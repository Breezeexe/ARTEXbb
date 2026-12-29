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
		if i == nil || i.db == nil || err != nil || id <= 0 {
			return db.ErrTaskPolicy
		}
		return i.db.CheckTaskPolicy(ctx, id)
	}
}

func (s TargetScope) CheckPolicy(ctx context.Context) error {
	// A storage or callback error may contain a DSN. Only a fixed reason
	// is suitable for a refusal returned to a tool or the operator.
	if s.PolicyCheck != nil && s.PolicyCheck(ctx) != nil {
		return db.ErrTaskPolicy
	}
	return nil
}

func (i *Interceptor) checkApprovalPolicy(ref db.TargetScopeRef) error {
	if ref.TaskID != 0 {
		return i.db.CheckTaskPolicy(context.Background(), ref.TaskID)
	}
	return i.db.CheckConversationPolicy(context.Background(), ref.ConversationID)
}
