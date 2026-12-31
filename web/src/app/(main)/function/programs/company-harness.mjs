import React from "react";

import { diffArrays } from "diff";
import ts from "typescript";

import { intlLocale, t } from "@/i18n";
import { api } from "@/lib/api";
import * as apiFetch from "@/lib/api-fetch";
import { setToken } from "@/lib/auth";
import * as coverage from "@/lib/coverage-frontier";
import * as format from "@/lib/format";
import * as clientStorage from "@/lib/local-storage.client";
import * as navigation from "@/lib/navigation";
import * as polling from "@/lib/polling";
import * as documents from "@/lib/program-documents";
import * as policy from "@/lib/program-policy";
import * as reports from "@/lib/program-reports";
import * as route from "@/lib/program-route";
import * as reportFiles from "@/lib/report-files";
import * as sortPreference from "@/lib/sort-preference";
import * as taskProgramPolicy from "@/lib/task-program-policy";
import { cn } from "@/lib/utils";

import * as assetsState from "../assets/_state/assets-page.reducer.ts";
import * as categoryState from "../tasks/_state/category-management-sheet.reducer.ts";
import * as concurrencyState from "../tasks/_state/concurrency-settings-dialog.reducer.ts";
import * as createTaskState from "../tasks/_state/create-task-sheet.reducer.ts";
import * as archivesState from "../tasks/_state/task-archives-panel.reducer.ts";
import * as tasksState from "../tasks/_state/tasks-page.reducer.ts";
import * as documentHistory from "./_components/document-history.tsx";
import * as policyState from "./policy-state.ts";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";

const A = { id: 1, name: "Program A", asset_count: 0, scope: [] };
const B = { id: 2, name: "Program B", asset_count: 0, scope: [] };
const programs = "/function/programs";
const assets = "/function/assets";
const directoryPath = "/api/companies";
const storage = new Map();
const localStorage = {
  get length() {
    return storage.size;
  },
  key: (index) => [...storage.keys()][index] ?? null,
  clear: () => storage.clear(),
  getItem: (key) => storage.get(key) ?? null,
  setItem: (key, value) => storage.set(key, value),
  removeItem: (key) => storage.delete(key),
};
function locationAt(path, base) {
  const url = new URL(path, base);
  url.replace = (next) => {
    url.href = next;
  };
  const { get, set } = Object.getOwnPropertyDescriptor(URL.prototype, "href");
  return Object.defineProperty(url, "href", {
    get,
    set: (next) => set.call(url, new URL(next, url).href),
  });
}
const browser = Object.assign(new EventTarget(), {
  location: locationAt(programs, "http://test.invalid"),
  localStorage,
  history: {
    pushState: (_state, _unused, url) => {
      browser.location = locationAt(url, browser.location);
    },
    replaceState: (_state, _unused, url) => {
      browser.location = locationAt(url, browser.location);
    },
  },
});
globalThis.window = browser;
const document = Object.assign(new EventTarget(), { cookie: "", visibilityState: "visible" });
globalThis.document = document;
Object.defineProperty(globalThis, "localStorage", { configurable: true, value: localStorage });
const companyStore = await import("@/stores/company/company-store");
const { useCompanyStore } = companyStore;
const active = () => useCompanyStore.getState().companyId;

const jsx = (type, props, key) => ({ type, props, key });
// Compile the original components. Only visual primitives and the Next router
// are substituted; the query hook, navigation, Zustand and HTTP client are real.
function moduleAt(file, dependencies) {
  const url = new URL(file, import.meta.url);
  const compiled = ts.transpileModule(readFileSync(url, "utf8"), {
    fileName: url.pathname,
    compilerOptions: { module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX, target: ts.ScriptTarget.ES2022 },
  }).outputText;
  const exports = {};
  vm.runInThisContext(`(function (exports, require) { ${compiled} })`, { filename: url.pathname })(exports, (id) => {
    if (Object.hasOwn(dependencies, id)) return dependencies[id];
    if (id.startsWith("@/components/") || id === "lucide-react" || id === "next/link" || id === "@dnd-kit/core")
      return new Proxy({}, { get: (_, name) => name });
    throw new Error(`Unexpected dependency: ${id}`);
  });
  return exports;
}

const common = {
  react: React,
  diff: { diffArrays },
  "react/jsx-runtime": { jsx, jsxs: jsx, Fragment: Symbol("Fragment") },
  "next/navigation": { usePathname: () => browser.location.pathname },
  "@/i18n": { intlLocale, t },
  "@/lib/coverage-frontier": coverage,
  "@/lib/format": format,
  "@/lib/local-storage.client": clientStorage,
  "@/lib/polling": polling,
  "@/lib/sort-preference": sortPreference,
  "./_state/category-management-sheet.reducer": categoryState,
  "./_state/concurrency-settings-dialog.reducer": concurrencyState,
  "./_state/create-task-sheet.reducer": createTaskState,
  "./_state/task-archives-panel.reducer": archivesState,
  "./_state/tasks-page.reducer": tasksState,
  "@/lib/api": { api },
  "@/lib/api-fetch": apiFetch,
  "@/lib/navigation": navigation,
  "@/lib/program-documents": documents,
  "@/lib/program-policy": policy,
  "@/lib/task-program-policy": taskProgramPolicy,
  "@/lib/program-reports": reports,
  "@/lib/report-files": reportFiles,
  "@/lib/program-route": route,
  "@/lib/utils": { cn },
  "@/lib/company-scope": {},
  "@/lib/http-href": {},
  "@/lib/status": {},
  "@/stores/company/company-store": companyStore,
  "./policy-state": policyState,
  "../policy-state": policyState,
  "./_state/assets-page.reducer": assetsState,
  "./_components/policy-view": {},
};
common["./rule-sections"] = moduleAt("./_components/rule-sections.tsx", common);
common["./_components/access-history"] = moduleAt("./_components/access-history.tsx", common);
common["../programs/_components/task-program-policy"] = moduleAt("./_components/task-program-policy.tsx", common);
common["./rules-page"] = moduleAt("./_components/rules-page.tsx", common);
common["./_components/policy-forms"] = moduleAt("./_components/policy-forms.tsx", common);
common["./_components/policy-import"] = moduleAt("./_components/policy-import.tsx", {
  ...common,
  "../policy-state": policyState,
});
common["./use-markdown-textarea"] = moduleAt("./_components/use-markdown-textarea.ts", common);
common["./report-templates"] = moduleAt("./_components/report-templates.tsx", common);
common["./use-report-request"] = moduleAt("./_components/use-report-request.ts", common);
common["./report-files"] = moduleAt("./_components/report-files.tsx", common);
common["./text-diff"] = moduleAt("./_components/text-diff.tsx", common);
common["./report-history"] = moduleAt("./_components/report-history.tsx", common);
common["./report-proposal"] = moduleAt("./_components/report-proposal.tsx", common);
common["./_components/program-reports"] = moduleAt("./_components/program-reports.tsx", common);
common["./_components/program-documents"] = moduleAt("./_components/program-documents.tsx", {
  ...common,
  "./document-history": documentHistory,
  "../policy-state": policyState,
});
const queryHook = moduleAt("../../../../hooks/use-query-state.ts", common);

function fixture(t, { defer = () => false } = {}) {
  const views = new Set();
  const calls = [];
  const toasts = [];
  const props = {
    ...common,
    "@/hooks/use-query-state": queryHook,
    "@/components/ui/sidebar": {
      SidebarMenu: "SidebarMenu",
      SidebarMenuButton: "SidebarMenuButton",
      SidebarMenuItem: "SidebarMenuItem",
      useSidebar: () => ({ isMobile: false, setOpenMobile: () => undefined }),
    },
    sonner: { toast: { success: (message) => toasts.push(message), error: (message) => toasts.push(message) } },
  };
  useCompanyStore.setState(useCompanyStore.getInitialState(), true);
  storage.clear();
  setToken("test-session");
  useCompanyStore.getState().setCompany(null);
  t.after(() => {
    for (const view of views) view.unmount();
    useCompanyStore.setState(useCompanyStore.getInitialState(), true);
  });
  t.mock.method(globalThis, "fetch", (path, init = {}) => {
    const call = { path, method: init.method ?? "GET", signal: init.signal, body: init.body };
    calls.push(call);
    if (defer(call) || path === directoryPath || (call.method === "DELETE" && path.startsWith(`${directoryPath}/`))) {
      Object.assign(call, Promise.withResolvers());
      return call.promise;
    }
    if (/^\/api\/programs\/\d+\/documents$/.test(path) && call.method === "GET")
      return Promise.resolve(Response.json([]));
    if (path === "/api/task-categories") return Promise.resolve(Response.json({ categories: [] }));
    if (path === "/api/assets/counts") return Promise.resolve(Response.json({}));
    if (path.startsWith("/api/assets?")) return Promise.resolve(Response.json({ assets: [], total: 0 }));
    if (path === "/api/tasks" || path.startsWith("/api/tasks?"))
      return Promise.resolve(Response.json({ tasks: [], active: "" }));
    assert.fail(`unexpected request: ${call.method} ${path}`);
  });

  function render() {
    for (let i = 0; i < 20; i++) {
      if (![...views].some((view) => view.dirty())) return;
      for (const view of views) if (view.dirty()) view.render();
    }
    assert.fail("Component effects did not settle");
  }
  function visit(path) {
    browser.location = locationAt(path, browser.location);
    browser.dispatchEvent(new Event("popstate"));
    for (const view of views) view.invalidate();
    render();
  }
  function mount(component, expand = false) {
    const view = hookHost(component, expand);
    views.add(view);
    render();
    return view;
  }
  function lastRequest(path = directoryPath) {
    const call = calls.findLast((call) => call.path === path && call.resolve && !call.replied);
    assert.ok(call, `missing in-flight request: ${path}`);
    return call;
  }
  async function flush() {
    // Let the real transport and React effect continuations settle without
    // waiting for unrelated unresolved requests.
    await new Promise(setImmediate);
    render();
  }
  async function respond(call, response) {
    call.replied = true;
    call.resolve(response);
    await flush();
  }
  function reply(call, body, status = 200) {
    return respond(call, Response.json(body, { status }));
  }
  function sidebar() {
    return mount(moduleAt("../../_components/sidebar/company-switcher.tsx", props).CompanySwitcher);
  }
  function programsPage({ renderPolicies = false } = {}) {
    const dependencies = renderPolicies
      ? {
          ...props,
          "./_components/policy-view": moduleAt("./_components/policy-view.tsx", {
            ...common,
            "../policy-state": policyState,
          }),
        }
      : props;
    return mount(moduleAt("./page.tsx", dependencies).default, renderPolicies);
  }
  function assetsPage() {
    return mount(moduleAt("../assets/page.tsx", props).default);
  }
  function reportsPage() {
    return mount(moduleAt("../reports/page.tsx", props).default, true);
  }
  function tasksPage() {
    return mount(moduleAt("../tasks/page.tsx", props).default);
  }
  return {
    calls,
    toasts,
    visit,
    render,
    mount,
    lastRequest,
    reply,
    flush,
    sidebar,
    programsPage,
    reportsPage,
    assetsPage,
    tasksPage,
  };
}

let nextId = 0;
function hookHost(component, expand) {
  const slots = [];
  let children = new Map();
  let tree;
  let index;
  let dirty = true;
  let mounted = true;
  const layout = [];
  const passive = [];
  const invalidate = () => {
    if (mounted) dirty = true;
  };
  const makeState = (initial) => {
    const i = index++;
    slots[i] ??= {
      value: initial(),
      set(update) {
        const value = update(slots[i].value);
        if (!Object.is(slots[i].value, value)) invalidate();
        slots[i].value = value;
      },
    };
    return slots[i];
  };
  const matches = (slot, deps) =>
    slot && deps && slot.deps?.length === deps.length && deps.every((item, i) => Object.is(item, slot.deps[i]));
  function effect(queue, run, deps) {
    const i = index++;
    const old = slots[i];
    if (matches(old, deps)) return;
    queue.push(() => {
      old?.cleanup?.();
      slots[i] = { deps, cleanup: run() };
    });
  }
  function memo(compute, deps) {
    const i = index++;
    if (!matches(slots[i], deps)) slots[i] = { deps, value: compute() };
    return slots[i].value;
  }
  const dispatcher = {
    useState(initial) {
      const slot = makeState(() => (typeof initial === "function" ? initial() : initial));
      slot.dispatch ??= (next) => slot.set((old) => (typeof next === "function" ? next(old) : next));
      return [slot.value, slot.dispatch];
    },
    useReducer(reduce, input, initialize) {
      const slot = makeState(() => (initialize ? initialize(input) : input));
      slot.dispatch ??= (action) => slot.set((old) => reduce(old, action));
      return [slot.value, slot.dispatch];
    },
    useRef(initial) {
      const i = index++;
      slots[i] ??= { current: initial };
      return slots[i];
    },
    useId() {
      return makeState(() => `test-${++nextId}`).value;
    },
    useMemo: memo,
    useCallback: (callback, deps) => memo(() => callback, deps),
    useLayoutEffect: (run, deps) => effect(layout, run, deps),
    useEffect: (run, deps) => effect(passive, run, deps),
    useDebugValue: () => undefined,
    useSyncExternalStore(subscribe, snapshot) {
      effect(layout, () => subscribe(invalidate), [subscribe]);
      return snapshot();
    },
  };
  function renderChildren() {
    const next = new Map();
    function renderNode(node, path, dialogOpen) {
      if (Array.isArray(node)) return node.map((item, i) => renderNode(item, `${path}:${item?.key ?? i}`, dialogOpen));
      if (!node?.props) return node;
      if (node.type === "DialogContent" && !dialogOpen) return null;
      if (typeof node.type !== "function") {
        return {
          ...node,
          props: {
            ...node.props,
            children: renderNode(
              node.props.children,
              `${path}/${String(node.type)}`,
              node.type === "Dialog" ? node.props.open : dialogOpen,
            ),
          },
        };
      }
      const key = `${path}/${node.key ?? ""}`;
      let child = children.get(key);
      if (child?.type !== node.type) {
        child?.host.unmount();
        child = {
          type: node.type,
          props: node.props,
          host: hookHost(() => child.type(child.props), true),
        };
      }
      child.props = node.props;
      next.set(key, child);
      child.host.render();
      return { ...node, rendered: child.host.tree() };
    }
    tree = renderNode(tree, "root", false);
    for (const [key, child] of children) if (!next.has(key)) child.host.unmount();
    children = next;
  }
  return {
    invalidate,
    dirty: () => mounted && (dirty || [...children.values()].some((child) => child.host.dirty())),
    tree: () => tree,
    render() {
      index = 0;
      dirty = false;
      const internals = React.__CLIENT_INTERNALS_DO_NOT_USE_OR_WARN_USERS_THEY_CANNOT_UPGRADE;
      const old = internals.H;
      internals.H = dispatcher;
      try {
        tree = component();
      } finally {
        internals.H = old;
      }
      for (const run of layout.splice(0)) run();
      for (const run of passive.splice(0)) run();
      if (expand) renderChildren();
    },
    unmount() {
      if (!mounted) return;
      mounted = false;
      for (const slot of slots) slot?.cleanup?.();
      for (const child of children.values()) child.host.unmount();
      children.clear();
    },
    find: (predicate) => find(tree, predicate),
  };
}

function find(node, predicate) {
  if (Array.isArray(node)) return node.map((child) => find(child, predicate)).find(Boolean);
  if (!node?.props) return undefined;
  return predicate(node) ? node : find(node.rendered ?? node.props.children, predicate);
}
const item = (sidebar, company) => sidebar.find((node) => node.props.value === `${company.name} ${company.id}`);
const openSidebar = (env, sidebar) => {
  sidebar.find((node) => node.type === "Popover").props.onOpenChange(true);
  env.render();
};
function confirmDelete(env, view, company = A) {
  view.find((node) => node.props["aria-label"] === `Delete program ${company.name}`).props.onClick();
  env.render();
  const dialog = view.find((node) => node.type === "AlertDialog" && node.props.open);
  find(dialog, (node) => node.type === "AlertDialogAction").props.onClick({ preventDefault: () => undefined });
  env.render();
  return env.lastRequest(`/api/companies/${company.id}`);
}

const panel = (view) => view.find((node) => typeof node.props.reloadDirectory === "function");
const picker = (view) => view.find((node) => node.props["aria-label"] === "Switch program");
function assertStored(company) {
  const expected = { companyId: company?.id ?? null, companyName: company?.name ?? "" };
  const { companyId, companyName } = useCompanyStore.getState();
  assert.deepEqual({ companyId, companyName }, expected);
  assert.deepEqual(JSON.parse(localStorage.getItem("artex-active-company")).state, expected);
}

async function assertUnfilteredRequests(env) {
  // Tasks and Assets obtain their API filter from this Zustand state.
  const cursor = env.calls.length;
  await api.tasks(active());
  await api.assets("ip", 50, 0, active());
  assert.deepEqual(
    env.calls.slice(cursor).map(({ path }) => path),
    ["/api/tasks", "/api/assets?type=ip&limit=50&offset=0"],
  );
}

export {
  A,
  active,
  assertStored,
  assertUnfilteredRequests,
  assets,
  B,
  browser,
  confirmDelete,
  directoryPath,
  fixture,
  item,
  localStorage,
  openSidebar,
  panel,
  picker,
  programs,
  useCompanyStore,
};
