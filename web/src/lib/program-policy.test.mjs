import { getToken, setToken } from "@/lib/auth";

import { ApiError } from "./api-fetch.ts";
import { isPolicyJSON, isPolicyText, parsePolicyObjectFields, policyApi } from "./program-policy.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

const company = 4;
const policy = 27;
const collection = `/api/companies/${company}/policy-versions`;
const detail = `${collection}/${policy}`;
const approved = { status: "approved", actor_id: 1, reason: "Reviewed", decided_at: "2026-01-03T00:00:00Z" };
const revoked = { ...approved, status: "revoked", reason: "Superseded", decided_at: "2026-01-04T00:00:00Z" };
const draft = {
  company_id: company,
  policy_version_id: policy,
  revision: 1,
  version_label: "1.0",
  source_type: "manual",
  source_url: "https://example.test/policy",
  status: "draft",
  created_by: "user:1",
  created_at: "2026-01-02T00:00:00Z",
  content_sha256: "a".repeat(64),
  decisions: [],
};
const normalized = '{"number":9007199254740993,"tiny":0.0000000000000000000010,"nested":{"ambiguities":[]}}';
const ambiguities = '[{"operator_note":"<b>review</b>","nested":[9007199254740999]}]';
const input = {
  version_label: "1.0",
  source_type: "manual",
  source_document: '<img src="bad" onerror="bad">\nstatus: approved',
  source_url: "https://example.test/policy",
  normalized_policy: normalized,
  ambiguities,
};
const detailBody = `{${JSON.stringify({ ...draft, source_document: input.source_document }).slice(1, -1)},"normalized_policy":${normalized},"ambiguities":${ambiguities}}`;

function respondsWith(t, ...responses) {
  const calls = [];
  t.mock.method(globalThis, "fetch", async (path, init) => {
    calls.push({ path, ...init });
    const [status, body] = responses.shift();
    return new Response(body, { status });
  });
  return calls;
}

function statusIs(status) {
  return (error) =>
    error instanceof ApiError && error.status === status && error.message === "Program policy request failed";
}

test("all five operations use only scoped GET/POST requests; draft creation does not approve", async (t) => {
  const approvedMetadata = { ...draft, status: "approved", decisions: [approved] };
  const revokedMetadata = { ...draft, status: "revoked", decisions: [approved, revoked] };
  const calls = respondsWith(
    t,
    [200, JSON.stringify([{ ...draft, source_document: "unexpected", normalized_policy: {}, ambiguities: [] }])],
    [200, detailBody],
    [201, JSON.stringify(draft)],
    [200, JSON.stringify(approvedMetadata)],
    [200, JSON.stringify(revokedMetadata)],
  );
  const { signal } = new AbortController();
  assert.deepEqual(await policyApi.list(company, signal), [draft]);
  assert.deepEqual(await policyApi.get(company, policy, signal), {
    ...draft,
    source_document: input.source_document,
    normalized_policy: normalized,
    ambiguities,
  });
  assert.deepEqual(
    await policyApi.create(
      company,
      { ...input, status: "approved", actor_id: 7, created_by: "other", company_id: 5 },
      signal,
    ),
    draft,
  );
  assert.equal(calls.length, 3, "create sends exactly one request");
  assert.deepEqual(await policyApi.decide(company, policy, "approve", "Reviewed", signal), approvedMetadata);
  assert.deepEqual(await policyApi.decide(company, policy, "revoke", "Superseded", signal), revokedMetadata);
  assert.deepEqual(
    calls.map(({ method, path }) => [method, path]),
    [
      ["GET", collection],
      ["GET", detail],
      ["POST", collection],
      ["POST", `${detail}/approve`],
      ["POST", `${detail}/revoke`],
    ],
  );
  assert.equal(
    calls[2].body,
    `{${JSON.stringify({ version_label: input.version_label, source_type: input.source_type, source_url: input.source_url, source_document: input.source_document }).slice(1, -1)},"normalized_policy":${normalized},"ambiguities":${ambiguities}}`,
  );
  assert.deepEqual(JSON.parse(calls[3].body), { expected_status: "draft", reason: "Reviewed" });
  assert.deepEqual(JSON.parse(calls[4].body), { expected_status: "approved", reason: "Superseded" });
  for (const { body, cache, credentials, headers, method, redirect, signal: actualSignal } of calls) {
    assert.equal(cache, "no-store");
    assert.equal(credentials, "same-origin");
    assert.equal(redirect, "error");
    assert.equal(actualSignal, signal);
    assert.equal(headers["Content-Type"], method === "POST" ? "application/json" : undefined);
    if (method === "GET") assert.equal(body, undefined);
  }
});

test("optional draft fields may be omitted without sending placeholder values", async (t) => {
  const calls = respondsWith(t, [201, JSON.stringify(draft)]);
  await policyApi.create(company, { source_type: "manual", source_document: "rules", normalized_policy: "{}" });
  assert.deepEqual(JSON.parse(calls[0].body), {
    source_type: "manual",
    source_document: "rules",
    normalized_policy: {},
  });
});

test("create a program with only its name and verbatim rules, then reopen the returned first draft", async (t) => {
  const calls = respondsWith(t, [201, JSON.stringify(draft)], [200, detailBody]);
  const version = await policyApi.createProgram({ ...input, name: "Program A", company_id: 8, status: "approved" });
  assert.equal(calls[0].method, "POST");
  assert.equal(calls[0].path, "/api/programs");
  assert.equal(calls[0].cache, "no-store");
  assert.deepEqual(JSON.parse(calls[0].body), { name: "Program A", source_document: input.source_document });
  const reopened = await policyApi.get(version.company_id, version.policy_version_id);
  assert.equal(reopened.source_document, input.source_document);
  assert.equal(reopened.status, "draft");
  assert.equal(reopened.revision, 1);
});

test("creation rejects invalid ownership, later revisions and non-draft responses", async (t) => {
  const request = { name: "Program A", source_document: "rules" };
  respondsWith(
    t,
    [201, JSON.stringify({ ...draft, company_id: 0 })],
    [201, JSON.stringify({ ...draft, revision: 2 })],
    [201, JSON.stringify({ ...draft, status: "approved", decisions: [approved] })],
  );
  for (let i = 0; i < 3; i++) await assert.rejects(policyApi.createProgram(request), statusIs(500));
});

test("leaving the new program page retires a late creation response before React cleanup", async (t) => {
  const previous = Object.getOwnPropertyDescriptor(globalThis, "window");
  const location = new URL("https://example.invalid/function/programs/new/");
  Object.defineProperty(globalThis, "window", { configurable: true, value: { location } });
  t.after(() => {
    if (previous) Object.defineProperty(globalThis, "window", previous);
    else Reflect.deleteProperty(globalThis, "window");
  });
  const response = t.mock.method(globalThis, "fetch", () => assert.fail("unexpected request"));
  for (const status of [201, 401]) {
    location.pathname = "/function/programs/new/";
    const pending = Promise.withResolvers();
    response.mock.mockImplementation(() => pending.promise);
    const created = policyApi.createProgram({ name: "Program A", source_document: "rules" });
    location.pathname = "/dashboard/";
    pending.resolve(Response.json(draft, { status }));
    await assert.rejects(created, { name: "AbortError" });
  }
});

test("invalid inputs do not reach fetch and oversized input is measured in UTF-8 bytes", async (t) => {
  const calls = respondsWith(t);
  await assert.rejects(policyApi.list("../2"), statusIs(400));
  await assert.rejects(policyApi.get(company, Number.MAX_SAFE_INTEGER + 1), statusIs(400));
  await assert.rejects(policyApi.create(company, { ...input, source_type: "\u0085" }), statusIs(400));
  await assert.rejects(policyApi.create(company, { ...input, source_document: "\0" }), statusIs(400));
  await assert.rejects(policyApi.create(company, { ...input, normalized_policy: "[]" }), statusIs(400));
  await assert.rejects(
    policyApi.create(company, { ...input, normalized_policy: '{},"status":"approved"' }),
    statusIs(400),
  );
  await assert.rejects(policyApi.create(company, { ...input, ambiguities: "{}" }), statusIs(400));
  await assert.rejects(policyApi.create(company, { ...input, source_document: "Ж".repeat(2 ** 20) }), statusIs(413));
  await assert.rejects(policyApi.decide(company, policy, "delete", "Reviewed"), statusIs(400));
  await assert.rejects(policyApi.decide(company, policy, "approve", " \t "), statusIs(400));
  assert.equal(calls.length, 0);
});

test("opaque text and JSON shape validation do not reinterpret document content", () => {
  assert.equal(isPolicyText("text\uD83D\uDD12"), true);
  assert.equal(isPolicyText("\uD83D"), false);
  assert.equal(isPolicyText("\uDD12"), false);
  assert.equal(isPolicyJSON("   [null, 1e50000]", "["), true);
  assert.equal(isPolicyJSON('{"raw":"\\u0000"}', "{"), true, "JSONB validation stays server-side");
  assert.equal(isPolicyJSON("null", "{"), false);
  assert.deepEqual(
    parsePolicyObjectFields(' { "__proto__":1, "":3, "a\\u0062": [ "],\\"{}",{ "sub":9007199254740993 } ] } '),
    new Map([
      ["__proto__", "1"],
      ["", "3"],
      ["ab", '[ "],\\"{}",{ "sub":9007199254740993 } ]'],
    ]),
  );
  assert.deepEqual(parsePolicyObjectFields("{}"), new Map());
  assert.throws(() => parsePolicyObjectFields("[]"), statusIs(400));
});

test("unexpected company, policy, state or document shape fails closed", async (t) => {
  const otherCompany = { ...draft, company_id: 5 };
  const approvedMetadata = { ...draft, status: "approved", decisions: [approved] };
  respondsWith(
    t,
    [200, JSON.stringify([draft, otherCompany])],
    [200, detailBody.replace('"company_id":4', '"company_id":5')],
    [200, detailBody.replace('"policy_version_id":27', '"policy_version_id":28')],
    [200, detailBody.replace(normalized, "[]")],
    [201, JSON.stringify(approvedMetadata)],
    [200, JSON.stringify(draft)],
    [200, JSON.stringify({ ...approvedMetadata, decisions: [] })],
    [200, "not json"],
  );
  await assert.rejects(policyApi.list(company), statusIs(500));
  await assert.rejects(policyApi.get(company, policy), statusIs(500));
  await assert.rejects(policyApi.get(company, policy), statusIs(500));
  await assert.rejects(policyApi.get(company, policy), statusIs(500));
  await assert.rejects(policyApi.create(company, input), statusIs(500));
  await assert.rejects(policyApi.decide(company, policy, "approve", "Reviewed"), statusIs(500));
  await assert.rejects(policyApi.list(company), statusIs(500));
  await assert.rejects(policyApi.list(company), statusIs(500));
});

test("HTTP errors preserve status without sharing response bodies", async (t) => {
  const codes = [401, 403, 404, 409, 400, 413, 503, 500];
  const calls = respondsWith(t, ...codes.map((code) => [code, '{"error":"private test sentinel"}']));
  for (const code of codes) {
    await assert.rejects(policyApi.list(company), statusIs(code));
  }
  assert.equal(calls.length, codes.length, "do not retry failing requests");
});

test("network and cancellation errors redact request detail and drop stale results", async (t) => {
  const mock = t.mock.method(globalThis, "fetch", async () => {
    throw new TypeError("private test sentinel");
  });
  await assert.rejects(policyApi.list(company), statusIs(0));

  const controller = new AbortController();
  mock.mock.mockImplementation(async () => {
    controller.abort("private test sentinel");
    return new Response(detailBody);
  });
  const checkAbort = { name: "AbortError", message: "Program policy request canceled" };
  await assert.rejects(policyApi.get(company, policy, controller.signal), checkAbort);
  await assert.rejects(policyApi.get(company, policy, controller.signal), checkAbort);
  assert.equal(mock.mock.callCount(), 2);
});

test("mock demo never calls the policy API", async (t) => {
  const previous = process.env.NEXT_PUBLIC_MOCK;
  const calls = respondsWith(t);
  process.env.NEXT_PUBLIC_MOCK = "1";
  try {
    await assert.rejects(policyApi.list(company), statusIs(503));
    await assert.rejects(policyApi.create(company, input), statusIs(503));
    assert.equal(calls.length, 0);
  } finally {
    if (previous === undefined) delete process.env.NEXT_PUBLIC_MOCK;
    else process.env.NEXT_PUBLIC_MOCK = previous;
  }
});

test("policy data never reaches storage; canceled writes or 401s cannot affect the new page", async (t) => {
  const { startRequest } = await import("@/app/(main)/function/programs/policy-state");
  const effects = [];
  const storage = {
    getItem: (key) => {
      assert.equal(key, "artex_token");
      return null;
    },
    setItem: () => effects.push("stored"),
    removeItem: () => effects.push("session reset"),
  };
  setToken("active");
  const globals = {
    localStorage: storage,
    sessionStorage: storage,
    window: {
      dispatchEvent: (event) => effects.push(event.type),
      localStorage: storage,
      sessionStorage: storage,
      location: { href: "/function/programs?company=5", protocol: "https:" },
    },
    document: { cookie: "" },
  };
  for (const [name, value] of Object.entries(globals)) {
    const old = Object.getOwnPropertyDescriptor(globalThis, name);
    Object.defineProperty(globalThis, name, { configurable: true, value });
    t.after(() => {
      if (old) Object.defineProperty(globalThis, name, old);
      else Reflect.deleteProperty(globalThis, name);
    });
  }
  const pending = Promise.withResolvers();
  const created = Promise.withResolvers();
  const response = t.mock.method(globalThis, "fetch", async () => new Response(detailBody));
  assert.equal((await policyApi.get(company, policy)).source_document, input.source_document);
  response.mock.mockImplementation((_url, init) => (init.method === "POST" ? created.promise : pending.promise));
  const { api } = await import("@/lib/api");
  const cancel = startRequest(
    (signal) => policyApi.create(company, input, signal),
    () => effects.push("navigate"),
    () => effects.push("error"),
  );
  const stale = new AbortController();
  const directory = api.companies(stale.signal);
  const read = policyApi.list(company, stale.signal);
  stale.abort();
  cancel();
  created.resolve(new Response(JSON.stringify(draft), { status: 201 }));
  pending.resolve(new Response(null, { status: 401 }));
  await assert.rejects(directory, { name: "AbortError" });
  await assert.rejects(read, { name: "AbortError" });
  await new Promise((resolve) => setImmediate(resolve));
  assert.deepEqual(effects, []);
  assert.equal(window.location.href, "/function/programs?company=5");
  response.mock.mockImplementation(async () => new Response(null, { status: 401 }));
  await assert.rejects(policyApi.list(company), statusIs(401));
  assert.equal(getToken(), null);
  assert.deepEqual(effects, ["artex:session-ended"]);
  assert.equal(window.location.href, "/function/programs?company=5");
});

test("list rejects any duplicate policy ID before exposing rows", async (t) => {
  const other = { ...draft, policy_version_id: 28, revision: 2 };
  const duplicate = { ...other, status: "revoked", decisions: [approved, revoked] };
  respondsWith(
    t,
    [200, JSON.stringify([draft, draft])],
    [200, JSON.stringify([draft, other, duplicate])],
    [200, JSON.stringify([draft, other])],
  );
  await assert.rejects(policyApi.list(company), statusIs(500));
  await assert.rejects(policyApi.list(company), statusIs(500));
  assert.deepEqual(await policyApi.list(company), [draft, other]);
});

test("preview local rules with the selected owner, without sending the filename or adopting policy fields", async (t) => {
  const cases = [
    ["Правила.TXT", "text/plain", "txt"],
    ["rules.md", "text/markdown", "markdown"],
    ["rules.markdown", "text/markdown", "markdown"],
    ["rules.pdf", "application/pdf", "pdf"],
  ];
  const source_document = "  Заголовок\r\n\r\nТекст\n";
  const calls = respondsWith(
    t,
    ...cases.map(([, , source_type]) => [
      200,
      JSON.stringify({
        company_id: company,
        source_type,
        source_document,
        status: "approved",
        normalized_policy: { a: 1 },
      }),
    ]),
  );
  for (const [name, media, source_type] of cases) {
    const file = new File(["sample"], name);
    assert.deepEqual(await policyApi.preview(company, file), { source_type, source_document, normalized_policy: "{}" });
    const request = calls.at(-1);
    assert.equal(request.path, `${collection}/preview`);
    assert.equal(request.method, "POST");
    assert.equal(request.cache, "no-store");
    assert.equal(request.headers["Content-Type"], media);
    assert.equal(await request.body.text(), "sample");
  }
});

test("do not offer an empty, mismatched or cross-program preview for saving", async (t) => {
  const valid = { company_id: company, source_type: "txt", source_document: "Правила" };
  const bad = [
    { company_id: company + 1 },
    { source_type: "pdf" },
    { source_document: " \n" },
    { source_document: "\0" },
  ];
  respondsWith(t, ...bad.map((patch) => [200, JSON.stringify({ ...valid, ...patch })]));
  await assert.rejects(policyApi.preview(company, new File(["text"], "rules.zip")), statusIs(415));
  await assert.rejects(
    policyApi.preview(company, new File([new Uint8Array((2 << 20) + 1)], "rules.txt")),
    statusIs(413),
  );
  for (const _ of bad) {
    await assert.rejects(policyApi.preview(company, new File(["rules"], "rules.txt")), statusIs(500));
  }
});
