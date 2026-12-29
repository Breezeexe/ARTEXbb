import {
  createRequests,
  isRequestAction,
  type RequestAction,
  type Requests,
  requestReducer,
} from "@/lib/reducers/request";
import { setSlice } from "@/lib/reducers/slice";
import type { TaskCredential } from "@/lib/types";

/** The "add credential" row. */
export type CredentialForm = {
  domain: string;
  username: string;
  /** Empty means the operator has not supplied a password. */
  password: string;
  note: string;
};

type CredentialReference = Pick<TaskCredential, "id" | "source" | "has_password">;
type CredentialOperation = "load" | "add" | "remove";

export type CredentialsTabState = {
  /** Null until the first load succeeds. */
  items: CredentialReference[] | null;
  /** Name of the failed operation, never a response message. */
  error: CredentialOperation | null;
  form: CredentialForm;
  requests: Requests<"add">;
};

export type CredentialsTabAction =
  | RequestAction<"add">
  | { type: "listLoaded"; taskId: string; items: TaskCredential[] }
  | { type: "failed"; operation: CredentialOperation }
  | { type: "formFieldChanged"; patch: Partial<CredentialForm> };

const emptyForm: CredentialForm = { domain: "", username: "", password: "", note: "" };

export const initialCredentialsTabState: CredentialsTabState = {
  items: null,
  error: null,
  form: emptyForm,
  requests: createRequests(["add"]),
};

export function credentialsTabReducer(state: CredentialsTabState, action: CredentialsTabAction): CredentialsTabState {
  if (isRequestAction<"add">(action)) {
    const next = setSlice(state, "requests", requestReducer(state.requests, action));
    return action.type === "request/started" ? { ...next, form: emptyForm, error: null } : next;
  }
  switch (action.type) {
    case "listLoaded": {
      if (!Array.isArray(action.items)) return { ...state, error: "load" };
      // Retain only the fields used for display, including when a legacy server
      // happens to return extra account details.
      const items: CredentialReference[] = [];
      for (const item of action.items) {
        if (
          !item ||
          String(item.task_id) !== action.taskId ||
          !Number.isSafeInteger(item.id) ||
          item.id <= 0 ||
          (item.source !== "user" && item.source !== "agent")
        )
          continue;
        items.push({ id: item.id, source: item.source, has_password: item.has_password === true });
      }
      // An unchanged poll keeps the state reference.
      if (!state.error && JSON.stringify(state.items) === JSON.stringify(items)) return state;
      return { ...state, items, error: null };
    }
    case "failed":
      return { ...state, error: action.operation };
    case "formFieldChanged":
      return state.requests.add.pending ? state : { ...state, form: { ...state.form, ...action.patch } };
  }
}
