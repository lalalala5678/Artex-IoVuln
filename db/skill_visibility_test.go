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
