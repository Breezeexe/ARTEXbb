import type { api } from "./api";
import type { Conversation, InterceptApprovalFilter, InterceptApprovalRow, Task, TaskScopeRow } from "./types";

type Assert<T extends true> = T;
type Retired = "turbo";

// Checked by tsc --noEmit. The historical actor survives only on read DTOs.
export type ApprovalHistoryContract = [
  Assert<Retired extends InterceptApprovalRow["decided_by"] ? true : false>,
  Assert<Retired extends InterceptApprovalFilter["decided_by"] ? false : true>,
  Assert<Retired extends TaskScopeRow["source"] ? false : true>,
  Assert<Retired extends keyof Task ? false : true>,
  Assert<Retired extends keyof Conversation ? false : true>,
  Assert<Retired extends keyof Parameters<typeof api.createTask>[0] ? false : true>,
  Assert<Retired extends keyof Parameters<typeof api.updateTask>[1] ? false : true>,
  Assert<Retired extends keyof Parameters<typeof api.updateConversation>[1] ? false : true>,
];
