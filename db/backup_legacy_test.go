package db

import (
	"bufio"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

type stringCopyStream struct{ *strings.Reader }

func (stringCopyStream) Close() error { return nil }

// copyStream returns an opener that serves COPY text-format rows, one per line.
func copyStream(rows ...string) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) {
		return stringCopyStream{strings.NewReader(strings.Join(rows, ""))}, nil
	}
}

// scratchDatabase opens a database of its own for a test that truncates tables.
func scratchDatabase(t *testing.T, prefix string) *DB {
	t.Helper()
	dsn := testDSN(t)
	u, err := url.Parse(dsn)
	if err != nil {
		t.Skipf("unparseable DSN: %v", err)
	}
	name := fmt.Sprintf("%s_%d", prefix, time.Now().UnixNano())
	u.Path = "/" + name
	admin := *u
	admin.Path = "/postgres"
	t.Cleanup(func() {
		conn, err := sql.Open("pgx", admin.String())
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`)
	})
	d, err := Open(u.String())
	if err != nil {
		t.Fatalf("open scratch database: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// legacyServiceNameDatabase creates a database whose components table still has the layout of an
// ARTEX-IOT release before service_name was renamed to component_name: two components, one with
// a name and one without, and none of the other tables. The returned database was opened by this
// release, i.e. schema.sql has run on it once.
func legacyServiceNameDatabase(t *testing.T) *DB {
	t.Helper()
	u, err := url.Parse(testDSN(t))
	if err != nil {
		t.Skipf("unparseable DSN: %v", err)
	}
	name := fmt.Sprintf("artex_legacy_service_name_%d", time.Now().UnixNano())
	u.Path = "/" + name
	admin := *u
	admin.Path = "/postgres"
	t.Cleanup(func() {
		conn, err := sql.Open("pgx", admin.String())
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Exec(`DROP DATABASE IF EXISTS "` + name + `" WITH (FORCE)`)
	})
	ctx := context.Background()
	create, err := sql.Open("pgx", admin.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create.ExecContext(ctx, `CREATE DATABASE "`+name+`"`); err != nil {
		t.Fatal(err)
	}
	_ = create.Close()
	legacy, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	if _, err := legacy.ExecContext(ctx, `CREATE TABLE components(
	id BIGSERIAL PRIMARY KEY,
	type TEXT NOT NULL DEFAULT 'other',
	company_id BIGINT,
	task_ids BIGINT[] NOT NULL DEFAULT '{}',
	port INTEGER,
	open_ports JSONB[] NOT NULL DEFAULT '{}',
	service_name TEXT NOT NULL,
	technologies TEXT[] NOT NULL DEFAULT '{}',
	extra JSONB NOT NULL DEFAULT '{}',
	created_at timestamptz NOT NULL DEFAULT now(),
	last_seen timestamptz NOT NULL DEFAULT now(),
	updated_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	if _, err := legacy.ExecContext(ctx, `INSERT INTO components(type, service_name) VALUES ('web', 'lighttpd'), ('other', '')`); err != nil {
		t.Fatal(err)
	}
	d, err := Open(u.String())
	if err != nil {
		t.Fatalf("open the legacy database: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// The rename of service_name to component_name must happen before the column is added: added
// first, the rename never applies, every component name is empty and the rows are deleted as
// having no component meaning.
func TestSchemaRenamesServiceNameBeforeAddingTheColumn(t *testing.T) {
	d := legacyServiceNameDatabase(t)
	var names []string
	rows, err := d.Query(`SELECT component_name FROM components ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	_ = rows.Close()
	if len(names) != 1 || names[0] != "lighttpd" {
		t.Fatalf("components after the migration: %q, want the named one only", names)
	}
	var columns int
	if err := d.QueryRow(`SELECT count(*) FROM information_schema.columns WHERE table_schema=current_schema() AND table_name='components' AND column_name IN ('service_name','component_name')`).Scan(&columns); err != nil || columns != 1 {
		t.Fatalf("service_name must be renamed, not kept beside component_name: %d columns, %v", columns, err)
	}
}

// RuoJi6/ARTEX 与 ARTEX-IOT 导出的一键备份要能恢复到本版本：备份里多出的资产表与审计列按迁移
// 规则处理（跳过、改名或从每行里剔除），而不是被当成“更新的版本”整体拒绝；真正未知的表和列仍然拒绝。
func TestRestoreTablesAdaptsLegacyBackupLayout(t *testing.T) {
	d := scratchDatabase(t, "artex_legacy_backup")
	legacy := []RestoreTable{
		{BackupTable: BackupTable{Name: "explorations", Columns: []string{"id", "description", "goal", "status"}, Rows: 2},
			Open: copyStream("1\tfirst exploration\tfind bugs\topen\n", "2\tsecond exploration\tfind bugs\topen\n")},
		{BackupTable: BackupTable{Name: "tasks", Columns: []string{"id", "exploration_id", "name", "description", "goal", "status", "share_global_assets"}, Rows: 2},
			Open: copyStream("1\t1\tlegacy one\tfirst task\tfind bugs\tdone\ttrue\n", "2\t2\tlegacy two\tsecond task\tfind bugs\tpaused\tfalse\n")},
		{BackupTable: BackupTable{Name: "assets", Columns: []string{"id", "type", "domain"}, Rows: 2},
			Open: copyStream("1\troot_domain\texample.com\n", "2\tip\t192.0.2.1\n")},
		{BackupTable: BackupTable{Name: "task_asset_links", Columns: []string{"task_id", "asset_id"}, Rows: 1},
			Open: copyStream("1\t1\n")},
		{BackupTable: BackupTable{Name: "exploration_anchors", Columns: []string{"node_id", "asset_id"}, Rows: 1},
			Open: copyStream("1\t1\n")},
		{BackupTable: BackupTable{Name: "findings", Columns: []string{"id", "task_id", "vulnclass", "severity", "summary", "evidence", "worker", "asset_ids", "merged_from", "audited_at", "audit_result"}, Rows: 1},
			Open: copyStream("1\t1\tsql-injection\thigh\tsummary\tevidence\tworker\t[7]\t\\N\t\\N\t\n")},
		{BackupTable: BackupTable{Name: "task_intelligence", Columns: []string{"id", "task_id", "kind", "title", "content", "evidence", "confidence", "status", "asset_ids", "worker", "fingerprint"}, Rows: 1},
			Open: copyStream("1\t1\tlead\ta lead\tsome content\t\tobserved\tpending\t[7]\tworker\tfp-1\n")},
		{BackupTable: BackupTable{Name: "components", Columns: []string{"id", "type", "component_name", "extra", "open_ports", "service_name"}, Rows: 1},
			Open: copyStream("7\tweb\tlighttpd\t{}\t{}\t\\N\n")},
	}
	manifest := make([]BackupTable, len(legacy))
	for i, table := range legacy {
		manifest[i] = table.BackupTable
	}
	if err := d.CheckRestoreTables(context.Background(), manifest); err != nil {
		t.Fatalf("a backup of an earlier release must be accepted: %v", err)
	}
	if err := d.RestoreTables(context.Background(), legacy, PathPrefixMove{}); err != nil {
		t.Fatalf("restore: %v", err)
	}

	// texts runs a query and returns every row as "|"-joined text values.
	texts := func(statement string, args ...any) []string {
		t.Helper()
		rows, err := d.Query(statement, args...)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			cols, err := rows.Columns()
			if err != nil {
				t.Fatal(err)
			}
			raw := make([]sql.NullString, len(cols))
			targets := make([]any, len(raw))
			for i := range raw {
				targets[i] = &raw[i]
			}
			if err := rows.Scan(targets...); err != nil {
				t.Fatal(err)
			}
			parts := make([]string, len(raw))
			for i, value := range raw {
				parts[i] = value.String
			}
			out = append(out, strings.Join(parts, "|"))
		}
		return out
	}
	// tasks.share_global_assets was restored as share_global_components, value kept.
	if got := texts(`SELECT id::text, share_global_components::text, name FROM tasks ORDER BY id`); len(got) != 2 || got[0] != "1|true|legacy one" || got[1] != "2|false|legacy two" {
		t.Fatalf("tasks: %v", got)
	}
	// Asset ids and the finding-audit columns were dropped; the columns ARTEX-IOT and the merge
	// added took their defaults.
	if got := texts(`SELECT task_id::text, component_ids::text, poc_files::text FROM findings`); len(got) != 1 || got[0] != "1|[]|[]" {
		t.Fatalf("findings: %v", got)
	}
	if got := texts(`SELECT task_id::text, component_ids::text FROM task_intelligence`); len(got) != 1 || got[0] != "1|[]" {
		t.Fatalf("task_intelligence: %v", got)
	}
	// Leftover columns of an in-place upgraded database (extra / open_ports / service_name) were
	// dropped from the row; the component itself is intact.
	if got := texts(`SELECT id::text, component_name, version IS NULL FROM components`); len(got) != 1 || got[0] != "7|lighttpd|true" {
		t.Fatalf("components: %v", got)
	}
	// Tables of the network-asset module and anchors that point at assets are not restored.
	if got := texts(`SELECT count(*)::text FROM exploration_anchors`); len(got) != 1 || got[0] != "0" {
		t.Fatalf("exploration_anchors: %v", got)
	}
	if got := texts(`SELECT count(*)::text FROM explorations`); len(got) != 1 || got[0] != "2" {
		t.Fatalf("explorations: %v", got)
	}

	// A backup of a newer release is still refused, by table and by column.
	future := []BackupTable{{Name: "from_the_future", Columns: []string{"id"}, Rows: 1}}
	if err := d.CheckRestoreTables(context.Background(), future); err == nil || !strings.Contains(err.Error(), "当前版本不存在的表 from_the_future") {
		t.Fatalf("unknown table must be refused, got %v", err)
	}
	future = []BackupTable{{Name: "tasks", Columns: []string{"id", "holo_field"}, Rows: 1}}
	if err := d.CheckRestoreTables(context.Background(), future); err == nil || !strings.Contains(err.Error(), "当前版本不存在的列 holo_field") {
		t.Fatalf("unknown column must be refused, got %v", err)
	}
}

// copyFieldFilter must keep COPY text values intact: escaped tabs and newlines stay inside their
// value, NULL stays NULL, and a last row without a line terminator is written as it was read.
func TestCopyFieldFilterKeepsEscapedValues(t *testing.T) {
	source := "a\tb\tc\\td\\ne\\nmore\n1\t\\N\t3"
	filter := &copyFieldFilter{src: bufio.NewReader(strings.NewReader(source)), keep: []int{0, 2}, width: 3, closer: io.NopCloser(nil)}
	out, err := io.ReadAll(filter)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "a\tc\\td\\ne\\nmore\n1\t3" {
		t.Fatalf("got %q", got)
	}
	// A row whose field count differs from the manifest is an error, not a silently changed row.
	filter = &copyFieldFilter{src: bufio.NewReader(strings.NewReader("only\ttwo\n")), keep: []int{0}, width: 3, closer: io.NopCloser(nil)}
	if _, err := io.ReadAll(filter); err == nil {
		t.Fatal("a row with the wrong field count must fail")
	}
}
