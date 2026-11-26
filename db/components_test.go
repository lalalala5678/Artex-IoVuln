package db

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

// 登记组件的两条回归（ARTEX-IOT 原实现里的缺陷，合并前就存在）：
//  1. technologies 要按 PostgreSQL 数组字面量写入：带 technologies 的组件必须能登记并原样读回；
//  2. 再次登记一个已存在、但未关联任何任务的组件时，task_ids 的合并结果是空集而不是 NULL。
func TestUpsertComponentsTechnologiesAndTasklessRepeat(t *testing.T) {
	d, cs, _ := testSetup(t)
	defer d.Close()
	// 引号与反斜杠在 PostgreSQL 数组字面量里都要转义，否则读回的值会变样。
	techs := []string{"openssl", `quoted"tech`, `C:\firmware\bin`}
	// 组件名带上时间戳：万一前一次运行异常退出留下残留行，也不会撞唯一键。
	web, mqtt := fmt.Sprintf("upsert-tech-%d", time.Now().UnixNano()), fmt.Sprintf("upsert-taskless-%d", time.Now().UnixNano())
	var ids []int64
	t.Cleanup(func() { _, _ = cs.DeleteByIDs(ids) })
	track := func(created []int64) {
		ids = append(ids, created...)
	}

	// 1. technologies
	inserted, updated, first, err := cs.UpsertComponents(nil, []ComponentInput{{Type: "web", Name: web, Technologies: techs}})
	if err != nil || inserted != 1 || updated != 0 || len(first) != 1 {
		t.Fatalf("register with technologies: inserted=%d updated=%d ids=%v err=%v", inserted, updated, first, err)
	}
	track(first)
	got, err := cs.GetByIDs(first)
	if err != nil || len(got) != 1 || !slices.Equal(got[0].Technologies, techs) {
		t.Fatalf("technologies round trip: %+v %v", got, err)
	}
	// 同一组件再登记一次但不带 technologies：沿用已写入的值（只补空字段，不覆盖）。
	inserted, updated, again, err := cs.UpsertComponents(nil, []ComponentInput{{Type: "web", Name: web}})
	if err != nil || inserted != 0 || updated != 1 || len(again) != 1 || again[0] != first[0] {
		t.Fatalf("re-register without technologies: inserted=%d updated=%d ids=%v err=%v", inserted, updated, again, err)
	}
	track(again)
	if got, err = cs.GetByIDs(first); err != nil || len(got) != 1 || !slices.Equal(got[0].Technologies, techs) {
		t.Fatalf("technologies were overwritten: %+v %v", got, err)
	}

	// 2. 未关联任务的组件重复登记
	assertTaskIDs := func(id int64, want ...int64) {
		t.Helper()
		var cardinality int
		var notNull bool
		if err := d.QueryRow(`SELECT cardinality(task_ids), task_ids IS NOT NULL FROM components WHERE id=$1`, id).Scan(&cardinality, &notNull); err != nil {
			t.Fatal(err)
		}
		if !notNull || cardinality != len(want) {
			t.Fatalf("component %d task_ids: not null=%v cardinality=%d want %v", id, notNull, cardinality, want)
		}
	}
	_, _, taskless, err := cs.UpsertComponents(nil, []ComponentInput{{Type: "mqtt", Name: mqtt}})
	if err != nil || len(taskless) != 1 {
		t.Fatalf("register task-less component: %v %v", taskless, err)
	}
	track(taskless)
	assertTaskIDs(taskless[0])
	// 唯一键 = (固件, 类型, 组件名, 版本)：同一条再登记一次走的是冲突更新分支。
	inserted, updated, repeated, err := cs.UpsertComponents(nil, []ComponentInput{{Type: "mqtt", Name: mqtt}})
	if err != nil || inserted != 0 || updated != 1 || len(repeated) != 1 || repeated[0] != taskless[0] {
		t.Fatalf("re-register task-less component: inserted=%d updated=%d ids=%v err=%v", inserted, updated, repeated, err)
	}
	assertTaskIDs(taskless[0])
	// 之后挂到一个任务上：合并出这个任务，而不是把它丢掉。
	task, err := d.CreateTask("upsert taskless", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	_, _, attached, err := cs.UpsertComponents([]int64{task.ID}, []ComponentInput{{Type: "mqtt", Name: mqtt}})
	if err != nil || len(attached) != 1 || attached[0] != taskless[0] {
		t.Fatalf("attach task-less component to a task: %v %v", attached, err)
	}
	assertTaskIDs(taskless[0], task.ID)
}
