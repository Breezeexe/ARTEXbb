package db

import "errors"

// ProgramContractVersion identifies the reference format, not a policy revision.
const ProgramContractVersion = 1

const (
	ProgramPolicyDraft    = "draft"
	ProgramPolicyApproved = "approved"
	ProgramPolicyRevoked  = "revoked"
)

// ProgramPolicyRef describes one stored revision, not an approval request.
// Status must come from the trusted policy history, never from a task payload.
type ProgramPolicyRef struct {
	Version         int    `json:"version"`
	CompanyID       int64  `json:"company_id"`
	PolicyVersionID int64  `json:"policy_version_id"`
	Status          string `json:"status"`
}

func (p ProgramPolicyRef) Validate() error {
	if p.Version != ProgramContractVersion || p.CompanyID <= 0 || p.PolicyVersionID <= 0 {
		return errors.New("invalid program policy reference")
	}
	switch p.Status {
	case ProgramPolicyDraft, ProgramPolicyApproved, ProgramPolicyRevoked:
		return nil
	default:
		return errors.New("unknown program policy status")
	}
}

// CanTransitionTo checks the lifecycle only. It does not authorize the actor.
func (p ProgramPolicyRef) CanTransitionTo(status string) bool {
	return p.Validate() == nil &&
		((p.Status == ProgramPolicyDraft && status == ProgramPolicyApproved) ||
			(p.Status == ProgramPolicyApproved && status == ProgramPolicyRevoked))
}

// AutonomousRunRef is the ownership projection of a persisted run.
// It is not a task creation DTO and does not enable a new task mode.
type AutonomousRunRef struct {
	Version         int   `json:"version"`
	TaskID          int64 `json:"task_id"`
	CompanyID       int64 `json:"company_id"`
	PolicyVersionID int64 `json:"policy_version_id"`
}

func (r AutonomousRunRef) valid() bool {
	return r.Version == ProgramContractVersion && r.TaskID > 0 && r.CompanyID > 0 && r.PolicyVersionID > 0
}

// ValidateBinding takes the legacy Task.CompanyIDs separately so even a
// singleton list cannot supply or override tasks.company_id.
func (r AutonomousRunRef) ValidateBinding(policy ProgramPolicyRef, legacyCompanyIDs []int64) error {
	if !r.valid() || len(legacyCompanyIDs) != 0 {
		return errors.New("autonomous run requires one explicit owner and no legacy company list")
	}
	if err := policy.Validate(); err != nil {
		return err
	}
	if r.CompanyID != policy.CompanyID || r.PolicyVersionID != policy.PolicyVersionID {
		return errors.New("run and policy ownership keys differ")
	}
	if policy.Status != ProgramPolicyApproved {
		return errors.New("run requires an approved policy revision")
	}
	return nil
}

// ProgramRecordRef is the common provenance of a run record, not its payload.
// In particular, findings derive company_id from task_id, never from an asset.
type ProgramRecordRef struct {
	Version         int    `json:"version"`
	Kind            string `json:"kind"`
	TaskID          int64  `json:"task_id"`
	PolicyVersionID int64  `json:"policy_version_id"`
}

// ValidateFor checks attribution only. Revocation does not invalidate history.
func (ref ProgramRecordRef) ValidateFor(run AutonomousRunRef) error {
	if !run.valid() || ref.Version != ProgramContractVersion ||
		ref.TaskID != run.TaskID || ref.PolicyVersionID != run.PolicyVersionID {
		return errors.New("invalid run record attribution")
	}
	switch ref.Kind {
	case "scope_decision", "action_decision", "operator_result", "evidence_bundle", "finding_state":
		return nil
	default:
		return errors.New("unknown program record kind")
	}
}
