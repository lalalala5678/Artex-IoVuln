package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Autumn-27/artex/db"
	"strings"
	"testing"
)

func TestIntelligenceGateRemovesTokenOverheadAndRejectsLiveWrites(t *testing.T) {
	oldEnabled, oldRecord := IntelligenceEnabled, IntelligenceRecord
	oldResolve, oldAugment := ToolResolve, ToolAugment
	defer func() {
		IntelligenceEnabled, IntelligenceRecord = oldEnabled, oldRecord
		ToolResolve, ToolAugment = oldResolve, oldAugment
	}()
	ToolResolve = nil
	ToolAugment = nil
	enabled := false
	calls := 0
	IntelligenceEnabled = func() bool { return enabled }
	IntelligenceRecord = func(_ context.Context, taskID, nodeID int64, worker string, in db.IntelligenceInput) (int64, error) {
		calls++
		if taskID != 42 || nodeID != 7 || worker != "qa" {
			t.Fatalf("bad attribution: %d %d %s", taskID, nodeID, worker)
		}
		return 123, nil
	}
	ts := NewToolSet(nil, "qa")
	ts.SetTaskID(42)
	ts.SetOwnerNode(7)
	ctx := WithRunInfo(context.Background(), RunInfo{TaskID: 42, IntentID: 7})
	tools, def, cleanup := AugmentTools(ctx, "worker", ts.WorkerTools())
	cleanup()
	if def.IntelligenceGuidance != "" {
		t.Fatal("disabled prompt overhead")
	}
	for _, tool := range tools {
		if tool.Name() == "record_intelligence" {
			t.Fatal("disabled tool exposed")
		}
		if tool.Name() == "record_fact" && strings.Contains(mustJSON(tool.InputSchema()), "intelligence") {
			t.Fatal("disabled schema overhead")
		}
	}
	enabled = true
	tools, def, cleanup = AugmentTools(ctx, "worker", ts.WorkerTools())
	cleanup()
	if def.IntelligenceGuidance == "" {
		t.Fatal("missing guidance")
	}
	input := json.RawMessage(`{"kind":"lead","title":"config path","content":"/tmp/qa","evidence":"fixture","confidence":"observed"}`)
	found := false
	for _, tool := range tools {
		if tool.Name() != "record_intelligence" {
			continue
		}
		found = true
		result, err := tool.Call(ctx, input, nil)
		if err != nil || result.IsError || calls != 1 || ts.Writes().Total() != 1 {
			t.Fatal("record failed", err, result.Flatten())
		}
		enabled = false
		result, err = tool.Call(ctx, input, nil)
		if err != nil || !result.IsError || calls != 1 {
			t.Fatal("live disable did not block write")
		}
	}
	if !found {
		t.Fatal("missing enabled tool")
	}
	enabled = true
	tools, def, cleanup = AugmentTools(context.Background(), "worker", ts.WorkerTools())
	cleanup()
	if def.IntelligenceGuidance != "" {
		t.Fatal("taskless guidance")
	}
	for _, tool := range tools {
		if tool.Name() == "record_intelligence" {
			t.Fatal("taskless tool")
		}
	}
}
func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }
func TestIntelligenceComponentAndFactWriteback(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("intelligence tool integration", "local fixtures", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	// 组件按 (firmware_sha256, type, component_name, version) 归并，夹具名带任务号以免与库内数据撞键。
	_, _, componentIDs, err := d.Components().UpsertComponents([]int64{task.ID}, []db.ComponentInput{
		{Type: "web", Name: fmt.Sprintf("intelligence-web-%d", task.ID)},
		{Type: "mqtt", Name: fmt.Sprintf("intelligence-mqtt-%d", task.ID)},
	})
	if err != nil || len(componentIDs) != 2 {
		t.Fatalf("component fixtures: %v %v", componentIDs, err)
	}
	// DeleteTask retains global components; drop the fixture rows before the handle closes.
	defer func() { _, _ = d.Components().DeleteByIDs(componentIDs) }()
	ts := NewToolSet(d.Exploration(task.ExplorationID), "qa")
	ts.SetTaskID(task.ID)
	ts.SetComponentStore(d.Components(), d.Companies())
	node, err := d.Exploration(task.ExplorationID).AddIntent(map[string]any{"summary": "fixture"}, 5, nil, "qa")
	if err != nil {
		t.Fatal(err)
	}
	ts.SetOwnerNode(node)
	oldEnabled, oldRecord := IntelligenceEnabled, IntelligenceRecord
	defer func() { IntelligenceEnabled, IntelligenceRecord = oldEnabled, oldRecord }()
	IntelligenceEnabled = func() bool { return true }
	IntelligenceRecord = func(ctx context.Context, tid, nid int64, w string, in db.IntelligenceInput) (int64, error) {
		item, err := d.RecordIntelligence(ctx, tid, nid, w, in)
		if err != nil {
			return 0, err
		}
		return item.ID, nil
	}
	credential := fmt.Sprintf(`{"kind":"credential","title":"fixture credential","content":"{\"username\":\"qa\",\"password\":\"fixture\"}","evidence":"read fixture","confidence":"observed","component_ids":[%d]}`, componentIDs[0])
	res, err := ts.recordIntelligence().Call(context.Background(), json.RawMessage(credential), nil)
	if err != nil || res.IsError {
		t.Fatal("credential intelligence", err, res.Flatten())
	}
	// The lead keeps its own component; the sensitive-data entry has none and inherits the fact's.
	raw := json.RawMessage(fmt.Sprintf(`{"summary":"found useful fixture","component_ids":[%d],"intelligence":[{"kind":"lead","title":"fixture path","content":"/tmp/config","evidence":"read fixture","confidence":"observed","component_ids":[%d]},{"kind":"sensitive_data","title":"fixture dataset","content":"qa@example.invalid","evidence":"/tmp/qa-users.json","confidence":"observed"}]}`, componentIDs[1], componentIDs[0]))
	res, err = ts.recordFact().Call(context.Background(), raw, nil)
	if err != nil || res.IsError {
		t.Fatal("fact intelligence", err, res.Flatten())
	}
	page, err := d.ListIntelligence(t.Context(), db.IntelligenceFilter{TaskID: task.ID})
	if err != nil || page.Total != 3 || page.Counts["credential"] != 1 || page.Counts["lead"] != 1 || page.Counts["sensitive_data"] != 1 {
		t.Fatalf("writebacks missing: %+v %v", page, err)
	}
	for _, item := range page.Items {
		if item.NodeID == nil {
			t.Fatal("lost source node")
		}
		want := componentIDs[0]
		if item.Kind == "sensitive_data" {
			want = componentIDs[1]
		}
		if len(item.ComponentIDs) != 1 || item.ComponentIDs[0] != want {
			t.Fatalf("%s linked to components %v, want %d", item.Kind, item.ComponentIDs, want)
		}
	}
}
