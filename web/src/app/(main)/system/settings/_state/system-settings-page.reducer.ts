import { mergePatch, setSlice } from "@/lib/reducers/slice";
import type { Settings } from "@/lib/types";

/** Last saved values for the automatic switches. */
export type SettingsSwitches = {
  trafficCapture: boolean;
  agentTrafficBinding: boolean;
  /** Operation constraint injection scope (both on by default). */
  injectPlanner: boolean;
  injectWorker: boolean;
  /** Experimental: noa context compaction (off by default). */
  noaCompaction: boolean;
};

export type WebSearchSettings = {
  enabled: boolean;
  backend: string;
  proxy: string;
};

export type ApiKeyProvider = "brave" | "tavily" | "keenable";

/** A write-only search API key: whether one is stored, and what is typed into the input. */
export type ApiKeyField = { set: boolean; input: string };

export type RuntimeSettings = {
  pythonInterpreter: string;
  workers: string;
};

export type DraftField = keyof RuntimeSettings | "proxy";

export type SystemSettingsPageState = {
  /** A full settings response from a different form must not replace these drafts. */
  dirty: Partial<Record<DraftField, boolean>>;
  switches: SettingsSwitches;
  webSearch: WebSearchSettings;
  apiKeys: Record<ApiKeyProvider, ApiKeyField>;
  globalProxy: string;
  /**
   * True while the global proxy input holds an edit not yet saved. Settings
   * changes from elsewhere (the proxy pool) then leave the input alone.
   */
  globalProxyDirty: boolean;
  runtime: RuntimeSettings;
  /** Traffic retention in days, as typed; "0" keeps traffic forever. */
  trafficRetention: string;
  /** True while the retention input holds an edit not yet saved. */
  retentionDirty: boolean;
};

export type SystemSettingsPageAction =
  | { type: "settingsLoaded"; settings: Settings; saved?: DraftField }
  | { type: "searchProxyChanged"; value: string }
  | { type: "apiKeyInputChanged"; provider: ApiKeyProvider; input: string }
  | { type: "apiKeySaved"; provider: ApiKeyProvider; settings: Settings }
  | { type: "globalProxyChanged"; value: string }
  /** The cached global proxy changed (the proxy pool activated an entry, or a save settled). */
  | { type: "globalProxySynced"; value: string }
  /** The global proxy input was saved: it follows the stored value again. */
  | { type: "globalProxySaved"; value: string }
  | { type: "retentionChanged"; value: string }
  | { type: "retentionSaved"; days: number }
  | { type: "runtimeChanged"; patch: Partial<RuntimeSettings> };

export const initialSystemSettingsPageState: SystemSettingsPageState = {
  dirty: {},
  switches: {
    trafficCapture: false,
    agentTrafficBinding: false,
    injectPlanner: true,
    injectWorker: true,
    noaCompaction: false,
  },
  webSearch: { enabled: false, backend: "ddgs", proxy: "" },
  apiKeys: {
    brave: { set: false, input: "" },
    tavily: { set: false, input: "" },
    keenable: { set: false, input: "" },
  },
  globalProxy: "",
  globalProxyDirty: false,
  runtime: { pythonInterpreter: "", workers: "3" },
  trafficRetention: "0",
  retentionDirty: false,
};

function setApiKey(state: SystemSettingsPageState, provider: ApiKeyProvider, patch: Partial<ApiKeyField>) {
  const next = mergePatch(state.apiKeys[provider], patch);
  return next === state.apiKeys[provider] ? state : { ...state, apiKeys: { ...state.apiKeys, [provider]: next } };
}

/** Copies server settings into the form. Typed API keys are left alone (the server never returns them). */
function applySettings(state: SystemSettingsPageState, s: Settings): SystemSettingsPageState {
  let next = setSlice(
    state,
    "switches",
    mergePatch(state.switches, {
      trafficCapture: !!s.traffic_capture,
      agentTrafficBinding: !!s.agent_traffic_binding,
      injectPlanner: s.constraints_inject_planner !== false,
      injectWorker: s.constraints_inject_worker !== false,
      noaCompaction: !!s.noa_compaction,
    }),
  );
  next = setSlice(
    next,
    "webSearch",
    mergePatch(next.webSearch, {
      enabled: !!s.web_search_enabled,
      backend: s.web_search_backend || "ddgs",
      proxy: state.dirty.proxy ? state.webSearch.proxy : (s.web_search_proxy ?? ""),
    }),
  );
  next = setApiKey(next, "brave", { set: !!s.brave_key_set });
  next = setApiKey(next, "tavily", { set: !!s.tavily_key_set });
  next = setApiKey(next, "keenable", { set: !!s.keenable_key_set });
  // The global proxy draft is not taken from here: a save's response may
  // carry an older proxy than the cache. globalProxySynced sets it from the
  // committed cache value.
  if (!state.retentionDirty) {
    next = setSlice(next, "trafficRetention", String(s.traffic_retention_days ?? 0));
  }
  return setSlice(
    next,
    "runtime",
    mergePatch(next.runtime, {
      pythonInterpreter: state.dirty.pythonInterpreter ? state.runtime.pythonInterpreter : (s.python_interpreter ?? ""),
      workers: state.dirty.workers ? state.runtime.workers : String(s.workers ?? 3),
    }),
  );
}

export function systemSettingsPageReducer(
  state: SystemSettingsPageState,
  action: SystemSettingsPageAction,
): SystemSettingsPageState {
  switch (action.type) {
    case "settingsLoaded":
      return applySettings(
        action.saved ? { ...state, dirty: { ...state.dirty, [action.saved]: false } } : state,
        action.settings,
      );
    case "searchProxyChanged": {
      const next = setSlice(state, "webSearch", mergePatch(state.webSearch, { proxy: action.value }));
      return setSlice(next, "dirty", mergePatch(next.dirty, { proxy: true }));
    }
    case "retentionChanged": {
      const next = setSlice(state, "trafficRetention", action.value);
      return setSlice(next, "retentionDirty", true);
    }
    case "retentionSaved": {
      const next = setSlice(state, "trafficRetention", String(action.days));
      return setSlice(next, "retentionDirty", false);
    }
    case "apiKeyInputChanged":
      return setApiKey(state, action.provider, { input: action.input });
    case "apiKeySaved":
      return setApiKey(applySettings(state, action.settings), action.provider, { input: "" });
    case "globalProxyChanged": {
      const next = setSlice(state, "globalProxy", action.value);
      return setSlice(next, "globalProxyDirty", true);
    }
    case "globalProxySynced":
      return state.globalProxyDirty ? state : setSlice(state, "globalProxy", action.value);
    case "globalProxySaved":
      return setSlice(setSlice(state, "globalProxyDirty", false), "globalProxy", action.value);
    case "runtimeChanged": {
      const dirty = { ...state.dirty };
      if (action.patch.workers !== undefined) dirty.workers = true;
      if (action.patch.pythonInterpreter !== undefined) dirty.pythonInterpreter = true;
      return { ...state, dirty, runtime: mergePatch(state.runtime, action.patch) };
    }
  }
}
