package db

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/netip"
	"strings"

	"github.com/Autumn-27/artex/sandbox"
)

func isDisallowedInitialGoalHost(host string) bool {
	h := DomainKey(host)
	return h == "" ||
		h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		h == "localdomain" ||
		strings.HasSuffix(h, ".localdomain")
}

// SeedInitialGoalOperatorScope records a single exact-host operator scope row
// inferred from the primary target of an operator-submitted task Goal.
//
// Guardrails enforced atomically before any write:
//   - Only exact-host kinds are accepted: "ip" (strictly /32 or /128, never a
//     CIDR range) or "subdomain" (exact hostname, never widened to root_domain).
//   - No-op if the task already has any approved manual scope row (including
//     linked companies).
//   - Hard-deny prefixes (loopback, link-local, IMDS, management overlays,
//     NAT64 forms), loopback hostname aliases, and all enabled global and
//     task-level asset block rules (including URL rules against targetURL) are
//     checked before inserting.
//
// Callers must invoke this only from authenticated operator task creation,
// never from LLM-triggered paths such as spawn_task.
func (s *AssetStore) SeedInitialGoalOperatorScope(taskID int64, kind, value, targetURL, reason string) (bool, error) {
	if s == nil || taskID <= 0 {
		return false, nil
	}
	raw := strings.TrimSpace(value)
	if raw == "" {
		return false, nil
	}

	var (
		domain    string
		netStr    string
		insertVal string
		domains   []string
		ips       []string
	)
	switch kind {
	case "ip":
		if strings.Contains(raw, "/") {
			return false, nil
		}
		host := strings.Trim(stripHostPort(raw), "[]")
		netStr = ipToHostCIDR(host)
		if netStr == "" {
			return false, nil
		}
		pfx, err := netip.ParsePrefix(netStr)
		if err != nil || sandbox.IsNeverAllowedPrefix(pfx) {
			return false, nil
		}
		insertVal = pfx.Addr().Unmap().String()
		ips = []string{insertVal}
	case "subdomain":
		if strings.ContainsAny(raw, "* \t\r\n/\\@%") {
			return false, nil
		}
		domain = DomainKey(stripHostPort(raw))
		if isDisallowedInitialGoalHost(domain) || strings.ContainsAny(domain, ":%") || net.ParseIP(domain) != nil {
			return false, nil
		}
		insertVal = domain
		domains = []string{domain}
	default:
		return false, nil
	}

	run := func(scoped *AssetStore) (bool, error) {
		var hasManual bool
		if err := scoped.scopeQuerier().QueryRow(`SELECT EXISTS(
			SELECT 1 FROM task_scope
			WHERE task_id=$1 AND approved_by_operator AND source='manual' AND NOT COALESCE(expanded,false)
		)`, taskID).Scan(&hasManual); err != nil {
			return false, err
		}
		if hasManual {
			return false, nil
		}
		blockRules, err := loadTaskBlockRules(scoped.scopeQuerier(), taskID)
		if err != nil {
			return false, err
		}
		if _, _, hit := MatchAssetInterceptRules(blockRules, domains, ips, nil); hit {
			return false, nil
		}
		if u := strings.TrimSpace(targetURL); u != "" {
			if _, _, hit := MatchAssetInterceptRules(blockRules, domains, ips, []string{u}); hit {
				return false, nil
			}
		}
		if _, err := scoped.addScopeInternal(taskID, kind, insertVal, reason, "manual", true); err != nil {
			return false, err
		}
		return true, nil
	}

	if s.tx != nil {
		if err := lockTaskRowForScopeWrite(s.tx, taskID); err != nil {
			return false, err
		}
		if err := lockTaskScopeDecisions(context.Background(), s.tx, taskID); err != nil {
			return false, err
		}
		return run(s)
	}
	if s.db == nil {
		return false, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck
	if err := lockTaskRowForScopeWrite(tx, taskID); err != nil {
		return false, err
	}
	if err := lockTaskScopeDecisions(context.Background(), tx, taskID); err != nil {
		return false, err
	}
	seeded, err := run(&AssetStore{db: s.db, company: s.company, tx: tx})
	if err != nil || !seeded {
		return false, err
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// loadTaskBlockRules returns all enabled global asset_intercept_rules and
// task-level block rules for taskID using q (either a transaction or *DB).
func loadTaskBlockRules(q scopeQuerier, taskID int64) ([]AssetInterceptRule, error) {
	if q == nil {
		return nil, errors.New("no database connection")
	}
	rows, err := q.Query(`SELECT id, enabled, kind, pattern, COALESCE(note,'') FROM asset_intercept_rules WHERE enabled = TRUE ORDER BY id`)
	if err != nil {
		return nil, err
	}
	out, err := appendBlockRules(nil, rows)
	if err != nil {
		return nil, err
	}
	if taskID > 0 {
		trows, err := q.Query(`SELECT id, enabled, kind, pattern, COALESCE(note,'') FROM task_intercept_rules WHERE task_id=$1 AND action='block' AND enabled = TRUE ORDER BY id`, taskID)
		if err != nil {
			return nil, err
		}
		out, err = appendBlockRules(out, trows)
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

func appendBlockRules(out []AssetInterceptRule, rows *sql.Rows) ([]AssetInterceptRule, error) {
	for rows.Next() {
		var r AssetInterceptRule
		if err := rows.Scan(&r.ID, &r.Enabled, &r.Kind, &r.Pattern, &r.Note); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return out, nil
}
