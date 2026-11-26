package db

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// restoreFindingRetestsTx puts the retest history of a task's findings back: every retest with
// its verdict, notes and evidence, and the recordings made during it — their rows; the video
// files are in the task's workspace, which the package carries as files. Deleting the findings
// at archive time removed these rows through the foreign keys, which is all the compaction has
// to do.
//
// A retest or recording that had not finished when the task was archived has nothing running
// for it any more, exactly like after a restart, and is closed the same way. Returns warnings
// for what could not be brought back as it was.
func restoreFindingRetestsTx(tx *sql.Tx, taskID int64, tables map[string]json.RawMessage) ([]string, error) {
	warnings := []string{}
	retests, err := decodeArchiveRows(tables["finding_retests"])
	if err != nil {
		return nil, err
	}
	for _, row := range retests {
		// The conversation a retest ran in is not part of the package; keep the link only
		// while the conversation still exists.
		conversationID, ok := jsonInt64(row["conversation_id"])
		if !ok || conversationID <= 0 {
			continue
		}
		var exists bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM conversations WHERE id=$1)`, conversationID).Scan(&exists); err != nil {
			return nil, err
		}
		if !exists {
			row["conversation_id"] = nil
			warnings = append(warnings, fmt.Sprintf("复测会话 %d 已删除，复测记录恢复为不带会话", conversationID))
		}
	}
	if len(retests) > 0 {
		raw, err := json.Marshal(retests)
		if err != nil {
			return nil, err
		}
		if err := insertArchiveRows(tx, "finding_retests", raw); err != nil {
			return nil, fmt.Errorf("restore finding_retests: %w", err)
		}
	}
	if err := insertArchiveRows(tx, "finding_retest_recordings", tables["finding_retest_recordings"]); err != nil {
		return nil, fmt.Errorf("restore finding_retest_recordings: %w", err)
	}
	if _, err := tx.Exec(`UPDATE finding_retests SET status='stopped', error='任务归档时复测未结束，请重新发起', finished_at=now()
WHERE status IN ('pending','running') AND finding_id IN (SELECT id FROM findings WHERE task_id=$1)`, taskID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`UPDATE finding_retest_recordings SET status='interrupted', error='任务归档时录制未结束', finished_at=now()
WHERE status IN ('starting','recording','stopping') AND task_id=$1`, taskID); err != nil {
		return nil, err
	}
	return warnings, nil
}
