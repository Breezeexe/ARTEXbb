package codexaccount

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAccountListsModelSpecificDaybreakAcrossPages(t *testing.T) {
	p := replay(login + connected + `{"id":4,"result":{"data":[{"model":"general","displayName":"General","isDefault":true,"availableAccessPrograms":{"cyber":["standard"],"daybreakAvailability":"unavailableForModel"}}],"nextCursor":"page-2"}}
{"id":5,"result":{"data":[{"model":"cyber","displayName":"Cyber","hidden":true,"availableAccessPrograms":{"cyber":["daybreakRed"],"daybreakAvailability":"available"}}],"nextCursor":null}}
`)
	s := service(t, p)
	s.Do(t.Context(), operator, "login", "", TestSelection{Program: ""})
	got, err := s.Do(t.Context(), operator, "account", "", TestSelection{Program: ""})
	if err != nil || got.State != "connected" || got.Daybreak != "unavailable" {
		t.Fatalf("account: %+v %v", got, err)
	}
	b, _ := json.Marshal(got)
	var response struct {
		Models []struct {
			ID        string   `json:"id"`
			Daybreak  string   `json:"daybreak"`
			Programs  []string `json:"programs"`
			IsDefault bool     `json:"is_default"`
		}
	}
	if err := json.Unmarshal(b, &response); err != nil {
		t.Fatal(err)
	}
	if len(response.Models) != 2 || response.Models[0].ID != "general" || !response.Models[0].IsDefault ||
		response.Models[1].ID != "cyber" || response.Models[1].Daybreak != "available" ||
		len(response.Models[1].Programs) != 1 || response.Models[1].Programs[0] != "daybreakRed" {
		t.Fatalf("expected the default and hidden Daybreak model, got %s", b)
	}
	if !strings.Contains(p.sent.String(), `"includeHidden":true`) || !strings.Contains(p.sent.String(), `"cursor":"page-2"`) {
		t.Fatal("catalogue did not include hidden models and follow pagination")
	}
}
