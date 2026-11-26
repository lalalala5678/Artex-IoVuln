package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// ARTEX-IOT 的「漏洞判重审计」已下线（去重由 RuoJi6 的漏洞案例承担）。这里重放一个老库：
// 启动时清掉内置 agent 行、它的工具行与绑定；三条人工触发路由从 mux 上消失；系统设置里
// 不再有判重开关。
func TestFindingAuditRemoved(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		t.Skipf("no database config (%v) - skipping", err)
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	const retiredAgent, probeTool = "auditor", "retired_finding_audit_probe"
	bind := func(keys ...string) string {
		raw, _ := json.Marshal(keys)
		return string(raw)
	}
	if _, err := pg.Exec(`INSERT INTO agents(key,name,role,builtin,enabled) VALUES($1,'漏洞审计',$1,true,true)
ON CONFLICT (key) DO UPDATE SET builtin=true`, retiredAgent); err != nil {
		_ = pg.Close()
		t.Fatalf("seed retired agent: %v", err)
	}
	// 老库的 tools 表：三个只绑给判重 agent 的工具、一个曾绑给 mainagent / auto 的触发工具，
	// 以及一条同时绑给别的 agent 的工具行。
	for _, row := range []struct{ key, agents string }{
		{retiredFindingAuditTools[0], bind(retiredAgent)},
		{retiredFindingAuditTools[1], bind(retiredAgent)},
		{retiredFindingAuditTools[2], bind(retiredAgent)},
		{retiredFindingAuditTools[3], bind("auto", "mainagent")},
		{probeTool, bind("pentest", retiredAgent)},
	} {
		if _, err := pg.Exec(`INSERT INTO tools(key,system,description,agents) VALUES($1,true,'',$2::jsonb)
ON CONFLICT (key) DO UPDATE SET system=true, agents=EXCLUDED.agents`, row.key, row.agents); err != nil {
			_ = pg.Close()
			t.Fatalf("seed old tool row: %v", err)
		}
	}
	_ = pg.Close()

	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	t.Cleanup(func() { m.Close() })
	t.Cleanup(func() {
		_, _ = m.pg.Exec(`DELETE FROM agents WHERE key=$1`, retiredAgent)
		_, _ = m.pg.Exec(`DELETE FROM tools WHERE key=$1`, probeTool)
		_, _ = m.pg.Exec(`DELETE FROM tools WHERE key = ANY($1::text[])`, retiredFindingAuditTools)
	})

	td := t.TempDir()
	s := New(context.Background(), m, td, td, td)
	h := s.Handler()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatalf("sign jwt: %v", err)
	}
	request := func(method, path string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Startup cleanup: the built-in row, its tool rows and its binding are gone.
	if a, err := m.pg.GetAgentByKey(retiredAgent); err != nil || a != nil {
		t.Fatalf("retired built-in agent is still there: agent=%+v err=%v", a, err)
	}
	var stale int
	if err := m.pg.QueryRow(`SELECT count(*) FROM tools WHERE system AND key = ANY($1::text[])`, retiredFindingAuditTools).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("retired tool rows: count=%d err=%v", stale, err)
	}
	var bound string
	if err := m.pg.QueryRow(`SELECT agents::text FROM tools WHERE key=$1`, probeTool).Scan(&bound); err != nil {
		t.Fatal(err)
	}
	if bound != bind("pentest") {
		t.Fatalf("tool binding still names the retired agent: %s", bound)
	}

	// The removed routes must fall through the mux instead of reaching a handler.
	for _, route := range [][2]string{
		{http.MethodPost, "/api/exploration/findings/1/audit"},
		{http.MethodPost, "/api/tasks/1/audit"},
		{http.MethodGet, "/api/tasks/1/audit/status"},
	} {
		if rec := request(route[0], route[1]); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "404 page not found") {
			t.Fatalf("%s %s still registered: status=%d body=%s", route[0], route[1], rec.Code, rec.Body.String())
		}
	}

	settings := request(http.MethodGet, "/api/settings")
	if settings.Code != http.StatusOK {
		t.Fatalf("settings: status=%d body=%s", settings.Code, settings.Body.String())
	}
	payload := map[string]json.RawMessage{}
	if err := json.Unmarshal(settings.Body.Bytes(), &payload); err != nil {
		t.Fatalf("settings payload: %v", err)
	}
	for key := range payload {
		if strings.HasPrefix(key, "finding_audit") {
			t.Fatalf("settings still expose the removed finding-audit switch: %s", key)
		}
	}
}

// 判重审计在漏洞 DTO 上加的三个字段（合并来源、审计时间、审计结论）随功能一起移除。
func TestFindingDTOHasNoAuditFields(t *testing.T) {
	raw, err := json.Marshal(findingFromDB(&db.DBFinding{ID: 7, VulnClass: "TEST", Summary: "s", Report: "# r"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]json.RawMessage{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		t.Fatal(err)
	}
	for key := range payload {
		if strings.Contains(key, "audit") || strings.Contains(key, "merged") {
			t.Fatalf("finding payload still carries the removed field %q: %s", key, raw)
		}
	}
}
