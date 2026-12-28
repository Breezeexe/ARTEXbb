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
	"out of scope": "exclusion", "out-of-scope": "exclusion", "exclusions": "exclusion", "excluded": "exclusion",
	"исключения": "exclusion", "исключение": "exclusion", "вне скоупа": "exclusion", "исключено": "exclusion",
	"prohibitions": "prohibition", "forbidden": "prohibition", "prohibited": "prohibition", "not allowed": "prohibition",
	"запреты": "prohibition", "запрет": "prohibition", "запрещено": "prohibition", "нельзя": "prohibition",
	"conditions": "condition", "condition": "condition", "required": "condition", "allowed": "condition",
	"условия": "condition", "условие": "condition", "требуется": "condition", "разрешено": "condition",
	"ограничения": "clarification", "restrictions": "clarification", "требует уточнения": "clarification", "needs clarification": "clarification",
}

func uncertain(text string) bool {
	s := strings.ToLower(text)
	for _, marker := range []string{"?", "возможн", "уточни", "не указан", "по согласованию", "может быть", "maybe", "unclear", "unspecified", "not specified", "tbd"} {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

func classify(line, section string) (kind, text, next string) {
	raw := strings.TrimSpace(line)
	if raw == "" {
		return "", "", section
	}
	clean := strings.TrimSpace(strings.TrimLeft(raw, "#"))
	for _, prefix := range []string{"* ", "- ", "• "} {
		clean = strings.TrimSpace(strings.TrimPrefix(clean, prefix))
	}
	label, value, _ := strings.Cut(clean, ":")
	if group := labels[strings.ToLower(strings.TrimSpace(strings.Trim(label, "*")))]; group != "" {
		value = strings.TrimSpace(strings.TrimPrefix(value, "**"))
		if value == "" {
			return "", "", group
		}
		return group, value, ""
	}
	lower := strings.ToLower(clean)
	for _, phrase := range []struct{ prefix, kind string }{
		{"запрещено ", "prohibition"}, {"запрещены ", "prohibition"}, {"нельзя ", "prohibition"}, {"не допускается ", "prohibition"},
		{"do not ", "prohibition"}, {"must not ", "prohibition"}, {"no ", "prohibition"},
		{"только ", "condition"}, {"не более ", "condition"}, {"обязательно ", "condition"},
		{"only ", "condition"}, {"must ", "condition"}, {"at most ", "condition"},
	} {
		if strings.HasPrefix(lower, phrase.prefix) {
			return phrase.kind, clean, section
		}
	}
	if section != "" && clean != "" && !strings.HasPrefix(raw, "#") && (!strings.Contains(clean, ":") || strings.Contains(clean, "://")) {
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
	return Proposal{Review: r, Issues: r.Issues()}, len(r.Items) > 0
}

func (r Review) Matches(companyID int64, source string) bool {
	return r.CompanyID == companyID && r.SourceHash == digest(source)
}

func (r Review) ValidItems(source string) bool {
	if len(r.Items) == 0 || len(r.Items) > MaxItems {
		return false
	}
	original := lines(source)
	for _, item := range r.Items {
		if item.Line < 1 || item.Line > len(original) || strings.TrimSpace(original[item.Line-1]) == "" || strings.TrimSpace(item.Text) == "" {
			return false
		}
		switch item.Kind {
		case "scope", "exclusion", "condition", "prohibition", "clarification":
		default:
			return false
		}
	}
	return true
}

func subject(text string) string {
	key := strings.ToLower(strings.Join(strings.Fields(text), " "))
	for _, prefix := range []string{"must not ", "do not ", "must ", "no ", "запрещено ", "нельзя ", "обязательно ", "разрешено "} {
		if strings.HasPrefix(key, prefix) {
			key = strings.TrimPrefix(key, prefix)
			break
		}
	}
	return strings.TrimRight(key, ".; ")
}

// Issues is computed from the current, edited items, never the client's
// assertion that ambiguity was resolved. Missing restrictions confer nothing.
func (r Review) Issues() []Issue {
	type entry struct{ kind, subject string }
	opposite := map[string]string{"scope": "exclusion", "exclusion": "scope", "condition": "prohibition", "prohibition": "condition"}
	active := make(map[entry]bool)
	hasScope := false
	for _, item := range r.Items {
		if !item.Rejected {
			active[entry{item.Kind, subject(item.Text)}] = true
			hasScope = hasScope || item.Kind == "scope"
		}
	}
	issues := []Issue{}
	if !hasScope {
		issues = append(issues, Issue{0, "missing_scope"})
	}
	for _, item := range r.Items {
		if item.Rejected {
			continue
		}
		switch {
		case active[entry{opposite[item.Kind], subject(item.Text)}]:
			issues = append(issues, Issue{item.Line, "conflict"})
		case item.Kind == "clarification" || uncertain(item.Text):
			issues = append(issues, Issue{item.Line, "unclear"})
		}
	}
	return issues
}
