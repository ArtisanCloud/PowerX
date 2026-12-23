package storagegovrepo

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	registry "github.com/ArtisanCloud/PowerX/pkg/corex/db/persistence/model/capability_registry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/sys/unix"
)

const (
	// IncrementalMaintenanceMode moves tuples within one fixed system table.
	IncrementalMaintenanceMode = "incremental"
	// IncrementalMaintenanceTable is the invocation notification relation ID.
	IncrementalMaintenanceTable = "capability-event-publications"
	incrementalAuditTable       = "capability-invocation-traces"
	// IncrementalMaintenanceNonWALBytes covers index growth, writes and runtime headroom.
	IncrementalMaintenanceNonWALBytes = 128 << 20
	// IncrementalMaintenanceMinimumPeakBytes preserves 128 MiB of WAL growth at minimum.
	IncrementalMaintenanceMinimumPeakBytes = 256 << 20
	incrementalBlockBytes                  = 8192
	incrementalPages                       = 1024
	incrementalPagesPerTransaction         = 32
	incrementalRowsPerTransaction          = 500
	incrementalMoveTimeLimit               = 4 * time.Second
	incrementalRollbackReserve             = time.Second
	incrementalTableLockRetry              = 2 * time.Second
	incrementalVersionsPerTransaction      = 1200
	incrementalSlicesPerRun                = 64
	incrementalSlicesPerPlan               = 512
	incrementalMinimumSliceTime            = 4 * time.Minute
	incrementalTruncationRetries           = 2
	incrementalWALBurstBytes               = 96 << 20
	incrementalDefaultRound                = 12 * time.Minute
	incrementalStatementLimit              = 12 * time.Minute
)

var (
	// These errors report an intentional stop with a known outcome.
	ErrIncrementalUnsupported = errors.New("database_maintenance_incremental_unsupported")
	ErrIncrementalFSM         = errors.New("database_maintenance_incremental_fsm_required")
	ErrIncrementalCapacity    = errors.New("database_maintenance_incremental_no_headroom")
	ErrIncrementalProtected   = errors.New("database_maintenance_incremental_protected_tail")
	ErrIncrementalLimit       = errors.New("database_maintenance_incremental_limit")
	ErrIncrementalWAL         = errors.New("database_maintenance_incremental_wal_budget")
	ErrIncrementalNoReclaim   = errors.New("database_maintenance_incremental_no_reclaim")
	// ErrIncrementalTableLock indicates that the table lock was refused and the move transaction rolled back.
	ErrIncrementalTableLock = errors.New("database_maintenance_incremental_table_lock")
	// ErrIncrementalLongTransaction 表示集群配置受支持，但仍有超过安全阈值的事务。
	ErrIncrementalLongTransaction = errors.New("database_maintenance_incremental_long_transaction")
	// ErrIncrementalWALProbeTimeout identifies only our read-only VACUUM guard's deadline.
	// A new attempt still requires independent confirmation that its session is gone.
	ErrIncrementalWALProbeTimeout = errors.New("database_maintenance_incremental_wal_probe_timeout")
)

// IncrementalWALStop records the protection measurement in the maintenance receipt.
type IncrementalWALStop struct {
	Phase         string `json:"phase"`
	Metric        string `json:"metric"`
	ObservedBytes int64  `json:"observed_bytes"`
	LimitBytes    int64  `json:"limit_bytes"`
}

func (e *IncrementalWALStop) Error() string { return ErrIncrementalWAL.Error() }
func (e *IncrementalWALStop) Unwrap() error { return ErrIncrementalWAL }

// IncrementalBatchStop carries the stopped slice into the durable terminal receipt.
type IncrementalBatchStop struct {
	Batch MaintenanceIncrementalBatch
	cause error
}

func (e *IncrementalBatchStop) Error() string { return e.cause.Error() }
func (e *IncrementalBatchStop) Unwrap() error { return e.cause }

func checkIncrementalWALFiles(phase string, measured, limit int64) error {
	if measured >= limit {
		return &IncrementalWALStop{Phase: phase, Metric: "wal_file_bytes", ObservedBytes: measured, LimitBytes: limit}
	}
	return nil
}

// ValidMaintenanceRequest checks mode and relation IDs, including recovered runs.
func ValidMaintenanceRequest(mode string, ids []string) bool {
	switch mode {
	case "reuse", "compact":
		return ValidMaintenanceTables(ids)
	case IncrementalMaintenanceMode:
		return len(ids) == 1 && (ids[0] == IncrementalMaintenanceTable || ids[0] == incrementalAuditTable)
	default:
		return false
	}
}

// IncrementalMaintenanceError identifies bounded, deliberate stops that need no session reconciliation.
func IncrementalMaintenanceError(e error) bool {
	return errors.Is(e, ErrIncrementalUnsupported) || errors.Is(e, ErrIncrementalFSM) ||
		errors.Is(e, ErrIncrementalCapacity) || errors.Is(e, ErrIncrementalProtected) ||
		errors.Is(e, ErrIncrementalLimit) || errors.Is(e, ErrIncrementalWAL) || errors.Is(e, ErrIncrementalNoReclaim) ||
		errors.Is(e, ErrIncrementalLongTransaction)
}

type incrementalQueryer interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// Lock the relation before rechecking this catalog contract in every write transaction.
// Exclude dependencies that could execute SQL or write to another relation during UPDATE.
func incrementalTableSafe(ctx context.Context, c incrementalQueryer, name string, table MaintenanceTable) (bool, error) {
	var safe bool
	e := c.QueryRowContext(ctx, `
SELECT EXISTS(
 SELECT FROM pg_catalog.pg_class c JOIN pg_catalog.pg_am am ON am.oid=c.relam
 WHERE c.oid=$1 AND c.oid=pg_catalog.to_regclass($2)
 AND ($4=0 OR pg_catalog.pg_relation_filenode(c.oid)::bigint=$4)
 AND c.relkind='r' AND c.relpersistence='p' AND am.amname='heap' AND c.reltablespace IN(0,1663)
 AND NOT c.relrowsecurity AND NOT c.relforcerowsecurity AND NOT c.relhasrules
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_inherits WHERE c.oid IN(inhparent,inhrelid))
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_trigger WHERE tgrelid=c.oid)
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_constraint WHERE c.oid IN(conrelid,confrelid) AND contype NOT IN('p','u'))
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_attribute WHERE attrelid=c.oid AND attnum>0 AND NOT attisdropped
  AND (attgenerated<>'' OR atttypid NOT IN ('pg_catalog.int4'::regtype,'pg_catalog.int8'::regtype,'pg_catalog.uuid'::regtype,
     'pg_catalog.varchar'::regtype,'pg_catalog.bpchar'::regtype,'pg_catalog.text'::regtype,'pg_catalog.timestamptz'::regtype,
     'pg_catalog.jsonb'::regtype,'pg_catalog.bool'::regtype)))
 AND (SELECT count(*) FROM pg_catalog.pg_attribute WHERE attrelid=c.oid AND NOT attisdropped
  AND (attname IN('record_class','status') AND atttypid='pg_catalog.varchar'::regtype
   OR attname='deleted_at' AND atttypid='pg_catalog.timestamptz'::regtype
   OR NOT $3 AND (attname='topic' AND atttypid='pg_catalog.varchar'::regtype
    OR attname='payload' AND atttypid='pg_catalog.jsonb'::regtype AND attnotnull
    OR attname='terminal_at' AND atttypid='pg_catalog.timestamptz'::regtype)
   OR $3 AND (attname IN('request_payload','response_payload') AND atttypid='pg_catalog.jsonb'::regtype
    OR attname='completed_at' AND atttypid='pg_catalog.timestamptz'::regtype)))=6
 AND (SELECT count(*) FROM pg_catalog.pg_index WHERE indrelid=c.oid)<=CASE WHEN $3 THEN 11 ELSE 8 END
 AND NOT EXISTS(
   SELECT FROM pg_catalog.pg_index i JOIN pg_catalog.pg_class ix ON ix.oid=i.indexrelid
   JOIN pg_catalog.pg_am iam ON iam.oid=ix.relam
   WHERE i.indrelid=c.oid AND (iam.amname<>'btree' OR NOT i.indisvalid OR NOT i.indisready
    OR i.indexprs IS NOT NULL OR i.indpred IS NOT NULL OR ix.reltablespace NOT IN(0,1663)
    OR EXISTS(SELECT FROM pg_catalog.pg_opclass oc WHERE oc.oid=ANY(i.indclass)
             AND oc.opcnamespace<>'pg_catalog'::regnamespace)))
)`, table.OID, name, table.ID == incrementalAuditTable, table.filenode).Scan(&safe)
	return safe, e
}

func checkIncrementalCluster(ctx context.Context, c incrementalQueryer) error {
	var supported, longTransaction bool
	e := c.QueryRowContext(ctx, `
SELECT current_setting('server_version_num')::int BETWEEN 160000 AND 169999
 AND current_setting('block_size')::int=8192
 AND pg_size_bytes(current_setting('wal_segment_size'))<=16777216
 AND current_setting('archive_mode')='off'
 AND pg_has_role(current_user,'pg_read_all_stats','USAGE')
 AND pg_catalog.has_function_privilege('pg_catalog.pg_ls_waldir()','EXECUTE')
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_replication_slots)
 AND NOT EXISTS(SELECT FROM pg_catalog.pg_prepared_xacts),
 `+maintenanceLongTransactionSQL).Scan(&supported, &longTransaction)
	if e != nil {
		return e
	}
	if !supported {
		return ErrIncrementalUnsupported
	}
	if longTransaction {
		return ErrIncrementalLongTransaction
	}
	return nil
}

func (r *DatabaseMaintenanceRepository) incrementalDiskSafe() bool {
	var data, wal, disk unix.Stat_t
	walPath := filepath.Join(r.dataDirectory, "pg_wal")
	walInfo, e := os.Lstat(walPath)
	return e == nil && walInfo.IsDir() && unix.Stat(r.dataDirectory, &data) == nil &&
		unix.Stat(walPath, &wal) == nil && unix.Stat(r.filesystem, &disk) == nil &&
		data.Ino == r.directoryInode && uint64(data.Dev) == r.directoryDevice && data.Dev == wal.Dev && data.Dev == disk.Dev
}

func incrementalFSM(ctx context.Context, c incrementalQueryer) (string, error) {
	var schema string
	e := c.QueryRowContext(ctx, `
SELECT n.nspname
FROM pg_catalog.pg_extension e JOIN pg_catalog.pg_depend d ON d.refobjid=e.oid
JOIN pg_catalog.pg_proc p ON d.objid=p.oid
JOIN pg_catalog.pg_namespace n ON n.oid=p.pronamespace
WHERE e.extname='pg_freespacemap' AND d.deptype='e' AND d.refclassid='pg_extension'::regclass
 AND d.classid='pg_proc'::regclass AND p.proname='pg_freespace'
 AND p.proargtypes='2205 20'::oidvector AND p.probin='$libdir/pg_freespacemap'
 AND p.prosrc='pg_freespace' AND pg_catalog.has_function_privilege(p.oid,'EXECUTE')
 AND pg_catalog.has_schema_privilege(n.oid,'USAGE')
`).Scan(&schema)
	if errors.Is(e, sql.ErrNoRows) {
		return "", ErrIncrementalFSM
	}
	return pgx.Identifier{schema, "pg_freespace"}.Sanitize(), e
}

func (r *DatabaseMaintenanceRepository) incrementalReady(ctx context.Context, c *sql.Conn, snap MaintenanceSnapshot, id string) (MaintenanceTable, string, error) {
	if !snap.LocalDiskVerified || !r.incrementalDiskSafe() {
		return MaintenanceTable{}, "", ErrMaintenanceDisk
	}
	if e := checkIncrementalCluster(ctx, c); e != nil {
		return MaintenanceTable{}, "", e
	}
	for _, t := range snap.Tables {
		if t.ID != id {
			continue
		}
		name := pgx.Identifier{r.schema, maintenanceTables[t.ID]}.Sanitize()
		safe, e := incrementalTableSafe(ctx, c, name, t)
		if e != nil {
			return MaintenanceTable{}, "", e
		}
		if !safe || !t.DefaultTablespace {
			return MaintenanceTable{}, "", ErrIncrementalUnsupported
		}
		fsm, e := incrementalFSM(ctx, c)
		return t, fsm, e
	}
	return MaintenanceTable{}, "", ErrMaintenanceTarget
}

// CheckIncremental validates the tail. The sampled free space only ranks candidates.
// It never authorizes a move or counts toward the database target.
func (r *DatabaseMaintenanceRepository) CheckIncremental(ctx context.Context, snap MaintenanceSnapshot, id string) (int64, error) {
	pool, e := r.pool()
	if e != nil {
		return 0, e
	}
	c, e := pool.Conn(ctx)
	if e != nil {
		return 0, e
	}
	defer c.Close()
	table, fsm, e := r.incrementalReady(ctx, c, snap, id)
	if e != nil {
		return 0, e
	}
	name := pgx.Identifier{r.schema, maintenanceTables[table.ID]}.Sanitize()
	end := table.HeapBytes / incrementalBlockBytes
	_, e = incrementalTailStart(ctx, c, name, fsm, table, max(1, end-incrementalPages), end)
	if e != nil {
		return 0, e
	}
	var estimate int64
	e = c.QueryRowContext(ctx, `SELECT COALESCE(avg(`+fsm+`($1::oid::regclass,b)) * $2::bigint,0)::bigint
FROM generate_series(0::bigint,$2::bigint-1,$3::bigint) b`, table.OID, end, max(int64(1), end/2048)).Scan(&estimate)
	return estimate, e
}

// Keep small relations on short slices. For larger ones, only use a fraction
// of the admitted WAL budget for the tail in a single slice. WAL itself is
// measured and guarded independently throughout the run.
func incrementalPageLimit(heapBytes, peakBytes int64) int64 {
	const maxPages = 16384
	walBudget := max(int64(0), peakBytes-IncrementalMaintenanceNonWALBytes)
	return max(int64(incrementalPages), min(int64(maxPages), heapBytes/(128*incrementalBlockBytes), incrementalPagesForWAL(walBudget)))
}

func incrementalPagesForWAL(remainingBytes int64) int64 {
	return max(int64(incrementalPages), remainingBytes/(2*incrementalBlockBytes))
}

func growIncrementalWindow(pages, limit int64, batch MaintenanceIncrementalBatch) int64 {
	if batch.VacuumAttempts == 1 && batch.ElapsedMS < incrementalMinimumSliceTime.Milliseconds() &&
		batch.HeapReclaimedBytes >= pages*incrementalBlockBytes && batch.TableChangeBytes != nil && *batch.TableChangeBytes < 0 {
		return min(2*pages, limit)
	}
	return max(int64(incrementalPages), pages/2)
}

// WAL traffic can be recycled into existing files. Keep separate limits for
// generated WAL and the net increase in space occupied by the WAL directory.
type incrementalWALSample struct {
	lsn          string
	trafficBytes int64
	fileBytes    int64
}

const incrementalWALFilesSQL = `SELECT COALESCE(sum(size),0)::bigint FROM pg_catalog.pg_ls_waldir()`

func incrementalWALFiles(ctx context.Context, c incrementalQueryer) (int64, error) {
	var bytes int64
	e := c.QueryRowContext(ctx, incrementalWALFilesSQL).Scan(&bytes)
	return bytes, e
}

func sampleIncrementalWAL(ctx context.Context, c incrementalQueryer, from string) (incrementalWALSample, error) {
	var s incrementalWALSample
	e := c.QueryRowContext(ctx, `SELECT lsn::text, pg_catalog.pg_wal_lsn_diff(lsn,$1::pg_lsn)::bigint,
(`+incrementalWALFilesSQL+`)
FROM pg_catalog.pg_current_wal_insert_lsn() AS lsn`, from).Scan(&s.lsn, &s.trafficBytes, &s.fileBytes)
	return s, e
}

func (r *DatabaseMaintenanceRepository) executeIncremental(ctx context.Context, c *sql.Conn, snap MaintenanceSnapshot, id string, peakBytes int64, pid int, guard func(context.Context) error, report func(MaintenanceIncrementalReport) error, plan MaintenanceIncrementalPlan) error {
	if !plan.Until.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, plan.Until)
		defer cancel()
	}
	table, fsm, e := r.incrementalReady(ctx, c, snap, id)
	if e != nil {
		return e
	}
	if _, e = c.ExecContext(ctx, `SELECT set_config('search_path','pg_catalog,pg_temp',false),
set_config('lock_timeout','500ms',false),set_config('vacuum_cost_delay','5ms',false),
set_config('vacuum_cost_limit','200',false),set_config('statement_timeout',$1,false)`,
		fmt.Sprintf("%dms", incrementalStatementLimit.Milliseconds())); e != nil {
		return e
	}
	name := pgx.Identifier{r.schema, maintenanceTables[id]}.Sanitize()
	if e = c.QueryRowContext(ctx, `SELECT pg_relation_filenode($1::oid)::bigint
WHERE to_regclass($2)=$1::oid`, table.OID, name).Scan(&table.filenode); e != nil {
		if errors.Is(e, sql.ErrNoRows) {
			return ErrMaintenanceTarget
		}
		return e
	}
	initialWAL, e := sampleIncrementalWAL(ctx, c, "0/0")
	if e != nil {
		return e
	}
	walGrowthBudget := peakBytes - IncrementalMaintenanceNonWALBytes
	walLimit := initialWAL.fileBytes + walGrowthBudget
	burstStart := initialWAL.lsn
	check := func(ctx context.Context) error {
		if e := guard(ctx); e != nil {
			return e
		}
		if !r.incrementalDiskSafe() {
			return ErrMaintenanceDisk
		}
		return checkIncrementalCluster(ctx, c)
	}
	pace := func(ctx context.Context) error {
		sample, e := sampleIncrementalWAL(ctx, c, burstStart)
		if e != nil {
			return e
		}
		if sample.trafficBytes < incrementalWALBurstBytes && sample.fileBytes < walLimit {
			return nil
		}
		for attempt := 0; attempt < 15; attempt++ {
			timer := time.NewTimer(2 * time.Second)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			}
			if e = check(ctx); e != nil {
				return e
			}
			// Resume only under the same task-level file growth limit and after
			// observing a quiet interval. A busy cluster gets priority.
			next, err := sampleIncrementalWAL(ctx, c, sample.lsn)
			if err != nil {
				return err
			}
			if next.trafficBytes < incrementalWALBurstBytes/4 && next.fileBytes < walLimit {
				burstStart = next.lsn
				return nil
			}
			sample = next
		}
		if e = checkIncrementalWALFiles("relocation", sample.fileBytes, walLimit); e != nil {
			return e
		}
		return &IncrementalWALStop{Phase: "relocation", Metric: "wal_quiet_interval_bytes",
			ObservedBytes: sample.trafficBytes, LimitBytes: incrementalWALBurstBytes / 4}
	}
	if e = incrementalMeasure(ctx, c, name, &table); e != nil {
		return e
	}
	resume := plan.Resume
	if resume == nil {
		resume = &MaintenanceIncrementalResume{}
	}
	if !resume.initialized {
		resume.initialized = true
		resume.walBaseline = initialWAL.fileBytes
		resume.tableBaseline = table.TotalBytes
		resume.pages = incrementalPages
	}
	// Small relations need fewer repeated index passes.
	slices := min(incrementalSlicesPerRun, max(4, table.HeapBytes/(32<<20)))
	pageLimit := incrementalPageLimit(table.HeapBytes, peakBytes)
	runSlice := func(ctx context.Context, batch *MaintenanceIncrementalBatch) error {
		batch.StopPhase = "checks"
		if e := check(ctx); e != nil {
			return e
		}
		batch.StopPhase = "measurement"
		if e := incrementalMeasure(ctx, c, name, &table); e != nil {
			return e
		}
		// Only verified net shrink can offset WAL growth. Recalculate using the
		// current relation size so concurrent growth also consumes that credit.
		walLimit = resume.walBaseline + walGrowthBudget + max(0, resume.tableBaseline-table.TotalBytes)
		walBytes, err := incrementalWALFiles(ctx, c)
		if err != nil {
			return err
		}
		if err = checkIncrementalWALFiles("relocation", walBytes, walLimit); err != nil {
			return err
		}
		// 批量先受当前 WAL 余量约束，每次写入仍执行原有保护检查。
		resume.pages = min(resume.pages, pageLimit, incrementalPagesForWAL(walLimit-walBytes))
		end := table.HeapBytes / incrementalBlockBytes
		batch.StopPhase = "eligibility"
		start, e := incrementalTailStart(ctx, c, name, fsm, table, max(1, end-resume.pages), end)
		if e != nil {
			return e
		}
		batch.TailPages = end - start
		batch.StopPhase = "relocation"
		checkSlice := func() error { return check(ctx) }
		paceSlice := func() error { return pace(ctx) }
		if e := prepareIncrementalTail(ctx, c, name, table, start, end, checkSlice, paceSlice, walLimit); e != nil {
			return e
		}
		after, e := r.reclaimIncrementalTail(ctx, c, name, table, start, end, walLimit, pid, checkSlice, paceSlice, batch)
		if e != nil {
			return e
		}
		change := after.TotalBytes - table.TotalBytes
		batch.TableChangeBytes = &change
		batch.HeapReclaimedBytes = max(0, table.HeapBytes-after.HeapBytes)
		if batch.HeapReclaimedBytes == 0 {
			if batch.StopPhase != "tail_refilled" {
				batch.StopPhase = "tail_not_truncated"
			}
			return ErrIncrementalNoReclaim
		}
		if change >= 0 {
			batch.StopPhase = "table_not_smaller"
			return ErrIncrementalNoReclaim
		}
		batch.StopPhase = ""
		return nil
	}
	targetReached := func(ctx context.Context) (bool, error) {
		if plan.TargetDatabaseBytes == 0 {
			return false, nil
		}
		var current int64
		err := c.QueryRowContext(ctx, "SELECT pg_catalog.pg_database_size(pg_catalog.current_database())").Scan(&current)
		return current <= plan.TargetDatabaseBytes, err
	}
	plan.Resume = resume
	return runIncrementalRounds(ctx, slices, plan, targetReached,
		runSlice, func(result MaintenanceIncrementalReport) error {
			if result.Batch != nil {
				resume.pages = growIncrementalWindow(resume.pages, pageLimit, *result.Batch)
			}
			return report(result)
		})
}

// IncrementalTransactionReady 复查长事务是否结束，同时核验集群仍支持分批缩容。
func (r *DatabaseMaintenanceRepository) IncrementalTransactionReady(ctx context.Context) (bool, error) {
	pool, err := r.pool()
	if err != nil {
		return false, err
	}
	err = checkIncrementalCluster(ctx, pool)
	if errors.Is(err, ErrIncrementalLongTransaction) {
		return false, nil
	}
	return err == nil, err
}

// IncrementalRecoveryReady verifies that WAL pressure eased without moving the approved ceiling.
func (r *DatabaseMaintenanceRepository) IncrementalRecoveryReady(ctx context.Context, stop *IncrementalWALStop, peakBytes int64) (bool, error) {
	pool, err := r.pool()
	if err != nil {
		return false, err
	}
	if stop.Metric == "wal_file_bytes" {
		files, err := incrementalWALFiles(ctx, pool)
		margin := min(int64(64<<20), (peakBytes-IncrementalMaintenanceNonWALBytes)/2)
		return files <= stop.LimitBytes-margin, err
	}
	if stop.Metric != "wal_quiet_interval_bytes" {
		return false, ErrMaintenanceUnavailable
	}
	first, err := sampleIncrementalWAL(ctx, pool, "0/0")
	if err != nil {
		return false, err
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false, ctx.Err()
	case <-timer.C:
	}
	next, err := sampleIncrementalWAL(ctx, pool, first.lsn)
	return next.trafficBytes < stop.LimitBytes, err
}

func runIncrementalRounds(ctx context.Context, slices int64, plan MaintenanceIncrementalPlan, targetReached func(context.Context) (bool, error),
	runSlice func(context.Context, *MaintenanceIncrementalBatch) error, report func(MaintenanceIncrementalReport) error) error {
	progress := plan.Resume
	if progress == nil {
		progress = &MaintenanceIncrementalResume{}
	}
	continuous := !plan.Until.IsZero()
	roundDuration := incrementalDefaultRound
	if continuous && plan.RoundDuration > 0 {
		roundDuration = plan.RoundDuration
	}
	windowEnd, hasWindowEnd := ctx.Deadline()
	estimate := incrementalMinimumSliceTime
	for {
		roundEnd := time.Now().Add(roundDuration)
		stopReason := "batch_limit"
		round := progress.round + 1
		for slice := int64(0); slice < slices; slice++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			reached, err := targetReached(ctx)
			if err != nil {
				return err
			}
			if reached {
				return report(MaintenanceIncrementalReport{StopReason: "target_reached"})
			}
			if continuous && hasWindowEnd && time.Until(windowEnd) < estimate {
				return report(MaintenanceIncrementalReport{StopReason: "time_budget"})
			}
			// A new round always admits its first slice, even after a slower previous round.
			if slice > 0 && time.Until(roundEnd) < estimate {
				stopReason = "time_budget"
				break
			}
			if progress.attempts == incrementalSlicesPerPlan {
				return report(MaintenanceIncrementalReport{StopReason: "batch_limit"})
			}
			progress.round = round
			progress.attempts++
			started := time.Now()
			batch := MaintenanceIncrementalBatch{}
			if continuous {
				batch.Round = round
				// Do not cancel a healthy VACUUM at a pacing boundary. The approved
				// window, cancellation, lease, disk and WAL guards still apply.
				err = runSlice(ctx, &batch)
			} else {
				work, cancel := context.WithDeadline(ctx, roundEnd)
				err = runSlice(work, &batch)
				cancel()
			}
			elapsed := time.Since(started)
			batch.ElapsedMS = elapsed.Milliseconds()
			if err != nil {
				if errors.Is(err, ErrIncrementalWAL) {
					progress.pages = max(int64(incrementalPages), progress.pages/2)
				}
				return &IncrementalBatchStop{Batch: batch, cause: err}
			}
			if err = report(MaintenanceIncrementalReport{Batch: &batch}); err != nil {
				return err
			}
			// The reporter updates the planned page count. Budget for growth
			// before admitting the next slice, including at a window boundary.
			if continuous && batch.TailPages > 0 && progress.pages > batch.TailPages {
				if hasWindowEnd && time.Until(windowEnd) < elapsed*2 {
					// Keep the proven size when only that size fits the window.
					progress.pages = max(int64(incrementalPages), batch.TailPages)
				} else {
					elapsed *= 2
				}
			}
			estimate = max(incrementalMinimumSliceTime, elapsed)
		}
		if !continuous {
			return report(MaintenanceIncrementalReport{StopReason: stopReason})
		}
	}
}

func incrementalMeasure(ctx context.Context, c *sql.Conn, name string, table *MaintenanceTable) error {
	e := c.QueryRowContext(ctx, `SELECT pg_relation_size(oid),pg_total_relation_size(oid)
FROM pg_class WHERE oid=to_regclass($1) AND oid=$2 AND pg_relation_filenode(oid)::bigint=$3`, name, table.OID, table.filenode).Scan(&table.HeapBytes, &table.TotalBytes)
	if errors.Is(e, sql.ErrNoRows) {
		return ErrMaintenanceTarget
	}
	return e
}

func prepareIncrementalTail(ctx context.Context, c *sql.Conn, name string, table MaintenanceTable, start, end int64, check, pace func() error, walLimit int64) error {
	pages := int64(incrementalPagesPerTransaction)
	retriedLock := false
	for end > start {
		if e := check(); e != nil {
			return e
		}
		if e := pace(); e != nil {
			return e
		}
		low := max(start, end-pages)
		e := moveIncrementalWindow(ctx, c, name, table, low, end, walLimit)
		if errors.Is(e, ErrIncrementalTableLock) {
			// Only one short retry per range. Persistent contention must release
			// the pinned connection and enter the worker's visible lock wait.
			if retriedLock {
				return e
			}
			retriedLock = true
			timer := time.NewTimer(incrementalTableLockRetry)
			select {
			case <-timer.C:
			case <-ctx.Done():
				timer.Stop()
				return errors.Join(e, ctx.Err())
			}
			continue
		}
		if errors.Is(e, ErrIncrementalLimit) && pages > 1 {
			pages /= 2
			continue
		}
		if e != nil {
			return e
		}
		retriedLock = false
		end = low
	}
	return nil
}

func (r *DatabaseMaintenanceRepository) reclaimIncrementalTail(ctx context.Context, c *sql.Conn, name string, table MaintenanceTable, start, end, walLimit int64, pid int, check, pace func() error, batch *MaintenanceIncrementalBatch) (MaintenanceTable, error) {
	after := table
	for attempt := 0; attempt <= incrementalTruncationRetries; attempt++ {
		batch.StopPhase = "checks"
		if e := check(); e != nil {
			return after, e
		}
		if e := pace(); e != nil {
			return after, e
		}
		safe, e := incrementalTableSafe(ctx, c, name, table)
		if e != nil {
			return after, e
		}
		if !safe {
			return after, ErrIncrementalUnsupported
		}
		if attempt > 0 {
			// VACUUM can finish index/heap cleanup but skip truncation, for
			// example if a concurrent reader holds the table. Retry the already
			// cleared tail without moving rows or cleaning the indexes again.
			var occupied bool
			e = c.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM ONLY `+name+` WHERE `+incrementalRange+`)`,
				incrementalTID(start), incrementalTID(end)).Scan(&occupied)
			if e != nil {
				return after, e
			}
			if occupied {
				batch.StopPhase = "tail_refilled"
				return after, nil
			}
		}
		batch.StopPhase = "vacuum"
		if e = r.vacuumIncrementalTail(ctx, c, name, walLimit, pid, batch); e != nil {
			return after, e
		}
		batch.StopPhase = "measurement"
		if e = incrementalMeasure(ctx, c, name, &after); e != nil || after.HeapBytes != table.HeapBytes {
			return after, e
		}
	}
	return after, nil
}

func (r *DatabaseMaintenanceRepository) vacuumIncrementalTail(ctx context.Context, c *sql.Conn, name string, walLimit int64, pid int, batch *MaintenanceIncrementalBatch) error {
	pool, e := r.pool()
	if e != nil {
		return e
	}
	// VACUUM's index pass may span multiple recycled WAL segments. Its cost
	// settings and deadline bound the work, while the task-wide WAL file
	// budget and the service's filesystem guard bound occupied space.
	walBytes, e := incrementalWALFiles(ctx, c)
	if e != nil {
		return e
	}
	if e = checkIncrementalWALFiles("vacuum", walBytes, walLimit); e != nil {
		return e
	}
	probe := func(check context.Context) (bool, error) {
		var bytes int64
		var waiting bool
		err := pool.QueryRowContext(check, `SELECT (`+incrementalWALFilesSQL+`), EXISTS(
 SELECT FROM pg_catalog.pg_stat_activity WHERE pid=$1 AND wait_event='VacuumTruncate')`, pid).Scan(&bytes, &waiting)
		if err != nil {
			return false, err
		}
		if err := checkIncrementalWALFiles("vacuum", bytes, walLimit); err != nil {
			return waiting, err
		}
		if !r.incrementalDiskSafe() {
			return waiting, ErrMaintenanceDisk
		}
		return waiting, nil
	}
	indexCleanup := "OFF"
	if batch.VacuumAttempts == 0 {
		indexCleanup = "ON"
	}
	batch.VacuumAttempts++
	waited, err := runGuardedIncrementalVacuum(ctx, probe, func(work context.Context) error {
		_, err := c.ExecContext(work, `VACUUM (TRUNCATE TRUE, INDEX_CLEANUP `+indexCleanup+`, PROCESS_TOAST FALSE,
SKIP_DATABASE_STATS TRUE, PARALLEL 0, BUFFER_USAGE_LIMIT '2MB') `+name)
		return err
	})
	if waited {
		batch.TruncateLockWaits++
	}
	return err
}

func runGuardedIncrementalVacuum(ctx context.Context, probe func(context.Context) (bool, error), vacuum func(context.Context) error) (bool, error) {
	work, stop := context.WithCancelCause(ctx)
	done := make(chan struct{})
	var observedTruncateLock bool
	go func() {
		defer close(done)
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-work.Done():
				return
			case <-tick.C:
				check, cancel := context.WithTimeoutCause(work, time.Second, ErrIncrementalWALProbeTimeout)
				waiting, err := probe(check)
				if errors.Is(err, context.DeadlineExceeded) && context.Cause(check) == ErrIncrementalWALProbeTimeout {
					err = ErrIncrementalWALProbeTimeout
				}
				cancel()
				observedTruncateLock = observedTruncateLock || waiting
				if work.Err() != nil {
					return
				}
				if err != nil {
					stop(err)
					return
				}
			}
		}
	}()
	err := vacuum(work)
	cause := context.Cause(work)
	stop(nil)
	<-done
	// A probe timeout or the worker's concurrent safety check must not
	// overwrite a separate SQL error (including 57014) or a successful VACUUM.
	if (cause == ErrIncrementalWALProbeTimeout || ctx.Err() != nil) && !errors.Is(err, context.Canceled) {
		return observedTruncateLock, err
	}
	if cause != nil {
		return observedTruncateLock, cause
	}
	return observedTruncateLock, err
}

// Relocate untouched legacy notifications without adopting them into retention
// or changing their delivery state. Older table layouts can still relocate
// terminal rows; absent delivery evidence cannot qualify a legacy row.
const incrementalNotificationEligible = `COALESCE(CASE
 WHEN deleted_at IS NULL
  AND topic IN ('_topic.integration.gateway.invocation.succeeded','_topic.integration.gateway.invocation.failed')
  AND pg_column_size(payload)<=8192 AND pg_column_size(entry)<=8192
 THEN CASE
  WHEN record_class=$3 THEN terminal_at IS NOT NULL
   AND status IN ('published','dispatched','failed','unrouted','quarantined')
  WHEN record_class='legacy_unclassified' AND status='pending' AND terminal_at IS NULL THEN
   payload->>'status' IN ('completed','success','succeeded','failed','error','denied')
   AND NULLIF(payload->>'trace_id','') IS NOT NULL
   AND NULLIF(payload->>'tenant_uuid','') IS NOT NULL
   AND to_jsonb(entry) @> jsonb_build_object(
    'attempts',0, 'publish_time',NULL::timestamptz, 'delivery_receipt','',
    'trace_id',payload->>'trace_id', 'tenant_uuid',payload->>'tenant_uuid')
   AND COALESCE(to_jsonb(entry)->>'last_error','')=''
 END
END,false)`

// Legacy traces predate completed_at. Only relocate intact completed traces
// with no publication link. Do not backfill timestamps or change retention.
// JSON access fails closed for older layouts without the identity columns.
const incrementalAuditEligible = `COALESCE(CASE
 WHEN deleted_at IS NULL AND pg_column_size(entry)<=8192
  AND coalesce(pg_column_size(request_payload),0)+coalesce(pg_column_size(response_payload),0)<=8192
 THEN CASE
  WHEN record_class=$3 THEN completed_at IS NOT NULL
   AND status IN ('completed','success','succeeded','failed','error','denied')
  WHEN record_class='legacy_unclassified' AND status='completed' AND completed_at IS NULL THEN
   to_jsonb(entry) @> '{"event_published":false,"event_publication_id":null}'::jsonb
   AND nullif(btrim(to_jsonb(entry)->>'uuid'),'') IS NOT NULL
   AND nullif(btrim(to_jsonb(entry)->>'tenant_uuid'),'') IS NOT NULL
   AND nullif(btrim(to_jsonb(entry)->>'trace_id'),'') IS NOT NULL
   AND nullif(btrim(to_jsonb(entry)->>'capability_id'),'') IS NOT NULL
   AND to_jsonb(entry)->>'created_at' IS NOT NULL
   AND to_jsonb(entry)->>'updated_at' IS NOT NULL
   AND coalesce(to_jsonb(entry)->>'error_summary','')=''
 END
END,false)`

func incrementalPolicy(id string) (eligible, class, selfAssignment string) {
	if id == incrementalAuditTable {
		return incrementalAuditEligible, registry.InvocationAuditClass, "response_payload=response_payload"
	}
	return incrementalNotificationEligible, registry.InvocationNotificationClass, "payload=payload"
}

const incrementalRange = `ctid >= $1::tid AND ctid < $2::tid`

func incrementalTID(block int64) string {
	return fmt.Sprintf("(%d,0)", block)
}

// Use only the suffix strictly after the last protected heap block. Row
// eligibility is checked again under the relation lock before every UPDATE.
func incrementalTailStart(ctx context.Context, c *sql.Conn, name, fsm string, table MaintenanceTable, start, end int64) (int64, error) {
	if end <= start {
		return 0, ErrIncrementalNoReclaim
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	eligible, class, _ := incrementalPolicy(table.ID)
	var lastProtected, lastOccupied sql.NullInt64
	// Expose the PostgreSQL block number only for tuples in the TID range.
	e := c.QueryRowContext(ctx, `SELECT max(block) FILTER (WHERE NOT eligible), max(block)
FROM (SELECT (ctid::text::point)[0]::bigint AS block, (`+eligible+`) AS eligible
      FROM ONLY `+name+` AS entry WHERE `+incrementalRange+`) AS tail`,
		incrementalTID(start), incrementalTID(end), class).Scan(&lastProtected, &lastOccupied)
	if e != nil {
		return 0, e
	}
	if lastProtected.Valid {
		start = lastProtected.Int64 + 1
		// PG16 lazy VACUUM uses the lesser of 1000 blocks and rel_pages/16
		// to decide whether to attempt truncation.
		if end-start < max(int64(1), min(int64(1000), end/16)) {
			return 0, ErrIncrementalProtected
		}
	}
	if !lastOccupied.Valid || lastOccupied.Int64 < start {
		return start, nil
	}
	var space bool
	early := min(start, end*7/10)
	step := max(int64(1), early/2048)
	e = c.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM generate_series(0::bigint,$2::bigint-1,$3::bigint) b
WHERE `+fsm+`($1::oid::regclass,b)>=2048 OFFSET 7)`, table.OID, early, step).Scan(&space)
	if e != nil {
		return 0, e
	}
	if !space {
		return 0, ErrIncrementalCapacity
	}
	return start, nil
}

func moveIncrementalWindow(parent context.Context, c *sql.Conn, name string, table MaintenanceTable, start, end, walLimit int64) error {
	ctx, cancel := context.WithTimeout(parent, incrementalMoveTimeLimit)
	defer cancel()
	tx, e := c.BeginTx(ctx, nil)
	if e != nil {
		return e
	}
	defer tx.Rollback()
	if _, e = tx.ExecContext(ctx, `LOCK TABLE ONLY `+name+` IN SHARE UPDATE EXCLUSIVE MODE NOWAIT`); e != nil {
		var pgError *pgconn.PgError
		if errors.As(e, &pgError) && pgError.Code == "55P03" {
			if rollbackError := tx.Rollback(); rollbackError != nil {
				return fmt.Errorf("rollback of refused relocation table lock: %w", rollbackError)
			}
			return fmt.Errorf("%w: %w", ErrIncrementalTableLock, e)
		}
		return e
	}
	safe, e := incrementalTableSafe(ctx, tx, name, table)
	if e != nil {
		return e
	}
	if !safe {
		return ErrIncrementalUnsupported
	}
	var positions string
	var remaining int
	var protected bool
	lo, hi := incrementalTID(start), incrementalTID(end)
	eligible, class, assignment := incrementalPolicy(table.ID)
	e = tx.QueryRowContext(ctx, `WITH candidates AS MATERIALIZED (
 SELECT ctid AS position,(`+eligible+`) AS eligible FROM ONLY `+name+` AS entry
 WHERE `+incrementalRange+` LIMIT $4 FOR UPDATE NOWAIT
)
SELECT COALESCE(array_agg(position),'{}')::text,count(*),COALESCE(bool_or(NOT eligible),false)
FROM candidates`, lo, hi, class, incrementalRowsPerTransaction+1).Scan(&positions, &remaining, &protected)
	if e != nil {
		return e
	}
	if protected {
		return ErrIncrementalProtected
	}
	if remaining > incrementalRowsPerTransaction {
		return ErrIncrementalLimit
	}
	written := 0
	for attempt := 0; remaining > 0 && attempt < 16; attempt++ {
		written += remaining
		if written > incrementalVersionsPerTransaction {
			return ErrIncrementalLimit
		}
		// 让 PostgreSQL 先取消慢 UPDATE，给同一维护连接留出回滚时间。
		// 只有本次搬行的预算耗尽才能缩小窗口，外层取消仍应停止整轮。
		deadline, _ := ctx.Deadline()
		ms := (time.Until(deadline) - incrementalRollbackReserve).Milliseconds()
		if ms <= 0 {
			return rollbackSlowIncrementalMove(parent, tx)
		}
		if _, e = tx.ExecContext(ctx, `SELECT set_config('statement_timeout',$1,true)`, fmt.Sprintf("%dms", ms)); e != nil {
			return e
		}
		var moved, pastEnd int
		e = tx.QueryRowContext(ctx, `
WITH moved AS (
 UPDATE ONLY `+name+` SET `+assignment+` WHERE ctid=ANY($1::tid[]) RETURNING ctid
)
SELECT COALESCE(array_agg(ctid) FILTER (WHERE ctid >= $2::tid),'{}')::text,
 count(*),count(*) FILTER (WHERE ctid >= $3::tid)
FROM moved`, positions, lo, hi).Scan(&positions, &moved, &pastEnd)
		if e != nil {
			return incrementalUpdateError(parent, tx, e)
		}
		if pastEnd != 0 || moved != remaining {
			return ErrIncrementalCapacity
		}
		if e = tx.QueryRowContext(ctx, `SELECT cardinality($1::tid[])`, positions).Scan(&remaining); e != nil {
			return e
		}
		walBytes, e := incrementalWALFiles(ctx, tx)
		if e != nil {
			return e
		}
		if e = checkIncrementalWALFiles("relocation", walBytes, walLimit); e != nil {
			return e
		}
	}
	var occupied bool
	e = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM ONLY `+name+` WHERE `+incrementalRange+`)
 OR pg_relation_size($3::oid)>$4 OR pg_total_relation_size($3::oid)>$5`,
		lo, hi, table.OID, table.HeapBytes, table.TotalBytes+(32<<20)).Scan(&occupied)
	if e != nil {
		return e
	}
	if remaining > 0 || occupied {
		return ErrIncrementalCapacity
	}
	return tx.Commit()
}

func incrementalUpdateError(parent context.Context, tx *sql.Tx, err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" || pgErr.Message != "canceling statement due to statement timeout" {
		return err
	}
	return rollbackSlowIncrementalMove(parent, tx)
}

func rollbackSlowIncrementalMove(parent context.Context, tx *sql.Tx) error {
	if err := tx.Rollback(); err != nil {
		return fmt.Errorf("rollback of timed out relocation: %w", err)
	}
	if err := parent.Err(); err != nil {
		return err
	}
	if deadline, ok := parent.Deadline(); ok && time.Until(deadline) <= incrementalRollbackReserve {
		return context.DeadlineExceeded
	}
	return ErrIncrementalLimit
}
