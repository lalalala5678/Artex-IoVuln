package agent

import (
	"context"
	"errors"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/harness"
	"github.com/Autumn-27/norma/llm"
)

func TestWorkerSessionIDIsStablePerIntent(t *testing.T) {
	if got := WorkerSessionID(12, 34); got != "exp12-worker-i34" {
		t.Fatalf("session id = %q, want exp12-worker-i34", got)
	}
}

func TestWorkerChatMarkerOnlyMatchesItsNormalUserTurn(t *testing.T) {
	requestID := "worker-message-123"
	messages := []llm.Message{
		{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock(workerChatMarker(requestID))}},
		llm.UserText(workerChatMarker("worker-message-other") + "\nother"),
		llm.UserText(workerChatMarker(requestID) + "\nnew intent"),
	}
	if !hasWorkerChatMessage(messages, requestID) {
		t.Fatal("expected the matching user turn to be detected")
	}
	if hasWorkerChatMessage(messages, "worker-message-missing") {
		t.Fatal("unrelated request id matched a Worker user turn")
	}
}

// 模型正常收场却始终不写经验时，收场后的同会话追问（C3）必须有上限：问到上限就照常完成；
// 提供方答不了追问（报错）则当场停问。两种情况 worker 都会返回，不会把槽位挂死。
func TestWorkerExperienceAsksAreBounded(t *testing.T) {
	dsn, _, err := db.DSN()
	if err != nil {
		t.Skip("no test database configured")
	}
	d, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	expID, err := d.CreateExploration("经验追问上限", "验证收场追问有上限")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID) })
	ts := d.Exploration(expID)
	for _, tc := range []struct {
		name    string
		refuses bool
		want    int
	}{
		{name: "model_never_writes_experience", want: 1 + experienceAskLimit},
		{name: "provider_cannot_answer_reminder", refuses: true, want: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			intentID, err := ts.AddNode("intent", map[string]any{"summary": "只回正文"}, 0, "running", "planner", nil)
			if err != nil {
				t.Fatal(err)
			}
			calls := 0
			provider := captureUsageProvider{stream: func(_ context.Context, yield func(llm.StreamEvent, error) bool) {
				calls++
				if tc.refuses && calls > 1 {
					yield(llm.StreamEvent{}, errors.New("fixture cannot answer the reminder"))
					return
				}
				yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "done"}, nil)
				yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
			}}
			worker := NewWorker(provider, "test-model", t.TempDir(), nil, 0, 0)
			reason, _, err := worker.Execute(t.Context(), "test-agent", expID, nil, ts, &db.Node{ID: intentID}, nil, nil, nil)
			if err != nil || reason != harness.ReasonCompleted {
				t.Fatalf("reason=%v err=%v", reason, err)
			}
			if calls != tc.want {
				t.Fatalf("model calls=%d, want %d", calls, tc.want)
			}
		})
	}
}
