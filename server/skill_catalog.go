package server

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/skill"
	"gopkg.in/yaml.v3"
)

const retiredSkillMessage = "skill is retired from the product catalog"

func activeSkillManifest(name, markdown string) bool {
	return !db.RetiredCatalogName(name) && !retiredSkillMarkdown(markdown)
}

func retiredSkillMCPs(names []string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		return db.RetiredCatalogTool(name, "", "")
	})
}

// Match Norma's legacy comma-separated scalar and YAML sequence forms.
// Decode resolves aliases; an unknown YAML type isn't a binding.
func retiredSkillMCPField(field yaml.Node) bool {
	var scalar string
	if field.Decode(&scalar) == nil {
		scalar = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(scalar), "["), "]")
		for _, name := range strings.Split(scalar, ",") {
			if db.RetiredCatalogTool(strings.Trim(name, `"' `), "", "") {
				return true
			}
		}
		return false
	}
	var names []string
	return field.Decode(&names) == nil && retiredSkillMCPs(names)
}

func retiredParsedSkill(sk skill.Skill) bool {
	return db.RetiredCatalogName(sk.Name) || db.RetiredCatalogWorkflow(sk.Description) ||
		db.RetiredCatalogWorkflow(sk.WhenToUse) || db.RetiredCatalogWorkflow(sk.Instructions) || retiredSkillMCPs(sk.MCPs)
}

func retiredSkillMarkdown(raw string) bool {
	if db.RetiredCatalogWorkflow(raw) {
		return true
	}
	// Match the loader's header boundaries and YAML decoding, including quoted
	// and block-scalar names. Directory identity alone misses restored aliases.
	if !strings.HasPrefix(raw, "---") {
		return false
	}
	header := strings.TrimLeft(strings.TrimPrefix(raw, "---"), "\r\n")
	end := strings.Index(header, "\n---")
	if end < 0 {
		return false
	}
	var fields struct {
		Name       string    `yaml:"name"`
		Desc       string    `yaml:"description"`
		When       string    `yaml:"whenToUse"`
		LegacyWhen string    `yaml:"when_to_use"`
		MCPs       yaml.Node `yaml:"mcps"`
		LegacyMCP  yaml.Node `yaml:"mcp"`
	}
	if yaml.Unmarshal([]byte(header[:end]), &fields) != nil {
		return false // the loader falls back to the directory name
	}
	return db.RetiredCatalogName(fields.Name) || db.RetiredCatalogWorkflow(fields.Desc) ||
		db.RetiredCatalogWorkflow(fields.When) || db.RetiredCatalogWorkflow(fields.LegacyWhen) ||
		retiredSkillMCPField(fields.MCPs) || retiredSkillMCPField(fields.LegacyMCP)
}

// Missing skill directories or manifests are not themselves retired. Configured
// roots can be restored without touching the DB, so inspect the actual file
// regardless of its current bindings.
func retiredSkillOnDisk(root, name string) (bool, error) {
	if db.RetiredCatalogName(name) {
		return true, nil
	}
	dir, err := resolveSkillDir(root, name)
	if err != nil || !dir.exists {
		return false, err
	}
	rel, err := filepath.Rel(dir.realRoot, dir.realPath)
	if err != nil {
		return false, err
	}
	topLevel, _, _ := strings.Cut(rel, string(filepath.Separator))
	if db.RetiredCatalogName(topLevel) {
		return true, nil
	}
	exists, cp, err := resolveSkillFile(root, name, "SKILL.md")
	if err != nil || !exists || !cp.exists {
		return false, err
	}
	fi, err := os.Stat(cp.realPath)
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, fmt.Errorf("skill manifest is not a regular file")
	}
	raw, err := os.ReadFile(cp.realPath)
	if err != nil {
		return false, err
	}
	return !activeSkillManifest(name, string(raw)), nil
}

func (s *Server) filterActiveSkillNames(names []string) []string {
	return slices.DeleteFunc(names, func(name string) bool {
		retired, err := retiredSkillOnDisk(s.skillDir, name)
		return err != nil || retired
	})
}

func (s *Server) unavailableSkill(w http.ResponseWriter, name string, status int) bool {
	retired, err := retiredSkillOnDisk(s.skillDir, name)
	switch {
	case err != nil:
		writeErr(w, http.StatusBadRequest, "invalid skill path")
	case retired && status == http.StatusNotFound:
		writeErr(w, status, "skill not found")
	case retired:
		writeErr(w, status, retiredSkillMessage)
	default:
		return false
	}
	return true
}

// An existing SKILL.md may point at an auxiliary file inside the same skill.
// Check edits to either spelling before any write. Other files are left alone.
func retiredSkillFileEdit(root, name, file string, cp confinedPath, content string) bool {
	if strings.EqualFold(file, "SKILL.md") {
		return retiredSkillMarkdown(content)
	}
	_, md, err := resolveSkillFile(root, name, "SKILL.md")
	return err == nil && md.exists && md.realPath == cp.realPath && retiredSkillMarkdown(content)
}

// Gaps suggest new skills rather than replaying past calls. Suppress retired
// identities here without changing the audit ledger.
func (s *Server) skipSkillSuggestion(name string) bool {
	if db.RetiredCatalogName(name) {
		return true
	}
	if !validSkillName(name) {
		return false
	}
	retired, err := retiredSkillOnDisk(s.skillDir, name)
	return err != nil || retired
}
