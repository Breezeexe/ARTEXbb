import * as nextServer from "next/server.js";

import ts from "typescript";

import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import { sep } from "node:path";
import { test } from "node:test";
import vm from "node:vm";

const transpile = (file) =>
  ts.transpileModule(readFileSync(new URL(file, import.meta.url), "utf8"), {
    compilerOptions: { module: ts.ModuleKind.CommonJS, target: ts.ScriptTarget.ES2022 },
  }).outputText;
const sources = {
  "@/lib/cookie.client": transpile("../src/lib/cookie.client.ts"),
  "@/lib/auth": transpile("../src/lib/auth.ts"),
  "@/lib/api-fetch": transpile("../src/lib/api-fetch.ts"),
  "@/lib/chunked-upload": transpile("../src/lib/chunked-upload.ts"),
  "@/lib/types": transpile("../src/lib/types.ts"),
  "@/lib/api": transpile("../src/lib/api.ts"),
  "@/lib/local-session": transpile("../src/lib/local-session.ts"),
  "@/lib/navigation": transpile("../src/lib/navigation.ts"),
  proxy: transpile("../src/proxy.ts"),
};

// browser loads the API client against a fake browser with a stored session.
// respond(url, init) returns { status, body } for each request.
function browser(respond, protocol = "https:", active = true) {
  const storage = new Map([["artex_token", "synthetic-session"]]);
  const window = Object.assign(new EventTarget(), { location: { protocol, href: "/tasks" } });
  const downloads = [];
  const revokedObjectURLs = [];
  const document = {
    cookie: "artex_token=1",
    body: {
      appendChild(link) {
        downloads.push(link);
      },
    },
    createElement(tag) {
      assert.equal(tag, "a");
      return {
        click() {
          this.clicked = true;
        },
        remove() {
          this.removed = true;
        },
      };
    },
  };
  const requests = [];
  const sseCalls = [];
  const loaded = {};
  const load = (name) => {
    if (!loaded[name]) {
      loaded[name] = {};
      vm.runInNewContext(sources[name], {
        exports: loaded[name],
        require,
        window,
        process: { env: {} },
        document,
        Event,
        AbortSignal,
        DOMException,
        FormData,
        URLSearchParams,
        URL: class extends URL {
          static createObjectURL() {
            return "blob:fixture";
          }
          static revokeObjectURL(url) {
            revokedObjectURLs.push(url);
          }
        },
        localStorage: {
          getItem: (k) => storage.get(k) ?? null,
          setItem: (k, v) => storage.set(k, v),
          removeItem: (k) => storage.delete(k),
        },
        fetch: async (url, init) => {
          requests.push({ url, init });
          const { status, body = "" } = await respond(url, init);
          return {
            status,
            ok: status >= 200 && status < 300,
            json: async () => JSON.parse(body),
            text: async () => body,
            blob: async () => body,
            headers: { get: () => null },
          };
        },
      });
    }
    return loaded[name];
  };
  function require(name) {
    if (Object.hasOwn(sources, name)) return load(name);
    if (name === "next/server") return nextServer;
    if (name === "@/i18n") return { t: (key, vars) => key.replace(/\{(\w+)\}/g, (_, k) => String(vars?.[k])) };
    if (name === "@/lib/mock/enabled") return { MOCK: false };
    if (name === "@/lib/mock/handler") return { mockHandle: () => assert.fail("unexpected mock request") };
    if (name === "@/lib/sse")
      return {
        SSEStream: class {
          constructor(...args) {
            sseCalls.push(args);
          }
        },
      };
    throw new Error(`Unexpected import: ${name}`);
  }
  if (active) load("@/lib/auth").setToken("synthetic-session");
  return {
    ...load("@/lib/auth"),
    ...load("@/lib/api-fetch"),
    ...load("@/lib/api"),
    ...load("@/lib/local-session"),
    ...load("proxy"),
    sseCalls,
    storage,
    window,
    document,
    requests,
    downloads,
    revokedObjectURLs,
  };
}

test("the route guard never depends on a cookie, and only retired pages redirect", () => {
  const b = browser(() => assert.fail("no request expected"), "http:", false);
  for (const cookie of ["", "artex_token=1"]) {
    const redirect = (path) =>
      b.proxy(new nextServer.NextRequest(`http://localhost${path}`, { headers: { cookie } })).headers.get("location");
    assert.equal(redirect("/"), null);
    assert.equal(redirect("/dashboard"), null);
    assert.equal(redirect("/function/programs"), null);
    for (const path of ["/login", "/setup", "/login/", "/setup/"]) {
      assert.equal(redirect(path), "http://localhost/dashboard");
    }
  }
});

const issued = { status: 200, body: '{"token":"local-fixture"}' };
const confirmed = { status: 200, body: '{"id":1,"username":"ARTEX","auth_method":"local_workspace"}' };

test("first visit and upgrade verify a fresh local session before publishing it, without a provider", async () => {
  for (const firstVisit of [true, false]) {
    const pending = Promise.withResolvers();
    const requested = Promise.withResolvers();
    const b = browser(
      (url) => {
        if (url === "/api/auth/workspace") return issued;
        requested.resolve();
        return pending.promise;
      },
      "http:",
      false,
    );
    if (firstVisit) b.storage.clear();
    const result = b.openVerifiedWorkspaceSession(new AbortController().signal);
    assert.equal(b.requests[0]?.url, "/api/auth/workspace");
    await requested.promise;
    assert.equal(b.getToken(), null);
    const [create, check] = b.requests;
    assert.equal(create.init.headers.Authorization, undefined);
    assert.equal(create.init.method, "POST");
    assert.equal(create.init.headers["Content-Type"], "application/json");
    assert.equal(create.init.cache, "no-store");
    assert.equal(check.url, "/api/me");
    assert.equal(check.init.headers.Authorization, "Bearer local-fixture");
    assert.equal(check.init.cache, "no-store");
    pending.resolve(confirmed);
    assert.equal(await result, "ready");
    assert.equal(b.getToken(), "local-fixture");
    assert.equal(b.storage.has("artex_token"), false);
    assert.ok(!b.document.cookie.includes("local-fixture"));
    assert.equal(b.window.location.href, "/tasks");
  }
});

test("switching, removing or losing an AI profile leaves local programs and documents accessible", async () => {
  const b = browser((url) => {
    switch (url) {
      case "/api/llm/profiles/active":
        return { status: 200, body: '{"ok":true}' };
      case "/api/llm/profiles/1":
        return { status: 200, body: '{"deleted":1}' };
      case "/api/llm/profiles/reload":
        return { status: 503, body: '{"error":"Provider offline"}' };
      case "/api/companies":
        return { status: 200, body: '[{"id":1,"name":"Local"}]' };
      case "/api/workspace/read?path=note.md":
        return { status: 200, body: '{"content":"Local note"}' };
      default:
        return assert.fail(`unexpected request: ${url}`);
    }
  });
  await b.api.activateLLMProfile("2");
  await b.api.deleteLLMProfile("1");
  await assert.rejects(b.api.reloadActiveLLMProfile(), /Provider offline/);
  assert.equal((await b.api.companies())[0].name, "Local");
  assert.equal((await b.api.workspaceRead("note.md")).content, "Local note");
  for (const { init } of b.requests) assert.equal(init.headers.Authorization, "Bearer synthetic-session");
});

test("inconclusive workspace checks stay closed without redirecting or replaying requests", async () => {
  for (const response of [
    { status: 401 },
    { status: 403 },
    { status: 503 },
    { status: 204 },
    { status: 200, body: "{}" },
    { status: 200, body: '{"id":1,"username":"ARTEX","auth_method":"password"}' },
  ]) {
    for (const failAt of ["/api/auth/workspace", "/api/me"]) {
      const b = browser((url) => (url === failAt ? response : issued), "http:", false);
      assert.equal(await b.openVerifiedWorkspaceSession(new AbortController().signal), "unavailable");
      assert.equal(b.getToken(), null);
      assert.equal(b.window.location.href, "/tasks");
      assert.equal(b.requests.length, failAt === "/api/me" ? 2 : 1);
    }
  }
});

test("a hung workspace session check times out and can be retried without a password", async (t) => {
  const deadline = new AbortController();
  t.mock.method(AbortSignal, "timeout", () => deadline.signal);
  const b = browser(
    (_, { signal }) => new Promise((_, reject) => signal.addEventListener("abort", () => reject(signal.reason))),
    "http:",
    false,
  );
  const result = b.openVerifiedWorkspaceSession(new AbortController().signal);
  deadline.abort();
  assert.ok(b.requests[0].init.signal.aborted);
  assert.equal(await result, "unavailable");
  assert.equal(b.getToken(), null);
});

test("a late workspace response cannot replace a newer session after unmount", async () => {
  const { promise, resolve } = Promise.withResolvers();
  const b = browser(() => promise, "http:", false);
  const controller = new AbortController();
  const result = b.openVerifiedWorkspaceSession(controller.signal);
  controller.abort();
  b.setToken("new-session");
  resolve(issued);
  assert.notEqual(await result, "ready");
  assert.equal(b.getToken(), "new-session");
  assert.equal(b.requests.length, 1);
});

test("HAR export keeps the active company and other traffic filters", async () => {
  for (const company of [42, null, undefined]) {
    const b = browser(() => ({ status: 200, body: "fixture HAR" }));
    await b.api.trafficExportHAR({
      company,
      host: "api.example.test",
      method: "GET",
      since: "2026-06-01T08:00:00Z",
      until: "2026-06-01T09:00:00Z",
    });
    const url = new URL(b.requests[0].url, "https://console.test");
    assert.equal(url.pathname, "/api/traffic/export/har");
    assert.equal(url.searchParams.get("company"), company == null ? null : String(company));
    assert.equal(url.searchParams.get("host"), "api.example.test");
    assert.equal(url.searchParams.get("method"), "GET");
    assert.equal(url.searchParams.get("since"), "2026-06-01T08:00:00Z");
    assert.equal(url.searchParams.get("until"), "2026-06-01T09:00:00Z");
    assert.equal(b.downloads[0].download, "artex-traffic.har");
    assert.equal(b.downloads[0].clicked, true);
    assert.equal(b.downloads[0].removed, true);
    assert.deepEqual(b.revokedObjectURLs, ["blob:fixture"]);
  }
});

test("apiFetch sends the bearer token and keeps the caller's headers", async () => {
  const b = browser(() => ({ status: 200, body: "{}" }));
  const r = await b.apiFetch("/intercept/tool-config", {
    method: "PUT",
    headers: { "Content-Type": "application/json" },
  });
  assert.equal(r.status, 200);
  assert.equal(b.requests[0].url, "/api/intercept/tool-config");
  assert.equal(b.requests[0].init.method, "PUT");
  assert.equal(b.requests[0].init.headers.Authorization, "Bearer synthetic-session");
  assert.equal(b.requests[0].init.headers["Content-Type"], "application/json");
  assert.equal(b.window.location.href, "/tasks");
});

test("apiFetch keeps credentials same-origin and refuses redirects, even if the caller asks otherwise", async () => {
  const b = browser(() => ({ status: 200, body: "{}" }));
  await b.apiFetch("/tasks", { credentials: "include", redirect: "follow" });
  assert.equal(b.requests[0].init.credentials, "same-origin");
  assert.equal(b.requests[0].init.redirect, "error");
});

// http() and every API call that used to call fetch itself.
const callers = {
  "http()": (b) => b.http("/tasks"),
  workspaceUpload: (b) => b.api.workspaceUpload("dir", []),
  workspaceDownload: (b) => b.api.workspaceDownload("a.txt"),
  exportFindings: (b) => b.api.exportFindings({ format: "csv", scope: "all" }),
  downloadFindingTrafficBody: (b) => b.api.downloadFindingTrafficBody("1", "2", "request"),
  trafficBlob: (b) => b.api.trafficBlob("abc"),
  trafficExportHAR: (b) => b.api.trafficExportHAR(),
  report: (b) => b.api.report(),
  chatUpload: (b) => b.api.chatUpload("task", "1", []),
  uploadSkill: (b) => b.api.uploadSkill({ name: "s.zip" }),
  interceptGetToolConfig: (b) => b.api.interceptGetToolConfig(),
  interceptSetToolConfig: (b) => b.api.interceptSetToolConfig([]),
};

for (const [name, call] of Object.entries(callers)) {
  test(`${name}: a 401 retires the workspace session without a redirect`, async () => {
    const b = browser(() => ({ status: 401, body: '{"error":"token is invalid or expired"}' }));
    await assert.rejects(call(b), /^Error: Unauthorized$/);
    assert.equal(b.requests.length, 1);
    assert.ok(b.requests[0].url.startsWith("/api/"), b.requests[0].url);
    assert.equal(b.requests[0].init.headers.Authorization, "Bearer synthetic-session");
    assert.equal(b.getToken(), null);
    assert.equal(b.window.location.href, "/tasks");
  });

  test(`${name}: a 403 throws ForbiddenError and keeps the session`, async () => {
    const b = browser(() => ({ status: 403, body: '{"error":"Forbidden"}' }));
    const err = await call(b).then(
      () => assert.fail("expected a rejection"),
      (e) => e,
    );
    assert.ok(err instanceof b.ForbiddenError, String(err));
    assert.ok(err instanceof b.ApiError);
    assert.equal(err.status, 403);
    assert.equal(err.message, "Forbidden");
    assert.equal(b.getToken(), "synthetic-session");
    assert.equal(b.window.location.href, "/tasks");
  });
}

test("a 403 without a JSON body keeps the status-based message http() used", async () => {
  const b = browser(() => ({ status: 403, body: "" }));
  await assert.rejects(b.http("/tasks", { method: "POST", body: "{}" }), (e) => {
    assert.ok(e instanceof b.ForbiddenError);
    assert.equal(e.message, "POST /tasks: 403");
    return true;
  });
});

test("other errors from http() are unchanged", async () => {
  const b = browser(() => ({ status: 409, body: '{"error":"already running"}' }));
  await assert.rejects(b.http("/tasks"), (e) => {
    assert.ok(e instanceof b.ApiError);
    assert.ok(!(e instanceof b.ForbiddenError));
    assert.equal(e.status, 409);
    assert.equal(e.message, "already running");
    return true;
  });
  assert.equal(b.window.location.href, "/tasks");
});

test("openSSE wires the token getter and clearSession into SSEStream", () => {
  const b = browser(() => assert.fail("no request expected"));
  assert.throws(() => b.openSSE("https://example.invalid/events"));
  b.openSSE("/api/events");
  assert.equal(b.sseCalls.length, 1);
  const [url, getToken, unauthorized] = b.sseCalls[0];
  assert.equal(url, "/api/events");
  assert.equal(getToken, b.getToken);
  assert.equal(unauthorized, b.clearSession);
});

test("FormData uploads leave Content-Type to the browser", async () => {
  for (const call of [
    (b) => b.api.workspaceUpload("dir", []),
    (b) => b.api.chatUpload("task", "1", []),
    (b) => b.api.uploadSkill({ name: "s.zip" }),
  ]) {
    const b = browser(() => ({ status: 200, body: "{}" }));
    await call(b);
    assert.equal(b.requests.length, 1);
    assert.equal(new Headers(b.requests[0].init.headers).get("Content-Type"), null);
  }
});

// Only the shared helper and the SSE client touch the network directly. Everything
// else goes through apiFetch, so 401 and 403 are handled in one place. The parse
// ignores comments and string literals; aliases of fetch cannot be detected.
test("no other source file calls the network directly", () => {
  const src = new URL("../src/", import.meta.url);
  const allowed = new Set(["lib/api-fetch.ts", "lib/sse.ts"]);
  const direct = (file, text) => {
    const kinds = {
      tsx: ts.ScriptKind.TSX,
      jsx: ts.ScriptKind.JSX,
      js: ts.ScriptKind.JS,
      mjs: ts.ScriptKind.JS,
      cjs: ts.ScriptKind.JS,
    };
    const kind = kinds[file.slice(file.lastIndexOf(".") + 1)] ?? ts.ScriptKind.TS;
    const sf = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true, kind);
    let found = false;
    const visit = (node) => {
      if (found) return;
      if (ts.isCallExpression(node)) {
        const callee = node.expression;
        if (ts.isIdentifier(callee)) {
          if (callee.text === "fetch" || callee.text === "sendBeacon") found = true;
        } else if (ts.isPropertyAccessExpression(callee)) {
          const name = callee.name.text;
          const base = callee.expression;
          if (name === "fetch" && ts.isIdentifier(base) && ["window", "globalThis", "self"].includes(base.text))
            found = true;
          if (name === "sendBeacon") found = true;
        }
      } else if (ts.isNewExpression(node)) {
        const callee = node.expression;
        if (ts.isIdentifier(callee) && ["XMLHttpRequest", "EventSource"].includes(callee.text)) found = true;
      }
      ts.forEachChild(node, visit);
    };
    visit(sf);
    return found;
  };
  const offenders = [];
  for (const entry of readdirSync(src, { recursive: true })) {
    const file = String(entry).split(sep).join("/");
    if (!/\.(ts|tsx|js|mjs|cjs|jsx)$/.test(file) || allowed.has(file)) continue;
    if (/\.(test|spec)\.[cm]?[jt]sx?$/.test(file)) continue;
    if (direct(file, readFileSync(new URL(file, src), "utf8"))) offenders.push(file);
  }
  assert.deepEqual(offenders, []);
});
