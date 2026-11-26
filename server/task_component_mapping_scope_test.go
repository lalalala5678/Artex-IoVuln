package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	actool "github.com/Autumn-27/norma/tool"
)

// 「梳理组件」的会话绑定在任务上：它拿到的 list_components / list_companies 是按任务收窄的实例，遵守任务的
// 共享开关（关闭时看不到别的任务的组件与企业范围，打开后才是整个组件库）。对话页里不带任务范围的
// 会话仍查询整个组件库——这是 RuoJi6 对话级工具的既有行为，工具说明里写明了。
func TestTaskBoundConversationToolsFollowSharingSwitch(t *testing.T) {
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

	stamp := time.Now().UnixNano()
	ownName, foreignName := fmt.Sprintf("scope-own-%d", stamp), fmt.Sprintf("scope-foreign-%d", stamp)
	companyName := fmt.Sprintf("scope-company-%d", stamp)
	task, err := m.CreateTask("scoped conversation", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	other, err := m.CreateTask("scoped conversation neighbour", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	otherID, _ := strconv.ParseInt(other.ID, 10, 64)
	t.Cleanup(func() {
		_ = pg.DeleteTask(otherID)
		_ = pg.DeleteTask(taskID)
		_, _ = pg.Exec(`DELETE FROM companies WHERE name=$1`, companyName)
	})
	_, _, own, err := cs.UpsertComponents([]int64{taskID}, []db.ComponentInput{{Type: "web", Name: ownName}})
	if err != nil || len(own) != 1 {
		t.Fatalf("own component: %v %v", own, err)
	}
	_, _, foreign, err := cs.UpsertComponents([]int64{otherID}, []db.ComponentInput{{Type: "web", Name: foreignName}})
	if err != nil || len(foreign) != 1 {
		t.Fatalf("foreign component: %v %v", foreign, err)
	}
	t.Cleanup(func() { _, _ = cs.DeleteByIDs(append(append([]int64{}, own...), foreign...)) })
	var companyID int64
	if err := pg.QueryRow(`INSERT INTO companies(name,nkey) VALUES($1,$2) RETURNING id`, companyName, companyName).Scan(&companyID); err != nil {
		t.Fatal(err)
	}
	if _, err := pg.Exec(`UPDATE components SET company_id=$2 WHERE id=$1`, foreign[0], companyID); err != nil {
		t.Fatal(err)
	}

	resolved := func(ctx context.Context) map[string]actool.CoreTool {
		t.Helper()
		out := map[string]actool.CoreTool{}
		for _, tool := range agent.ToolResolve(ctx, componentMappingAgentKey, nil) {
			out[tool.Name()] = tool
		}
		return out
	}
	call := func(tools map[string]actool.CoreTool, name, input string) string {
		t.Helper()
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("component_mapper does not have %s", name)
		}
		result, err := tool.Call(context.Background(), json.RawMessage(input), nil)
		if err != nil || result.IsError {
			t.Fatalf("%s: err=%v result=%s", name, err, result.Flatten())
		}
		return result.Flatten()
	}
	pageTools := resolved(context.Background())
	scopedTools := resolved(agent.WithToolTaskScope(context.Background(), taskID))

	// The chat page's instance reads the whole library; the task-bound instance only the task.
	pageComponents := call(pageTools, "list_components", `{"dsl":"component_name=scope-"}`)
	if !strings.Contains(pageComponents, ownName) || !strings.Contains(pageComponents, foreignName) {
		t.Fatalf("chat-page list_components must see both components: %s", pageComponents)
	}
	scopedComponents := call(scopedTools, "list_components", `{"dsl":"component_name=scope-"}`)
	if !strings.Contains(scopedComponents, ownName) || strings.Contains(scopedComponents, foreignName) {
		t.Fatalf("task-bound list_components with sharing off: %s", scopedComponents)
	}
	pageCompanies := call(pageTools, "list_companies", `{}`)
	if !strings.Contains(pageCompanies, companyName) {
		t.Fatalf("chat-page list_companies must see the company: %s", pageCompanies)
	}
	scopedCompanies := call(scopedTools, "list_companies", `{}`)
	if strings.Contains(scopedCompanies, companyName) {
		t.Fatalf("task-bound list_companies with sharing off must not see another task's company: %s", scopedCompanies)
	}
	// The user's switch is read live: with sharing on the task sees the whole library.
	on := true
	if _, err := m.pg.UpdateTask(taskID, db.TaskPatch{ShareGlobalComponents: &on}); err != nil {
		t.Fatal(err)
	}
	scopedComponents = call(resolved(agent.WithToolTaskScope(context.Background(), taskID)), "list_components", `{"dsl":"component_name=scope-"}`)
	if !strings.Contains(scopedComponents, ownName) || !strings.Contains(scopedComponents, foreignName) {
		t.Fatalf("task-bound list_components with sharing on: %s", scopedComponents)
	}
	scopedCompanies = call(resolved(agent.WithToolTaskScope(context.Background(), taskID)), "list_companies", `{}`)
	if !strings.Contains(scopedCompanies, companyName) {
		t.Fatalf("task-bound list_companies with sharing on: %s", scopedCompanies)
	}

	// The tool text tells the model which of the two it is talking to.
	if desc := pageTools["list_components"].Description(); !strings.Contains(desc, "不带任务上下文") {
		t.Fatalf("list_components description must state its behaviour without a task context: %s", desc)
	}
}
