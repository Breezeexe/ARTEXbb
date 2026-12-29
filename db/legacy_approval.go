package db

import (
	"context"
	"database/sql"
	"encoding/json"
)

// DecidedByTurbo is historical provenance only. It is not a valid new actor.
const DecidedByTurbo = "turbo"

const retiredScopeSource = "turbo"

// RetiredScopeEntry is a display-only projection, not a TaskScope. In
// particular, never expose the old approved_by_operator bit as authority.
type RetiredScopeEntry struct {
	ID                int64    `json:"id"`
	Kind              string   `json:"kind"`
	Value             string   `json:"value"`
	Source            string   `json:"source"`
	CreatedAt         string   `json:"created_at,omitempty"`
	FrozenValues      []string `json:"frozen_values,omitempty"`
	FrozenUnavailable bool     `json:"frozen_unavailable,omitempty"`
}

// RetiredTaskScope lists only this task's own history. It deliberately does
// not follow task relations or join current company inventory.
func (d *DB) RetiredTaskScope(ctx context.Context, taskID int64) ([]RetiredScopeEntry, error) {
	return queryListContext(ctx, d, func(rows *sql.Rows) (RetiredScopeEntry, error) {
		var r RetiredScopeEntry
		var values []byte
		if err := rows.Scan(&r.ID, &r.Kind, &r.Value, &r.Source, &r.CreatedAt, &values, &r.FrozenUnavailable); err != nil {
			return r, err
		}
		err := json.Unmarshal(values, &r.FrozenValues)
		return r, err
	}, `SELECT scope_id, snapshot->>'kind',
    COALESCE(NULLIF(snapshot->>'domain',''), NULLIF(snapshot->>'net',''),
             NULLIF(snapshot->>'value',''), snapshot->>'company_id', ''),
    snapshot->>'source', COALESCE(snapshot->>'created_at',''),
    jsonb_path_query_array(frozen_egress, '$[*].value'), frozen_egress='null'::jsonb
FROM retired_task_scope WHERE task_id=$1 ORDER BY scope_id`, taskID)
}
