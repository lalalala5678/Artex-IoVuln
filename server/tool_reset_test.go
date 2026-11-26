package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Autumn-27/artex/agent"
)

// 工具页的「恢复默认」必须把每个内置工具恢复成全新库最终得到的默认绑定：编排/平台工具不能只剩
// auto（否则漏洞案例工具一点恢复默认，reporter 就调不到它们），流量 host 工具也要能恢复而不是 404。
// 期望值取自同一个全新库播种后的行，不取自被测处理器用的清单。
func TestResetToolRestoresSeededDefaultBindings(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer m.Close()
	pg := m.PG()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	// 清理顺序（后注册先执行）：关服务 → 把工具行改回去 → 关库。t.Cleanup 在 defer 之后才跑，那时库已关。
	restore := func(key string, agents []string) {
		raw, _ := json.Marshal(agents)
		if _, err := pg.Exec(`UPDATE tools SET agents=$2::jsonb WHERE key=$1`, key, string(raw)); err != nil {
			t.Error(err)
		}
	}
	var undone []func()
	defer func() { cancel(); s.Close() }()
	defer func() {
		for _, f := range undone {
			f()
		}
	}()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	reset := func(key string) int {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/tools/"+key+"/reset", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code
	}
	agentsOf := func(key string) []string {
		t.Helper()
		row, err := pg.GetTool(key)
		if err != nil || row == nil {
			t.Fatalf("tool %s: %v", key, err)
		}
		return row.Agents
	}

	keys := []string{"merge_finding_records", "get_finding_traffic", "list_companies", "traffic_get", "traffic_search"}
	for _, key := range keys {
		row, err := pg.GetTool(key)
		if err != nil || row == nil || len(row.Agents) == 0 {
			t.Fatalf("fresh database must have %s with a default binding: %v", key, err)
		}
	}
	// 期望值：全新库播种后的绑定。
	want := map[string][]string{}
	for _, key := range keys {
		want[key] = append([]string(nil), agentsOf(key)...)
	}
	if !slices.Equal(want["merge_finding_records"], []string{"reporter", "auto"}) {
		t.Fatalf("the finding-case tools must be bound to reporter and auto on a fresh database: %v", want["merge_finding_records"])
	}
	if got := want["traffic_get"]; !slices.Contains(got, "worker") || !slices.Contains(got, "reporter") {
		t.Fatalf("traffic tools must be bound to worker and reporter on a fresh database: %v", got)
	}
	// 模拟用户改乱了绑定。
	for _, key := range keys {
		raw, _ := json.Marshal([]string{"custom_agent"})
		if _, err := pg.Exec(`UPDATE tools SET agents=$2::jsonb WHERE key=$1`, key, string(raw)); err != nil {
			t.Fatal(err)
		}
	}
	for key, agents := range want {
		undone = append(undone, func() { restore(key, agents) })
	}
	for key, agents := range want {
		if code := reset(key); code != http.StatusOK {
			t.Fatalf("reset %s: %d", key, code)
		}
		if got := agentsOf(key); !slices.Equal(got, agents) {
			t.Fatalf("after reset %s is bound to %v, a fresh database has %v", key, got, agents)
		}
	}
	if code := reset("no_such_builtin_tool"); code != http.StatusNotFound {
		t.Fatalf("an unknown tool must stay 404: %d", code)
	}
	// 内置 agent 工具同样恢复成播种时的绑定。
	builtin := agent.BuiltinToolSeeds()[0].Key
	seeded := agentsOf(builtin)
	raw, _ := json.Marshal([]string{"custom_agent"})
	if _, err := pg.Exec(`UPDATE tools SET agents=$2::jsonb WHERE key=$1`, builtin, string(raw)); err != nil {
		t.Fatal(err)
	}
	undone = append(undone, func() { restore(builtin, seeded) })
	if code := reset(builtin); code != http.StatusOK {
		t.Fatalf("reset %s: %d", builtin, code)
	}
	if got := agentsOf(builtin); !slices.Equal(got, seeded) {
		t.Fatalf("after reset %s is bound to %v, a fresh database has %v", builtin, got, seeded)
	}
}
