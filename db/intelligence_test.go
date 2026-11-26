package db

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func testIntelligenceInput() IntelligenceInput {
	return IntelligenceInput{Kind: "credential", Title: "测试数据库账号", Content: `{"username":"qa","password":"local-fixture-secret"}`, Evidence: "本机测试配置文件 /tmp/fixture", Confidence: "observed"}
}
func TestIntelligenceValidation(t *testing.T) {
	for _, change := range []func(*IntelligenceInput){
		func(i *IntelligenceInput) { i.Kind = "other" }, func(i *IntelligenceInput) { i.Evidence = "" }, func(i *IntelligenceInput) { i.Status = "confirmed" },
		func(i *IntelligenceInput) { i.Confidence = "inferred"; i.Status = "verified" }, func(i *IntelligenceInput) { i.ComponentIDs = []int64{-1} },
		func(i *IntelligenceInput) { i.Content = strings.Repeat("x", 32769) },
	} {
		in := testIntelligenceInput()
		change(&in)
		if _, err := NormalizeIntelligence(in); !errors.Is(err, ErrIntelligenceInvalid) {
			t.Fatalf("accepted invalid input: %v", err)
		}
	}
	in := testIntelligenceInput()
	in.ComponentIDs = []int64{2, 1, 2}
	got, err := NormalizeIntelligence(in)
	if err != nil || got.Status != "unverified" || len(got.ComponentIDs) != 2 {
		t.Fatalf("normalization failed: %+v %v", got, err)
	}
}
func TestIntelligenceProvenanceDedupAndDirectContent(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	first, err := d.CreateTask("intelligence source", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(first.ID)
	second, err := d.CreateTask("intelligence unrelated", "test", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(second.ID)
	node, err := d.Exploration(first.ExplorationID).AddIntent(map[string]any{"summary": "read fixture"}, 5, nil, "qa")
	if err != nil {
		t.Fatal(err)
	}
	in := testIntelligenceInput()
	item, err := d.RecordIntelligence(t.Context(), first.ID, node, "worker-qa", in)
	if err != nil {
		t.Fatal(err)
	}
	in.Content = `{ "password":"local-fixture-secret", "username":"qa" }`
	in.Title = "不同标题"
	again, err := d.RecordIntelligence(t.Context(), first.ID, node, "worker-qa", in)
	if err != nil || again.ID != item.ID {
		t.Fatalf("dedup failed: %+v %v", again, err)
	}
	if _, err = d.RecordIntelligence(t.Context(), second.ID, node, "qa", in); !errors.Is(err, ErrIntelligenceInvalid) {
		t.Fatalf("cross-task node accepted: %v", err)
	}
	page, err := d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: first.ID})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(page)
	if page.Total != 1 || !strings.Contains(string(raw), "local-fixture-secret") || !strings.Contains(string(raw), "/tmp/fixture") {
		t.Fatal("list omitted recorded content or evidence")
	}
	if err = d.UpdateIntelligenceStatus(t.Context(), second.ID, item.ID, "verified"); !errors.Is(err, ErrIntelligenceNotFound) {
		t.Fatalf("cross-task mutation accepted: %v", err)
	}
	if err = d.UpdateIntelligenceStatus(t.Context(), first.ID, item.ID, "verified"); err != nil {
		t.Fatal(err)
	}
	if _, err = d.RecordIntelligence(t.Context(), first.ID, node, "qa", in); err != nil {
		t.Fatal(err)
	}
	got, err := d.GetIntelligence(t.Context(), item.ID)
	if err != nil || got.Status != "verified" {
		t.Fatal("duplicate reset triage")
	}
	page, err = d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: second.ID})
	if err != nil || page.Total != 0 {
		t.Fatal("unrelated task sees intelligence")
	}
	if _, err = d.Exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, second.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	page, err = d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: second.ID})
	if err != nil || page.Total != 1 || !page.Items[0].Inherited {
		t.Fatalf("inheritance failed: %+v %v", page, err)
	}
	if err = d.DeleteTask(second.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = d.RecordIntelligence(t.Context(), second.ID, 0, "qa", in); !errors.Is(err, ErrIntelligenceNotFound) {
		t.Fatalf("deleted task accepted: %v", err)
	}
}

func TestIntelligenceArchiveComponentRemapPreservesManualTriage(t *testing.T) {
	row := map[string]any{"kind": "credential", "title": "manual validation", "content": "fixture", "evidence": "fixture", "confidence": "inferred", "status": "verified", "component_ids": []int64{10, 20}}
	raw, _ := json.Marshal([]any{row})
	tables, err := remapArchiveComponentReferences(map[string]json.RawMessage{"task_intelligence": raw}, map[int64]int64{10: 30})
	if err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err = json.Unmarshal(tables["task_intelligence"], &rows); err != nil {
		t.Fatal(err)
	}
	expected := intelligenceFingerprint(IntelligenceInput{Content: "fixture", ComponentIDs: []int64{20, 30}})
	if len(rows) != 1 || rows[0]["fingerprint"] != expected || rows[0]["status"] != "verified" {
		t.Fatal("remap lost dedup or manual triage")
	}
	if ids, ok := rows[0]["component_ids"].([]any); !ok || len(ids) != 2 || ids[0] != float64(30) || ids[1] != float64(20) {
		t.Fatalf("component ids were not remapped: %#v", rows[0]["component_ids"])
	}
}

func TestIntelligenceComponentLinksAndComponentScope(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("intelligence component links", "local fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	components := d.Components()
	_, _, ids, err := components.UpsertComponents([]int64{task.ID}, []ComponentInput{
		{Type: "web", Name: fmt.Sprintf("intelligence-%d", task.ID)},
		{Type: "mqtt", Name: fmt.Sprintf("intelligence-other-%d", task.ID)},
	})
	if err != nil || len(ids) != 2 {
		t.Fatalf("component fixtures: %v %v", ids, err)
	}
	linkedID, otherID := ids[0], ids[1]
	// DeleteTask retains global components; drop the fixture rows before the handle closes.
	defer func() { _, _ = components.DeleteByIDs([]int64{linkedID, otherID}) }()

	in := testIntelligenceInput()
	// Duplicates are dropped and the ids are sorted, exactly as asset ids used to be.
	in.ComponentIDs = []int64{linkedID, linkedID}
	item, err := d.RecordIntelligence(t.Context(), task.ID, 0, "qa", in)
	if err != nil || len(item.ComponentIDs) != 1 || item.ComponentIDs[0] != linkedID {
		t.Fatalf("component link not saved: %+v %v", item, err)
	}
	in.Content = "fixture linked to a missing component"
	in.ComponentIDs = []int64{linkedID, otherID + 1<<40}
	if _, err = d.RecordIntelligence(t.Context(), task.ID, 0, "qa", in); !errors.Is(err, ErrIntelligenceInvalid) {
		t.Fatalf("unknown component accepted: %v", err)
	}
	// The component scope only returns entries linked to that component, across tasks.
	in.Content = "fixture for the other component"
	in.ComponentIDs = []int64{otherID}
	if _, err = d.RecordIntelligence(t.Context(), task.ID, 0, "qa", in); err != nil {
		t.Fatal(err)
	}
	page, err := d.ListIntelligence(t.Context(), IntelligenceFilter{ComponentID: linkedID})
	if err != nil || page.Total != 1 || len(page.Items) != 1 || page.Items[0].ID != item.ID || len(page.Items[0].ComponentIDs) != 1 {
		t.Fatalf("component scope: %+v %v", page, err)
	}
	if page, err = d.ListIntelligence(t.Context(), IntelligenceFilter{ComponentID: otherID}); err != nil || page.Total != 1 || page.Items[0].ComponentIDs[0] != otherID {
		t.Fatalf("other component scope: %+v %v", page, err)
	}
	if page, err = d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: task.ID}); err != nil || page.Total != 2 {
		t.Fatalf("task scope lost entries: %+v %v", page, err)
	}
}

func TestIntelligenceSensitiveDataListIncludesContent(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("direct sensitive data display", "local fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	in := IntelligenceInput{Kind: "sensitive_data", Title: "fixture dataset", Content: "qa@example.invalid", Evidence: "/tmp/qa-users.json", Confidence: "observed"}
	_, err = d.RecordIntelligence(t.Context(), task.ID, 0, "qa", in)
	if err != nil {
		t.Fatal(err)
	}
	page, err := d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: task.ID, Kind: "sensitive_data"})
	if err != nil || page.Total != 1 || page.Items[0].Content != in.Content || page.Items[0].Evidence != in.Evidence {
		t.Fatalf("missing sensitive data content: %+v %v", page, err)
	}
}

func TestIntelligenceSourceSessionUsesGraphProvenance(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	task, err := d.CreateTask("source navigation", "local fixture", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	store := d.Exploration(task.ExplorationID)
	intent, err := store.AddIntent(map[string]any{"summary": "origin worker"}, 5, nil, "qa")
	if err != nil {
		t.Fatal(err)
	}
	fact, err := store.AddNode("fact", map[string]any{"summary": "reported observation"}, 0, "confirmed", "qa", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Link(intent, RelYields, fact); err != nil {
		t.Fatal(err)
	}
	for _, node := range []int64{intent, fact} {
		in := testIntelligenceInput()
		in.Content = fmt.Sprintf("fixture node %d", node)
		item, err := d.RecordIntelligence(t.Context(), task.ID, node, "work#3", in)
		if err != nil {
			t.Fatal(err)
		}
		got, err := d.GetIntelligence(t.Context(), item.ID)
		if err != nil || got.SourceSession != fmt.Sprintf("intent:%d", intent) {
			t.Fatalf("wrong source: %+v %v", got, err)
		}
	}
	page, err := d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: task.ID})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("list: %+v %v", page, err)
	}
	for _, item := range page.Items {
		if item.SourceSession != fmt.Sprintf("intent:%d", intent) {
			t.Fatalf("list source: %+v", item)
		}
	}
	// Multiple yielding parents must not send the user to an arbitrary worker.
	other, err := store.AddIntent(map[string]any{"summary": "other worker"}, 5, nil, "qa")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Link(other, RelYields, fact); err != nil {
		t.Fatal(err)
	}
	page, err = d.ListIntelligence(t.Context(), IntelligenceFilter{TaskID: task.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range page.Items {
		if *item.NodeID == fact && item.SourceSession != "" {
			t.Fatalf("ambiguous fact has exact session: %+v", item)
		}
	}
	// No guessed session from a display label when graph provenance is absent.
	in := testIntelligenceInput()
	in.Content = "orphan fixture"
	item, err := d.RecordIntelligence(t.Context(), task.ID, 0, "work#3", in)
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.GetIntelligence(t.Context(), item.ID)
	if err != nil || got.SourceSession != "" {
		t.Fatalf("guessed session: %+v %v", got, err)
	}
	// Component IDs stored on an entry resolve back to component rows.
	_, _, componentIDs, err := d.Components().UpsertComponents([]int64{task.ID}, []ComponentInput{{Type: "web", Name: fmt.Sprintf("navigation-%d.example.invalid", task.ID)}})
	if err != nil || len(componentIDs) != 1 {
		t.Fatalf("component fixture: %v %v", componentIDs, err)
	}
	componentID := componentIDs[0]
	defer func() { _, _ = d.Components().DeleteByIDs([]int64{componentID}) }()
	linked, err := d.RecordIntelligence(t.Context(), task.ID, 0, "work#3", IntelligenceInput{Kind: "lead", Title: "navigation source", Content: "component fixture", Evidence: "local fixture", Confidence: "observed", ComponentIDs: []int64{componentID}})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := d.Components().GetByIDs(linked.ComponentIDs)
	if err != nil || len(resolved) != 1 || resolved[0].ID != componentID {
		t.Fatalf("component ID lookup failed: %+v %v", resolved, err)
	}
}
