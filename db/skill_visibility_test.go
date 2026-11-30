package db

import (
	"slices"
	"testing"
)

// builtinAgentIDs returns the ids of the built-in agents named by key.
func builtinAgentIDs(t *testing.T, d *DB, keys ...string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	for _, key := range keys {
		var id int64
		if err := d.QueryRow(`SELECT id FROM agents WHERE key=$1 AND builtin`, key).Scan(&id); err != nil {
			t.Fatalf("built-in agent %q: %v", key, err)
		}
		out[key] = id
	}
	return out
}

// reopen runs the startup seed of the schema the way a restart does.
func reopen(t *testing.T, dsn string) {
	t.Helper()
	d, err := Open(dsn)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	_ = d.Close()
}

// sortedIDs returns the ids of `keys` in ascending order, to compare with SkillAgents.
func sortedIDs(ids map[string]int64, keys ...string) []int64 {
	out := make([]int64, 0, len(keys))
	for _, key := range keys {
		out = append(out, ids[key])
	}
	slices.Sort(out)
	return out
}

// Every opening seeds each built-in default skill for exactly the agents the table names.
func TestOpenSeedsBuiltinSkillDefaults(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })

	// Unpacking the firmware is the first step of a firmware audit: the execution agents have to know the skill exists.
	if got := builtinSkillVisibility["firmware-extract"]; !slices.Equal(got, []string{"auto", "pentest", "worker"}) {
		t.Fatalf("firmware-extract is seeded for %v, want the execution agents", got)
	}

	ids := builtinAgentIDs(t, d, "auto", "pentest", "worker", "planner", "mainagent")
	for skill := range builtinSkillVisibility {
		if _, err := d.Exec(`DELETE FROM agent_skill_visibility WHERE skill_name=$1`, skill); err != nil {
			t.Fatalf("clear the rows of %s: %v", skill, err)
		}
	}
	reopen(t, dsn)

	for skill, keys := range builtinSkillVisibility {
		agents, err := d.SkillAgents(skill)
		if err != nil {
			t.Fatalf("agents of %s: %v", skill, err)
		}
		slices.Sort(agents)
		if !slices.Equal(agents, sortedIDs(ids, keys...)) {
			t.Fatalf("%s is visible to agents %v after a fresh start, want exactly %v (%v)", skill, agents, keys, sortedIDs(ids, keys...))
		}
	}
}

// A skill the user turns off for an agent stays off. The startup seed inserts a built-in
// default wherever no row exists, so "off" has to be written down, not deleted.
func TestSkillTurnedOffStaysOffAcrossReopen(t *testing.T) {
	dsn := testDSN(t)
	d, err := Open(dsn)
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	worker := builtinAgentIDs(t, d, "worker")["worker"]
	before, err := d.AgentSkillNames(worker)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.SetAgentSkillVisibility(worker, before); err != nil {
			t.Errorf("restore the skills of the worker: %v", err)
		}
	})
	const skill = "rea-reverse"
	if !slices.Contains(before, skill) {
		t.Fatalf("the worker does not see %s by default: %v", skill, before)
	}
	off := func(step string) {
		t.Helper()
		names, err := d.AgentSkillNames(worker)
		if err != nil {
			t.Fatal(err)
		}
		agents, err := d.SkillAgents(skill)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(names, skill) || slices.Contains(agents, worker) {
			t.Fatalf("after %s and a restart the worker sees %s again (skills %v)", step, skill, names)
		}
	}

	// The per-skill switch.
	if err := d.ToggleSkillVisibility(worker, skill, false); err != nil {
		t.Fatal(err)
	}
	reopen(t, dsn)
	off("the switch was turned off")

	// Saving the agent with the skill left out of its list.
	kept := slices.DeleteFunc(slices.Clone(before), func(name string) bool { return name == skill })
	if err := d.SetAgentSkillVisibility(worker, kept); err != nil {
		t.Fatal(err)
	}
	reopen(t, dsn)
	off("the agent was saved without it")

	// And back on again.
	if err := d.ToggleSkillVisibility(worker, skill, true); err != nil {
		t.Fatal(err)
	}
	reopen(t, dsn)
	names, err := d.AgentSkillNames(worker)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, before) {
		t.Fatalf("after turning it back on and a restart the worker sees %v, want %v", names, before)
	}
}
