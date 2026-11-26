package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// 组件梳理的 HTTP 契约（POST 的 404/503、GET status 的两种形态）和发给 Agent 的消息：一份报告、
// 恰好两个 H2、只许用本任务及直接来源任务的真实数据、禁止探测与改库，末尾是真实的组件快照。
func TestTaskComponentMappingContract(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable: %v", err)
	}
	defer m.Close()
	pg := m.PG()
	task, err := m.CreateTask("component mapping", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID, _ := strconv.ParseInt(task.ID, 10, 64)
	source, err := m.CreateTaskWithOptions("component mapping source", "goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sourceID, _ := strconv.ParseInt(source.ID, 10, 64)
	t.Cleanup(func() { _ = pg.DeleteTask(sourceID); _ = pg.DeleteTask(taskID) })
	if _, err := pg.Exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, taskID, sourceID); err != nil {
		t.Fatal(err)
	}
	cs := m.Components()
	_, _, own, err := cs.UpsertComponents([]int64{taskID}, []db.ComponentInput{
		{Type: "web", Name: "mapping-lighttpd", Version: "1.4.53", Vendor: "openwrt", BinaryPath: "/usr/sbin/lighttpd",
			ConfigPath: "/etc/lighttpd.conf", StartedBy: "/etc/init.d/lighttpd", Port: 80, FirmwareSha256: strings.Repeat("ab", 32),
			Technologies: []string{"openssl"}, Status: "running"},
		{Type: "mqtt", Name: "mapping-mosquitto", Port: 1883},
	})
	if err != nil || len(own) != 2 {
		t.Fatalf("seed own components: %v %v", own, err)
	}
	_, _, inherited, err := cs.UpsertComponents([]int64{sourceID}, []db.ComponentInput{{Type: "ssh", Name: "mapping-dropbear"}})
	if err != nil || len(inherited) != 1 {
		t.Fatalf("seed inherited component: %v %v", inherited, err)
	}
	_, _, foreign, err := cs.UpsertComponents(nil, []db.ComponentInput{{Type: "web", Name: "mapping-unrelated"}})
	if err != nil || len(foreign) != 1 {
		t.Fatalf("seed foreign component: %v %v", foreign, err)
	}
	created := append(append(append([]int64{}, own...), inherited...), foreign...)
	t.Cleanup(func() { _, _ = cs.DeleteByIDs(created) })
	older, err := pg.AddFinding(taskID, 0, "mapping", "older lighttpd report", "low", "s", "e", "worker", []int64{own[0]})
	if err != nil {
		t.Fatal(err)
	}
	finding, err := pg.AddFinding(taskID, 0, "mapping", "lighttpd report", "high", "s", "e", "worker", []int64{own[0]})
	if err != nil {
		t.Fatal(err)
	}
	sourceFinding, err := pg.AddFinding(sourceID, 0, "mapping", "dropbear report", "medium", "s", "e", "worker", []int64{inherited[0]})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, id := range []int64{older, finding, sourceFinding} {
			_, _ = pg.DeleteFinding(id)
		}
	})

	// 和其它会 Close 的测试一样用可取消的 ctx：Close 要等代理池巡检协程退出，它只在 ctx 取消后退出。
	ctx, cancel := context.WithCancel(context.Background())
	s := New(ctx, m, t.TempDir(), t.TempDir(), t.TempDir())
	defer func() { cancel(); s.Close() }()
	token, err := signJWT(s.jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
	base := "/api/tasks/" + task.ID + "/component-mapping"
	if code, body := request(http.MethodPost, "/api/tasks/999999999/component-mapping"); code != http.StatusNotFound || !strings.Contains(body, "task not found") {
		t.Fatalf("unknown task: %d %s", code, body)
	}
	// 不依赖库里是否残留其它测试激活的 LLM 配置：显式清空对话 Agent，验证「没有可用对话模型」的守卫。
	s.cfgMu.Lock()
	s.chatAgent = nil
	s.cfgMu.Unlock()
	if code, body := request(http.MethodPost, base); code != http.StatusServiceUnavailable || !strings.Contains(body, `"error":"`) {
		t.Fatalf("without a chat model: %d %s", code, body)
	}
	// 有对话模型但组件梳理 Agent 被停用：503，不建会话。空壳 ChatAgent 只为通过非空判断；
	// 这条请求在停用检查处就返回，不会启动任何后台对话。
	if _, err := pg.Exec(`UPDATE agents SET enabled=false WHERE key=$1`, componentMappingAgentKey); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pg.Exec(`UPDATE agents SET enabled=true WHERE key=$1`, componentMappingAgentKey) })
	s.cfgMu.Lock()
	s.chatAgent = &agent.ChatAgent{}
	s.cfgMu.Unlock()
	if code, body := request(http.MethodPost, base); code != http.StatusServiceUnavailable || !strings.Contains(body, "组件梳理 Agent 未启用") {
		t.Fatalf("disabled agent: %d %s", code, body)
	}
	var conversations int
	if err := pg.QueryRow(`SELECT count(*) FROM conversations WHERE agent_key=$1`, componentMappingAgentKey).Scan(&conversations); err != nil || conversations != 0 {
		t.Fatalf("rejected requests must not create a conversation: count=%d err=%v", conversations, err)
	}
	// 空壳 ChatAgent 用完即撤，免得后台协程拿到一个没有 provider 的对话 Agent。
	s.cfgMu.Lock()
	s.chatAgent = nil
	s.cfgMu.Unlock()

	type status struct {
		Running        bool  `json:"running"`
		ConversationID int64 `json:"conversation_id"`
	}
	statusOf := func(path string) (int, status) {
		t.Helper()
		code, body := request(http.MethodGet, path)
		var st status
		if code == http.StatusOK {
			raw := map[string]json.RawMessage{}
			if err := json.Unmarshal([]byte(body), &raw); err != nil {
				t.Fatalf("status %s: %v", body, err)
			}
			if err := json.Unmarshal([]byte(body), &st); err != nil {
				t.Fatalf("status %s: %v", body, err)
			}
			// 契约：未运行只有 running；运行中是 running + conversation_id。
			var want []string
			if st.Running {
				want = []string{"conversation_id", "running"}
			} else {
				want = []string{"running"}
			}
			keys := make([]string, 0, len(raw))
			for key := range raw {
				keys = append(keys, key)
			}
			slices.Sort(keys)
			if !slices.Equal(keys, want) {
				t.Fatalf("status payload %s has keys %v, want %v", body, keys, want)
			}
		}
		return code, st
	}
	conversation, err := pg.CreateConversation(componentMappingAgentKey, fmt.Sprintf("组件梳理 · 任务 #%d", taskID), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pg.DeleteConversation(conversation.ID) })
	// A finished mapping conversation is history, not an active run.
	if code, st := statusOf(base + "/status"); code != http.StatusOK || st.Running {
		t.Fatalf("idle status: %d %+v", code, st)
	}
	busyKey := s.convBusyKey(conversation.ID)
	s.chatBusy[busyKey] = true
	if code, st := statusOf(base + "/status"); code != http.StatusOK || !st.Running || st.ConversationID != conversation.ID {
		t.Fatalf("running status: %d %+v", code, st)
	}
	delete(s.chatBusy, busyKey)
	if code, st := statusOf(base + "/status"); code != http.StatusOK || st.Running {
		t.Fatalf("finished conversation reported as running: %d %+v", code, st)
	}
	if code, _ := statusOf("/api/tasks/999999999/component-mapping/status"); code != http.StatusNotFound {
		t.Fatalf("unknown task status: %d", code)
	}

	message := s.componentMappingMessage(taskID)
	for _, want := range []string{"## 组件暴露面", "## 启动与依赖关系", "只能使用当前任务及其直接关联任务的真实组件数据", "禁止探测任何目标", "禁止修改组件库"} {
		if !strings.Contains(message, want) {
			t.Fatalf("message missing %q", want)
		}
	}
	if n := strings.Count(message, "\n## "); n != 2 {
		t.Fatalf("the report must ask for exactly two H2 sections, message has %d", n)
	}
	if strings.Index(message, "## 组件暴露面") > strings.Index(message, "## 启动与依赖关系") {
		t.Fatal("exposure section must come before the dependency section")
	}
	for _, name := range []string{"mapping-lighttpd", "mapping-mosquitto", "mapping-dropbear"} {
		if !strings.Contains(message, `"component_name":"`+name+`"`) {
			t.Fatalf("snapshot in message lacks %s", name)
		}
	}
	if strings.Contains(message, "mapping-unrelated") {
		t.Fatal("a component of another task leaked into the mapping message")
	}

	type snapshotRow struct {
		ID                   int64                     `json:"id"`
		Type                 string                    `json:"type"`
		Name                 string                    `json:"component_name"`
		Version              string                    `json:"version"`
		Vendor               string                    `json:"vendor"`
		BinaryPath           string                    `json:"binary_path"`
		ConfigPath           string                    `json:"config_path"`
		StartedBy            string                    `json:"started_by"`
		Port                 *int                      `json:"port"`
		Status               string                    `json:"status"`
		FirmwareSha256Prefix string                    `json:"firmware_sha256_prefix"`
		Technologies         []string                  `json:"technologies"`
		Findings             *componentMappingFindings `json:"findings"`
	}
	type snapshot struct {
		Total     int            `json:"components_total"`
		Counts    map[string]int `json:"counts_by_type"`
		Sample    []snapshotRow  `json:"component_sample"`
		Truncated bool           `json:"truncated"`
	}
	read := func() snapshot {
		t.Helper()
		raw, ok := s.componentMappingSnapshot(taskID, cs)
		if !ok {
			t.Fatal("snapshot unavailable")
		}
		var got snapshot
		if err := json.Unmarshal(raw, &got); err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read()
	if got.Total != 3 || len(got.Sample) != 3 || got.Truncated {
		t.Fatalf("snapshot: total=%d listed=%d truncated=%v", got.Total, len(got.Sample), got.Truncated)
	}
	if !reflect.DeepEqual(got.Counts, map[string]int{"web": 1, "mqtt": 1, "ssh": 1}) {
		t.Fatalf("counts by type: %v", got.Counts)
	}
	byName := map[string]snapshotRow{}
	for _, row := range got.Sample {
		byName[row.Name] = row
	}
	light, mosquitto, dropbear := byName["mapping-lighttpd"], byName["mapping-mosquitto"], byName["mapping-dropbear"]
	if light.ID != own[0] || light.Type != "web" || light.Version != "1.4.53" || light.Vendor != "openwrt" ||
		light.BinaryPath != "/usr/sbin/lighttpd" || light.ConfigPath != "/etc/lighttpd.conf" || light.StartedBy != "/etc/init.d/lighttpd" ||
		light.Port == nil || *light.Port != 80 || light.Status != "running" || light.FirmwareSha256Prefix != "abababababab" ||
		!slices.Equal(light.Technologies, []string{"openssl"}) {
		t.Fatalf("lighttpd row: %+v", light)
	}
	if light.Findings == nil || light.Findings.Total != 2 || len(light.Findings.Findings) != 2 ||
		light.Findings.Findings[0].ID != i64s(finding) || light.Findings.Findings[0].Severity != "high" ||
		light.Findings.Findings[1].ID != i64s(older) {
		t.Fatalf("lighttpd findings (newest first): %+v", light.Findings)
	}
	if mosquitto.Port == nil || *mosquitto.Port != 1883 || mosquitto.Technologies == nil || len(mosquitto.Technologies) != 0 || mosquitto.Findings != nil {
		t.Fatalf("mosquitto row: %+v", mosquitto)
	}
	if dropbear.Type != "ssh" || dropbear.Findings == nil || dropbear.Findings.Total != 1 || dropbear.Findings.Findings[0].ID != i64s(sourceFinding) {
		t.Fatalf("inherited row: %+v", dropbear)
	}

	// 超过上限的组件只计数、不逐个列出，truncated 置位。
	bulk := make([]db.ComponentInput, 0, componentMappingSampleLimit-2)
	for i := 0; i < componentMappingSampleLimit-2; i++ {
		bulk = append(bulk, db.ComponentInput{Type: "other", Name: fmt.Sprintf("mapping-bulk-%d-%d", taskID, i)})
	}
	_, _, bulkIDs, err := cs.UpsertComponents([]int64{taskID}, bulk)
	if err != nil || len(bulkIDs) != len(bulk) {
		t.Fatalf("seed bulk components: %d %v", len(bulkIDs), err)
	}
	t.Cleanup(func() { _, _ = cs.DeleteByIDs(bulkIDs) })
	if got = read(); got.Total != componentMappingSampleLimit+1 || len(got.Sample) != componentMappingSampleLimit || !got.Truncated {
		t.Fatalf("truncated snapshot: total=%d listed=%d truncated=%v", got.Total, len(got.Sample), got.Truncated)
	}
}
