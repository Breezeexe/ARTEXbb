package intercept

import (
	"context"
	"net/netip"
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

// Program scope is an upper bound even when prompts are disabled or a stored
// exemption/pin names a destination. Re-read the exact revision on every use.
func (i *Interceptor) checkProgramTarget(ctx context.Context, s TargetScope, host string, ips []string) error {
	if i == nil || i.db == nil {
		return nil
	}
	parsed := make([]netip.Addr, 0, len(ips))
	for _, raw := range ips {
		if ip, err := netip.ParseAddr(raw); err == nil {
			parsed = append(parsed, ip)
		} else if prefix, err := netip.ParsePrefix(raw); err == nil && prefix.String() == host {
			// A declared scan range is checked as a whole by the program evaluator.
		} else {
			return db.ErrTaskPolicy
		}
	}
	if s.TaskID != "" {
		id, err := strconv.ParseInt(s.TaskID, 10, 64)
		if err != nil {
			return db.ErrTaskPolicy
		}
		return i.db.CheckTaskProgramTarget(ctx, id, host, parsed)
	}
	if s.ConversationID > 0 {
		return i.db.CheckConversationProgramTarget(ctx, s.ConversationID, host, parsed)
	}
	return nil
}
