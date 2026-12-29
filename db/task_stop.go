package db

import (
	"database/sql"
	"errors"
	"strconv"
	"time"
)

const EndReasonOperatorStop = "operator_stop"

// TaskStopState retains the original result of an already finished run.
type TaskStopState struct {
	Status      string
	CompletedAt *time.Time
}

// StopTask locks the same row as deadline settlement and normal completion.
// The first terminal outcome wins. Even the updated_at stamp stays unchanged
// when a client retries a Stop whose reply was lost.
func (d *DB) StopTask(id int64) (TaskStopState, error) {
	tx, err := d.Begin()
	if err != nil {
		return TaskStopState{}, err
	}
	defer tx.Rollback()
	var expID int64
	var status string
	var ended *time.Time
	var stopped bool
	err = tx.QueryRow(`SELECT exploration_id, status, completed_at, external_stop FROM tasks
		WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, id).Scan(&expID, &status, &ended, &stopped)
	if errors.Is(err, sql.ErrNoRows) {
		return TaskStopState{}, ErrTaskNotFound
	}
	if err != nil {
		return TaskStopState{}, err
	}
	if stopped {
		return TaskStopState{Status: status, CompletedAt: ended}, nil
	}
	// A Run outcome and permission for follow-up work are independent.
	// Preserve completed_at and end_reason when completion won the lock.
	if !IsTerminal(status) {
		status = "stopped"
		if err := tx.QueryRow(`UPDATE tasks SET status='stopped', end_reason=$2, completed_at=now(),
            external_stop=true,stop_cleanup_pending=true,paused=false, paused_at=NULL, queued=false, queued_at=NULL, queue_mode=''
            WHERE id=$1 RETURNING completed_at`, id, EndReasonOperatorStop).Scan(&ended); err != nil {
			return TaskStopState{}, err
		}
	} else if _, err := tx.Exec(`UPDATE tasks SET external_stop=true,stop_cleanup_pending=true,paused=false,paused_at=NULL,
        queued=false,queued_at=NULL,queue_mode='' WHERE id=$1`, id); err != nil {
		return TaskStopState{}, err
	}
	// Invalidate outstanding leases in the same commit as the stop. A
	// concurrent completion either committed first (and no longer matches)
	// or loses its claim. Never delete the transcript or change a result.
	if _, err := tx.Exec(`UPDATE exploration_nodes
		SET state='stopped', completed_at=now(), unclaim_token=NULL, content_version=content_version+1
		WHERE exploration_id=$1 AND kind='intent' AND state IN ('open','running','paused')`, expID); err != nil {
		return TaskStopState{}, err
	}
	if _, err := tx.Exec(`WITH interrupted AS (
		UPDATE finding_retests r SET status='stopped', error=$2, finished_at=now()
		FROM findings f WHERE f.task_id=$1 AND f.id=r.finding_id AND r.status IN ('pending','running')
		RETURNING r.conversation_id)
		UPDATE tasks SET stop_cleanup_retests=ARRAY(SELECT conversation_id FROM interrupted WHERE conversation_id IS NOT NULL)
		WHERE id=$1`, id, EndReasonOperatorStop); err != nil {
		return TaskStopState{}, err
	}
	// Requests still waiting for approval were never executed. An allow
	// with no saved result is different: its effect is unknown. A delayed
	// callback must not convert either state to success.
	taskID := strconv.FormatInt(id, 10)
	if _, err := tx.Exec(`UPDATE intercept_pending
		SET status='denied', decided_by='system', decided_at=now(),
			audit=audit || '{"effective_action":"deny","decision_reason":"operator_stop","execution_status":"not_executed"}'::jsonb
		WHERE task_id=$1 AND status='pending' AND decided_by <> 'turbo'`, taskID); err != nil {
		return TaskStopState{}, err
	}
	if _, err := tx.Exec(`UPDATE intercept_pending
		SET audit=audit || '{"execution_status":"unknown"}'::jsonb
		WHERE task_id=$1 AND decided_by <> 'turbo' AND audit->>'execution_status'='awaiting_result'`, taskID); err != nil {
		return TaskStopState{}, err
	}
	return TaskStopState{Status: status, CompletedAt: ended}, tx.Commit()
}

// ConfirmTaskStop only acknowledges cleanup; it cannot change the run outcome.
func (d *DB) ConfirmTaskStop(id int64) error {
	_, err := d.Exec(`UPDATE tasks SET stop_cleanup_pending=false, stop_cleanup_retests='{}'
		WHERE id=$1 AND external_stop AND stop_cleanup_pending`, id)
	return err
}

// StoppedRetestConversations returns only the children interrupted by this
// stop. The same set is available after a restart for a cleanup retry.
func (d *DB) StoppedRetestConversations(taskID int64) ([]int64, error) {
	rows, err := d.Query(`SELECT unnest(stop_cleanup_retests) FROM tasks WHERE id=$1 AND stop_cleanup_pending`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// TaskStopped reads the durable barrier without hydrating the task's data.
func (d *DB) TaskStopped(id int64) (bool, error) {
	var stopped bool
	err := d.QueryRow("SELECT status='stopped' OR external_stop FROM tasks WHERE id=$1 AND deleted_at IS NULL", id).Scan(&stopped)
	return stopped, err
}
