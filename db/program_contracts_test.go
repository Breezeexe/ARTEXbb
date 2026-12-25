package db

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestProgramContractV1JSON(t *testing.T) {
	// Pin the v1 field names and values, not the order of JSON object keys.
	for _, tc := range []struct {
		name string
		wire string
		dst  any
	}{
		{"policy", `{"version":1,"company_id":7,"policy_version_id":31,"status":"approved"}`, &ProgramPolicyRef{}},
		{"run", `{"version":1,"task_id":22,"company_id":7,"policy_version_id":31}`, &AutonomousRunRef{}},
		{"finding", `{"version":1,"kind":"finding_state","task_id":22,"policy_version_id":31}`, &ProgramRecordRef{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := json.Unmarshal([]byte(tc.wire), tc.dst); err != nil {
				t.Fatal(err)
			}
			encoded, err := json.Marshal(tc.dst)
			if err != nil {
				t.Fatal(err)
			}
			var got, want map[string]any
			if err := json.Unmarshal([]byte(tc.wire), &want); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(encoded, &got); err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("round trip: %s, want %s, err %v", encoded, tc.wire, err)
			}
		})
	}
}

func TestProgramPolicyLifecycle(t *testing.T) {
	states := []string{"draft", "approved", "revoked", "", "unknown"}
	for _, from := range states {
		p := ProgramPolicyRef{Version: 1, CompanyID: 7, PolicyVersionID: 31, Status: from}
		known := from == "draft" || from == "approved" || from == "revoked"
		if (p.Validate() == nil) != known {
			t.Errorf("unexpected validity of %q", from)
		}
		for _, to := range states {
			want := (from == "draft" && to == "approved") || (from == "approved" && to == "revoked")
			if p.CanTransitionTo(to) != want {
				t.Errorf("transition %q -> %q: want %t", from, to, want)
			}
		}
	}
}

func TestProgramRunBinding(t *testing.T) {
	run := AutonomousRunRef{Version: 1, TaskID: 22, CompanyID: 7, PolicyVersionID: 31}
	policy := ProgramPolicyRef{Version: 1, CompanyID: 7, PolicyVersionID: 31, Status: "approved"}
	if err := run.ValidateBinding(policy, nil); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		edit func(*AutonomousRunRef, *ProgramPolicyRef)
	}{
		{"missing run version", func(r *AutonomousRunRef, _ *ProgramPolicyRef) { r.Version = 0 }},
		{"future run version", func(r *AutonomousRunRef, _ *ProgramPolicyRef) { r.Version = 2 }},
		{"missing task", func(r *AutonomousRunRef, _ *ProgramPolicyRef) { r.TaskID = 0 }},
		{"missing owner", func(r *AutonomousRunRef, _ *ProgramPolicyRef) { r.CompanyID = 0 }},
		{"missing revision", func(r *AutonomousRunRef, _ *ProgramPolicyRef) { r.PolicyVersionID = 0 }},
		{"missing policy", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { *p = ProgramPolicyRef{} }},
		{"future policy version", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.Version = 2 }},
		{"other company", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.CompanyID++ }},
		{"other revision", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.PolicyVersionID++ }},
		{"draft", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.Status = "draft" }},
		{"revoked", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.Status = "revoked" }},
		{"unknown status", func(_ *AutonomousRunRef, p *ProgramPolicyRef) { p.Status = "unknown" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, p := run, policy
			tc.edit(&r, &p)
			if r.ValidateBinding(p, nil) == nil {
				t.Fatal("accepted invalid binding")
			}
		})
	}
	for _, ids := range [][]int64{{7}, {8}, {7, 8}, {7, 7}} {
		if run.ValidateBinding(policy, ids) == nil {
			t.Errorf("accepted legacy company_ids %v", ids)
		}
	}
}

func TestProgramRecordAttribution(t *testing.T) {
	run := AutonomousRunRef{Version: 1, TaskID: 22, CompanyID: 7, PolicyVersionID: 31}
	for _, kind := range []string{"scope_decision", "action_decision", "operator_result", "evidence_bundle", "finding_state"} {
		ref := ProgramRecordRef{Version: 1, Kind: kind, TaskID: 22, PolicyVersionID: 31}
		if err := ref.ValidateFor(run); err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	for _, wire := range []string{
		`{"kind":"finding_state","task_id":22,"policy_version_id":31}`,
		`{"version":1,"kind":"finding_state","policy_version_id":31}`,
		`{"version":1,"kind":"finding_state","task_id":null,"policy_version_id":31}`,
		`{"version":1,"kind":"finding_state","task_id":23,"policy_version_id":31}`,
		`{"version":1,"kind":"finding_state","task_id":22,"policy_version_id":32}`,
		`{"version":2,"kind":"finding_state","task_id":22,"policy_version_id":31}`,
		`{"version":1,"kind":"unknown","task_id":22,"policy_version_id":31}`,
	} {
		var ref ProgramRecordRef
		if err := json.Unmarshal([]byte(wire), &ref); err != nil {
			t.Fatal(err)
		}
		if ref.ValidateFor(run) == nil {
			t.Errorf("accepted invalid record: %s", wire)
		}
	}
}
