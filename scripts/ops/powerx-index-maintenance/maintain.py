"""PowerX native PostgreSQL 16 index maintenance. Dry-run unless --daily."""
import argparse
import datetime as dt
import fcntl
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import time
import urllib.request
import uuid

MIB = 1 << 20
BJ = dt.timezone(dt.timedelta(hours=8))
DATA = Path("/var/lib/postgresql/16/main")
STATE = Path("/var/lib/powerx-index-maintenance")
DATABASES = ("powerx_pro", "powerx_dev")
LOCKS = ("/run/lock/powerx-release-200.lock", "/var/lib/powerx-idle-retention/worker.lock")
TRACES = "capability_registry_invocation_traces"
EVENTS = "capability_registry_event_publications"
# Only reviewed plain B-tree definitions. Never take a SQL identifier from an API.
KEYS = {
    "idx_capability_trace_retention": (TRACES, "tenant_uuid, status, completed_at"),
    "idx_capability_event_retention": (EVENTS, "tenant_uuid, status, terminal_at"),
    "idx_capability_event_trace": (EVENTS, "trace_id"),
    "idx_capability_invocation_trace": (TRACES, "trace_id"),
    "idx_capability_trace_publication": (TRACES, "event_publication_id"),
    "idx_capability_invocation_capability": (TRACES, "capability_id"),
    "idx_capability_invocation_caller": (TRACES, "caller_subject"),
    "idx_capability_invocation_status": (TRACES, "status"),
    "idx_capability_invocation_plugin": (TRACES, "plugin_id"),
    "idx_capability_invocation_tenant": (TRACES, "tenant_uuid"),
    "idx_capability_event_status": (EVENTS, "status"),
    "idx_capability_event_topic": (EVENTS, "topic"),
    "idx_capability_event_tenant": (EVENTS, "tenant_uuid"),
}
for relation in (TRACES, EVENTS):
    KEYS[relation + "_pkey"] = (relation, "id")
    KEYS["idx_public_" + relation + "_uuid"] = (relation, "uuid, uuid")
    KEYS["idx_public_" + relation + "_deleted_at"] = (relation, "deleted_at")


def definition(name):
    table, columns = KEYS[name]
    unique = "UNIQUE " if name.endswith(("_pkey", "_uuid")) else ""
    return f"CREATE {unique}INDEX {name} ON public.{table} USING btree ({columns})"


def require(value, reason):
    if not value:
        raise RuntimeError(reason)


def now():
    return dt.datetime.now(BJ)


def window(clock):
    # Reserve 10 minutes for the 5-minute statement plus verification.
    return dt.time(2) <= clock.astimezone(BJ).time() < dt.time(5, 50)


def saving(row):
    if (row["name"] not in KEYS or row["ddl"] != definition(row["name"])
            or not row["healthy"] or not row["fresh"] or not row["width"]
            or row["rows"] <= 0 or row["size"] < 256 * MIB):
        return 0
    # Overestimate packed bytes to tolerate page splits and imperfect statistics.
    budget = MIB + 2 * (32 + row["width"]) * row["rows"]
    delta = row["size"] - budget
    return delta if delta >= 128 * MIB and delta * 100 >= row["size"] * 40 else 0


def record(state, rows, clock):
    """Missing day, changed physical file, bad sample or healthy size resets streak."""
    today = clock.astimezone(BJ).date()
    previous = state.get("observations", {})
    current = {}
    for row in rows:
        key = row["db"] + "." + row["name"]
        old = previous.get(key, {})
        identity = [row[k] for k in ("cluster", "database", "table_oid", "oid", "node", "ddl")]
        streak = 0
        benefit = saving(row)
        if benefit:
            streak = 1
            if old.get("identity") == identity:
                if old["day"] == str(today - dt.timedelta(days=1)):
                    streak += old["days"]
                elif old["day"] == str(today):
                    streak = max(1, old["days"])
        current[key] = dict(day=str(today), identity=identity, days=streak,
                            size=row["size"], estimated_saving=benefit)
    state["observations"] = current


def select_index(state, clock):
    clock = clock.astimezone(BJ)
    if not window(clock) or state.get("pending") or state.get("last_day") == str(clock.date()):
        return None
    cutoff = clock.timestamp() - 7 * 86400
    options = [(obs["estimated_saving"], key) for key, obs in state["observations"].items()
               if obs["day"] == str(clock.date()) and obs["days"] >= 3
               and state.get("cooldown", {}).get(key, 0) <= cutoff]
    return max(options)[1] if options else None


CATALOG = """
SELECT coalesce(json_agg(q),'[]') FROM (
 SELECT current_database() AS db, (pg_control_system()).system_identifier::text AS cluster,
 d.oid::bigint AS database,t.oid::bigint AS table_oid,c.oid::bigint AS oid,
 c.relfilenode::bigint AS node,c.relname AS name,pg_relation_size(c.oid) AS size,
 pg_get_indexdef(c.oid) AS ddl,
 (i.indisvalid AND i.indisready AND i.indislive AND NOT i.indisexclusion
  AND c.reltablespace=0 AND t.reltablespace=0 AND t.relkind='r' AND c.relkind='i'
  AND t.relpersistence='p' AND pg_get_userbyid(t.relowner)=current_user
  AND i.indexprs IS NULL AND i.indpred IS NULL AND am.amname='btree') AS healthy,
 greatest(t.reltuples::bigint,c.reltuples::bigint,st.n_live_tup) AS rows,
 (greatest(st.last_analyze,st.last_autoanalyze)>now()-interval '7 days'
  AND st.n_mod_since_analyze <= greatest(1000,st.n_live_tup/5)) AS fresh,
 (SELECT CASE WHEN count(*)=count(s.avg_width) THEN sum(8*((s.avg_width+7)/8)) END
  FROM unnest(i.indkey) AS k(num)
  LEFT JOIN pg_attribute a ON a.attrelid=t.oid AND a.attnum=k.num
  LEFT JOIN pg_stats s ON s.schemaname='public' AND s.tablename=t.relname
                       AND s.attname=a.attname AND NOT s.inherited) AS width,
 (SELECT count(*) FROM pg_constraint WHERE conindid=c.oid) AS constraints
 FROM pg_index i JOIN pg_class t ON t.oid=i.indrelid JOIN pg_class c ON c.oid=i.indexrelid
 JOIN pg_am am ON am.oid=c.relam JOIN pg_stat_user_tables st ON st.relid=t.oid
 JOIN pg_database d ON d.datname=current_database()
 WHERE t.oid IN ('public.capability_registry_invocation_traces'::regclass,
                 'public.capability_registry_event_publications'::regclass)
 LIMIT 65) q
"""

GUARDS = """
SELECT row_to_json(g) FROM (SELECT current_database() AS db,
 (pg_control_system()).system_identifier::text AS cluster,
 (SELECT oid::bigint FROM pg_database WHERE datname=current_database() AND dattablespace=1663) AS database,
 current_setting('data_directory') AS path, current_setting('server_version_num')::int/10000 AS major,
 pg_is_in_recovery() OR EXISTS (SELECT FROM pg_replication_slots)
 OR EXISTS (SELECT FROM pg_stat_replication) OR EXISTS (SELECT FROM pg_stat_progress_basebackup)
 OR EXISTS (SELECT FROM pg_stat_activity WHERE application_name LIKE 'px.dbmaint.%' AND state!='idle')
 OR EXISTS (SELECT FROM public.ops_storage_cleanup_runs WHERE tenant_id=0 AND deleted_at IS NULL
   AND instance_id LIKE 'db-maintenance:%' AND (state IN ('queued','running','executing','cancel_requested')
      OR (state='scheduled' AND (document->>'window_starts_at')::timestamptz < now()+interval '10 min')))
 AS busy,
 EXISTS (SELECT FROM pg_stat_progress_create_index) OR EXISTS (SELECT FROM pg_stat_progress_vacuum)
 OR EXISTS (SELECT FROM pg_stat_activity WHERE backend_type='client backend'
    AND (xact_start<now()-interval '30 seconds' OR cardinality(pg_blocking_pids(pid))>0)) AS contested,
 (SELECT sum(size) FROM pg_ls_waldir()) AS wal, pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0') AS lsn,
 pg_database_size(current_database()) AS db_bytes) g
"""


def command(db, app="px_index_observe", write=False):
    require(db in DATABASES, "database")
    options = ("-c statement_timeout=300s -c lock_timeout=4s -c maintenance_work_mem=96MB "
               "-c max_parallel_maintenance_workers=0 -c temp_file_limit=2GB" if write else
               "-c default_transaction_read_only=on -c statement_timeout=5s -c lock_timeout=400ms")
    return ["/usr/sbin/runuser", "-u", "powerx", "--", "/usr/bin/env", "-i", "PATH=/usr/bin:/bin",
            "PGAPPNAME=" + app, "PGOPTIONS=-c search_path=pg_catalog -c timezone=Asia/Shanghai " + options,
            "/usr/bin/psql", "-XwqAt", "-v", "ON_ERROR_STOP=1", "-h", "/var/run/postgresql",
            "-p", "5432", "-d", db]


def query(db, sql):
    result = subprocess.run(command(db), input=sql, text=True, timeout=8, capture_output=True)
    require(result.returncode == 0, "catalog_unavailable")
    return json.loads(result.stdout)


def catalog(db):
    rows = query(db, CATALOG)
    require(0 < len(rows) <= 64 and all(row["healthy"] for row in rows), "inspect_indexes")
    return [row for row in rows if row["name"] in KEYS]


def inspect_host(binding, during=False):
    readings = {}
    for db in DATABASES:
        info = query(db, GUARDS)
        require(info["db"] == db and info["cluster"] == binding["cluster"]
                and info["database"] == binding[db] and info["major"] == 16
                and info["path"] == str(DATA), "wrong_target")
        require(not info["busy"] and (during or not info["contested"]), "maintenance_busy")
        readings[db] = info
    require(DATA.stat().st_dev == (DATA / "pg_wal").stat().st_dev == (DATA / "base").stat().st_dev,
            "storage_unverified")
    for port, env in [(8080, "prod"), (8081, "dev")]:
        start = time.monotonic()
        with urllib.request.urlopen(f"http://127.0.0.1:{port}/api/v1/health", timeout=2) as response:
            data = json.load(response)["data"]
        require(data["status"] == "ok" and data["deployment_env"] == env
                and time.monotonic() - start < (1.2 if during else .5), "service_unhealthy")
    return readings


def resources(size, stats, start_lsn=None):
    free = shutil.disk_usage(DATA).free
    io = float(Path("/proc/pressure/io").read_text().splitlines()[1].split()[1].split("=")[1])
    if start_lsn is None:
        require(free > 9 * 1024 * MIB + size * 3 and stats["wal"] < 896 * MIB
                and io < 5 and os.getloadavg()[0] < 2.5, "resource_busy")
    else:
        require(free > 8 * 1024 * MIB and stats["wal"] < 1536 * MIB
                and 0 <= stats["lsn"] - start_lsn < 1024 * MIB, "resource_limit")
    return io


def statement(row):
    oid, database, table, node = (int(row[k]) for k in ("oid", "database", "table_oid", "node"))
    name = row["name"]
    require(row["ddl"] == definition(name), "unexpected_definition")
    # Same session key as DatabaseMaintenanceRepository.Execute. No transaction around REINDEX.
    digest = hashlib.sha256(f"powerx.database.maintenance/v1\0{database}".encode()).digest()
    key = int.from_bytes(digest[:8], "big", signed=True)
    return f"""SELECT pg_try_advisory_lock({key}) AND
 (SELECT oid={database} FROM pg_database WHERE datname=current_database())
 AND EXISTS (SELECT FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid
 WHERE c.oid='public.{name}'::regclass AND c.oid={oid} AND c.relfilenode={node}
 AND i.indrelid={table} AND i.indisvalid AND i.indisready AND i.indislive
 AND pg_get_indexdef(c.oid)='{definition(name)}')
 AND NOT EXISTS (SELECT FROM pg_stat_progress_vacuum WHERE relid={table})
 AND NOT EXISTS (SELECT FROM pg_stat_progress_create_index)
 AS permitted \\gset
\\if :permitted
REINDEX INDEX CONCURRENTLY public."{name}";
\\echo rebuilt
\\else
\\echo skipped
\\endif
"""


def rebuild(row, binding, start_lsn):
    db = row["db"]
    sql = statement(row)
    app = "px_reindex_" + uuid.uuid4().hex
    with subprocess.Popen(command(db, app, True), stdin=subprocess.PIPE,
                          stdout=subprocess.PIPE, text=True) as proc:
        try:
            proc.stdin.write(sql)
            proc.stdin.close()
            high_io = 0
            while True:
                try:
                    require(proc.wait(timeout=3) == 0, "reindex_failed")
                    result = proc.stdout.read().strip()
                    require(result in ("rebuilt", "skipped"), "unconfirmed")
                    return result == "rebuilt"
                except subprocess.TimeoutExpired:
                    info = inspect_host(binding, during=True)[db]
                    io = resources(row["size"], info, start_lsn)
                    high_io = high_io + 1 if io >= 65 else 0
                    require(high_io < 4 and os.getloadavg()[0] < 6, "io_pressure")
                    blocked = query(db, f"""SELECT count(*) FROM pg_stat_activity w
                        JOIN pg_stat_activity b ON b.pid=ANY(pg_blocking_pids(w.pid))
                        WHERE b.application_name='{app}' AND w.backend_type='client backend'
                        AND w.query_start < now()-interval '2 seconds'""")
                    require(not blocked, "blocking_clients")
        except BaseException:
            # Cancel only this invocation. Never terminate a user session or drop an index.
            query(db, f"""SELECT coalesce(bool_or(pg_cancel_backend(pid)),false)
                FROM pg_stat_activity WHERE application_name='{app}' AND datname=current_database()
                AND state='active' AND query LIKE 'REINDEX INDEX CONCURRENTLY%'""")
            raise


def verify(before, after):
    fields = ("db", "cluster", "database", "table_oid", "name", "ddl", "constraints")
    require(all(before[k] == after[k] for k in fields) and after["healthy"]
            and before["oid"] != after["oid"] and before["node"] != after["node"]
            and after["size"] > 0, "verify_index")


def save(state):
    tmp = STATE / "state.tmp"
    with tmp.open("w") as f:
        json.dump(state, f, sort_keys=True)
        f.flush()
        os.fsync(f.fileno())
    os.replace(tmp, STATE / "state.json")
    fd = os.open(STATE, os.O_RDONLY | os.O_DIRECTORY)
    try:
        os.fsync(fd)
    finally:
        os.close(fd)


def daily(binding, state):
    clock = now()
    require(window(clock), "outside_window")
    require(not state.get("pending"), "manual_review_required")
    rows = [row for db in DATABASES for row in catalog(db)]
    require(all(row["cluster"] == binding["cluster"] and row["database"] == binding[row["db"]]
                for row in rows), "wrong_cluster")
    record(state, rows, clock)
    save(state)
    key = select_index(state, clock)
    print(json.dumps(dict(observed=len(rows), candidate=key, day=str(clock.date()))), flush=True)
    if not key:
        return
    db, name = key.split(".")
    stats = inspect_host(binding)[db]
    row = next(r for r in catalog(db) if r["name"] == name)
    before = next(r for r in rows if r["db"] == db and r["name"] == name)
    require(saving(row) and row["oid"] == before["oid"] and row["node"] == before["node"]
            and row["table_oid"] == before["table_oid"] and row["cluster"] == before["cluster"]
            and row["database"] == before["database"], "candidate_changed")
    resources(row["size"], stats)
    require(window(now()), "outside_window")
    state["last_day"] = str(clock.date())
    state["pending"] = dict(started=clock.isoformat(), before=row, stats=stats)
    save(state)
    if not rebuild(row, binding, stats["lsn"]):
        state.pop("pending")
        save(state)
        print(json.dumps(dict(skipped=key, reason="guard_refused")))
        return
    after = next(r for r in catalog(db) if r["name"] == name)
    verify(row, after)
    end = inspect_host(binding, during=True)[db]
    receipt = dict(key=key, finished=now().isoformat(), saved_bytes=row["size"] - after["size"],
                   cluster_wal_bytes=end["lsn"] - stats["lsn"], before_oid=row["oid"],
                   after_oid=after["oid"], after_bytes=after["size"])
    state["history"] = (state.get("history", []) + [receipt])[-30:]
    state.setdefault("cooldown", {})[key] = now().timestamp()
    state["observations"][key]["days"] = 0
    state.pop("pending")
    save(state)
    print(json.dumps(receipt))


def main():
    parser = argparse.ArgumentParser()
    modes = parser.add_mutually_exclusive_group()
    modes.add_argument("--daily", action="store_true")
    modes.add_argument("--check", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    if not args.daily and not args.check:
        for db in DATABASES:
            rows = catalog(db)
            print(json.dumps(dict(database=db, checked=len(rows),
                                  candidate_bytes={r["name"]: saving(r) for r in rows if saving(r)})))
        return
    require(os.geteuid() == 0 and not STATE.is_symlink() and STATE.stat().st_uid == 0
            and STATE.stat().st_mode & 0o077 == 0, "unsafe_state")
    locks = []
    for path in LOCKS:
        locks.append(os.open(path, os.O_RDONLY | os.O_NOFOLLOW))
        try:
            fcntl.flock(locks[-1], fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print('{"skipped":"host_busy"}')
            return
    binding = json.loads((STATE / "binding.json").read_text())
    require(os.uname().nodename == binding["hostname"], "wrong_host")
    state = json.loads((STATE / "state.json").read_text())
    if args.check:
        require(not state.get("pending"), "manual_review_required")
        stats = inspect_host(binding)
        for db in DATABASES:
            rows = catalog(db)
            approved = [r for r in rows if r["ddl"] == definition(r["name"])]
            require(len(approved) == len(KEYS), "unexpected_index_set")
            print(json.dumps(dict(database=db, checked=len(approved),
                                  size=stats[db]["db_bytes"], candidates=sum(bool(saving(r)) for r in approved),
                                  cooldown=len(state.get("cooldown", {})), in_window=window(now()))))
        return
    daily(binding, state)


if __name__ == "__main__":
    main()
