package db

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
)

func TestTaskComponentSharingOffAllowsManualAssociations(t *testing.T) {
	d, components, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("manual components while sharing off", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	if task.ShareGlobalComponents {
		t.Fatal("task must default to sharing off")
	}
	var ids []int64
	defer func() { _, _ = components.DeleteByIDs(ids) }()
	for _, name := range []string{"selected", "unrelated"} {
		_, _, created, err := components.UpsertComponents(nil, []ComponentInput{{Type: "web", Name: fmt.Sprintf("manual-sharing-%d-%s", task.ID, name)}})
		if err != nil || len(created) != 1 {
			t.Fatalf("seed component %s: %v %v", name, created, err)
		}
		ids = append(ids, created...)
	}
	if got, err := components.GetByIDsInScope(task.ID, ids); err != nil || len(got) != 0 {
		t.Fatalf("unassociated global components must be invisible: got=%v err=%v", got, err)
	}
	if _, err := components.AttachComponentsToTask(task.ID, ids[:1], "用户明确选择的测试组件"); err != nil {
		t.Fatal(err)
	}
	got, err := components.GetByIDsInScope(task.ID, ids)
	if err != nil || len(got) != 1 || got[0].ID != ids[0] {
		t.Fatalf("only the manually associated component should be visible: got=%v err=%v", got, err)
	}
	query := fmt.Sprintf("id==%d OR id==%d", ids[0], ids[1])
	got, err = components.QueryDSLInScope(query, "", "", task.ID, 10, 0)
	if err != nil || len(got) != 1 || got[0].ID != ids[0] {
		t.Fatalf("DSL must allow the association without exposing unrelated components: got=%v err=%v", got, err)
	}
}

// 可见范围（visibleComponentsCTE）在每条按任务读取的路径上是同一个口径：关闭共享 = 本任务 +
// 直接来源任务的组件，开启共享 = 整个组件库；来源任务自己的共享设置不带给本任务。它只管读，
// 按任务归属的写守卫不随共享放开。期望值由组件库全局视角的清单按规则在 Go 侧算出，不依赖被测路径。
func TestTaskComponentSharingVisibilityPolicy(t *testing.T) {
	d, components, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("sharing visibility", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	source, err := d.CreateTaskWithOptions("sharing source", "goal", TaskCreateOptions{ShareGlobalComponents: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(source.ID)
	if _, err := d.Exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, task.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	seed := func(owner int64, name string) int64 {
		t.Helper()
		var owners []int64
		if owner > 0 {
			owners = []int64{owner}
		}
		_, _, ids, err := components.UpsertComponents(owners, []ComponentInput{{Type: "web", Name: name}})
		if err != nil || len(ids) != 1 {
			t.Fatalf("seed %s: %v %v", name, ids, err)
		}
		return ids[0]
	}
	own := seed(task.ID, fmt.Sprintf("sharing-own-%d", task.ID))
	inherited := seed(source.ID, fmt.Sprintf("sharing-inherited-%d", task.ID))
	foreign := seed(0, fmt.Sprintf("sharing-foreign-%d", task.ID))
	ids := []int64{own, inherited, foreign}
	t.Cleanup(func() { _, _ = components.DeleteByIDs(ids) })

	sortedIDs := func(cs []*Component) []int64 {
		out := make([]int64, 0, len(cs))
		for _, c := range cs {
			out = append(out, c.ID)
		}
		slices.Sort(out)
		return out
	}
	dsl := fmt.Sprintf("id==%d OR id==%d OR id==%d", own, inherited, foreign)
	// 组件库全局视角（taskID=0）不受任务开关影响。
	if got, err := components.QueryDSL(dsl, "", "", 0, 1_000_000, 0); err != nil || len(got) != 3 {
		t.Fatalf("component library view must ignore the task switch: %v %v", got, err)
	}
	for _, enabled := range []bool{false, true, false} {
		updated, err := d.UpdateTask(task.ID, TaskPatch{ShareGlobalComponents: &enabled})
		if err != nil || updated == nil || updated.ShareGlobalComponents != enabled {
			t.Fatalf("update sharing=%v: %+v %v", enabled, updated, err)
		}
		// 期望的可见集合：开启 = 全库；关闭 = task_ids 含本任务或直接来源任务。
		all, _, err := components.ListComponents(ComponentFilter{Limit: 1_000_000})
		if err != nil {
			t.Fatal(err)
		}
		wantAll, wantScoped := []int64{}, []int64{}
		nonIgnored, untested := 0, 0
		for _, c := range all {
			if !enabled && !slices.Contains(c.TaskIDs, task.ID) && !slices.Contains(c.TaskIDs, source.ID) {
				continue
			}
			wantAll = append(wantAll, c.ID)
			if slices.Contains(ids, c.ID) {
				wantScoped = append(wantScoped, c.ID)
			}
			if c.Status != "ignored" {
				nonIgnored++
			}
			if c.Status == "pending" || c.Status == "running" {
				untested++
			}
		}
		assertIDs := func(path string, got []*Component, err error, want []int64) {
			t.Helper()
			if err != nil {
				t.Fatalf("sharing=%v %s: %v", enabled, path, err)
			}
			want = append([]int64(nil), want...)
			slices.Sort(want)
			if gotIDs := sortedIDs(got); !slices.Equal(gotIDs, want) {
				t.Fatalf("sharing=%v %s: got %v want %v", enabled, path, gotIDs, want)
			}
		}
		assertCount := func(path string, got, want int, err error) {
			t.Helper()
			if err != nil || got != want {
				t.Fatalf("sharing=%v %s: got %d want %d err=%v", enabled, path, got, want, err)
			}
		}
		got, err := components.GetByIDsInScope(task.ID, ids)
		assertIDs("GetByIDsInScope", got, err, wantScoped)
		got, err = components.QueryDSLInScope(dsl, "", "", task.ID, 1_000_000, 0)
		assertIDs("QueryDSLInScope", got, err, wantScoped)
		got, err = components.QueryDSL(dsl, "", "", task.ID, 1_000_000, 0)
		assertIDs("QueryDSL", got, err, wantScoped)
		n, err := components.CountDSL(dsl, "", "", task.ID)
		assertCount("CountDSL", n, len(wantScoped), err)
		var total int
		got, total, err = components.ListComponents(ComponentFilter{TaskID: task.ID, Limit: 1_000_000})
		assertIDs("ListComponents", got, err, wantAll)
		assertCount("ListComponents total", total, len(wantAll), nil)
		got, err = components.QueryDSL("", "", "", task.ID, 1_000_000, 0)
		assertIDs("QueryDSL without a DSL", got, err, wantAll)
		n, err = components.CountDSL("", "", "", task.ID)
		assertCount("CountDSL without a DSL", n, len(wantAll), err)
		byType, err := components.CountsByType(task.ID)
		sum := 0
		for _, v := range byType {
			sum += v
		}
		assertCount("CountsByType", sum, nonIgnored, err)
		byStatus, err := components.StatusCounts(task.ID)
		sum = 0
		for _, v := range byStatus {
			sum += v
		}
		assertCount("StatusCounts", sum, len(wantAll), err)
		cov, err := components.TaskCoverage(task.ID, 0)
		if err != nil {
			t.Fatal(err)
		}
		assertCount("TaskCoverage denominator", cov.Denominator, nonIgnored, nil)
		_, n, err = components.ListUntestedComponents(task.ID, 0, "", 10, 0)
		assertCount("ListUntestedComponents", n, untested, err)
		// 可见范围只管读：归属写守卫仍是 task_ids 成员判定，开启共享后也不例外。
		changed, err := components.SetComponentsStatus(task.ID, []int64{foreign}, "running")
		assertCount("SetComponentsStatus on a non-member", int(changed), 0, err)
	}
	// 来源任务删除后不再贡献组件。
	if err := d.DeleteTask(source.ID); err != nil {
		t.Fatal(err)
	}
	got, err := components.GetByIDsInScope(task.ID, ids)
	if want := []int64{own}; err != nil || !slices.Equal(sortedIDs(got), want) {
		t.Fatalf("deleted source must stop contributing components: got %v want %v err=%v", sortedIDs(got), want, err)
	}
}

func TestTaskComponentSharingLegacyArchiveDefault(t *testing.T) {
	d, _, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTaskWithOptions("legacy sharing archive", "goal", TaskCreateOptions{ShareGlobalComponents: true})
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	var raw []byte
	if err := d.QueryRow(`SELECT row_to_json(t) FROM tasks t WHERE id=$1`, task.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var row map[string]any
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	delete(row, "share_global_components")
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := restoreTaskStub(tx, row, task.ID, 0); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	if err := tx.QueryRow(`SELECT share_global_components FROM tasks WHERE id=$1`, task.ID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("archives created before the sharing field must restore with sharing disabled")
	}
}

// RuoJi6 归档的快照键是 share_global_assets：恢复时按同一个开关处理，升级前归档的任务
// 不会在恢复后悄悄变成「不共享」。
func TestTaskComponentSharingLegacyArchiveKey(t *testing.T) {
	d, _, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("legacy sharing key", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	var raw []byte
	if err := d.QueryRow(`SELECT row_to_json(t) FROM tasks t WHERE id=$1`, task.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	row := map[string]any{}
	if err := json.Unmarshal(raw, &row); err != nil {
		t.Fatal(err)
	}
	legacy := map[string]any{}
	for k, v := range row {
		legacy[k] = v
	}
	delete(legacy, "share_global_components")
	legacy["share_global_assets"] = true
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := restoreTaskStub(tx, legacy, task.ID, 0); err != nil {
		t.Fatal(err)
	}
	var enabled bool
	if err := tx.QueryRow(`SELECT share_global_components FROM tasks WHERE id=$1`, task.ID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if !enabled {
		t.Fatal("the legacy share_global_assets key must restore as share_global_components")
	}
	// 两种键都有时以新键为准。
	row["share_global_assets"] = true
	if err := restoreTaskStub(tx, row, task.ID, 0); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(`SELECT share_global_components FROM tasks WHERE id=$1`, task.ID).Scan(&enabled); err != nil {
		t.Fatal(err)
	}
	if enabled {
		t.Fatal("share_global_components must win over the legacy key")
	}
}

// 被任务的探索图节点锚定的组件对任务可见（RuoJi6 的锚定规则）：关闭共享时，任务自己登记过的
// 事实/漏洞引用的组件仍读得到；别的任务的锚点不贡献可见性；锚定只管读，不管写。
func TestTaskComponentSharingAnchoredComponent(t *testing.T) {
	d, components, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("anchored components", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	other, err := d.CreateTask("unrelated anchors", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(other.ID)
	seed := func(name string) int64 {
		t.Helper()
		_, _, ids, err := components.UpsertComponents(nil, []ComponentInput{{Type: "web", Name: name}})
		if err != nil || len(ids) != 1 {
			t.Fatalf("seed %s: %v %v", name, ids, err)
		}
		t.Cleanup(func() { _, _ = components.DeleteByIDs(ids) })
		return ids[0]
	}
	anchored := seed(fmt.Sprintf("sharing-anchored-%d", task.ID))
	stranger := seed(fmt.Sprintf("sharing-stranger-%d", task.ID))
	anchor := func(owner *Task, component int64) {
		t.Helper()
		var node int64
		if err := d.QueryRow(`INSERT INTO exploration_nodes(exploration_id, kind, state) VALUES($1,'fact','confirmed') RETURNING id`, owner.ExplorationID).Scan(&node); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`INSERT INTO exploration_anchors(node_id, component_id) VALUES($1,$2)`, node, component); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := components.GetByIDsInScope(task.ID, []int64{anchored, stranger}); err != nil || len(got) != 0 {
		t.Fatalf("unanchored global components must be invisible: got=%v err=%v", got, err)
	}
	anchor(task, anchored)
	anchor(other, stranger)
	got, err := components.GetByIDsInScope(task.ID, []int64{anchored, stranger})
	if err != nil || len(got) != 1 || got[0].ID != anchored {
		t.Fatalf("only the component anchored by the task's own nodes is visible: got=%v err=%v", got, err)
	}
	query := fmt.Sprintf("id==%d OR id==%d", anchored, stranger)
	if got, err := components.QueryDSLInScope(query, "", "", task.ID, 10, 0); err != nil || len(got) != 1 || got[0].ID != anchored {
		t.Fatalf("DSL must honour anchors too: got=%v err=%v", got, err)
	}
	if n, err := components.CountDSL(query, "", "", task.ID); err != nil || n != 1 {
		t.Fatalf("CountDSL must honour anchors too: n=%d err=%v", n, err)
	}
	changed, err := components.SetComponentsStatus(task.ID, []int64{anchored}, "running")
	if err != nil || changed != 0 {
		t.Fatalf("an anchored component is still read-only for the task: changed=%d err=%v", int(changed), err)
	}
}
