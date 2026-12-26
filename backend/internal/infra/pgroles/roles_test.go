package pgroles

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestArchiveRoles(t *testing.T) {
	got, err := parse(`
\restrict abc
-- GRANT CONNECT ON DATABASE nope TO bogus;
ALTER DATABASE powerx_pro OWNER TO postgres;
ALTER SCHEMA px OWNER TO pxu_prod_plugin;
ALTER TABLE px.t OWNER TO pxu_prod_plugin;
GRANT CONNECT ON DATABASE powerx_pro TO pxu_legacy;
SET SESSION AUTHORIZATION grantor;
GRANT SELECT ON TABLE px.t TO PUBLIC, "two words", "a""b" GRANTED BY manager;
SET SESSION AUTHORIZATION DEFAULT;
REVOKE ALL ON SCHEMA public FROM PUBLIC;
ALTER DEFAULT PRIVILEGES FOR ROLE powerx IN SCHEMA px GRANT SELECT ON TABLES TO reader;
CREATE POLICY p ON px.t AS PERMISSIVE FOR SELECT TO reader, "public" USING (x = 'TO nope');
CREATE FUNCTION px.f() RETURNS void LANGUAGE sql AS $function$
 GRANT CONNECT ON DATABASE x TO bogus;
$function$;
SELECT 'GRANT SELECT ON TABLE x TO bogus;';
\unrestrict abc
`)
	want := []string{"a\"b", "grantor", "manager", "postgres", "powerx", "public", "pxu_legacy", "pxu_prod_plugin", "reader", "two words"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestArchiveRolesByMode(t *testing.T) {
	tool := filepath.Join(t.TempDir(), "pg_restore")
	script := `#!/bin/sh
case "$*" in
  *--create*) echo 'GRANT CONNECT ON DATABASE p TO old_plugin; ALTER SCHEMA x OWNER TO current_plugin;' ;;
  *--no-owner*--no-privileges*) ;;
  *) echo 'ALTER SCHEMA x OWNER TO current_plugin;' ;;
esac
echo 'CREATE POLICY p ON px.t TO reader USING (true);'
`
	if err := os.WriteFile(tool, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for mode, want := range map[Mode][]string{
		CreateDatabase:   {"current_plugin", "old_plugin", "reader"},
		ExistingDatabase: {"current_plugin", "reader"},
		Remapped:         {"reader"},
	} {
		got, err := Inventory(context.Background(), tool, "legacy.dump", mode)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%d: got %q, %v", mode, got, err)
		}
	}
	if err := Preflight(context.Background(), roleQuery{t: t, missing: []string{"old_plugin"}}, tool, "legacy.dump", CreateDatabase); err == nil || !strings.Contains(err.Error(), "old_plugin") {
		t.Fatal("missing CONNECT grantee must block restore")
	}
}

type roleQuery struct {
	t       *testing.T
	missing []string
	err     error
}

func (q roleQuery) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if !strings.Contains(sql, "$1") || strings.Contains(sql, "old_plugin") || len(args) != 1 {
		q.t.Fatal("expected one parameterized catalog query")
	}
	return q
}

func (q roleQuery) Scan(out ...any) error {
	*out[0].(*[]string) = q.missing
	return q.err
}

func TestRoleCheck(t *testing.T) {
	ctx := context.Background()
	q := roleQuery{t: t, missing: []string{"old_plugin"}}
	if err := Check(ctx, q, q.missing); err == nil || !strings.Contains(err.Error(), "old_plugin") {
		t.Fatal("missing role was not reported")
	}
	q.missing = nil
	if err := Check(ctx, q, []string{"old_plugin"}); err != nil {
		t.Fatal(err)
	}
	q.err = errors.New("secret")
	if err := Check(ctx, q, []string{"old_plugin"}); err == nil || strings.Contains(err.Error(), "secret") {
		t.Fatal("catalog failure must stop preflight without connection details")
	}
	if err := Check(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRoleInvalidArchive(t *testing.T) {
	for _, invalid := range []string{"ALTER SCHEMA x OWNER TO;", "GRANT SELECT ON x TO \"oops;", "CREATE FUNCTION f() RETURNS int AS $$"} {
		if _, err := parse(invalid); err == nil {
			t.Fatal("accepted invalid role metadata")
		}
	}
	if _, err := Inventory(context.Background(), filepath.Join(t.TempDir(), "missing"), "bad.dump", Remapped); err == nil {
		t.Fatal("missing pg_restore")
	}
}
