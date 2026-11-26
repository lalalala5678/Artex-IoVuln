package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// 组件把各模块串成一条链，这里走真实的路由与鉴权（s.Handler()）：组件 → 漏洞(component_ids)
// → 漏洞案例(component_count / components) → 组件引用（覆盖度图抽屉）→ 任务情报(component_ids)
// → 任务之间的可见性（共享开关 / 直接来源任务）→ 组件覆盖度。断言的是模块之间的一致性，
// 不是单个模块自身的行为；单模块的行为由各自的测试保护。
func TestComponentChainAcrossModules(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer m.Close()
	pg := m.PG()
	cs := m.Components()
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer func() { cancel(); s.Close() }()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}

	call := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		out := map[string]any{}
		if rec.Body.Len() > 0 {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("%s %s -> %d: not JSON: %.200s", method, path, rec.Code, rec.Body.String())
			}
		}
		return rec.Code, out
	}
	list := func(page map[string]any, key string) []map[string]any {
		t.Helper()
		raw, _ := page[key].([]any)
		out := make([]map[string]any, 0, len(raw))
		for _, item := range raw {
			if m, ok := item.(map[string]any); ok {
				out = append(out, m)
			} else {
				out = append(out, map[string]any{"value": item})
			}
		}
		return out
	}

	taskA, err := m.CreateTaskWithOptions("chain A", "goal", db.TaskCreateOptions{Name: "chain-A"})
	if err != nil {
		t.Fatal(err)
	}
	taskB, err := m.CreateTaskWithOptions("chain B", "goal", db.TaskCreateOptions{Name: "chain-B"})
	if err != nil {
		t.Fatal(err)
	}
	idA, _ := strconv.ParseInt(taskA.ID, 10, 64)
	idB, _ := strconv.ParseInt(taskB.ID, 10, 64)
	taskC, err := m.CreateTaskWithOptions("chain C", "goal", db.TaskCreateOptions{SourceTaskIDs: []int64{idA}})
	if err != nil {
		t.Fatal(err)
	}
	idC, _ := strconv.ParseInt(taskC.ID, 10, 64)
	t.Cleanup(func() {
		_, _ = pg.Exec(`DELETE FROM finding_cases WHERE origin_task_id=$1`, idA)
		_, _ = pg.Exec(`DELETE FROM task_intelligence WHERE task_id=$1`, idA)
		_ = pg.DeleteTask(idC)
		_ = pg.DeleteTask(idB)
		_ = pg.DeleteTask(idA)
	})

	// ---- 组件属于任务 A
	_, _, ids, err := cs.UpsertComponents([]int64{idA}, []db.ComponentInput{
		{Type: "web", Name: fmt.Sprintf("chain-lighttpd-%d", idA), Version: "1.4.35", Port: 80, Technologies: []string{"openssl"}},
		{Type: "mqtt", Name: fmt.Sprintf("chain-mosquitto-%d", idA), Port: 1883},
	})
	if err != nil || len(ids) != 2 {
		t.Fatalf("seed components: %v %v", ids, err)
	}
	t.Cleanup(func() { _, _ = cs.DeleteByIDs(ids) })
	lighttpd, mosquitto := ids[0], ids[1]

	// ---- 漏洞：像 report_finding 那样既有探索图节点（锚定组件）又有独立漏洞行
	report := func(vulnclass, name, severity, summary string, component int64) (node, finding int64) {
		t.Helper()
		node, err := taskA.Store.AddNode("finding", map[string]any{"vulnclass": vulnclass, "name": name, "severity": severity, "summary": summary}, 5, "confirmed", "worker", []int64{component})
		if err != nil {
			t.Fatal(err)
		}
		finding, err = pg.AddFinding(idA, node, vulnclass, name, severity, summary, "proof "+summary, "worker", []int64{component})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _, _ = pg.DeleteFinding(finding) })
		return node, finding
	}
	_, f1 := report("path-traversal", "lighttpd 路径穿越", "high", "one", lighttpd)
	_, f2 := report("path-traversal", "lighttpd 路径穿越（重复）", "high", "two", lighttpd)
	_, f3 := report("auth-bypass", "mosquitto 匿名访问", "medium", "three", mosquitto)
	code, detail3 := call(http.MethodGet, fmt.Sprintf("/api/exploration/findings/%d", f3), "")
	if comps := list(detail3, "components"); len(comps) != 1 || fmt.Sprint(comps[0]["id"]) != strconv.FormatInt(mosquitto, 10) {
		t.Fatalf("the other finding carries its own component: %v", detail3["components"])
	}

	// ---- 漏洞 → 组件
	code, page := call(http.MethodGet, fmt.Sprintf("/api/exploration/findings?task_id=%d&page=1&size=50", idA), "")
	if rows := list(page, "items"); code != http.StatusOK || len(rows) != 3 {
		t.Fatalf("findings of task A: %d rows=%d %v", code, len(rows), page)
	}
	code, detail := call(http.MethodGet, fmt.Sprintf("/api/exploration/findings/%d", f1), "")
	if comps := list(detail, "components"); code != http.StatusOK || len(comps) != 1 || fmt.Sprint(comps[0]["id"]) != strconv.FormatInt(lighttpd, 10) || comps[0]["label"] != fmt.Sprintf("chain-lighttpd-%d 1.4.35", idA) {
		t.Fatalf("finding detail must carry its component: %d %v", code, detail["components"])
	}

	// ---- 漏洞 → 案例：案例行里的组件与数量跟着成员走
	code, merged := call(http.MethodPost, "/api/exploration/finding-cases",
		fmt.Sprintf(`{"task_id":%d,"finding_ids":[%d,%d],"title":"lighttpd 路径穿越案例","reason":"same root cause","severity":"high"}`, idA, f1, f2))
	if code != http.StatusOK || merged["case_id"] == "" {
		t.Fatalf("merge case: %d %v", code, merged)
	}
	caseID := fmt.Sprint(merged["case_id"])
	code, cases := call(http.MethodGet, fmt.Sprintf("/api/exploration/finding-cases?task_id=%d", idA), "")
	var row map[string]any
	for _, item := range list(cases, "items") {
		if item["case"] != nil {
			row = item
		}
	}
	if comps := list(row, "components"); code != http.StatusOK || row["component_count"] != float64(1) || len(comps) != 1 || fmt.Sprint(comps[0]["id"]) != strconv.FormatInt(lighttpd, 10) {
		t.Fatalf("the case row must show the one component of its members: %d %v", code, row)
	}
	code, caseDetail := call(http.MethodGet, "/api/exploration/finding-cases/"+caseID, "")
	if c := caseDetail["case"].(map[string]any); code != http.StatusOK || c["count"] != float64(2) || c["high"] != float64(2) {
		t.Fatalf("case detail: %d %v", code, caseDetail)
	}

	// ---- 组件 → 引用（覆盖度图抽屉的「关联意图 / 关联事实」）
	code, refs := call(http.MethodGet, fmt.Sprintf("/api/tasks/%d/component-refs?component_id=%d", idA, lighttpd), "")
	if code != http.StatusOK || len(list(refs, "findings")) != 2 {
		t.Fatalf("refs of the component: %d %v", code, refs)
	}
	code, refs = call(http.MethodGet, fmt.Sprintf("/api/tasks/%d/component-refs?component_id=%d", idA, mosquitto), "")
	if code != http.StatusOK || len(list(refs, "findings")) != 1 {
		t.Fatalf("refs of the other component: %d %v", code, refs)
	}

	// ---- 组件 → 任务情报
	if _, err := pg.RecordIntelligence(context.Background(), idA, 0, "worker", db.IntelligenceInput{
		Kind: "credential", Title: "管理后台口令", Content: "admin / admin123", Evidence: "login succeeded",
		Confidence: "observed", Status: "verified", ComponentIDs: []int64{lighttpd},
	}); err != nil {
		t.Fatal(err)
	}
	code, intel := call(http.MethodGet, fmt.Sprintf("/api/tasks/%d/intelligence", idA), "")
	rows := list(intel, "items")
	if code != http.StatusOK || len(rows) != 1 {
		t.Fatalf("task intelligence: %d %v", code, intel)
	}
	if ids := list(rows[0], "component_ids"); len(ids) != 1 || fmt.Sprint(ids[0]["value"]) != strconv.FormatInt(lighttpd, 10) {
		t.Fatalf("intelligence item must link the component: %v", rows[0]["component_ids"])
	}
	code, intel = call(http.MethodGet, fmt.Sprintf("/api/components/%d/intelligence", lighttpd), "")
	if code != http.StatusOK || len(list(intel, "items")) != 1 {
		t.Fatalf("component intelligence: %d %v", code, intel)
	}
	code, intel = call(http.MethodGet, fmt.Sprintf("/api/components/%d/intelligence", mosquitto), "")
	if code != http.StatusOK || len(list(intel, "items")) != 0 {
		t.Fatalf("the other component has no intelligence: %d %v", code, intel)
	}

	// ---- 任务之间的可见性：自己的 / 直接来源任务的 / 无关的 / 开启共享后的
	visible := func(taskID int64) []string {
		t.Helper()
		code, out := call(http.MethodGet, fmt.Sprintf("/api/components?task_id=%d", taskID), "")
		if code != http.StatusOK {
			t.Fatalf("components of task %d: %d %v", taskID, code, out)
		}
		names := []string{}
		for _, c := range list(out, "components") {
			names = append(names, fmt.Sprint(c["component_name"]))
		}
		slices.Sort(names)
		return names
	}
	want := []string{fmt.Sprintf("chain-lighttpd-%d", idA), fmt.Sprintf("chain-mosquitto-%d", idA)}
	if got := visible(idA); !slices.Equal(got, want) {
		t.Fatalf("task A sees its own components: %v", got)
	}
	if got := visible(idC); !slices.Equal(got, want) {
		t.Fatalf("task C inherits the components of its direct source A: %v", got)
	}
	if got := visible(idB); len(got) != 0 {
		t.Fatalf("an unrelated task must not see task A's components: %v", got)
	}
	code, patched := call(http.MethodPatch, fmt.Sprintf("/api/tasks/%d", idB), `{"share_global_components":true}`)
	if code != http.StatusOK || patched["share_global_components"] != true {
		t.Fatalf("turn sharing on: %d %v", code, patched)
	}
	// 共享测试库里还有别的用例留下的组件，这里只要求本任务的组件都在可见范围内。
	if got := visible(idB); !slices.Contains(got, want[0]) || !slices.Contains(got, want[1]) {
		t.Fatalf("with sharing on the task sees the whole library: %v", got)
	}
	code, patched = call(http.MethodPatch, fmt.Sprintf("/api/tasks/%d", idB), `{"share_global_components":false}`)
	if code != http.StatusOK || patched["share_global_components"] != false {
		t.Fatalf("turn sharing off: %d %v", code, patched)
	}
	if got := visible(idB); len(got) != 0 {
		t.Fatalf("sharing off isolates the task again: %v", got)
	}

	// ---- 组件 → 覆盖度
	coverage := func() map[string]any {
		t.Helper()
		code, out := call(http.MethodGet, fmt.Sprintf("/api/tasks/%d/coverage", idA), "")
		if code != http.StatusOK {
			t.Fatalf("coverage: %d %v", code, out)
		}
		return out
	}
	if cov := coverage(); cov["denominator"] != float64(2) || cov["tested"] != float64(0) {
		t.Fatalf("coverage before completing a component: %v", cov)
	}
	if changed, err := cs.SetComponentsStatus(idA, []int64{lighttpd}, "completed"); err != nil || changed != 1 {
		t.Fatalf("complete one component: %d %v", int(changed), err)
	}
	if cov := coverage(); cov["tested"] != float64(1) {
		t.Fatalf("coverage after completing a component: %v", cov)
	}
	if changed, err := cs.SetComponentsStatus(idA, []int64{mosquitto}, "ignored"); err != nil || changed != 1 {
		t.Fatalf("ignore one component: %d %v", int(changed), err)
	}
	if cov := coverage(); cov["denominator"] != float64(1) || cov["tested"] != float64(1) {
		t.Fatalf("an ignored component leaves the denominator: %v", cov)
	}
	if got := visible(idA); !slices.Equal(got, want) {
		t.Fatalf("an ignored component is still visible: %v", got)
	}
}
