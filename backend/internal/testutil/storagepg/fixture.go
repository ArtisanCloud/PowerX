// Package storagepg restricts storage tests to their own temporary PostgreSQL.
package storagepg

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// Open refuses the development database before the first schema or table write.
func Open(t testing.TB) *sql.DB {
	t.Helper()
	dsn := os.Getenv("POWERX_STORAGE_CONTROL_TEST_DSN")
	if dsn == "" {
		t.Skip("requires owned temporary PostgreSQL")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.User != "storage_control_test" || cfg.Database != "postgres" || len(cfg.Fallbacks) != 0 {
		t.Fatal("invalid isolated PostgreSQL configuration")
	}
	host := cfg.Host
	cwd, err := os.Getwd()
	if err != nil || !ownedSocket(host, os.TempDir(), os.Getenv("XDOCKER_BUILD_OUT"), cwd, os.Getuid()) {
		t.Fatal("refuse PostgreSQL outside the current storage fixture")
	}
	if real, err := filepath.EvalSymlinks(host); err != nil || real != host {
		t.Fatal("invalid PostgreSQL socket directory")
	}
	socket, err := os.Lstat(filepath.Join(host, fmt.Sprintf(".s.PGSQL.%d", cfg.Port)))
	if err != nil || socket.Mode()&os.ModeSocket == 0 {
		t.Fatal("expected a local PostgreSQL socket")
	}
	db := stdlib.OpenDB(*cfg, stdlib.OptionAfterConnect(func(ctx context.Context, c *pgx.Conn) error {
		// Verify every physical connection, including replacements after cancellation.
		var data, listen string
		var local bool
		err := c.QueryRow(ctx, `SELECT current_setting('data_directory'), current_setting('listen_addresses'),
 inet_server_addr() IS NULL AND current_user='storage_control_test' AND current_database()='postgres'`).Scan(&data, &listen, &local)
		if err != nil {
			return err
		}
		if !local || !ownedServer(host, data, listen) {
			return errors.New("PostgreSQL server does not belong to this fixture")
		}
		return nil
	}))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// powerx-build pg-test runs in the job's backend snapshot. Anchor the
// private socket and output to that same job, regardless of the node name.
func ownedSocket(host, tmp, out, cwd string, uid int) bool {
	if filepath.Clean(host) != host || !filepath.IsAbs(host) {
		return false
	}
	if filepath.Dir(host) == "/tmp" {
		return strings.HasPrefix(filepath.Base(host), "powerx-control-owned-")
	}
	job := filepath.Dir(tmp)
	root := filepath.Dir(job)
	src := filepath.Join(job, "src", "backend")
	if root == "/" || filepath.Dir(host) != tmp || filepath.Base(tmp) != "tmp" ||
		out != filepath.Join(job, "output") || filepath.Clean(cwd) != cwd ||
		(cwd != src && !strings.HasPrefix(cwd, src+"/")) ||
		!strings.HasPrefix(filepath.Base(job), "job.") || filepath.Base(job) == "job." ||
		!strings.HasPrefix(filepath.Base(host), "powerx-pg.") || filepath.Base(host) == "powerx-pg." {
		return false
	}
	info, err := os.Lstat(root)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(stat.Uid) == uid
}

func ownedServer(host, data, listen string) bool {
	if filepath.Dir(host) == "/tmp" {
		return filepath.Dir(data) == host && filepath.Clean(data) == data
	}
	return data == filepath.Join(host, "data") && listen == ""
}
