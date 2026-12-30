package codexaccount

import (
	"regexp"
	"slices"
	"strings"
)

// Model contains only public picker metadata from the official caller-specific
// catalogue. Availability is not evidence of a completed turn's effective mode.
type Model struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	IsDefault bool     `json:"is_default"`
	Daybreak  string   `json:"daybreak"`
	Programs  []string `json:"programs"`
}

var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,159}$`)

func (s *session) catalog() ([]Model, string, error) {
	params := map[string]any{"limit": 100, "includeHidden": true, "modelProvider": "openai"}
	models := []Model{}
	seen, cursors := map[string]bool{}, map[string]bool{}
	defaultAccess := "unknown"
	for range 10 {
		var page struct {
			Data []struct {
				Model, DisplayName      string
				IsDefault               bool
				AvailableAccessPrograms *struct {
					Cyber                []string
					DaybreakAvailability string
				}
			}
			NextCursor string
		}
		if err := s.conn.call("model/list", params, &page, s.event); err != nil {
			return nil, "unknown", err
		}
		for _, entry := range page.Data {
			if !modelID.MatchString(entry.Model) || seen[entry.Model] || len(models) >= 1000 {
				return nil, "unknown", errRPC
			}
			seen[entry.Model] = true
			m := Model{ID: entry.Model, Name: entry.Model, IsDefault: entry.IsDefault, Daybreak: "unknown", Programs: []string{}}
			if name := strings.TrimSpace(entry.DisplayName); name != "" && len(name) <= 160 && !strings.ContainsAny(name, "\r\n\x00") {
				m.Name = name
			}
			if p := entry.AvailableAccessPrograms; p != nil {
				if slices.Contains(p.Cyber, "standard") {
					m.Programs = append(m.Programs, "standard")
				}
				switch p.DaybreakAvailability {
				case "enrollmentRequired", "unavailableForModel":
					m.Daybreak = "unavailable"
				case "available":
					for _, program := range []string{"daybreakBlue", "daybreakRed"} {
						if slices.Contains(p.Cyber, program) {
							m.Programs = append(m.Programs, program)
							m.Daybreak = "available"
						}
					}
				}
			}
			if m.IsDefault {
				defaultAccess = m.Daybreak
			}
			models = append(models, m)
		}
		if page.NextCursor == "" {
			return models, defaultAccess, nil
		}
		if cursors[page.NextCursor] {
			return nil, "unknown", errRPC
		}
		cursors[page.NextCursor] = true
		params["cursor"] = page.NextCursor
	}
	return nil, "unknown", errRPC
}
