package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"reflect"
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

// TestOpenHandsAssetMapperBindingsToComponentMapper replays a RuoJi6 database that still
// carries the built-in 资产梳理 agent (asset_mapper), which 组件梳理 (component_mapper)
// replaced. Re-opening the database (seedBuiltins) must hand its tool bindings to the
// successor IN PLACE — the successor takes over the retired key's slot, so the row equals
// a freshly seeded one — before dropping the row with its cascading rows and its trigger.
// Conversations stay as history, a second open is a no-op, and a user's own (non-builtin)
// agent under the same key is left alone.
func TestOpenHandsAssetMapperBindingsToComponentMapper(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	const oldKey = "asset_mapper"
	const handOver, present, custom, user = "retired_asset_mapper_handover", "retired_asset_mapper_present", "retired_asset_mapper_custom", "retired_asset_mapper_user"
	const title = "retired asset mapper session"
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM agents WHERE key=$1`, oldKey)
		_, _ = d.Exec(`DELETE FROM agent_triggers WHERE agent_key=$1`, oldKey)
		_, _ = d.Exec(`DELETE FROM tools WHERE key = ANY($1::text[])`, []string{handOver, present, custom, user})
		_, _ = d.Exec(`DELETE FROM conversations WHERE title=$1`, title)
	})

	var agentID int64
	if err := d.QueryRow(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES($1,'资产梳理','assistant',true,true) RETURNING id`, oldKey).Scan(&agentID); err != nil {
		t.Fatalf("seed retired agent: %v", err)
	}
	for _, q := range []string{
		`INSERT INTO agent_prompts(agent_id,version,template_text) VALUES($1,1,'资产梳理提示词')`,
		`INSERT INTO agent_visibility(agent_id,resource_kind,resource_id) VALUES($1,'mcp',1)`,
	} {
		if _, err := d.Exec(q, agentID); err != nil {
			t.Fatalf("seed cascading row: %v", err)
		}
	}
	// Rows pointing at the agent by key without a foreign key:
	//   handOver — the RuoJi6 default layout: the retired key sits between auto and pentest,
	//              exactly where a freshly seeded row has the successor.
	//   present  — the successor is already listed: the retired key is only removed.
	//   custom   — a user's custom tool bound to the retired agent is handed over too.
	//   user     — a user's own system-tool row that must not change.
	for _, row := range []struct {
		q    string
		args []any
	}{
		{`INSERT INTO tools(key,system,description,agents) VALUES($1,true,'RuoJi6 描述','["planner","auto","asset_mapper","pentest"]'::jsonb)`, []any{handOver}},
		{`INSERT INTO tools(key,system,description,agents) VALUES($1,true,'','["asset_mapper","component_mapper","auto"]'::jsonb)`, []any{present}},
		{`INSERT INTO tools(key,system,description,agents) VALUES($1,true,'用户改过的描述','["my_agent"]'::jsonb)`, []any{user}},
		{`INSERT INTO agent_triggers(agent_key) VALUES($1)`, []any{oldKey}},
		{`INSERT INTO conversations(agent_key,title) VALUES($1,$2)`, []any{oldKey, title}},
	} {
		if _, err := d.Exec(row.q, row.args...); err != nil {
			t.Fatalf("seed keyed row: %v", err)
		}
	}
	if err := d.CreateCustomTool(&Tool{Key: custom, Kind: "command", Exec: json.RawMessage(`{"command":"echo"}`), Agents: []string{"my_agent", oldKey}}); err != nil {
		t.Fatalf("seed custom tool: %v", err)
	}
	count := func(q string, args ...any) int {
		t.Helper()
		var n int
		if err := d.QueryRow(q, args...).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", q, err)
		}
		return n
	}
	bound := func(key string) string {
		t.Helper()
		var raw string
		if err := d.QueryRow(`SELECT agents::text FROM tools WHERE key=$1`, key).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}

	if reopened, err := Open(dsn); err != nil {
		t.Fatalf("reopen: %v", err)
	} else {
		_ = reopened.Close()
	}
	if count(`SELECT count(*) FROM agents WHERE key=$1 AND builtin`, oldKey) != 0 ||
		count(`SELECT count(*) FROM agent_prompts WHERE agent_id=$1`, agentID) != 0 ||
		count(`SELECT count(*) FROM agent_visibility WHERE agent_id=$1`, agentID) != 0 ||
		count(`SELECT count(*) FROM agent_triggers WHERE agent_key=$1`, oldKey) != 0 {
		t.Fatal("the retired built-in agent or its dependent rows are still there")
	}
	for key, want := range map[string]string{
		handOver: `["planner", "auto", "component_mapper", "pentest"]`,
		present:  `["component_mapper", "auto"]`,
		custom:   `["my_agent", "component_mapper"]`,
		user:     `["my_agent"]`,
	} {
		if got := bound(key); got != want {
			t.Errorf("binding of %s = %s, want %s", key, got, want)
		}
	}
	if row, _ := d.GetTool(custom); row.System || row.Kind != "command" || string(row.Exec) != `{"command": "echo"}` {
		t.Errorf("the custom tool's own definition was modified: %+v", row)
	}
	if count(`SELECT count(*) FROM tools WHERE description='用户改过的描述' AND key=$1`, user) != 1 {
		t.Error("an unrelated tool row was modified")
	}
	if count(`SELECT count(*) FROM conversations WHERE agent_key=$1 AND title=$2`, oldKey, title) != 1 {
		t.Error("conversations of the retired agent must be kept")
	}
	if count(`SELECT count(*) FROM agents WHERE builtin`) != len(builtinAgents) {
		t.Error("the other built-in agents must be left alone")
	}
	if reopened, err := Open(dsn); err != nil {
		t.Fatalf("second reopen: %v", err)
	} else {
		_ = reopened.Close()
	}
	if bound(handOver) != `["planner", "auto", "component_mapper", "pentest"]` || count(`SELECT count(*) FROM agents WHERE key=$1`, oldKey) != 0 {
		t.Fatal("second reopen must be a no-op")
	}

	// A user's own agent under the same key is not the retired built-in row: nothing is moved.
	if _, err := d.Exec(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES($1,'自定义','assistant',false,true)`, oldKey); err != nil {
		t.Fatalf("seed custom agent: %v", err)
	}
	if _, err := d.Exec(`UPDATE tools SET agents=agents || to_jsonb($2::text) WHERE key=$1`, handOver, oldKey); err != nil {
		t.Fatal(err)
	}
	if reopened, err := Open(dsn); err != nil {
		t.Fatalf("third reopen: %v", err)
	} else {
		_ = reopened.Close()
	}
	if count(`SELECT count(*) FROM agents WHERE key=$1 AND NOT builtin`, oldKey) != 1 ||
		bound(handOver) != `["planner", "auto", "component_mapper", "pentest", "asset_mapper"]` {
		t.Fatal("a user's own agent under the same key must keep its row and binding")
	}
}

// TestSystemToolStatesAndSetSystemToolAgents covers the two row-level operations the merge
// upgrade rests on: the fingerprint of a system tool row — the expression the fingerprints of
// the parent releases were taken with — together with its binding, and replacing the binding of
// a system tool while custom tools and unknown keys stay untouched.
func TestSystemToolStatesAndSetSystemToolAgents(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	const (
		key    = "merged_tool_state_system"
		custom = "merged_tool_state_custom"
	)
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM tools WHERE key = ANY($1::text[])`, []string{key, custom})
	})
	if _, err := d.Exec(`INSERT INTO tools(key,system,description,schema,agents,enabled) VALUES($1,true,'出厂描述','{"type":"object","properties":{"q":{"type":"string"}}}','["mainagent","planner"]'::jsonb,false)`, key); err != nil {
		t.Fatal(err)
	}
	if err := d.CreateCustomTool(&Tool{Key: custom, Kind: "command", Exec: json.RawMessage(`{"command":"echo"}`), Agents: []string{"my_agent"}}); err != nil {
		t.Fatal(err)
	}

	fingerprint := func() string {
		t.Helper()
		var want string
		if err := d.QueryRow(`SELECT encode(sha256(convert_to(description || chr(31) || schema::text, 'UTF8')), 'hex') FROM tools WHERE key=$1`, key).Scan(&want); err != nil {
			t.Fatal(err)
		}
		return want
	}
	states, err := d.SystemToolStates([]string{key, "merged_tool_state_unknown"})
	if err != nil || len(states) != 1 {
		t.Fatalf("states = %+v, %v", states, err)
	}
	st := states[0]
	if st.Key != key || st.Digest != fingerprint() || !reflect.DeepEqual(st.Agents, []string{"mainagent", "planner"}) {
		t.Fatalf("state = %+v, want the row's fingerprint %s", st, fingerprint())
	}
	// The fingerprint follows the description and the schema as PostgreSQL prints it.
	for _, change := range []string{
		`UPDATE tools SET description='管理员改过的描述' WHERE key='` + key + `'`,
		`UPDATE tools SET schema='{"type":"object","properties":{"q":{"type":"string"},"more":{"type":"integer"}}}'::jsonb WHERE key='` + key + `'`,
	} {
		before := fingerprint()
		if _, err := d.Exec(change); err != nil {
			t.Fatal(err)
		}
		if after := fingerprint(); after == before {
			t.Fatalf("the fingerprint did not change after %s", change)
		}
	}

	// The binding of a system tool is replaced; description, schema and the switch are not.
	if err := d.SetSystemToolAgents(key, []string{"planner", "auto"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := d.GetTool(key); !reflect.DeepEqual(row.Agents, []string{"planner", "auto"}) || row.Description != "管理员改过的描述" || row.Enabled {
		t.Fatalf("system tool after replacing its binding: %+v", row)
	}
	// A custom tool and an unknown key are left alone.
	if err := d.SetSystemToolAgents(custom, []string{"other"}); err != nil {
		t.Fatal(err)
	}
	if err := d.SetSystemToolAgents("merged_tool_state_unknown", []string{"other"}); err != nil {
		t.Fatal(err)
	}
	if row, _ := d.GetTool(custom); row.System || !reflect.DeepEqual(row.Agents, []string{"my_agent"}) {
		t.Fatalf("custom tool was modified: %+v", row)
	}

	// ToolTextDigests gives the fingerprint a row gets when RefreshToolDefaults stores the same
	// text. Whitespace and key order of the schema do not matter (PostgreSQL normalizes both as
	// jsonb); an empty schema is the empty object.
	texts := []ToolText{
		{Key: key, Description: "本版默认说明", Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`)},
		{Key: custom, Description: "本版默认说明", Schema: json.RawMessage(`{ "properties" : { "q" : {"type":"string"} } , "type":"object" }`)},
	}
	digests, err := d.ToolTextDigests(texts)
	if err != nil || len(digests) != 2 || digests[key] == "" || digests[custom] == "" {
		t.Fatalf("digests = %v, %v", digests, err)
	}
	if digests[key] != digests[custom] {
		t.Fatalf("the same schema spelled differently got different fingerprints: %s / %s", digests[key], digests[custom])
	}
	if err := d.RefreshToolDefaults(key, texts[0].Description, texts[0].Schema); err != nil {
		t.Fatal(err)
	}
	if got := fingerprint(); got != digests[key] {
		t.Fatalf("fingerprint of the stored row = %s, ToolTextDigests said %s", got, digests[key])
	}
	if empty, err := d.ToolTextDigests([]ToolText{{Key: key, Description: "", Schema: nil}}); err != nil || len(empty) != 1 || empty[key] == digests[key] {
		t.Fatalf("digests of an empty text = %v, %v", empty, err)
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
