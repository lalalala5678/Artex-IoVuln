package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

type schemaExecFunc func(context.Context, string, ...any) (sql.Result, error)

func (f schemaExecFunc) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return f(ctx, query, args...)
}

func TestApplySchemaRetriesOnlyDeadlocks(t *testing.T) {
	deadlockAttempts := 0
	delays := []time.Duration{}
	err := applySchemaWithRetry(t.Context(), schemaExecFunc(func(context.Context, string, ...any) (sql.Result, error) {
		deadlockAttempts++
		if deadlockAttempts < 3 {
			return nil, &pgconn.PgError{Code: "40P01", Message: "deadlock detected"}
		}
		return nil, nil
	}), func(delay time.Duration) {
		delays = append(delays, delay)
	})
	if err != nil {
		t.Fatal(err)
	}
	if deadlockAttempts != 3 {
		t.Fatalf("schema attempts=%d, want 3", deadlockAttempts)
	}
	if len(delays) != 2 || delays[0] != schemaDeadlockRetryDelays[0] || delays[1] != schemaDeadlockRetryDelays[1] {
		t.Fatalf("schema retry delays=%v", delays)
	}

	nonRetryable := errors.New("permission denied")
	nonRetryableAttempts := 0
	err = applySchemaWithRetry(t.Context(), schemaExecFunc(func(context.Context, string, ...any) (sql.Result, error) {
		nonRetryableAttempts++
		return nil, nonRetryable
	}), func(time.Duration) {
		t.Fatal("non-deadlock error must not be retried")
	})
	if !errors.Is(err, nonRetryable) || nonRetryableAttempts != 1 {
		t.Fatalf("non-retryable result: attempts=%d err=%v", nonRetryableAttempts, err)
	}
}

// testDSN returns the configured DSN, skipping the test when neither the env var
// nor a config file supplies one (DSN no longer has a built-in default).
func testDSN(t *testing.T) string {
	t.Helper()
	dsn, _, err := DSN()
	if err != nil {
		t.Skipf("no database config (%v) — skipping", err)
	}
	return dsn
}

// TestOpenSeed opens the live dev PG, applies schema, seeds, and verifies the
// builtin agents + their variable catalog exist. Skips if PG is unreachable.
func TestOpenSeed(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	wantAgents := len(builtinAgents)
	var agents int
	if err := d.QueryRow(`SELECT count(*) FROM agents WHERE builtin`).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if agents != wantAgents {
		t.Fatalf("want %d builtin agents, got %d", wantAgents, agents)
	}

	// planner should have at least its seeded catalog vars
	wantPlannerVars := 0
	for _, a := range builtinAgents {
		if a.key == "planner" {
			wantPlannerVars = len(a.vars)
			break
		}
	}
	var plannerVars int
	if err := d.QueryRow(`
SELECT count(*) FROM agent_prompt_vars v
JOIN agents a ON a.id = v.agent_id
WHERE a.key = 'planner'`).Scan(&plannerVars); err != nil {
		t.Fatal(err)
	}
	if plannerVars < wantPlannerVars {
		t.Fatalf("want at least %d planner vars, got %d", wantPlannerVars, plannerVars)
	}

	// re-open must be idempotent (no duplicate agents)
	d2, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d2.Close()
	if err := d2.QueryRow(`SELECT count(*) FROM agents WHERE builtin`).Scan(&agents); err != nil {
		t.Fatal(err)
	}
	if agents != wantAgents {
		t.Fatalf("after re-open want %d agents, got %d", wantAgents, agents)
	}
}

// TestOpenRemovesRetiredAuditAgent replays an ARTEX-IOT database that still carries
// the built-in finding-audit agent (removed from the code) and its dependent rows.
// Re-opening the database (seedBuiltins) must drop that row together with the rows
// cascading from it and the tool binding / trigger that point at it by key, while
// conversations and usage ledgers stay as history. A second open must be a no-op
// and a user's own (non-builtin) agent under the same key must be left alone.
func TestOpenRemovesRetiredAuditAgent(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	const key, probeTool, title = "auditor", "retired_audit_agent_probe", "retired audit session"
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM agents WHERE key=$1`, key)
		_, _ = d.Exec(`DELETE FROM agent_triggers WHERE agent_key=$1`, key)
		_, _ = d.Exec(`DELETE FROM tools WHERE key=$1`, probeTool)
		_, _ = d.Exec(`DELETE FROM conversations WHERE title=$1`, title)
		_, _ = d.Exec(`DELETE FROM skill_usage WHERE agent_key=$1 AND skill='api-recon'`, key)
		_, _ = d.Exec(`DELETE FROM tool_usage WHERE agent_key=$1 AND tool_key='list_findings'`, key)
	})

	var agentID int64
	if err := d.QueryRow(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES($1,'漏洞审计',$2,true,true) RETURNING id`, key, key).Scan(&agentID); err != nil {
		t.Fatalf("seed retired agent: %v", err)
	}
	// Rows that cascade from agents (ON DELETE CASCADE).
	for _, q := range []string{
		`INSERT INTO agent_prompts(agent_id,version,template_text) VALUES($1,1,'判重审计提示词')`,
		`INSERT INTO agent_prompt_vars(agent_id,var_name,source) VALUES($1,'DataDir','runtime')`,
		`INSERT INTO agent_visibility(agent_id,resource_kind,resource_id) VALUES($1,'mcp',1)`,
		`INSERT INTO agent_skill_visibility(agent_id,skill_name) VALUES($1,'api-recon')`,
	} {
		if _, err := d.Exec(q, agentID); err != nil {
			t.Fatalf("seed cascading row: %v", err)
		}
	}
	// Rows pointing at the agent by key without a foreign key, plus history rows.
	for _, row := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tools(key,system,description,agents) VALUES($1,true,'','["mainagent"]'::jsonb || to_jsonb($2::text))`, []any{probeTool, key}},
		{`INSERT INTO agent_triggers(agent_key) VALUES($1)`, []any{key}},
		{`INSERT INTO conversations(agent_key,title) VALUES($1,$2)`, []any{key, title}},
		{`INSERT INTO skill_usage(skill,agent_key) VALUES('api-recon',$1)`, []any{key}},
		{`INSERT INTO tool_usage(tool_key,agent_key) VALUES('list_findings',$1)`, []any{key}},
	} {
		if _, err := d.Exec(row.q, row.args...); err != nil {
			t.Fatalf("seed keyed/history row: %v", err)
		}
	}

	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := d.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", q, err)
		}
		return n
	}
	if reopened, err := Open(dsn); err != nil {
		t.Fatalf("reopen: %v", err)
	} else {
		_ = reopened.Close()
	}
	if count(`SELECT count(*) FROM agents WHERE key=$1 AND builtin`, key) != 0 {
		t.Fatal("retired built-in agent row is still there")
	}
	if count(`SELECT count(*) FROM agent_prompts WHERE agent_id=$1`, agentID) != 0 ||
		count(`SELECT count(*) FROM agent_prompt_vars WHERE agent_id=$1`, agentID) != 0 ||
		count(`SELECT count(*) FROM agent_visibility WHERE agent_id=$1`, agentID) != 0 ||
		count(`SELECT count(*) FROM agent_skill_visibility WHERE agent_id=$1`, agentID) != 0 {
		t.Fatal("rows cascading from the retired agent are still there")
	}
	if count(`SELECT count(*) FROM agent_triggers WHERE agent_key=$1`, key) != 0 {
		t.Fatal("trigger of the retired agent is still there")
	}
	var bound string
	if err := d.QueryRow(`SELECT agents::text FROM tools WHERE key=$1`, probeTool).Scan(&bound); err != nil {
		t.Fatal(err)
	}
	if bound != `["mainagent"]` {
		t.Fatalf("tool binding still names the retired agent: %s", bound)
	}
	if count(`SELECT count(*) FROM conversations WHERE agent_key=$1 AND title=$2`, key, title) != 1 ||
		count(`SELECT count(*) FROM skill_usage WHERE agent_key=$1 AND skill='api-recon'`, key) != 1 ||
		count(`SELECT count(*) FROM tool_usage WHERE agent_key=$1 AND tool_key='list_findings'`, key) != 1 {
		t.Fatal("history rows of the retired agent must be kept")
	}
	if count(`SELECT count(*) FROM agents WHERE builtin`) != len(builtinAgents) {
		t.Fatal("the other built-in agents must be left alone")
	}

	// A user's own agent under the same key is not the retired built-in row.
	if _, err := d.Exec(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES($1,'自定义','assistant',false,true)`, key); err != nil {
		t.Fatalf("seed custom agent: %v", err)
	}
	for _, row := range []struct {
		q    string
		args []any
	}{
		{`UPDATE tools SET agents = agents || to_jsonb($2::text) WHERE key=$1`, []any{probeTool, key}},
		{`INSERT INTO agent_triggers(agent_key) VALUES($1)`, []any{key}},
	} {
		if _, err := d.Exec(row.q, row.args...); err != nil {
			t.Fatalf("seed custom agent bindings: %v", err)
		}
	}
	reopened, err := Open(dsn)
	if err != nil {
		t.Fatalf("second reopen: %v", err)
	}
	_ = reopened.Close()
	if count(`SELECT count(*) FROM agents WHERE key=$1 AND NOT builtin`, key) != 1 ||
		count(`SELECT count(*) FROM agent_triggers WHERE agent_key=$1`, key) != 1 ||
		count(`SELECT count(*) FROM tools WHERE key=$1 AND agents ? $2`, probeTool, key) != 1 {
		t.Fatal("a user's own agent under the same key must keep its row, binding and trigger")
	}
}

// 两个上游各自留下、本版本不再写入的列（RuoJi6 的 components.extra / open_ports，ARTEX-IOT 的
// findings.audit_result）在老库里是 NOT NULL。归档恢复用 json_populate_recordset 写行，缺键的列
// 得到的是 NULL 而不是列默认值，所以每次 Open 重放 schema 时必须把这些列改成可空，且不丢老数据。
func TestSchemaRelaxesRetiredColumns(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	retired := []struct{ table, column, ddl, probe string }{
		{"findings", "audit_result", `ALTER TABLE findings ADD COLUMN audit_result TEXT NOT NULL DEFAULT ''`,
			`INSERT INTO findings(vulnclass,severity,summary,evidence,worker) VALUES('retired-columns','high','s','e','w')`},
		{"components", "extra", `ALTER TABLE components ADD COLUMN extra JSONB NOT NULL DEFAULT '{}'`,
			`INSERT INTO components(type,component_name) VALUES('web','retired-columns-probe')`},
		{"components", "open_ports", `ALTER TABLE components ADD COLUMN open_ports JSONB[] NOT NULL DEFAULT '{}'`, ""},
	}
	// 每张表只留一行探针数据，收尾时连同残留列一起删掉。
	if _, err := d.Exec(`DELETE FROM components WHERE component_name='retired-columns-probe'`); err != nil {
		t.Fatal(err)
	}
	for _, c := range retired {
		t.Cleanup(func() { _, _ = d.Exec(`ALTER TABLE ` + c.table + ` DROP COLUMN IF EXISTS ` + c.column) })
		if _, err := d.Exec(c.ddl); err != nil {
			t.Fatalf("add retired column %s.%s: %v", c.table, c.column, err)
		}
		if c.probe != "" {
			if _, err := d.Exec(c.probe); err != nil {
				t.Fatalf("seed probe row for %s: %v", c.table, err)
			}
		}
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM findings WHERE vulnclass='retired-columns'`)
		_, _ = d.Exec(`DELETE FROM components WHERE component_name='retired-columns-probe'`)
	})
	// 老数据：IOT 库里已合并出的漏洞带 audit_result。
	if _, err := d.Exec(`UPDATE findings SET audit_result='merged' WHERE vulnclass='retired-columns'`); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(dsn)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = reopened.Close()

	for _, c := range retired {
		var nullable string
		if err := d.QueryRow(`SELECT is_nullable FROM information_schema.columns
WHERE table_schema=current_schema() AND table_name=$1 AND column_name=$2`, c.table, c.column).Scan(&nullable); err != nil {
			t.Fatalf("column %s.%s: %v", c.table, c.column, err)
		}
		if nullable != "YES" {
			t.Fatalf("retired column %s.%s is still NOT NULL", c.table, c.column)
		}
	}
	var kept string
	if err := d.QueryRow(`SELECT audit_result FROM findings WHERE vulnclass='retired-columns'`).Scan(&kept); err != nil || kept != "merged" {
		t.Fatalf("old data in a retired column must survive: %q %v", kept, err)
	}

	// 归档恢复的真实写法：把一行导出成 JSON、去掉残留列的键，再按行类型灌回去。
	for _, c := range []struct{ table, key, where string }{
		{"findings", "vulnclass", "vulnclass='retired-columns'"},
		{"components", "component_name", "component_name='retired-columns-probe'"},
	} {
		var raw []byte
		if err := d.QueryRow(`SELECT row_to_json(t)::text FROM ` + c.table + ` t WHERE ` + c.where).Scan(&raw); err != nil {
			t.Fatalf("export %s row: %v", c.table, err)
		}
		var row map[string]any
		if err := json.Unmarshal(raw, &row); err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{"audit_result", "extra", "open_ports"} {
			delete(row, gone)
		}
		without, _ := json.Marshal([]map[string]any{row})
		// 原行先删掉，再把不带残留键的同一行按原 id 灌回去。
		if _, err := d.Exec(`DELETE FROM ` + c.table + ` WHERE ` + c.where); err != nil {
			t.Fatalf("remove the %s probe row: %v", c.table, err)
		}
		if _, err := d.Exec(`INSERT INTO `+c.table+` SELECT * FROM json_populate_recordset(NULL::`+c.table+`, $1::json)`, string(without)); err != nil {
			t.Fatalf("restoring a %s row that lacks the retired keys must work: %v", c.table, err)
		}
	}
}
