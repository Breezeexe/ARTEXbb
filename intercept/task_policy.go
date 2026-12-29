package intercept

import (
	"context"
	"strconv"

	"github.com/Autumn-27/artex/db"
)

// TaskPolicyCheck captures only the persisted identity, never an allow bit.
func (i *Interceptor) TaskPolicyCheck(taskID string) func(context.Context) error {
	id, err := strconv.ParseInt(taskID, 10, 64)
	return func(ctx context.Context) error {
		if i == nil || err != nil || id <= 0 {
			return db.ErrTaskPolicy
		}
		return i.db.CheckTaskPolicy(ctx, id)
	}
}

func (s TargetScope) CheckPolicy(ctx context.Context) error {
	if s.PolicyCheck == nil {
		return nil
	}
	return s.PolicyCheck(ctx)
}

func (i *Interceptor) checkApprovalPolicy(ref db.TargetScopeRef) error {
	if ref.TaskID != 0 {
		return i.db.CheckTaskPolicy(context.Background(), ref.TaskID)
	}
	return i.db.CheckConversationPolicy(context.Background(), ref.ConversationID)
}
