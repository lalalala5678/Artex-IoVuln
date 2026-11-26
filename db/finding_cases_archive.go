package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// findingArchiveCaseQuery selects the finding cases a task owns: the case row points at the
// task, it was created there, or it has a member among the task's findings. $1 is the task id.
const findingArchiveCaseQuery = `SELECT c.id FROM finding_cases c
WHERE c.task_id=$1 OR c.origin_task_id=$1
   OR c.id IN (SELECT m.case_id FROM finding_case_members m JOIN findings f ON f.id=m.finding_id WHERE f.task_id=$1)`

// findingArchiveTables are the tables a task's finding-case structure lives in, in the order the
// restore inserts them (foreign keys first).
var findingArchiveTables = []string{
	"finding_cases", "finding_case_members", "finding_case_events",
	"finding_case_suggestions", "finding_case_suggestion_members", "finding_case_blocks",
}

// deleteFindingCasesTx removes a task's finding-case structure from the hot store when the task
// is archived; the package holds it from then on. Members go first: the member table has no
// cascading foreign key to the case.
func deleteFindingCasesTx(tx *sql.Tx, taskID int64) error {
	for _, statement := range []string{
		`DELETE FROM finding_case_members WHERE case_id IN (` + findingArchiveCaseQuery + `)`,
		`DELETE FROM finding_case_events WHERE case_id IN (` + findingArchiveCaseQuery + `)`,
		`DELETE FROM finding_cases WHERE id IN (` + findingArchiveCaseQuery + `)`,
	} {
		if _, err := tx.Exec(statement, taskID); err != nil {
			return err
		}
	}
	return nil
}

// restoreFindingCasesTx puts a task's finding cases back once its findings are there again: the
// cases, which findings belong to them, the case history, pending merge suggestions and the
// pairs a person kept apart. All of it travels in the package with the findings, original ids
// included, so nothing is remapped.
//
// A package written by RuoJi6/ARTEX carries none of it (see rebuildFindingCasesFromParentArchive).
// Returns warnings for what could not be brought back as it was.
func restoreFindingCasesTx(tx *sql.Tx, taskID int64, tables map[string]json.RawMessage, archivedAt sql.NullTime) ([]string, error) {
	if tables["finding_cases"] == nil {
		return rebuildFindingCasesFromParentArchive(tx, taskID, archivedAt)
	}
	for _, table := range findingArchiveTables {
		if err := insertArchiveRows(tx, table, tables[table]); err != nil {
			return nil, fmt.Errorf("restore %s: %w", table, err)
		}
	}
	return nil, nil
}

// rebuildFindingCasesFromParentArchive restores the case membership of a task whose package
// RuoJi6/ARTEX wrote. That release archived the findings but not the finding cases: deleting
// the findings left every case of the task inactive without members, which is what a restore
// brought back — the findings, and beside them an empty folder.
//
// The database still records what the package lacks. The member trigger wrote a "member_deleted"
// event for every member the archive took away, in the transaction that archived the task —
// PostgreSQL' now() is the transaction start time, so those events carry exactly the archive's
// archived_at, unlike any event a person's own detach produced. The membership is rebuilt from
// them, the case is activated again when it has two members or more, and the archive's own
// events are removed from the case history. A case without such events was already empty when
// the task was archived and stays as it is.
func rebuildFindingCasesFromParentArchive(tx *sql.Tx, taskID int64, archivedAt sql.NullTime) ([]string, error) {
	warnings := []string{}
	if !archivedAt.Valid {
		return warnings, nil
	}
	rows, err := tx.Query(`SELECT c.id,c.title FROM finding_cases c
WHERE c.id IN (`+findingArchiveCaseQuery+`) AND NOT c.active ORDER BY c.id`, taskID)
	if err != nil {
		return nil, err
	}
	type emptyCase struct {
		id    int64
		title string
	}
	empty := []emptyCase{}
	for rows.Next() {
		var c emptyCase
		if err := rows.Scan(&c.id, &c.title); err != nil {
			rows.Close()
			return nil, err
		}
		empty = append(empty, c)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, c := range empty {
		// The member ids as JSON text: database/sql hands an array over as text.
		var archivedJSON string
		if err := tx.QueryRow(`SELECT coalesce(json_agg(DISTINCT (member.value #>> '{}')::bigint ORDER BY (member.value #>> '{}')::bigint)::text,'[]')
FROM finding_case_events e
CROSS JOIN LATERAL jsonb_array_elements(e.finding_ids) AS member(value)
WHERE e.case_id=$1 AND e.action='member_deleted' AND e.actor='system' AND e.created_at=$2`, c.id, archivedAt.Time).Scan(&archivedJSON); err != nil {
			return nil, err
		}
		archived := []int64{}
		if err := json.Unmarshal([]byte(archivedJSON), &archived); err != nil {
			return nil, fmt.Errorf("case %d: archived members %q: %w", c.id, archivedJSON, err)
		}
		if len(archived) == 0 {
			continue
		}
		// Only findings the package brought back can be members again.
		if _, err := tx.Exec(`INSERT INTO finding_case_members(finding_id,case_id)
SELECT f.id,$1 FROM unnest($2::bigint[]) AS archived(id)
JOIN findings f ON f.id=archived.id AND f.task_id=$3
ON CONFLICT (finding_id) DO NOTHING`, c.id, archived, taskID); err != nil {
			return nil, err
		}
		var members int
		if err := tx.QueryRow(`SELECT count(*) FROM finding_case_members WHERE case_id=$1`, c.id).Scan(&members); err != nil {
			return nil, err
		}
		// A case is a folder of two or more findings; below that it stays retired.
		if _, err := tx.Exec(`UPDATE finding_cases SET active=$2 WHERE id=$1`, c.id, members >= 2); err != nil {
			return nil, err
		}
		if _, err := tx.Exec(`DELETE FROM finding_case_events
WHERE case_id=$1 AND action='member_deleted' AND actor='system' AND created_at=$2`, c.id, archivedAt.Time); err != nil {
			return nil, err
		}
		if members < len(archived) {
			warnings = append(warnings, fmt.Sprintf("归档由 RuoJi6/ARTEX 写出，不含漏洞案例：《%s》归档时有 %d 个成员，恢复后找回 %d 个", c.title, len(archived), members))
		}
	}
	return warnings, nil
}
