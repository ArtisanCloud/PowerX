// Package pgroles inventories role references in a PostgreSQL custom archive.
// It reads schema SQL emitted by pg_restore, never executes it or stores DDL.
package pgroles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type Mode int

const (
	CreateDatabase Mode = iota // -C also restores database-level grants.
	ExistingDatabase
	Remapped // --no-owner --no-privileges still restores named policies.
)

func (m Mode) args() []string {
	args := []string{"--schema-only", "--no-comments", "--no-security-labels", "--file=-"}
	switch m {
	case CreateDatabase:
		return append(args, "--create")
	case Remapped:
		return append(args, "--no-owner", "--no-privileges")
	default:
		return args
	}
}

type boundedOutput struct{ buf bytes.Buffer }

func (b *boundedOutput) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > 32<<20 {
		return 0, errors.New("schema output too large")
	}
	return b.buf.Write(p)
}

// Inventory uses the archive itself, including for older backups without metadata.
func Inventory(ctx context.Context, tool, file string, mode Mode) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, tool, append(mode.args(), "--", file)...)
	var schema boundedOutput
	cmd.Stdout = &schema
	if err := cmd.Run(); err != nil {
		return nil, errors.New("无法从备份读取 PostgreSQL 角色依赖，请检查归档和 pg_restore 版本")
	}
	return parse(schema.buf.String())
}

type Querier interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func Check(ctx context.Context, conn Querier, roles []string) error {
	if len(roles) == 0 {
		return nil
	}
	var missing []string
	err := conn.QueryRow(ctx, `SELECT ARRAY(
		SELECT required FROM unnest($1::text[]) AS required
		WHERE NOT EXISTS (SELECT FROM pg_catalog.pg_roles WHERE rolname::text = required)
		ORDER BY required)`, roles).Scan(&missing)
	if err != nil {
		return errors.New("无法核对目标 PostgreSQL 角色")
	}
	if len(missing) != 0 {
		return fmt.Errorf("恢复前检查未通过，目标 PostgreSQL 缺少角色 %q。请管理员核对角色归属和权限后再恢复", missing)
	}
	return nil
}

func Preflight(ctx context.Context, conn Querier, tool, file string, mode Mode) error {
	roles, err := Inventory(ctx, tool, file, mode)
	if err != nil {
		return err
	}
	return Check(ctx, conn, roles)
}

func CheckTarget(ctx context.Context, dsn, tool, file string, mode Mode) error {
	roles, err := Inventory(ctx, tool, file, mode)
	if err != nil || len(roles) == 0 {
		return err
	}
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return errors.New("无法连接目标 PostgreSQL 核对角色")
	}
	defer conn.Close(ctx)
	return Check(ctx, conn, roles)
}

// Only examine role-bearing clauses emitted by pg_restore. Quoted identifiers
// remain quoted until extraction so that e.g. "public" is distinct from PUBLIC.
func parse(sql string) ([]string, error) {
	seen := make(map[string]bool)
	add := func(name string) error {
		switch name {
		case "PUBLIC", "CURRENT_USER", "CURRENT_ROLE", "SESSION_USER":
			return nil
		}
		if strings.HasPrefix(name, `"`) {
			name = strings.ReplaceAll(name[1:len(name)-1], `""`, `"`)
		}
		if name == "" || len(name) > 63 || strings.ContainsAny(name, "\x00\r\n") || (!seen[name] && len(seen) >= 4096) {
			return errors.New("备份中的 PostgreSQL 角色引用不受支持")
		}
		seen[name] = true
		return nil
	}
	for sql != "" {
		t, rest, err := statement(sql)
		if err != nil {
			return nil, err
		}
		sql = rest
		if len(t) < 3 {
			continue
		}
		// Keep only top-level tokens. A function signature or policy condition
		// may contain words such as TO, FROM or OWNER.
		for i := 0; i+1 < len(t); i++ {
			start := -1
			switch {
			case t[0] == "SET" && i == 2 && t[1] == "SESSION" && t[2] == "AUTHORIZATION" && t[3] != "DEFAULT":
				start = i + 1
			case (t[0] == "GRANT" || t[0] == "REVOKE") && t[i] == "GRANTED" && t[i+1] == "BY":
				start = i + 2
			case t[0] == "ALTER" && t[i] == "OWNER" && t[i+1] == "TO":
				start = i + 2
			case t[0] == "ALTER" && i == 1 && t[i] == "ROLE":
				start = i + 1
			case t[0] == "ALTER" && t[1] == "DEFAULT" && t[i] == "FOR" && (t[i+1] == "ROLE" || t[i+1] == "USER"):
				start = i + 2
			case (t[0] == "GRANT" || t[0] == "REVOKE" || t[0] == "ALTER" && t[1] == "DEFAULT") && (t[i] == "TO" || t[i] == "FROM"):
				start = i + 1
			case t[0] == "CREATE" && t[1] == "POLICY" && t[i] == "TO":
				start = i + 1
			case t[0] == "CREATE" && t[1] == "USER" && t[2] == "MAPPING" && t[i] == "FOR":
				start = i + 1
			}
			if start < 0 {
				continue
			}
			for {
				if start >= len(t) {
					return nil, errors.New("备份角色引用不完整")
				}
				if err := add(t[start]); err != nil {
					return nil, err
				}
				if start+1 >= len(t) || t[start+1] != "," {
					break
				}
				start += 2
			}
		}
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}
