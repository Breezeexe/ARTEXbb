// Package rulereview annotates a document for human review. It does not
// interpret addresses, fetch links or produce executable policy.
package rulereview

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// Line is a one-based reference into the immutable source, never assistant prose.
type Item struct {
	Line     int    `json:"line"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	Rejected bool   `json:"rejected"`
}

type Review struct {
	CompanyID  int64  `json:"company_id"`
	BaseID     int64  `json:"base_policy_version_id"`
	SourceHash string `json:"source_sha256"`
	Items      []Item `json:"items"`
}

type Issue struct {
	Line int    `json:"line"`
	Code string `json:"code"`
}

type Proposal struct {
	Review Review  `json:"rules_review"`
	Issues []Issue `json:"ambiguities"`
}

func digest(source string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(source))) }

func lines(source string) []string {
	return strings.Split(strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n"), "\n")
}

// Only explicit labels and lists under a known heading are classified.
// Unknown prose is retained rather than inferred from the previous clause.
var labels = map[string]string{
	"scope": "scope", "program scope": "scope", "in scope": "scope", "in-scope": "scope",
	"скоуп": "scope", "скоуп программы": "scope", "в скоупе": "scope", "входит в скоуп": "scope",
	"out of scope": "exclusion", "out-of-scope": "exclusion", "exclusion": "exclusion", "exclusions": "exclusion", "excluded": "exclusion",
	"исключения": "exclusion", "исключение": "exclusion", "вне скоупа": "exclusion", "исключено": "exclusion",
	"prohibitions": "prohibition", "forbidden": "prohibition", "prohibited": "prohibition", "not allowed": "prohibition",
	"запреты": "prohibition", "запрет": "prohibition", "запрещено": "prohibition", "нельзя": "prohibition",
	"conditions": "condition", "condition": "condition", "required": "condition", "allowed": "condition",
	"условия": "condition", "условие": "condition", "требуется": "condition", "разрешено": "condition",
	"ограничения": "clarification", "restrictions": "clarification", "требует уточнения": "clarification", "needs clarification": "clarification",
}

var phrases = []struct{ prefix, kind string }{
	{"запрещено ", "prohibition"}, {"запрещены ", "prohibition"}, {"нельзя ", "prohibition"}, {"не допускается ", "prohibition"},
	{"do not ", "prohibition"}, {"must not ", "prohibition"}, {"no ", "prohibition"}, {"not allowed ", "prohibition"},
	{"только ", "condition"}, {"не более ", "condition"}, {"обязательно ", "condition"}, {"разрешено ", "condition"},
	{"only ", "condition"}, {"must ", "condition"}, {"at most ", "condition"}, {"allowed ", "condition"},
}

func uncertain(text string) bool {
	// A single category cannot describe several clauses with potentially
	// opposite meanings. Let the reviewer split these into separate items.
	if _, rest, found := strings.Cut(text, ";"); found && strings.TrimSpace(rest) != "" {
		return true
	}
	s := strings.ToLower(text)
	for _, marker := range []string{"?", "возможн", "уточни", "не указан", "по согласованию", "может быть", "maybe", "unclear", "unspecified", "not specified", "tbd"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func labeled(text string) (kind, value string) {
	label, value, _ := strings.Cut(text, ":")
	kind = labels[strings.ToLower(strings.TrimSpace(strings.Trim(label, "*")))]
	return kind, strings.TrimSpace(strings.TrimPrefix(value, "**"))
}

func classify(line, section string) (kind, text, next string) {
	raw := strings.TrimSpace(line)
	if raw == "" {
		return "", "", section
	}
	clean := strings.TrimSpace(strings.TrimLeft(raw, "#"))
	bullet := false
	for _, prefix := range []string{"* ", "- ", "• "} {
		if rest, found := strings.CutPrefix(clean, prefix); found {
			bullet = true
			clean = strings.TrimSpace(rest)
			break
		}
	}
	if group, value := labeled(clean); group != "" {
		if value == "" {
			return "", "", group
		}
		return group, value, ""
	}
	lower := strings.ToLower(clean)
	for _, phrase := range phrases {
		if strings.HasPrefix(lower, phrase.prefix) {
			return phrase.kind, clean, section
		}
	}
	if bullet && section != "" && clean != "" && !strings.ContainsAny(clean, " \t") {
		return section, clean, section
	}
	return "clarification", raw, ""
}

const MaxItems = 1000

func Propose(companyID, baseID int64, source string) (Proposal, bool) {
	r := Review{CompanyID: companyID, BaseID: baseID, SourceHash: digest(source), Items: []Item{}}
	section := ""
	for i, line := range lines(source) {
		kind, text, next := classify(line, section)
		section = next
		if kind == "" {
			continue
		}
		if len(r.Items) == MaxItems {
			return Proposal{}, false
		}
		if uncertain(text) {
			kind = "clarification"
		}
		r.Items = append(r.Items, Item{Line: i + 1, Kind: kind, Text: text})
	}
	return Proposal{Review: r, Issues: r.Issues(source)}, len(r.Items) > 0
}

func (r Review) Matches(companyID int64, source string) bool {
	return r.CompanyID == companyID && r.SourceHash == digest(source)
}

func (r Review) ValidItems(source string) bool {
	return r.validItems(source, false)
}

// Complete requires a disposition even for unfamiliar prose. A partial
// suggestion can be saved, but omission is not an operator rejection.
func (r Review) Complete(source string) bool {
	return r.validItems(source, true)
}

func (r Review) validItems(source string, requireAll bool) bool {
	if len(r.Items) == 0 || len(r.Items) > MaxItems {
		return false
	}
	original := lines(source)
	cited := make(map[int]bool)
	for _, item := range r.Items {
		if item.Line < 1 || item.Line > len(original) || strings.TrimSpace(original[item.Line-1]) == "" || strings.TrimSpace(item.Text) == "" {
			return false
		}
		switch item.Kind {
		case "scope", "exclusion", "condition", "prohibition", "clarification":
		default:
			return false
		}
		cited[item.Line] = true
	}
	// Explicit clauses must have a disposition. Rejection is retained for
	// audit; removing a conflicting row from the request is not rejection.
	section := ""
	for i, line := range original {
		kind, _, next := classify(line, section)
		section = next
		if !cited[i+1] && kind != "" && (requireAll || kind != "clarification" || uncertain(line)) {
			return false
		}
	}
	return true
}

func subject(text string) string {
	key := strings.ToLower(strings.Join(strings.Fields(text), " "))
	if group, value := labeled(key); group != "" && value != "" {
		key = value
	}
	for _, phrase := range phrases {
		if strings.HasPrefix(key, phrase.prefix) {
			key = strings.TrimPrefix(key, phrase.prefix)
			break
		}
	}
	return strings.TrimRight(key, ".; ")
}

// Issues checks the edited items against each other and the original text.
// A proposed category cannot turn an explicit restriction into an inclusion.
func (r Review) Issues(source string) []Issue {
	type entry struct{ kind, subject string }
	opposite := map[string]string{"scope": "exclusion", "exclusion": "scope", "condition": "prohibition", "prohibition": "condition"}
	active := make(map[entry]bool)
	inclusions := make(map[int]entry)
	for _, item := range r.Items {
		if !item.Rejected {
			active[entry{item.Kind, subject(item.Text)}] = true
			if item.Kind == "scope" {
				inclusions[item.Line] = entry{}
			}
		}
	}
	// A page suggestion only selects verbatim lines. Reclassifying unknown
	// prose is not a clarification; the operator must edit or reject it.
	section := ""
	for i, line := range lines(source) {
		kind, _, next := classify(line, section)
		section = next
		if _, claimed := inclusions[i+1]; claimed {
			inclusions[i+1] = entry{kind, subject(line)}
		}
	}
	issues := []Issue{}
	if len(inclusions) == 0 {
		issues = append(issues, Issue{0, "missing_scope"})
	}
	for _, item := range r.Items {
		if item.Rejected {
			continue
		}
		original := inclusions[item.Line]
		key := subject(item.Text)
		switch {
		case active[entry{opposite[item.Kind], key}],
			item.Kind == "scope" && (original.kind == "exclusion" || original.kind == "prohibition" || original.kind == "condition"):
			issues = append(issues, Issue{item.Line, "conflict"})
		case item.Kind == "clarification" || uncertain(item.Text),
			item.Kind == "scope" && original.kind == "clarification" && key == original.subject:
			issues = append(issues, Issue{item.Line, "unclear"})
		}
	}
	return issues
}
