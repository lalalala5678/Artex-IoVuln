package agent

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestTaskComponentSharingLiveToolPolicy(t *testing.T) {
	d := testDB(t)
	defer d.Close()
	task, err := d.CreateTask("tool sharing", "goal", nil, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer d.DeleteTask(task.ID)
	components := d.Components()
	company, _, err := d.Companies().UpsertCompany(fmt.Sprintf("sharing-tool-%d", task.ID), "")
	if err != nil {
		t.Fatal(err)
	}
	defer d.Companies().DeleteCompany(company)
	name := fmt.Sprintf("sharing-tool-%d.web", task.ID)
	_, _, created, err := components.UpsertComponents(nil, []db.ComponentInput{{Type: "web", Name: name}})
	if err != nil || len(created) != 1 {
		t.Fatalf("seed component %s: %v %v", name, created, err)
	}
	foreign := created[0]
	defer components.DeleteByIDs([]int64{foreign})
	if _, err = d.Exec(`UPDATE components SET company_id=$2 WHERE id=$1`, foreign, company); err != nil {
		t.Fatal(err)
	}
	tools := NewToolSet(d.Exploration(task.ExplorationID), "planner")
	tools.SetTaskID(task.ID)
	tools.SetComponentStore(components, d.Companies())
	idJSON, _ := json.Marshal(foreign)
	intent := intentItem{Summary: "reference foreign target", ComponentIDs: []json.RawMessage{idJSON, idJSON}}
	if _, err := tools.addOneIntent(intent); err == nil {
		t.Fatal("foreign intent should fail while sharing off")
	}
	query := fmt.Sprintf(`{"id":%d}`, foreign)
	if got := callReadJSON(t, tools.listComponents(), query); strings.Contains(fmt.Sprint(got), name) {
		t.Fatalf("foreign component leaked: %v", got)
	}
	for _, enabled := range []bool{true, false} {
		if _, err := d.UpdateTask(task.ID, db.TaskPatch{ShareGlobalComponents: &enabled}); err != nil {
			t.Fatal(err)
		}
		got := callReadJSON(t, tools.listComponents(), query)
		visible := strings.Contains(fmt.Sprint(got), name)
		if visible != enabled {
			t.Fatalf("live list_components enabled=%v result=%v", enabled, got)
		}
		companies, err := d.Companies().ListCompaniesForTask(task.ID)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, c := range companies {
			if c.ID == company {
				found = true
			}
		}
		if found != enabled {
			t.Fatalf("live company policy enabled=%v found=%v", enabled, found)
		}
	}
	enabled := true
	if _, err := d.UpdateTask(task.ID, db.TaskPatch{ShareGlobalComponents: &enabled}); err != nil {
		t.Fatal(err)
	}
	if _, err := tools.addOneIntent(intent); err != nil {
		t.Fatalf("explicit opt-in should allow target and duplicate IDs: %v", err)
	}
}
