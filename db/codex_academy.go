package db

import (
	"context"
	"time"
)

// CodexAcademyAgentKey reserves a non-chat conversation as a one-use target
// scope. A persisted pin alone never authorizes this scope: the DB instance
// that created it must still hold the live, bounded lease below. Restarted or
// detached processes start with no lease and fail closed even after a crash.
const CodexAcademyAgentKey = "__codex_academy_live"

func (d *DB) CreateCodexAcademyConversation(ctx context.Context) (*Conversation, func() error, error) {
	deadline, ok := ctx.Deadline()
	if !ok || ctx.Err() != nil || time.Until(deadline) <= 0 || time.Until(deadline) > 4*time.Minute {
		return nil, nil, ErrTaskPolicy
	}
	c, err := d.CreateConversationGated(CodexAcademyAgentKey, "Codex: approved PortSwigger Academy live test", nil, true)
	if err != nil {
		return nil, nil, err
	}
	d.academyLeases.Store(c.ID, ctx)
	return c, func() error {
		// Revoke in memory before storage access. A DB outage must not leave the
		// retained pin usable in this process, even if row deletion fails.
		d.academyLeases.Delete(c.ID)
		return d.DeleteConversation(c.ID)
	}, nil
}

func (d *DB) academyLeaseCurrent(id int64) bool {
	value, ok := d.academyLeases.Load(id)
	if !ok {
		return false
	}
	ctx, ok := value.(context.Context)
	return ok && ctx.Err() == nil
}
