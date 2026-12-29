package server

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/sandbox"
	"github.com/Autumn-27/artex/sidequestion"
)

var operatorStop = agent.Causef(db.EndReasonOperatorStop, "Stopped by operator",
	"The operator stopped the task. Unconfirmed outcomes are unknown; do not retry.")

// Serialize Stop with FIFO promotion and all admissions, then with the
// manager's terminal writers. Never revive a stopped run, even on cleanup
// failure. A repeated request can finish cleanup without rewriting history.
func (s *Server) stopTask(t *Task) (taskControlResult, error) {
	out := taskControlResult{ID: t.ID, StopReason: db.EndReasonOperatorStop}
	unlock, err := s.lockTaskControl(t, "stop")
	if err != nil {
		return taskControlResult{}, err
	}
	defer unlock()
	lifecycle := t.lifecycleSnapshot()
	out.Status = lifecycle.Status
	if lifecycle.ExternalStop && !lifecycle.StopCleanupPending && !t.mirroredStopCleanupOwed() {
		return out, nil
	}
	id, err := strconv.ParseInt(t.ID, 10, 64)
	if err != nil {
		return taskControlResult{}, err
	}
	if err := s.m.applyTaskStop(t, id); err != nil {
		return taskControlResult{}, err
	}
	out.Status = t.lifecycleSnapshot().Status
	s.engine.stopExecution(t.ID)
	t.fingerprintCancels.Range(func(key, _ any) bool {
		(*key.(*context.CancelFunc))()
		return true
	})
	s.cancelTaskChat(t.ID, operatorStop)
	s.stopTaskTriggers(id)
	if s.side != nil {
		s.side.commands.Lock()
		s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.TaskID == id })
		s.side.commands.Unlock()
	}
	children, err := s.m.pg.StoppedRetestConversations(id)
	for _, child := range children {
		s.cancelTaskChat(s.convBusyKey(child), operatorStop)
	}
	err = errors.Join(err, s.cleanupStopOwner(t.ID))
	for _, child := range children {
		err = errors.Join(err, s.cleanupStopOwner("retest-"+i64s(child)))
	}
	if err == nil {
		err = s.m.pg.ConfirmTaskStop(id)
	}
	if err != nil {
		return taskControlResult{}, fmt.Errorf("task stopped; retry Stop to finish cleanup: %w", err)
	}
	t.supersedeMirroredStopCleanup()
	t.localPauseIncomplete = false
	t.updateLifecycle(func(state *taskLifecycleState) { state.StopCleanupPending = false })
	s.m.notifyTerminal(t.ID)
	go s.reconcileConcurrency()
	return out, nil
}

func (m *Manager) applyTaskStop(t *Task, id int64) error {
	m.taskStateMu.Lock()
	defer m.taskStateMu.Unlock()
	result, err := m.pg.StopTask(id)
	if err != nil {
		return err
	}
	t.updateLifecycle(func(state *taskLifecycleState) {
		state.Status = result.Status
		state.ExternalStop = true
		state.StopCleanupPending = true
		state.CompletedAt = unixOrZero(result.CompletedAt)
		state.Paused, state.Queued = false, false
		state.QueuedAt, state.QueueMode = 0, ""
	})
	return nil
}

// Unlike Pause, Stop also cancels the long-lived loops (including the
// independent deadline coordinator). Do not wait on them under concMu.
func (e *Engine) stopExecution(id string) {
	e.paused.Store(id, true)
	e.cancelExec(id, operatorStop)
	e.runtimeMu.Lock()
	if rt := e.runtimes[id]; rt != nil {
		rt.cancel(operatorStop)
	}
	e.runtimeMu.Unlock()
}

func (s *Server) cleanupStopOwner(id string) error {
	var err error
	if s.browser != nil {
		err = s.browser.stopForTask(id)
	}
	if s.engine.sandboxMode == sandbox.ModeRequired {
		return errors.Join(err, s.engine.killSandboxTask(id))
	}
	if child, ok := parseRetestTaskID(id); ok {
		// Local chat workers use sessions/conv-N, not tasks/retest-N.
		return errors.Join(err, s.engine.killLocalOwner("sessions", s.convBusyKey(child)))
	}
	return errors.Join(err, s.engine.killLocalTask(id))
}

// A trigger may outlive its originating worker, and the shared browser
// deliberately survives ordinary task completion. Both need a fresh check.
func (m *Manager) taskStopBlocked(id string) bool {
	if m.operatorStopped(id) {
		return true
	}
	n, err := strconv.ParseInt(id, 10, 64)
	if err != nil || n <= 0 || m.pg == nil {
		return false // non-task identities have their own scope
	}
	stopped, err := m.pg.TaskStopped(n)
	return err != nil || stopped
}

func (s *Server) retestSourceBlocked(r *db.FindingRetest) bool {
	if r.Status == "stopped" && r.Error == db.EndReasonOperatorStop {
		return true
	}
	f, err := s.m.pg.GetFinding(r.FindingID)
	return err != nil || f == nil || f.TaskID != nil && s.m.taskStopBlocked(i64s(*f.TaskID))
}

// A queued event carries attribution, not an authorization. Both a durable
// Stop and a change to the source program's policy veto the event.
func (s *Server) checkTriggerSource(ctx context.Context, id int64) error {
	if id <= 0 || s.m.pg == nil {
		return db.ErrTaskPolicy
	}
	if s.m.taskStopBlocked(i64s(id)) {
		return operatorStop
	}
	return s.m.pg.CheckTaskPolicy(ctx, id)
}

func (s *Server) checkTriggerSources(ctx context.Context, ids []int64) error {
	for _, id := range ids {
		if err := s.checkTriggerSource(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) triggerSourcesBlocked(ids []int64) bool {
	return s.checkTriggerSources(context.Background(), ids) != nil
}

// Stop or revocation can race with the queue pump after it has dequeued a
// merged batch. Only before the first turn can the inputs be separated;
// after dispatch, cancel a shared turn as a unit and never replay it.
func (s *Server) filterStoppedFires(item triggeredRun) (triggeredRun, bool) {
	if len(item.mergedFires) == 0 {
		return item, !s.triggerSourcesBlocked(item.sourceTaskIDs)
	}
	blocked := make(map[int64]bool)
	for _, id := range item.sourceTaskIDs {
		if s.checkTriggerSource(context.Background(), id) != nil {
			blocked[id] = true
		}
	}
	if len(blocked) == 0 {
		return item, true
	}
	var kept []triggeredRun
	for _, fire := range item.mergedFires {
		if !blocked[fire.taskID] {
			kept = append(kept, fire)
		}
	}
	if len(kept) == 0 {
		return triggeredRun{}, false
	}
	filtered := mergeAllRuns(kept)
	filtered.targetGate = item.targetGate // pruning must never relax the gate
	return filtered, true
}

func (s *Server) stopTaskTriggers(id int64) {
	// Drop individual entries before merge so unrelated work stays queued.
	s.queueMu.Lock()
	for agentKey, queue := range s.triggerQ {
		s.triggerQ[agentKey] = slices.DeleteFunc(queue, func(run triggeredRun) bool {
			return run.taskID == id || slices.Contains(run.sourceTaskIDs, id)
		})
	}
	s.queueMu.Unlock()
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	for key, owners := range s.chatSources {
		if slices.Contains(owners, id) && s.chatCancel[key] != nil {
			s.chatCancel[key](operatorStop)
		}
	}
}

func (m *Manager) operatorStopped(id string) bool {
	task, ok := m.Task(id)
	return ok && task.lifecycleSnapshot().ExternalStop
}
