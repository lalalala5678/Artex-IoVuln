package server

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/traffic"
)

// 本文件对应合并版的一次性迁移（refreshBuiltinToolSchemas、seedMergedDefaultBindings、
// reseedSeededPrompts，以及 asset_mapper 退役），按用户定的规则：两个前任版本留下的数据库，经过本
// 版本的首次启动之后，内置提示词与本版本的默认一致（旧版本留在历史里）；内置工具的说明、参数和
// 默认绑定只对「仍是上游原版默认值」的条目对齐，管理员改过的保持不变。每个用例各用一个临时库
// （scratchDSN），走真实的启动路径（db.Open 的 seedBuiltins + New 里的播种），不碰共享测试库。

// mergedSeedFlags 是本次合并自己的一次性标记：两个前任版本的数据库里都没有。
var mergedSeedFlags = []string{"tool_schema_refresh_v10_merge", "merged_default_bindings_v1", "merged_prompt_reseed_v1"}

// rj6UserTool is the custom tool of the simulated RuoJi6 user that is bound to 资产梳理.
const rj6UserTool = "ge_rj6_user_tool"

// mergedSeededAgents lists every agent whose prompt the code seeds: the built-in agents plus the
// preset ones that are builtin=false (reporter / retester / credential_processor). Written out on
// purpose — the checks below must fail when one of them drops out of the seeding, which they
// would not notice by reading the same table the seeding reads.
var mergedSeededAgents = []string{
	"auto", "component_mapper", "credential_processor", "goals", "mainagent",
	"pentest", "planner", "reporter", "retester", "worker",
}

// mergedPromptDefault is the text agent key must run on after a start of this build ("" when
// the code seeds no prompt for it, which makes every comparison fail).
func mergedPromptDefault(key string) string {
	if key == db.CredentialAgentKey {
		return agent.CredentialProcessorPrompt
	}
	return agent.BuiltinPromptSeeds()[key]
}

// startMergedSeedServer runs one real start of this build against dsn — db.Open's seedBuiltins
// plus the seeding New does — and returns a function that stops it again.
func startMergedSeedServer(t *testing.T, dsn string) (*Manager, func()) {
	t.Helper()
	t.Setenv("ARTEX_PG_DSN", dsn)
	dir := t.TempDir()
	m, err := NewManager(dir, "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := New(ctx, m, dir, dir, dir)
	return m, func() {
		s.archiveWG.Wait()
		<-s.side.done
		_ = m.Close()
	}
}

// mergedScratchDSN points the server at a new, empty database that is dropped when the test ends.
func mergedScratchDSN(t *testing.T, flavor string) string {
	t.Helper()
	base, _, err := db.DSN()
	if err != nil {
		t.Skipf("no database config (%v) - skipping", err)
	}
	return scratchDSN(t, base, fmt.Sprintf("artex_ge_seed_%s_%d", flavor, time.Now().UnixNano()))
}

// codeSeededTool is one system tool row the code seeds, with the defaults a fresh database
// ends up with.
type codeSeededTool struct {
	key, desc string
	schema    any
	agents    []string
}

// codeSeededTools lists every system tool the code seeds: the built-in agent tools, the
// orchestration / platform tools and the traffic host tools.
func codeSeededTools(pg *db.DB) []codeSeededTool {
	s := &Server{m: &Manager{pg: pg}}
	out := []codeSeededTool{}
	for _, sd := range agent.BuiltinToolSeeds() {
		out = append(out, codeSeededTool{sd.Key, sd.Desc, sd.Schema, sd.Agents})
	}
	for _, t := range append(s.orchestrationTools(), s.platformTools()...) {
		out = append(out, codeSeededTool{t.Name(), t.Description(), t.InputSchema(), orchestrationToolAgents(t.Name())})
	}
	for _, t := range traffic.SeedToolMetas() {
		out = append(out, codeSeededTool{t.Name(), t.Description(), t.InputSchema(), trafficToolAgents})
	}
	return out
}

func sameJSON(t *testing.T, got json.RawMessage, want any) bool {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("stored schema is not JSON: %v", err)
	}
	raw, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("code schema: %v", err)
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatalf("code schema is not JSON: %v", err)
	}
	return reflect.DeepEqual(g, w)
}

func containsAll(list, wanted []string) bool {
	for _, w := range wanted {
		if !contains(list, w) {
			return false
		}
	}
	return true
}

// assertPromptsOnCodeDefaults checks that every seeded agent except the keys in except runs on
// the merged code default.
func assertPromptsOnCodeDefaults(t *testing.T, pg *db.DB, except ...string) {
	t.Helper()
	for _, key := range mergedSeededAgents {
		if contains(except, key) {
			continue
		}
		a, err := pg.GetAgentByKey(key)
		if err != nil || a == nil {
			t.Errorf("agent %s is missing after the start: %v", key, err)
			continue
		}
		if got, _ := pg.CurrentPrompt(a.ID); got != mergedPromptDefault(key) {
			t.Errorf("prompt of %s is not the merged code default", key)
		}
	}
}

// assertToolsOnCodeDefaults checks that every system tool the code seeds is on the merged code
// default: description, schema and its default binding. exactBindings also demands the code's
// order and nothing else; otherwise the row only has to contain every default agent, for rows
// the caller gave keys of its own.
func assertToolsOnCodeDefaults(t *testing.T, pg *db.DB, exactBindings bool, except ...string) {
	t.Helper()
	for _, ct := range codeSeededTools(pg) {
		if contains(except, ct.key) {
			continue
		}
		row, err := pg.GetTool(ct.key)
		if err != nil || row == nil || !row.System {
			t.Errorf("tool %s is missing after the start: %v", ct.key, err)
			continue
		}
		if row.Description != ct.desc || !sameJSON(t, row.Schema, ct.schema) {
			t.Errorf("description/schema of tool %s is not the merged code default", ct.key)
		}
		same := reflect.DeepEqual(row.Agents, ct.agents)
		if !same && (exactBindings || !containsAll(row.Agents, ct.agents)) {
			t.Errorf("binding of tool %s = %v, want the code default %v", ct.key, row.Agents, ct.agents)
		}
	}
}

// assertOnlyEditedToolsCountAsEdited classifies every system tool row the code seeds the way the
// pass does, after a start: exactly the keys in edited may count as changed before the upgrade.
// A tool only one parent had is inserted with the default and must not be reported as edited,
// and a row the pass realigned is this release's default afterwards.
func assertOnlyEditedToolsCountAsEdited(t *testing.T, pg *db.DB, edited ...string) {
	t.Helper()
	tools := codeSeededTools(pg)
	keys := make([]string, 0, len(tools))
	texts := make([]db.ToolText, 0, len(tools))
	for _, ct := range tools {
		raw, err := json.Marshal(ct.schema)
		if err != nil {
			t.Fatalf("code schema of %s: %v", ct.key, err)
		}
		keys = append(keys, ct.key)
		texts = append(texts, db.ToolText{Key: ct.key, Description: ct.desc, Schema: raw})
	}
	states, err := pg.SystemToolStates(keys)
	if err != nil {
		t.Fatal(err)
	}
	current, err := pg.ToolTextDigests(texts)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, st := range states {
		switch classifyToolText(st.Key, st.Digest, current[st.Key]) {
		case toolTextEdited:
			seen[st.Key] = true
			if !contains(edited, st.Key) {
				t.Errorf("tool %s counts as edited before the upgrade, want this release's default", st.Key)
			}
		case toolTextParent:
			t.Errorf("tool %s still is the parent's default after the start", st.Key)
		}
	}
	for _, key := range edited {
		if !seen[key] {
			t.Errorf("tool %s does not count as edited before the upgrade", key)
		}
	}
}

// assertPredecessorRetired checks that nothing is left of RuoJi6's built-in 资产梳理 agent.
func assertPredecessorRetired(t *testing.T, pg *db.DB) {
	t.Helper()
	for _, q := range []string{
		`SELECT count(*) FROM agents WHERE key='asset_mapper'`,
		`SELECT count(*) FROM tools WHERE agents ? 'asset_mapper'`,
		`SELECT count(*) FROM agent_triggers WHERE agent_key='asset_mapper'`,
	} {
		var n int
		if err := pg.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s: count=%d err=%v", q, n, err)
		}
	}
}

// promptTexts returns the stored prompt texts of agent key, oldest version first.
func promptTexts(t *testing.T, pg *db.DB, key string) []string {
	t.Helper()
	a, err := pg.GetAgentByKey(key)
	if err != nil || a == nil {
		t.Fatalf("agent %s: %v", key, err)
	}
	versions, err := pg.ListPromptVersions(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	texts := make([]string, 0, len(versions))
	for i := len(versions) - 1; i >= 0; i-- { // ListPromptVersions is newest first
		texts = append(texts, versions[i].Template)
	}
	return texts
}

// setCurrentPrompt rewrites the text of the agent's current version in place — the way the
// default of an earlier release sits in the database it seeded (v1, written by the system).
func setCurrentPrompt(t *testing.T, pg *db.DB, key, text string) {
	t.Helper()
	if _, err := pg.Exec(`UPDATE agent_prompts SET template_text=$2 WHERE id=(SELECT current_prompt_id FROM agents WHERE key=$1)`, key, text); err != nil {
		t.Fatalf("age prompt of %s: %v", key, err)
	}
}

// simulateRuoJi6Database ages a fresh database into what RuoJi6 v0.3.31 left behind: the asset
// model with the built-in 资产梳理 agent where component_mapper belongs, prompts that call
// list_assets / insert_assets, and tool rows that still speak of assets (asset_ids, no
// firmware / device scope). Returns the outdated prompt of each agent it rewrote.
func simulateRuoJi6Database(t *testing.T, pg *db.DB) map[string]string {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pg.Exec(q, args...); err != nil {
			t.Fatalf("age database: %v", err)
		}
	}
	old := map[string]string{}
	for _, key := range []string{"auto", "goals", "mainagent", "pentest", "planner", "reporter", "retester", "worker"} {
		old[key] = fmt.Sprintf("RuoJi6 旧版提示词（%s）：先用 list_assets 看资产，再用 insert_assets 登记。", key)
		setCurrentPrompt(t, pg, key, old[key])
	}
	var id int64
	if err := pg.QueryRow(`INSERT INTO agents(key,name,description,role,builtin,enabled) VALUES('asset_mapper','资产梳理','资产梳理助手','assistant',true,true) RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("seed asset_mapper: %v", err)
	}
	exec(`INSERT INTO agent_prompts(agent_id,version,template_text,note,updated_by) VALUES($1,1,'RuoJi6 旧版资产梳理提示词：list_assets / list_companies','内置默认','system')`, id)
	exec(`UPDATE agents SET current_prompt_id=(SELECT max(id) FROM agent_prompts WHERE agent_id=$1) WHERE id=$1`, id)
	// RuoJi6 bound 资产梳理 where the merged default has 组件梳理; its asset tool is retired with it.
	exec(`UPDATE tools SET agents='["planner","auto","asset_mapper","pentest"]'::jsonb, description='列出企业。用于 insert_assets 关联 app、list_assets 按 company_id 过滤' WHERE key='list_companies'`)
	exec(`INSERT INTO tools(key,system,description,schema,agents) VALUES('list_assets',true,'RuoJi6 资产工具','{"type":"object","properties":{"asset_ids":{"type":"array"}}}','["mainagent","planner","worker","auto","asset_mapper","pentest"]'::jsonb)`)
	exec(`DELETE FROM tools WHERE key IN ('list_components','insert_components')`) // RuoJi6 has no component tools
	// Tool rows of the asset era.
	for key, schema := range map[string]string{
		"add_hint":            `{"type":"object","properties":{"asset_ids":{"type":"array","items":{"type":"integer"}}},"required":["asset_ids"]}`,
		"add_intent":          `{"type":"object","properties":{"intents":{"type":"array"},"asset_ids":{"type":"array","items":{"type":"integer"}}}}`,
		"record_fact":         `{"type":"object","properties":{"facts":{"type":"array"},"asset_ids":{"type":"array","items":{"type":"integer"}}}}`,
		"record_intelligence": `{"type":"object","properties":{"asset_ids":{"type":"array","items":{"type":"integer"}}}}`,
		"add_task_scope":      `{"type":"object","properties":{"entries":{"type":"array","items":{"type":"object","properties":{"kind":{"type":"string"},"value":{"type":"string"}}}}}}`,
		"add_company_scope":   `{"type":"object","properties":{"scope":{"type":"string","description":"会自动认领命中的资产"}}}`,
		"node_detail":         `{"type":"object","properties":{"id":{"type":"integer","description":"资产 id"}}}`,
	} {
		// 每条旧 schema 都必须是合法 JSON：下面按 JSON 比对，写错了会让「刷成代码默认」的断言失去意义。
		if !json.Valid([]byte(schema)) {
			t.Fatalf("outdated schema of %s is not JSON: %s", key, schema)
		}
		exec(`UPDATE tools SET schema=$2::jsonb, description='资产版描述：' || description WHERE key=$1`, key, schema)
	}
	for _, key := range []string{"graph_overview", "list_findings", "report_finding", "goal_met", "list_facts", "save_poc"} {
		exec(`UPDATE tools SET description='资产版描述：' || description WHERE key=$1`, key)
	}
	// A custom tool of the RuoJi6 user bound to 资产梳理. The merged backfill never touches
	// custom tools, so only the hand-over in db.Open can give it 组件梳理.
	if err := pg.CreateCustomTool(&db.Tool{Key: rj6UserTool, Kind: "command", Exec: json.RawMessage(`{"command":"echo hi"}`),
		Agents: []string{"asset_mapper", "ge_rj6_agent"}}); err != nil {
		t.Fatalf("seed the RuoJi6 user's custom tool: %v", err)
	}
	return old
}

// simulateARTEXIOTDatabase ages a fresh database into what the ARTEX-IOT head left behind:
// component tools without component_mapper, finding-case tools bound to the reporter only,
// older prompts, and traffic_get on its old description and schema. Returns the outdated
// prompt of each agent it rewrote.
func simulateARTEXIOTDatabase(t *testing.T, pg *db.DB) map[string]string {
	t.Helper()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pg.Exec(q, args...); err != nil {
			t.Fatalf("age database: %v", err)
		}
	}
	old := map[string]string{}
	for _, key := range []string{"auto", "planner", "reporter"} {
		old[key] = fmt.Sprintf("ARTEX-IOT 旧版提示词（%s）：只看本任务的组件，不分共享开关。", key)
		setCurrentPrompt(t, pg, key, old[key])
	}
	exec(`UPDATE tools SET agents='["mainagent","planner","worker","auto","pentest"]'::jsonb, description='ARTEX-IOT 旧描述：列出范围内的组件' WHERE key='list_components'`)
	exec(`UPDATE tools SET agents='["planner","auto","pentest"]'::jsonb, description='ARTEX-IOT 旧描述：列出企业' WHERE key='list_companies'`)
	exec(`UPDATE tools SET description='ARTEX-IOT 旧描述：范围内未测组件' WHERE key='list_untested_components'`)
	for _, tool := range (&Server{m: &Manager{pg: pg}}).findingCaseTools() {
		exec(`UPDATE tools SET agents='["reporter"]'::jsonb WHERE key=$1`, tool.Name())
	}
	exec(`UPDATE tools SET description='ARTEX-IOT 旧描述：按流量 ID 读请求/响应', schema='{"type":"object","properties":{"id":{"type":"string"}},"required":["id"]}'::jsonb WHERE key='traffic_get'`)
	exec(`UPDATE tools SET description='ARTEX-IOT 旧描述：' || description WHERE key='add_task_scope'`)
	return old
}

// adoptPlantedAsParentDefaults registers every system tool row of the aged database as what the
// simulated parent release shipped. The simulations stand in for a parent; for the pass, what
// the parent left behind is its default (in production the table comes from databases the parent
// binaries created, see legacy_tool_defaults.go). The returned function restores the real table.
func adoptPlantedAsParentDefaults(t *testing.T, pg *db.DB) func() {
	t.Helper()
	keys := []string{}
	for _, ct := range codeSeededTools(pg) {
		keys = append(keys, ct.key)
	}
	states, err := pg.SystemToolStates(keys)
	if err != nil {
		t.Fatal(err)
	}
	saved := parentToolDefaults
	parentToolDefaults = legacyDefaults{text: map[string]map[string]string{}, agents: map[string]map[string][]string{}}
	for _, st := range states {
		parentToolDefaults.text[st.Key] = map[string]string{"planted": st.Digest}
		parentToolDefaults.agents[st.Key] = map[string][]string{"planted": slices.Clone(st.Agents)} // any order: the comparison sorts
	}
	return func() { parentToolDefaults = saved }
}

// A database created by either parent must, after the first start of this build, run on this
// release's built-in defaults: prompts (the old versions stay in the history), and — for every
// tool row that still is the parent's default — description, schema and default binding, the
// same state as a database this build created from scratch. A tool row the administrator
// changed before the upgrade keeps its description, its schema and its binding, default key
// removed or not.
func TestMergedSeedsConvergeFromEitherParent(t *testing.T) {
	for _, parent := range []struct {
		name     string
		simulate func(*testing.T, *db.DB) map[string]string
	}{
		{"ruoji6", simulateRuoJi6Database},
		{"artex_iot", simulateARTEXIOTDatabase},
	} {
		t.Run(parent.name, func(t *testing.T) {
			dsn := mergedScratchDSN(t, parent.name)
			m, stop := startMergedSeedServer(t, dsn)
			assertPromptsOnCodeDefaults(t, m.pg)
			assertToolsOnCodeDefaults(t, m.pg, true) // the reference state: a fresh database of this build
			stop()

			// Age the database the way the parent left it, without this merge's flags.
			pg, err := db.Open(dsn)
			if err != nil {
				t.Fatal(err)
			}
			old := parent.simulate(t, pg)
			// From here on the planted rows count as the parent's shipped defaults …
			t.Cleanup(adoptPlantedAsParentDefaults(t, pg))
			// … so what the administrator changed on top of them must survive the upgrade: an
			// edited description and schema, and a default key removed from the binding.
			const editedSchema = `{"type":"object","properties":{"facts":{"type":"array","description":"管理员写的参数说明"}}}`
			for _, q := range []string{
				`UPDATE tools SET description='管理员改过的 record_fact 说明', schema='` + editedSchema + `'::jsonb WHERE key='record_fact'`,
				`UPDATE tools SET agents=agents-'worker'::text WHERE key='record_fact'`,
			} {
				if _, err := pg.Exec(q); err != nil {
					t.Fatalf("administrator edit: %v", err)
				}
			}
			var recordFactAgents string
			if err := pg.QueryRow(`SELECT agents::text FROM tools WHERE key='record_fact'`).Scan(&recordFactAgents); err != nil {
				t.Fatal(err)
			}
			// A release before the parent's head had not run the finding-case tools' own refresh
			// step yet (its flag is missing). That step must follow the same rule: the edited
			// description of a finding-case tool survives it.
			editedCaseTool := ""
			if parent.name == "ruoji6" { // only RuoJi6/ARTEX has finding-case tool rows
				editedCaseTool = "merge_finding_records"
				for _, q := range []string{
					`DELETE FROM settings WHERE key='finding_case_tools_v3_review'`,
					`UPDATE tools SET description='管理员改过的 merge_finding_records 说明' WHERE key='merge_finding_records'`,
				} {
					if _, err := pg.Exec(q); err != nil {
						t.Fatalf("administrator edit of the finding-case tool: %v", err)
					}
				}
			}
			if _, err := pg.Exec(`DELETE FROM settings WHERE key = ANY($1::text[])`, mergedSeedFlags); err != nil {
				t.Fatal(err)
			}
			_ = pg.Close()

			m, stop = startMergedSeedServer(t, dsn)
			defer stop()
			assertPromptsOnCodeDefaults(t, m.pg)
			edited := []string{"record_fact"}
			if editedCaseTool != "" {
				edited = append(edited, editedCaseTool)
			}
			assertToolsOnCodeDefaults(t, m.pg, true, edited...)
			assertOnlyEditedToolsCountAsEdited(t, m.pg, edited...)
			assertPredecessorRetired(t, m.pg)
			if row, _ := m.pg.GetTool("record_fact"); row == nil || row.Description != "管理员改过的 record_fact 说明" ||
				!sameJSON(t, row.Schema, json.RawMessage(editedSchema)) || contains(row.Agents, "worker") {
				t.Errorf("the administrator's edit of record_fact was overwritten: %+v", row)
			}
			if editedCaseTool != "" {
				if row, _ := m.pg.GetTool(editedCaseTool); row == nil || row.Description != "管理员改过的 merge_finding_records 说明" {
					t.Errorf("the administrator's edit of %s was overwritten by the finding-case tools' own step: %+v", editedCaseTool, row)
				}
			}
			for key, text := range old {
				if texts := promptTexts(t, m.pg, key); !contains(texts, text) {
					t.Errorf("old prompt of %s was dropped from the history: %d versions", key, len(texts))
				}
			}
			if a, _ := m.pg.GetAgentByKey("asset_mapper"); a != nil {
				t.Error("RuoJi6's built-in asset_mapper is still there")
			}
			if row, _ := m.pg.GetTool("list_assets"); row != nil {
				t.Error("RuoJi6's retired list_assets tool row is still there")
			}
			if parent.name == "ruoji6" {
				// The retired agent's bindings went to component_mapper in the same slot.
				row, _ := m.pg.GetTool(rj6UserTool)
				if row == nil || row.System || !reflect.DeepEqual(row.Agents, []string{"component_mapper", "ge_rj6_agent"}) {
					t.Errorf("the binding of the custom tool was not handed over to component_mapper in place: %+v", row)
				}
			}
		})
	}
}

// A fresh database of this build holds the code defaults exactly once: every seeded system
// tool is bound to its code-defined default list (which is what a fresh database ends up
// with, so the merged backfill means the same thing for an old one), and no prompt gets a
// duplicate version of the default. A second start changes nothing.
func TestMergedSeedsFreshDatabaseMatchesCodeDefaults(t *testing.T) {
	dsn := mergedScratchDSN(t, "fresh")
	m, stop := startMergedSeedServer(t, dsn)
	assertPromptsOnCodeDefaults(t, m.pg)
	assertToolsOnCodeDefaults(t, m.pg, true)
	assertOnlyEditedToolsCountAsEdited(t, m.pg) // nothing was edited on a fresh database
	before := map[string][]string{}
	for _, key := range mergedSeededAgents {
		before[key] = promptTexts(t, m.pg, key)
		if len(before[key]) != 1 || before[key][0] != mergedPromptDefault(key) {
			t.Errorf("a fresh database must hold the code default of %s exactly once, got %d versions", key, len(before[key]))
		}
	}
	stop()

	m, stop = startMergedSeedServer(t, dsn)
	defer stop()
	assertPromptsOnCodeDefaults(t, m.pg)
	assertToolsOnCodeDefaults(t, m.pg, true)
	for _, key := range mergedSeededAgents {
		if !reflect.DeepEqual(promptTexts(t, m.pg, key), before[key]) {
			t.Errorf("second start changed the prompt history of %s", key)
		}
	}
	for _, flag := range mergedSeedFlags {
		if v, _, err := m.pg.GetSetting(flag); err != nil || v != "true" {
			t.Errorf("flag %s = %q after the start (err=%v)", flag, v, err)
		}
	}
}

// The pass realigns built-in configuration only. A user's own agent, its prompt, a custom tool,
// a key the user added to a built-in tool's binding, a tool the user switched off and the
// earlier prompt versions all survive it. The same goes for a user's own agent under the key of
// a preset agent, and for the conversations of the retired 资产梳理 agent.
func TestMergedSeedsLeaveUserDataAlone(t *testing.T) {
	dsn := mergedScratchDSN(t, "user")
	m, stop := startMergedSeedServer(t, dsn)
	pg := m.pg

	const userAgent, userPrompt, userTool = "ge_user_agent", "用户自定义提示词：只做我要求的事。", "ge_user_tool"
	own, err := pg.CreateAgent(userAgent, "我的 agent", "用户自建")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SavePrompt(own.ID, userPrompt, "mine", "ui"); err != nil {
		t.Fatal(err)
	}
	customTool := &db.Tool{Key: userTool, Description: "用户自定义工具", Kind: "command", Exec: json.RawMessage(`{"command":"echo hi"}`),
		Schema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string","description":"用户写的参数"}}}`), Agents: []string{userAgent, "auto"}}
	if err := pg.CreateCustomTool(customTool); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddAgentToToolBinding(userAgent, []string{"list_components"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.UpdateTool("list_facts", "", json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","description":"用户改过的参数说明"}}}`), json.RawMessage(`["mainagent"]`), false); err != nil {
		t.Fatal(err)
	}
	// An edited prompt of a built-in agent is replaced by the merged default, but stays in the history.
	const editedWorkerPrompt = "用户改过的 worker 提示词。"
	worker, _ := pg.GetAgentByKey("worker")
	if _, err := pg.SavePrompt(worker.ID, editedWorkerPrompt, "mine", "ui"); err != nil {
		t.Fatal(err)
	}
	// The user deleted the preset reporter and created an agent of their own under that key.
	for _, q := range []string{
		`DELETE FROM agent_triggers WHERE agent_key='reporter'`,
		`DELETE FROM agents WHERE key='reporter'`,
	} {
		if _, err := pg.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	ownReporter, err := pg.CreateAgent("reporter", "我的报告助手", "用户手建的同名 agent")
	if err != nil {
		t.Fatal(err)
	}
	if err := pg.SeedPromptIfEmpty(ownReporter.ID, agent.DefaultAssistantPrompt); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.SavePrompt(ownReporter.ID, "我的报告助手提示词", "mine", "ui"); err != nil {
		t.Fatal(err)
	}
	// A conversation of the retired 资产梳理 agent.
	if _, err := pg.Exec(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES('asset_mapper','资产梳理','assistant',true,true)`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`INSERT INTO conversations(agent_key,title) VALUES('asset_mapper','资产梳理会话')`); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`DELETE FROM settings WHERE key = ANY($1::text[])`, mergedSeedFlags); err != nil {
		t.Fatal(err)
	}
	stop()

	m, stop = startMergedSeedServer(t, dsn)
	defer stop()
	pg = m.pg
	assertPromptsOnCodeDefaults(t, m.pg, "reporter")
	assertToolsOnCodeDefaults(t, m.pg, false, "list_facts")
	assertOnlyEditedToolsCountAsEdited(t, m.pg, "list_facts")
	assertPredecessorRetired(t, m.pg)

	// The user's own agent and its prompt.
	if a, _ := pg.GetAgentByKey(userAgent); a == nil || a.Builtin {
		t.Error("the user's own agent was removed or turned built-in")
	}
	if texts := promptTexts(t, pg, userAgent); !reflect.DeepEqual(texts, []string{userPrompt}) {
		t.Errorf("prompt of the user's own agent changed: %q", texts)
	}
	if texts := promptTexts(t, pg, "reporter"); !reflect.DeepEqual(texts, []string{agent.DefaultAssistantPrompt, "我的报告助手提示词"}) {
		t.Errorf("the user's own agent under the reporter key had its prompt replaced: %q", texts)
	}
	// The custom tool, byte for byte.
	if row, _ := pg.GetTool(userTool); row == nil || row.System || row.Description != customTool.Description ||
		!sameJSON(t, row.Schema, customTool.Schema) || !sameJSON(t, row.Exec, customTool.Exec) ||
		row.Kind != "command" || row.Deferred || row.Enabled || !reflect.DeepEqual(row.Agents, customTool.Agents) {
		t.Errorf("custom tool was modified: %+v", row)
	}
	// The user's changes to built-in tool rows: an own key on the binding, an edited schema and
	// description, and the switch — the pass only realigns rows that still are a parent default.
	if row, _ := pg.GetTool("list_components"); !contains(row.Agents, userAgent) {
		t.Errorf("the user's key on list_components was dropped: %v", row.Agents)
	}
	if row, _ := pg.GetTool("list_facts"); row.Enabled {
		t.Error("the user's switch-off of list_facts was undone")
	}
	if row, _ := pg.GetTool("list_facts"); row.Description != "" || !sameJSON(t, row.Schema, json.RawMessage(`{"type":"object","properties":{"limit":{"type":"integer","description":"用户改过的参数说明"}}}`)) {
		t.Errorf("the user's edit of list_facts was overwritten: %q %s", row.Description, row.Schema)
	}
	// The replaced prompt version stays in the history verbatim.
	if texts := promptTexts(t, pg, "worker"); !contains(texts, editedWorkerPrompt) {
		t.Errorf("the user's edited worker prompt was dropped from the history: %d versions", len(texts))
	}
	var kept int
	if err := pg.QueryRow(`SELECT count(*) FROM conversations WHERE agent_key='asset_mapper'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("conversations of the retired agent must be kept: count=%d err=%v", kept, err)
	}
}

// The generated table of the parent releases' tool rows is well formed: every tool it lists a
// binding for also has fingerprints, each binding is sorted and free of the retired agents, and
// it names both parents.
func TestParentToolDefaultsTableIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for key, lineages := range legacyToolAgents {
		if _, ok := legacyToolText[key]; !ok {
			t.Errorf("binding of %s has no fingerprint", key)
		}
		for lineage, agents := range lineages {
			seen[lineage] = true
			if !slices.IsSorted(agents) {
				t.Errorf("binding of %s for %s is not sorted: %v", key, lineage, agents)
			}
			if contains(agents, "auditor") || contains(agents, "asset_mapper") {
				t.Errorf("binding of %s for %s names a retired agent: %v", key, lineage, agents)
			}
		}
	}
	for key, lineages := range legacyToolText {
		if len(lineages) == 0 {
			t.Errorf("tool %s has no fingerprint", key)
		}
		for lineage, digest := range lineages {
			seen[lineage] = true
			if len(digest) != 64 {
				t.Errorf("fingerprint of %s for %s is not a sha256 hex string", key, lineage)
			}
		}
	}
	if !seen["ruoji6"] || !seen["artex-iot"] {
		t.Errorf("the table must cover both parents, saw %v", seen)
	}
	if parentToolDefaults.text == nil || parentToolDefaults.agents == nil {
		t.Fatal("the seed steps would consult an empty table")
	}
}
