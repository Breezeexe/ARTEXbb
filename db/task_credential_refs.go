package db

import (
	"context"
	"database/sql"
)

// OperatorCredentialIDs resolves non-secret references for the live task
// bound to this exploration. A supplied task ID must match that binding.
// sql.ErrNoRows means no such binding; a bound task may have no credentials.
func (s *ExplorationStore) OperatorCredentialIDs(ctx context.Context, taskID int64) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `
SELECT c.id
FROM public.tasks t
LEFT JOIN public.task_credentials c ON c.task_id=t.id AND c.source='user' AND c.id > 0
WHERE t.exploration_id=$1 AND t.deleted_at IS NULL AND t.id > 0
  AND ($2=0 OR t.id=$2)
ORDER BY c.id`, s.expID, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	ids := []int64{}
	for {
		var id sql.NullInt64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		if id.Valid {
			ids = append(ids, id.Int64)
		}
		if !rows.Next() {
			break
		}
	}
	return ids, rows.Err()
}
