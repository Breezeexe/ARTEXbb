package agent

import (
	"fmt"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestPathLengthLimit(t *testing.T) {
	all, kinds := capabilityHops, capabilityKinds
	defer func() { capabilityHops, capabilityKinds = all, kinds }()
	capabilityHops, capabilityKinds = nil, nil
	for i := range 11 {
		capabilityKinds = append(capabilityKinds, struct{ verb, meaning string }{fmt.Sprintf("k%d", i), "x"})
		if i > 0 {
			capabilityHops = append(capabilityHops, capabilityHop{fmt.Sprintf("k%d", i-1), fmt.Sprintf("k%d", i), "x"})
		}
	}
	for to, want := range map[int]int{4: 4, 5: 5, 8: 8, 9: 0} {
		if _, path := capabilityPath(ref(50, fmt.Sprintf("k%d", to), ""), []capRef{ref(1, "k0", "")}, noneClosed); len(path) != want {
			t.Errorf("k0 to k%d: %d hops, want %d", to, len(path), want)
		}
	}
}

func TestRestoredCapabilitiesCannotSuggestACrossHostPath(t *testing.T) {
	required := grantOf(t, 30, "required", "act_as_admin", pathHost)
	for _, verb := range []string{"read_file", "read_source", "execute_command", "request_internal", "know_credential", "reach_scoped_service", "access_scoped_service"} {
		t.Run(verb, func(t *testing.T) {
			facts := []*db.Node{required, grantOf(t, 20, "held", verb, "other.example.test")}
			if got := perceiveUnlockedChains(facts, nil, nil, nil, chainHistory{}); len(got) != 0 {
				t.Fatalf("another host yielded active recommendations: %v", chainIDs(got))
			}
		})
	}
}
