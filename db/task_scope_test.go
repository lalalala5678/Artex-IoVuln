package db

import (
	"slices"
	"testing"
)

// TestStripHostPort covers the ip:port / [ipv6]:port stripping used by the
// ip/cidr scope path so a target like "10.0.188.136:3000" no longer 404s.
func TestStripHostPort(t *testing.T) {
	cases := []struct{ in, want string }{
		{"10.0.188.136:3000", "10.0.188.136"},       // the reported IP case
		{"10.0.188.136", "10.0.188.136"},            // bare IPv4 unchanged
		{"[2001:db8::1]:8080", "2001:db8::1"},       // bracketed IPv6 + port
		{"2001:db8::1", "2001:db8::1"},              // bare IPv6 unchanged (has colons)
		{" 1.2.3.4:80 ", "1.2.3.4"},                 // trims surrounding space
		{"example.com:443", "example.com"},          // domain + port → bare host
		{"api.example.com:8080", "api.example.com"}, // subdomain + port
		{"example.com", "example.com"},              // bare domain unchanged
	}
	for _, c := range cases {
		if got := stripHostPort(c.in); got != c.want {
			t.Errorf("stripHostPort(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

// TestTaskTrafficHosts 流量标签页按任务登记的靶机收窄：本任务与直接来源任务的 kind='device'
// 行（host(net)），小写、去重、排序；别的 kind 与无关任务的靶机不算。
func TestTaskTrafficHosts(t *testing.T) {
	d, components, _ := testSetup(t)
	defer d.Close()
	task, err := d.CreateTask("traffic hosts", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	source, err := d.CreateTask("traffic hosts source", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(source.ID)
	if _, err := d.Exec(`INSERT INTO task_relations(task_id,source_task_id) VALUES($1,$2)`, task.ID, source.ID); err != nil {
		t.Fatal(err)
	}
	unrelated, err := d.CreateTask("traffic hosts unrelated", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(unrelated.ID)
	for _, scope := range []struct {
		task        int64
		kind, value string
	}{
		{task.ID, "device", "192.0.2.10 RP09"},
		{task.ID, "ip", "198.51.100.7"}, // 非 device 的范围不算
		{source.ID, "device", "2001:DB8::1"},
		{source.ID, "device", "192.0.2.10"},     // 与本任务重复 → 去重
		{unrelated.ID, "device", "203.0.113.5"}, // 无关任务的靶机
	} {
		if _, err := components.AddAgentScope(scope.task, scope.kind, scope.value, "test", "manual"); err != nil {
			t.Fatalf("%s %s: %v", scope.kind, scope.value, err)
		}
	}
	if got, err := d.TaskTrafficHosts(task.ID); err != nil || !slices.Equal(got, []string{"192.0.2.10", "2001:db8::1"}) {
		t.Fatalf("task traffic hosts: %v %v", got, err)
	}
	if got, err := d.TaskTrafficHosts(unrelated.ID); err != nil || !slices.Equal(got, []string{"203.0.113.5"}) {
		t.Fatalf("unrelated task traffic hosts: %v %v", got, err)
	}
}
