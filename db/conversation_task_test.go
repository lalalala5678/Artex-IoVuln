package db

import (
	"testing"
)

// 会话可以绑定一个任务：由任务的动作发起的会话（覆盖度页的「梳理组件」）在每一轮都按该任务收窄领域
// 工具。对话页自己新建的会话不带绑定；任务被删除后绑定置空，会话本身保留。
func TestConversationTaskBinding(t *testing.T) {
	d, _, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("bound conversation", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	taskID := task.ID
	t.Cleanup(func() { _ = d.DeleteTask(taskID) })

	plain, err := d.CreateConversation("auto", "unbound conversation", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(plain.ID) })
	if plain.TaskID != nil {
		t.Fatalf("a chat-page conversation must not be bound to a task: %+v", plain.TaskID)
	}
	bound, err := d.CreateTaskConversation("auto", "bound conversation", taskID, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.DeleteConversation(bound.ID) })
	if bound.TaskID == nil || *bound.TaskID != taskID {
		t.Fatalf("bound conversation = %+v", bound.TaskID)
	}
	loaded, err := d.GetConversation(bound.ID)
	if err != nil || loaded.TaskID == nil || *loaded.TaskID != taskID {
		t.Fatalf("GetConversation lost the task binding: %+v %v", loaded, err)
	}
	listed, err := d.ListConversations()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range listed {
		if c.ID == bound.ID {
			found = c.TaskID != nil && *c.TaskID == taskID
		}
	}
	if !found {
		t.Fatal("ListConversations lost the task binding")
	}
	if err := d.DeleteTask(taskID); err != nil {
		t.Fatal(err)
	}
	loaded, err = d.GetConversation(bound.ID)
	if err != nil || loaded == nil || loaded.TaskID != nil {
		t.Fatalf("deleting the task must clear the binding and keep the conversation: %+v %v", loaded, err)
	}
}
