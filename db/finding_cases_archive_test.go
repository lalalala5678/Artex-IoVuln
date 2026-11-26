package db

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"
)

// findingCaseArchiveFixture creates a paused task with three findings that are tied together the
// way the 漏洞案例 page ties them: two in a folder with a unified report and a history entry, a
// pending merge suggestion on two others, and a pair a person kept apart.
func findingCaseArchiveFixture(t *testing.T, d *DB) (task *Task, findings []int64, caseID, suggestionID int64) {
	t.Helper()
	// The archive streams these two tables; a fresh schema does not create them by itself.
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("finding case archive", "cases survive an archive", TaskCreateOptions{Name: "case task"})
	if err != nil {
		t.Fatal(err)
	}
	nodeID, err := d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "case fixture"}, 1, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 3 {
		id, err := d.AddFinding(task.ID, nodeID, fmt.Sprintf("case-archive-%d", task.ID), fmt.Sprintf("finding %d", i+1), SeverityHigh, "summary", "evidence", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		findings = append(findings, id)
	}
	if err := d.QueryRow(`INSERT INTO finding_cases(task_id,origin_task_id,title,reason,report) VALUES($1,$1,'同一根因','证据指向同一个处理器','# 统一报告') RETURNING id`, task.ID).Scan(&caseID); err != nil {
		t.Fatal(err)
	}
	for _, findingID := range findings[:2] {
		if _, err := d.Exec(`INSERT INTO finding_case_members(finding_id,case_id) VALUES($1,$2)`, findingID, caseID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(`INSERT INTO finding_case_events(case_id,action,actor,reason,finding_ids) VALUES($1,'create','qa','人工归并',jsonb_build_array($2::bigint,$3::bigint))`, caseID, findings[0], findings[1]); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO finding_case_suggestions(task_id,left_id,right_id,title,reason) VALUES($1,$2,$3,'疑似重复','同一端点') RETURNING id`, task.ID, findings[1], findings[2]).Scan(&suggestionID); err != nil {
		t.Fatal(err)
	}
	for _, findingID := range findings[1:] {
		if _, err := d.Exec(`INSERT INTO finding_case_suggestion_members(suggestion_id,finding_id) VALUES($1,$2)`, suggestionID, findingID); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := d.Exec(`INSERT INTO finding_case_blocks(left_id,right_id,reason) VALUES($1,$2,'人工否决：不是同一个缺陷')`, findings[0], findings[2]); err != nil {
		t.Fatal(err)
	}
	if err := d.SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM task_archives WHERE task_id=$1`, task.ID)
		_, _ = d.Exec(`DELETE FROM finding_cases WHERE origin_task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	return task, findings, caseID, suggestionID
}

// findingCaseStructure is a task's finding-case structure, each table as sorted lines.
type findingCaseStructure struct {
	cases, members, events, suggestions, suggestionMembers, blocks []string
}

// findingCaseRows reads the task's finding-case structure back.
func findingCaseRows(t *testing.T, d *DB, taskID int64) findingCaseStructure {
	t.Helper()
	queries := []struct {
		name  string
		query string
	}{
		{"cases", `SELECT id::text||'|'||title||'|'||report||'|'||active::text FROM finding_cases WHERE origin_task_id=$1`},
		{"members", `SELECT finding_id::text||'>'||case_id FROM finding_case_members WHERE case_id IN (SELECT id FROM finding_cases WHERE origin_task_id=$1)`},
		{"events", `SELECT case_id::text||'|'||action||'|'||actor||'|'||finding_ids::text FROM finding_case_events WHERE case_id IN (SELECT id FROM finding_cases WHERE origin_task_id=$1)`},
		{"suggestions", `SELECT id::text||'|'||left_id::text||'|'||right_id::text||'|'||state FROM finding_case_suggestions WHERE task_id=$1`},
		{"suggestionMembers", `SELECT suggestion_id::text||'>'||finding_id FROM finding_case_suggestion_members WHERE suggestion_id IN (SELECT id FROM finding_case_suggestions WHERE task_id=$1)`},
		{"blocks", `SELECT left_id::text||'|'||right_id::text||'|'||reason FROM finding_case_blocks WHERE left_id IN (SELECT id FROM findings WHERE task_id=$1)`},
	}
	var s findingCaseStructure
	targets := []*[]string{&s.cases, &s.members, &s.events, &s.suggestions, &s.suggestionMembers, &s.blocks}
	for i, q := range queries {
		rows, err := d.Query(q.query, taskID)
		if err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			*targets[i] = append(*targets[i], line)
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("%s: %v", q.name, err)
		}
		slices.Sort(*targets[i])
	}
	return s
}

// equal reports whether two structures are the same, table by table.
func (s findingCaseStructure) equal(other findingCaseStructure) bool {
	pairs := [][2][]string{
		{s.cases, other.cases}, {s.members, other.members}, {s.events, other.events},
		{s.suggestions, other.suggestions}, {s.suggestionMembers, other.suggestionMembers}, {s.blocks, other.blocks},
	}
	for _, pair := range pairs {
		if len(pair[0]) != len(pair[1]) {
			return false
		}
		for i := range pair[0] {
			if pair[0][i] != pair[1][i] {
				return false
			}
		}
	}
	return true
}

func assertLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("%s:\n got %q\nwant %q", what, got, want)
	}
}

// 归档带走了任务的漏洞，也必须带走「哪些漏洞在同一个案例里」：案例、成员、历史、待确认的归并建议、
// 建议的成员明细和人工否决的配对都进归档包，热库里不留空壳案例；恢复后原样回来。
func TestTaskArchiveCarriesFindingCases(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	// Closed through t.Cleanup so the cleanups registered below still have the connection.
	t.Cleanup(func() { _ = d.Close() })
	task, findings, caseID, suggestionID := findingCaseArchiveFixture(t, d)
	want := findingCaseStructure{
		cases:             []string{fmt.Sprintf("%d|同一根因|# 统一报告|true", caseID)},
		members:           []string{fmt.Sprintf("%d>%d", findings[0], caseID), fmt.Sprintf("%d>%d", findings[1], caseID)},
		events:            []string{fmt.Sprintf("%d|create|qa|[%d, %d]", caseID, findings[0], findings[1])},
		suggestions:       []string{fmt.Sprintf("%d|%d|%d|pending", suggestionID, findings[1], findings[2])},
		suggestionMembers: []string{fmt.Sprintf("%d>%d", suggestionID, findings[1]), fmt.Sprintf("%d>%d", suggestionID, findings[2])},
		blocks:            []string{fmt.Sprintf("%d|%d|人工否决：不是同一个缺陷", findings[0], findings[2])},
	}
	if got := findingCaseRows(t, d, task.ID); !got.equal(want) {
		t.Fatalf("fixture structure: got %+v, want %+v", got, want)
	}

	archive, err := d.QueueTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.ID != archive.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	var llmRecords bytes.Buffer
	snapshot, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, &llmRecords)
	if err != nil {
		t.Fatal(err)
	}
	for table, wantCount := range map[string]int64{
		"finding_cases": 1, "finding_case_members": 2, "finding_case_events": 1, "finding_case_suggestions": 1,
		"finding_case_suggestion_members": 2, "finding_case_blocks": 1,
	} {
		if snapshot.DataCounts[table] != wantCount || rawRowCount(snapshot.Tables[table]) != wantCount {
			t.Errorf("snapshot %s: count %d, rows %d, want %d", table, snapshot.DataCounts[table], rawRowCount(snapshot.Tables[table]), wantCount)
		}
	}
	if err := d.CompleteTaskArchive(archive.ID, snapshot, "/tmp/test-task.tar.zst", "abc", 100, 50); err != nil {
		t.Fatal(err)
	}
	if got := findingCaseRows(t, d, task.ID); !got.equal(findingCaseStructure{}) {
		t.Fatalf("left in the hot store after the archive: %+v", got)
	}
	// A retired shell of the case left in the hot store by an older release, with an event of
	// its own: the package's rows replace it instead of colliding with it.
	for _, q := range []string{
		fmt.Sprintf(`INSERT INTO finding_cases(id,task_id,origin_task_id,title,reason,version,active) VALUES(%d,%d,%d,'空壳','left behind',9,false)`, caseID, task.ID, task.ID),
		fmt.Sprintf(`INSERT INTO finding_case_events(case_id,action,actor,reason,finding_ids) VALUES(%d,'member_deleted','system','left behind','[0]'::jsonb)`, caseID),
	} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := d.QueueTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.State != Restoring {
		t.Fatalf("restore claim = %+v, %v", claimed, err)
	}
	warnings, err := d.RestoreTaskArchiveWithLLMRecords(archive.ID, snapshot, 600, bytes.NewReader(llmRecords.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if len(warnings) != 0 {
		t.Fatalf("restoring a package of this release must not warn: %v", warnings)
	}
	// The history is exactly what it was: the archive adds no deletion of its own.
	if got := findingCaseRows(t, d, task.ID); !got.equal(want) {
		t.Fatalf("structure after the restore:\n got %+v\nwant %+v", got, want)
	}
	if err := d.CompleteTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
}

// RuoJi6/ARTEX 写的归档包里没有漏洞案例。它归档时删掉了任务的漏洞：案例被触发器改成停用、成员清空，
// 每个被带走的成员在同一次事务里留了一条 system 写的 member_deleted 事件——PostgreSQL 的 now() 是
// 事务开始时间，所以这些事件的时间戳正好等于归档的 archived_at，而用户自己的移出各有各的时间。
// 本版本恢复这种归档时按这些事件把成员关系找回来，归档自己写的事件从案例历史里去掉；用户在此之前的
// 移出保持移出。
func TestTaskArchiveRestoreRebuildsCasesFromParentArchive(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	// Closed through t.Cleanup so the cleanups registered below still have the connection.
	t.Cleanup(func() { _ = d.Close() })
	task, findings, caseID, _ := findingCaseArchiveFixture(t, d)
	// A person detached the third finding before the task was archived. The trigger records that
	// with the time of its own statement.
	if _, err := d.Exec(`INSERT INTO finding_case_members(finding_id,case_id) VALUES($1,$2)`, findings[2], caseID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM finding_case_members WHERE finding_id=$1`, findings[2]); err != nil {
		t.Fatal(err)
	}
	var detachedAt time.Time
	if err := d.QueryRow(`SELECT created_at FROM finding_case_events WHERE case_id=$1 AND action='member_deleted'`, caseID).Scan(&detachedAt); err != nil {
		t.Fatalf("the trigger must record the person's detach: %v", err)
	}

	archive, err := d.QueueTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.ID != archive.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	var llmRecords bytes.Buffer
	snapshot, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, &llmRecords)
	if err != nil {
		t.Fatal(err)
	}
	// The package RuoJi6/ARTEX wrote: no finding-case tables at all.
	for _, table := range findingArchiveTables {
		delete(snapshot.Tables, table)
		delete(snapshot.DataCounts, table)
	}
	if err := d.CompleteTaskArchive(archive.ID, snapshot, "/tmp/test-task.tar.zst", "abc", 100, 50); err != nil {
		t.Fatal(err)
	}
	// What RuoJi6/ARTEX left behind instead of removing the case: the folder retired without
	// members, its history, the person's detach, and one system event per archived member at
	// the archive's own time.
	for _, statement := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO finding_cases(id,task_id,origin_task_id,title,reason,report,version,report_version,active)
		  VALUES($1,$2,$2,'同一根因','证据指向同一个处理器','# 统一报告',4,2,false)`, []any{caseID, task.ID}},
		{`INSERT INTO finding_case_events(case_id,action,actor,reason,finding_ids)
		  VALUES($1,'create','qa','人工归并',jsonb_build_array($2::bigint,$3::bigint))`, []any{caseID, findings[0], findings[1]}},
		{`INSERT INTO finding_case_events(case_id,action,actor,reason,finding_ids,created_at)
		  VALUES($1,'member_deleted','system','成员移出或删除',jsonb_build_array($2::bigint),$3)`, []any{caseID, findings[2], detachedAt}},
		{`INSERT INTO finding_case_events(case_id,action,actor,reason,finding_ids,created_at)
		  SELECT $1::bigint,'member_deleted','system','成员移出或删除',jsonb_build_array(f.id),archive.archived_at
		  FROM task_archives archive, unnest($2::bigint[]) AS f(id) WHERE archive.id=$3`, []any{caseID, []int64{findings[0], findings[1]}, archive.ID}},
	} {
		if _, err := d.Exec(statement.query, statement.args...); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := d.QueueTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.State != Restoring {
		t.Fatalf("restore claim = %+v, %v", claimed, err)
	}
	warnings, err := d.RestoreTaskArchiveWithLLMRecords(archive.ID, snapshot, 600, bytes.NewReader(llmRecords.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, "warnings", warnings, []string{"归档由 RuoJi6/ARTEX 写出，其中不含漏洞案例的归并建议和人工否决记录，这两类记录无法随归档恢复"})
	// The trigger had bumped the version once per archived member (2 → 4): it is back at 2, so
	// the unified report written for version 2 is not shown as outdated.
	var version string
	if err := d.QueryRow(`SELECT version::text||'/'||report_version::text FROM finding_cases WHERE id=$1`, caseID).Scan(&version); err != nil || version != "2/2" {
		t.Fatalf("case version after the rebuild = %q, %v; want 2/2", version, err)
	}
	want := findingCaseStructure{
		cases:   []string{fmt.Sprintf("%d|同一根因|# 统一报告|true", caseID)},
		members: []string{fmt.Sprintf("%d>%d", findings[0], caseID), fmt.Sprintf("%d>%d", findings[1], caseID)},
		// The person's detach stays in the history; the archive's two events are gone.
		events: []string{
			fmt.Sprintf("%d|create|qa|[%d, %d]", caseID, findings[0], findings[1]),
			fmt.Sprintf("%d|member_deleted|system|[%d]", caseID, findings[2]),
		},
	}
	got := findingCaseRows(t, d, task.ID)
	assertLines(t, "rebuilt cases", got.cases, want.cases)
	assertLines(t, "rebuilt members", got.members, want.members)
	assertLines(t, "rebuilt history", got.events, want.events)
	// Suggestions and vetoes cascade with the findings in a RuoJi6/ARTEX archive: nothing brings
	// them back, and nothing is invented.
	assertLines(t, "suggestions", got.suggestions, nil)
	assertLines(t, "vetoes", got.blocks, nil)
}

// findingRetestArchiveFixture gives the task's findings a retest history: one retest that
// finished with a verdict and a completed recording, and one that was still pending when the
// task was archived, running in a conversation of its own with a recording still running.
func findingRetestArchiveFixture(t *testing.T, d *DB, task *Task, findings []int64) (doneID, pendingID, conversationID int64) {
	t.Helper()
	if err := d.QueryRow(`INSERT INTO finding_retests(finding_id,status,verdict,notes,snapshot,summary,evidence)
VALUES($1,'completed','reproduced','备注','{"k":1}','摘要','证据') RETURNING id`, findings[0]).Scan(&doneID); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`INSERT INTO conversations(agent_key,title) VALUES('retester',$1) RETURNING id`, fmt.Sprintf("复测会话-%d", task.ID)).Scan(&conversationID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM conversations WHERE id=$1`, conversationID) })
	if err := d.QueryRow(`INSERT INTO finding_retests(finding_id,conversation_id,status,snapshot) VALUES($1,$2,'pending','{}') RETURNING id`, findings[1], conversationID).Scan(&pendingID); err != nil {
		t.Fatal(err)
	}
	for _, recording := range []struct {
		retest int64
		path   string
		status string
	}{{doneID, "recordings/1/1.mp4", "completed"}, {pendingID, "recordings/2/2.mp4", "recording"}} {
		if _, err := d.Exec(`INSERT INTO finding_retest_recordings(retest_id,task_id,app,path,status) VALUES($1,$2,'terminal',$3,$4)`, recording.retest, task.ID, recording.path, recording.status); err != nil {
			t.Fatal(err)
		}
	}
	return doneID, pendingID, conversationID
}

// findingRetestRows reads the task's retests and recordings back as sorted lines.
func findingRetestRows(t *testing.T, d *DB, taskID int64) (retests, recordings []string) {
	t.Helper()
	rows, err := d.Query(`SELECT finding_id::text||'|'||status||'|'||verdict||'|'||coalesce(conversation_id::text,'-')||'|'||error
FROM finding_retests WHERE finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		retests = append(retests, line)
	}
	_ = rows.Close()
	rows, err = d.Query(`SELECT retest_id::text||'|'||status||'|'||path FROM finding_retest_recordings WHERE task_id=$1`, taskID)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		recordings = append(recordings, line)
	}
	_ = rows.Close()
	slices.Sort(retests)
	slices.Sort(recordings)
	return retests, recordings
}

// 归档删漏洞时会按外键级联删掉复测历史和录屏元数据（录屏文件在任务目录里，随文件进包）。它们现在也进
// 归档包，恢复后回来；归档时还没结束的复测和录制已经没有进程在跑，按服务重启的口径收尾。
func TestTaskArchiveCarriesFindingRetests(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	// Closed through t.Cleanup so the cleanups registered below still have the connection.
	t.Cleanup(func() { _ = d.Close() })
	task, findings, _, _ := findingCaseArchiveFixture(t, d)
	doneID, pendingID, conversationID := findingRetestArchiveFixture(t, d, task, findings)
	retests, recordings := findingRetestRows(t, d, task.ID)
	assertLines(t, "fixture retests", retests, []string{
		fmt.Sprintf("%d|completed|reproduced|-|", findings[0]),
		fmt.Sprintf("%d|pending||%d|", findings[1], conversationID),
	})
	assertLines(t, "fixture recordings", recordings, []string{
		fmt.Sprintf("%d|completed|recordings/1/1.mp4", doneID),
		fmt.Sprintf("%d|recording|recordings/2/2.mp4", pendingID),
	})

	archive, err := d.QueueTaskArchive(task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.ID != archive.ID {
		t.Fatalf("claim = %+v, %v", claimed, err)
	}
	var llmRecords bytes.Buffer
	snapshot, err := d.SnapshotTaskArchiveWithLLMRecords(task.ID, &llmRecords)
	if err != nil {
		t.Fatal(err)
	}
	for table, wantCount := range map[string]int64{"finding_retests": 2, "finding_retest_recordings": 2} {
		if snapshot.DataCounts[table] != wantCount || rawRowCount(snapshot.Tables[table]) != wantCount {
			t.Errorf("snapshot %s: count %d, rows %d, want %d", table, snapshot.DataCounts[table], rawRowCount(snapshot.Tables[table]), wantCount)
		}
	}
	if err := d.CompleteTaskArchive(archive.ID, snapshot, "/tmp/test-task.tar.zst", "abc", 100, 50); err != nil {
		t.Fatal(err)
	}
	if retests, recordings = findingRetestRows(t, d, task.ID); len(retests) != 0 || len(recordings) != 0 {
		t.Fatalf("retests left in the hot store after the archive: %q %q", retests, recordings)
	}
	// While the task is archived, the conversation of the pending retest is deleted.
	if _, err := d.Exec(`DELETE FROM conversations WHERE id=$1`, conversationID); err != nil {
		t.Fatal(err)
	}

	if _, err := d.QueueTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
	if claimed, err := d.ClaimTaskArchiveJob(t.Context()); err != nil || claimed == nil || claimed.State != Restoring {
		t.Fatalf("restore claim = %+v, %v", claimed, err)
	}
	warnings, err := d.RestoreTaskArchiveWithLLMRecords(archive.ID, snapshot, 600, bytes.NewReader(llmRecords.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	assertLines(t, "restore warnings", warnings, []string{fmt.Sprintf("复测会话 %d 已删除，复测记录恢复为不带会话", conversationID)})
	retests, recordings = findingRetestRows(t, d, task.ID)
	assertLines(t, "restored retests", retests, []string{
		fmt.Sprintf("%d|completed|reproduced|-|", findings[0]),
		fmt.Sprintf("%d|stopped||-|任务归档时复测未结束，请重新发起", findings[1]),
	})
	assertLines(t, "restored recordings", recordings, []string{
		fmt.Sprintf("%d|completed|recordings/1/1.mp4", doneID),
		fmt.Sprintf("%d|interrupted|recordings/2/2.mp4", pendingID),
	})
	if err := d.CompleteTaskArchiveRestore(archive.ID); err != nil {
		t.Fatal(err)
	}
}

// 排了归档之后，任务的漏洞案例和复测不能再写入：快照已经取过，这之后的改动会随压缩一起丢掉
// （与漏洞流量证据同一口径）。
func TestFindingCaseAndRetestWritesRefusedWhileArchiving(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if err := d.EnsureLLMRecordsTable(); err != nil {
		t.Fatal(err)
	}
	if err := d.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	task, err := d.CreateTaskWithOptions("archive window", "writes refused once queued", TaskCreateOptions{Name: "archive window"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = d.Exec(`DELETE FROM task_archives WHERE task_id=$1`, task.ID)
		_ = d.DeleteTask(task.ID)
	})
	nodeID, err := d.Exploration(task.ExplorationID).AddNode(KindFact, map[string]any{"summary": "window"}, 1, "confirmed", "worker", nil)
	if err != nil {
		t.Fatal(err)
	}
	var findings []int64
	for i := range 3 {
		id, err := d.AddFinding(task.ID, nodeID, "archive-window", fmt.Sprintf("window %d", i), SeverityHigh, "s", "e", "worker", nil)
		if err != nil {
			t.Fatal(err)
		}
		findings = append(findings, id)
	}
	if err := d.SetPaused(task.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := d.MergeFindingCase(t.Context(), task.ID, findings[:2], "窗口", "同一根因", "qa"); err != nil {
		t.Fatalf("before the archive is queued a merge must work: %v", err)
	}
	if _, err := d.QueueTaskArchive(task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.MergeFindingCase(t.Context(), task.ID, []int64{findings[0], findings[2]}, "窗口", "同一根因", "qa"); !errors.Is(err, ErrTaskArchiveState) {
		t.Fatalf("merge after the archive was queued: %v, want ErrTaskArchiveState", err)
	}
	if _, _, _, err := d.CreateFindingRetest(t.Context(), findings[1], ""); !errors.Is(err, ErrTaskArchiveState) {
		t.Fatalf("retest after the archive was queued: %v, want ErrTaskArchiveState", err)
	}
	var cases, retests int
	if err := d.QueryRow(`SELECT (SELECT count(*) FROM finding_cases WHERE origin_task_id=$1), (SELECT count(*) FROM finding_retests r JOIN findings f ON f.id=r.finding_id WHERE f.task_id=$1)`, task.ID).Scan(&cases, &retests); err != nil || cases != 1 || retests != 0 {
		t.Fatalf("nothing may be written: cases=%d retests=%d %v", cases, retests, err)
	}
}
