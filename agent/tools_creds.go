package agent

import (
	"context"
	"encoding/json"

	actool "github.com/Autumn-27/norma/tool"
)

func (t *ToolSet) listTaskCredentials() actool.CoreTool {
	return readTool(
		"list_task_credentials",
		"List metadata for this task's operator-declared test accounts. The result contains no passwords and does not authorize creating an account.",
		obj(map[string]any{}),
		func(_ context.Context, _ json.RawMessage) (actool.Result, error) {
			if t.ts == nil {
				return actool.Errorf("list_task_credentials is not enabled: task store is not initialized"), nil
			}
			taskID := t.taskID
			if taskID <= 0 {
				var err error
				taskID, err = t.ts.TaskID()
				if err != nil || taskID <= 0 {
					return actool.Errorf("list_task_credentials is only available inside a task"), nil
				}
			}
			list, err := t.operatorTestAccounts(taskID)
			if err != nil {
				return actool.Errorf("list_task_credentials failed: " + err.Error()), nil
			}
			return jsonResult(map[string]any{"credentials": list})
		})
}

// taskCredentialOverview exposes only the metadata selected for the model.
func (t *ToolSet) taskCredentialOverview() []map[string]any {
	if t.ts == nil || t.taskID <= 0 {
		return nil
	}
	list, err := t.operatorTestAccounts(t.taskID)
	if err != nil || len(list) == 0 {
		return nil
	}
	return list
}

// Both tool output and prompt context use an explicit metadata projection.
// Historical agent records and free-form notes are not sent to the model.
func (t *ToolSet) operatorTestAccounts(taskID int64) ([]map[string]any, error) {
	list, err := t.ts.TaskCredentials(taskID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(list))
	for _, c := range list {
		if c.Source != "user" {
			continue
		}
		out = append(out, map[string]any{
			"id": c.ID, "domain": c.Domain, "username": c.Username, "source": c.Source,
		})
	}
	return out, nil
}
