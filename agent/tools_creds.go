package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	actool "github.com/Autumn-27/norma/tool"
)

func (t *ToolSet) listTaskCredentials() actool.CoreTool {
	return readTool(
		"list_task_credentials",
		"List reference IDs for this task's operator-declared test accounts. The IDs do not authorize any account action.",
		obj(map[string]any{}),
		func(ctx context.Context, _ json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("list_task_credentials is not enabled: task store is not initialized"), nil
			}
			list, err := t.operatorCredentialReferences(ctx)
			switch {
			case errors.Is(err, sql.ErrNoRows):
				return actool.Errorf("list_task_credentials is only available inside its own task"), nil
			case err != nil:
				return actool.Errorf("list_task_credentials failed: account references unavailable"), nil
			}
			return jsonResult(map[string]any{"credentials": list})
		})
}

// taskCredentialOverview exposes only the reference IDs selected for the model.
func (t *ToolSet) taskCredentialOverview() []map[string]any {
	if t.ts == nil || t.taskID <= 0 {
		return nil
	}
	list, err := t.operatorCredentialReferences(context.Background())
	if err != nil || len(list) == 0 {
		return nil
	}
	return list
}

// Both tool output and prompt context use this ID-only projection.
func (t *ToolSet) operatorCredentialReferences(ctx context.Context) ([]map[string]any, error) {
	ids, err := t.ts.OperatorCredentialIDs(ctx, t.taskID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		out = append(out, map[string]any{"id": id})
	}
	return out, nil
}
