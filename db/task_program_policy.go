package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/internal/managementnet"
	"github.com/Autumn-27/artex/internal/rulereview"
	"golang.org/x/net/idna"
)

// TaskProgramPolicy is a live projection of the immutable rules document. It
// never promotes company inventory, task pins or model prose into permission.
type TaskProgramPolicy struct {
	CompanyID       int64             `json:"company_id"`
	PolicyVersionID int64             `json:"policy_version_id"`
	Revision        int64             `json:"revision"`
	Status          string            `json:"status"`
	Current         bool              `json:"current"`
	ContentSHA256   string            `json:"content_sha256"`
	SourceDocument  string            `json:"source_document"`
	SourceURL       string            `json:"source_url"`
	Scope           []ScopeEgress     `json:"scope"`
	Exclusions      []ScopeEgress     `json:"exclusions"`
	Restrictions    []rulereview.Item `json:"restrictions"`
	Enforcement     string            `json:"enforcement"`
}

// Only a complete compact address token is executable. A mention of an address
// inside prose, a URL, a keyword, a port or a path is not a scope declaration.
func programScopeEntry(raw string) (ScopeEgress, error) {
	s := strings.TrimSpace(raw)
	if ip, err := netip.ParseAddr(s); err == nil {
		if ip.Zone() != "" {
			return ScopeEgress{}, ErrTaskPolicy
		}
		ip = ip.Unmap()
		return ScopeEgress{Kind: "cidr", Value: netip.PrefixFrom(ip, ip.BitLen()).String()}, nil
	}
	if p, err := netip.ParsePrefix(s); err == nil {
		if p.Addr().Is4In6() {
			return ScopeEgress{}, ErrTaskPolicy
		}
		return ScopeEgress{Kind: "cidr", Value: p.Masked().String()}, nil
	}
	kind := "exact_host"
	if strings.HasPrefix(s, "*.") {
		kind, s = "wildcard", strings.TrimPrefix(s, "*.")
	}
	s, err := idna.Lookup.ToASCII(strings.ToLower(strings.TrimSuffix(s, ".")))
	if err != nil || len(s) > 253 || !strings.Contains(s, ".") || managementnet.IsInternalName(s) {
		return ScopeEgress{}, ErrTaskPolicy
	}
	for _, label := range strings.Split(s, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return ScopeEgress{}, ErrTaskPolicy
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return ScopeEgress{}, ErrTaskPolicy
			}
		}
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return ScopeEgress{}, ErrTaskPolicy
	}
	return ScopeEgress{Kind: kind, Value: s}, nil
}

func compileProgramScope(v *PolicyVersion) (*TaskProgramPolicy, error) {
	review, err := v.reviewForApproval()
	if err != nil || len(review.Issues(v.SourceDocument)) != 0 {
		return nil, ErrTaskPolicy
	}
	p := &TaskProgramPolicy{CompanyID: v.CompanyID, PolicyVersionID: v.PolicyVersionID, Revision: v.Revision, Status: v.Status, ContentSHA256: v.ContentSHA256, SourceDocument: v.SourceDocument, SourceURL: v.SourceURL,
		Scope: []ScopeEgress{}, Exclusions: []ScopeEgress{}, Restrictions: []rulereview.Item{},
		Enforcement: "Network scope and exclusions are enforced. Other program restrictions are context for every AI role, not automatically enforced action rules."}
	for _, item := range review.Items {
		if item.Rejected {
			continue
		}
		if item.Kind != "scope" && item.Kind != "exclusion" {
			p.Restrictions = append(p.Restrictions, item)
			continue
		}
		e, err := programScopeEntry(item.Text)
		if err != nil {
			return nil, ErrTaskPolicy
		}
		if item.Kind == "scope" {
			if e.Kind == "cidr" {
				prefix, err := netip.ParsePrefix(e.Value)
				if err != nil || managementnet.IsNonPublicPrefix(prefix) {
					return nil, ErrTaskPolicy
				}
			}
			p.Scope = append(p.Scope, e)
		} else {
			p.Exclusions = append(p.Exclusions, e)
		}
	}
	if len(p.Scope) == 0 {
		return nil, ErrTaskPolicy
	}
	return p, nil
}

func readProgramPolicy(ctx context.Context, q policyQueryer, company, version int64) (*TaskProgramPolicy, error) {
	v, err := (&PolicyStore{ctx: ctx, query: q}).GetPolicyVersion(company, version)
	if err != nil {
		return nil, err
	}
	p, err := compileProgramScope(v)
	if err != nil {
		return nil, err
	}
	if err = q.QueryRowContext(ctx, `SELECT ($2 OPERATOR(pg_catalog.=) public.current_program_policy($1)) IS TRUE`, company, version).Scan(&p.Current); err != nil {
		return nil, errPolicyStorage
	}
	return p, nil
}

func (d *DB) ProgramPolicyScope(ctx context.Context, company, version int64) (*TaskProgramPolicy, error) {
	if d == nil || d.DB == nil || company <= 0 || version <= 0 {
		return nil, ErrTaskPolicy
	}
	p, err := readProgramPolicy(ctx, d, company, version)
	if err != nil {
		return nil, err
	}
	if !p.Current {
		return nil, ErrTaskPolicy
	}
	return p, nil
}

// TaskProgramPolicy retains history after revocation, with Current=false. Any
// consumer admitting work must additionally require Current and CheckTaskPolicy.
func (d *DB) TaskProgramPolicy(ctx context.Context, taskID int64) (*TaskProgramPolicy, error) {
	if d == nil || d.DB == nil || taskID <= 0 {
		return nil, ErrTaskPolicy
	}
	var company, version sql.NullInt64
	if err := d.QueryRowContext(ctx, `SELECT company_id,policy_version_id FROM public.tasks WHERE id=$1 AND deleted_at IS NULL`, taskID).Scan(&company, &version); err != nil {
		return nil, errPolicyStorage
	}
	if !version.Valid {
		return nil, nil
	}
	if !company.Valid {
		return nil, ErrTaskPolicy
	}
	p, err := readProgramPolicy(ctx, d, company.Int64, version.Int64)
	if err != nil {
		return nil, err
	}
	if p.Current {
		if err = d.CheckTaskPolicy(ctx, taskID); err != nil {
			if err == ErrTaskPolicy {
				p.Current = false
			} else {
				return nil, err
			}
		}
	}
	return p, nil
}

func programEntryMatches(e ScopeEgress, host string) bool {
	switch e.Kind {
	case "exact_host":
		return host == e.Value
	case "wildcard":
		return strings.HasSuffix(host, "."+e.Value)
	case "cidr":
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return false
		}
		p, err := netip.ParsePrefix(e.Value)
		return err == nil && p.Contains(ip.Unmap())
	}
	return false
}

func (p *TaskProgramPolicy) CheckTarget(host string, ips []netip.Addr) error {
	if prefix, err := netip.ParsePrefix(host); err == nil {
		prefix = prefix.Masked()
		if !p.Current || managementnet.IsNonPublicPrefix(prefix) {
			return ErrTaskPolicy
		}
		allowed := false
		for _, e := range p.Scope {
			if e.Kind == "cidr" {
				scope, err := netip.ParsePrefix(e.Value)
				allowed = allowed || err == nil && scope.Bits() <= prefix.Bits() && scope.Contains(prefix.Addr())
			}
		}
		if !allowed {
			return ErrTaskPolicy
		}
		for _, e := range p.Exclusions {
			if e.Kind == "cidr" {
				excluded, err := netip.ParsePrefix(e.Value)
				if err != nil || excluded.Overlaps(prefix) {
					return ErrTaskPolicy
				}
			}
		}
		return nil
	}

	if !p.Current {
		return ErrTaskPolicy
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		if managementnet.IsNonPublic(ip) {
			return ErrTaskPolicy
		}
		host = ip.Unmap().String()
	} else {
		var err error
		host, err = idna.Lookup.ToASCII(host)
		if err != nil || managementnet.IsInternalName(host) {
			return ErrTaskPolicy
		}
	}
	allowed := false
	for _, e := range p.Scope {
		allowed = allowed || programEntryMatches(e, host)
	}
	if !allowed {
		return ErrTaskPolicy
	}
	for _, e := range p.Exclusions {
		if programEntryMatches(e, host) {
			return ErrTaskPolicy
		}
	}
	for _, ip := range ips {
		if managementnet.IsNonPublic(ip) {
			return ErrTaskPolicy
		}
		for _, e := range p.Exclusions {
			if programEntryMatches(e, ip.Unmap().String()) {
				return ErrTaskPolicy
			}
		}
	}
	return nil
}

func (d *DB) CheckTaskProgramTarget(ctx context.Context, taskID int64, host string, ips []netip.Addr) error {
	p, err := d.TaskProgramPolicy(ctx, taskID)
	if err != nil {
		return err
	}
	if p == nil {
		return nil
	}
	if err = d.CheckTaskPolicy(ctx, taskID); err != nil {
		return err
	}
	if err = p.CheckTarget(host, ips); err != nil {
		return err
	}
	return nil
}

// Conversations inherit only persisted source tasks. Their own pins do not
// waive a source program's upper bound (including finding retests).
func (d *DB) CheckConversationProgramTarget(ctx context.Context, id int64, host string, ips []netip.Addr) error {
	if err := d.CheckConversationPolicy(ctx, id); err != nil {
		return err
	}
	var sources []byte
	var task sql.NullInt64
	err := d.QueryRowContext(ctx, `SELECT pg_catalog.to_json(c.trigger_task_ids),f.task_id FROM public.conversations c LEFT JOIN public.finding_retests r ON r.conversation_id=c.id LEFT JOIN public.findings f ON f.id=r.finding_id WHERE c.id=$1`, id).Scan(&sources, &task)
	if err != nil {
		return errPolicyStorage
	}
	var ids []int64
	if json.Unmarshal(sources, &ids) != nil || ids == nil {
		return ErrTaskPolicy
	}
	if task.Valid {
		ids = append(ids, task.Int64)
	}
	for _, id := range ids {
		if err := d.CheckTaskProgramTarget(ctx, id, host, ips); err != nil {
			return err
		}
	}
	return nil
}

// ProgramPolicyDocument links the immutable source document to its run, without
// copying it into a mutable task description or model-authored constraints.
func (s *ExplorationStore) ProgramPolicyDocument(ctx context.Context) (*TaskProgramPolicy, error) {
	if s == nil || s.db == nil {
		return nil, nil
	}
	id, err := s.TaskID()
	if err != nil || id == 0 {
		return nil, err
	}
	return s.db.TaskProgramPolicy(ctx, id)
}
