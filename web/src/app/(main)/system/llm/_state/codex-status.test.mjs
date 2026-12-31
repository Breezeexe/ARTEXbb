import { act, createElement, Fragment } from "react";

import { JSDOM } from "jsdom";

import { CodexAccount } from "../_components/codex-account.tsx";
import { DashboardCodexStatus } from "../_components/codex-status.tsx";
import assert from "node:assert/strict";
import { test } from "node:test";

const signedOut = { state: "signed_out", daybreak: "unknown", revision: "" };
const pending = { state: "signing_in", daybreak: "unknown", revision: "first" };
function connected(daybreak, revision = "first") {
  const programs = daybreak === "available" ? ["standard", "daybreakBlue"] : ["standard"];
  return {
    state: "connected",
    revision,
    daybreak,
    models: [{ id: "default", name: "Default", is_default: true, daybreak, programs }],
  };
}

async function mount(t, component, respond) {
  const { window } = new JSDOM("<div id='root'></div>", { url: "https://app.test/" });
  const { document } = window;
  const globals = { window, document, IS_REACT_ACT_ENVIRONMENT: true };
  const originals = Object.keys(globals).map((key) => [key, Object.getOwnPropertyDescriptor(globalThis, key)]);
  for (const [key, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, key, { value, configurable: true });
  }
  t.mock.method(globalThis, "fetch", async (path, init) => {
    const result = await respond(path, init);
    return result instanceof Response ? result : Response.json(result);
  });
  const { createRoot } = await import("react-dom/client");
  const root = createRoot(document.querySelector("#root"));
  t.after(async () => {
    await act(() => root.unmount());
    window.close();
    for (const [key, previous] of originals) {
      if (previous) Object.defineProperty(globalThis, key, previous);
      else Reflect.deleteProperty(globalThis, key);
    }
  });
  await act(() => root.render(createElement(component)));
  return {
    document,
    async focus() {
      await act(() => window.dispatchEvent(new window.Event("focus")));
    },
    async click(label) {
      const button = Array.from(document.querySelectorAll("button")).find((item) => item.textContent === label);
      assert.ok(button && !button.disabled, label);
      await act(() => button.click());
    },
    status() {
      return Array.from(
        document.querySelector('[role="status"][aria-label="Codex · ChatGPT"]').children,
        (node) => node.textContent,
      );
    },
  };
}

test("the first connected status after device sign-in reports the default model, not the login outcome", async (t) => {
  let response = signedOut;
  const { status, click, document } = await mount(t, CodexAccount, (path) => {
    if (path === "/api/codex/login") {
      response = pending;
      return { ...response, user_code: "ABCD-1234" };
    }
    return response;
  });
  const check = (state, access) =>
    assert.deepEqual(status(), [state, `Daybreak access for the default Codex model: ${access}`]);
  check("Signed out", "Unknown");
  await click("Sign in with ChatGPT");
  check("Sign-in pending", "Unknown");
  assert.equal(document.querySelector("code").textContent, "ABCD-1234");
  response = connected("available");
  await click("Check connection");
  check("Connected", "Available");
  assert.equal(document.querySelector("select").value, "", "status must not choose a model on behalf of the operator");
  assert.doesNotMatch(document.body.textContent, /ABCD-1234/);
  response = connected("unavailable");
  await click("Check connection");
  check("Connected", "Unavailable");
  response = connected("unknown");
  await click("Check connection");
  check("Connected", "Unknown");
  response = { ...connected("available"), state: "expired" };
  await click("Check connection");
  check("Sign in again", "Unknown");
  assert.equal(document.querySelector("select"), null);
});

test("an empty catalogue disables saving but still permits the standard connection check", async (t) => {
  const account = connected("unavailable");
  let response = { ...account, models: [] };
  const { document, focus } = await mount(t, CodexAccount, () => response);
  const button = (label) => Array.from(document.querySelectorAll("button")).find((item) => item.textContent === label);
  assert.equal(button("Run standard test").disabled, false);
  assert.equal(button("Use Codex for all AI features").disabled, true);

  response = { ...account, selection: { model: "default", program: "standard" } };
  await focus();
  assert.equal(document.querySelector("select").value, "default");
  assert.equal(button("Use Codex for all AI features").disabled, false);
});

test("a fresh check after switching accounts wins even if the previous response ignores abort", async (t) => {
  const delayed = Promise.withResolvers();
  const responses = [connected("available"), delayed.promise, connected("unavailable", "second")];
  const { click, status, document } = await mount(t, CodexAccount, () => responses.shift());
  await click("Check connection");
  await click("Check connection");
  assert.equal(status()[1], "Daybreak access for selected Codex model: Unavailable");
  await act(() => delayed.resolve(connected("available")));
  assert.equal(status()[1], "Daybreak access for selected Codex model: Unavailable");
  assert.equal(document.querySelectorAll("select")[1].disabled, false, "Standard remains selectable when Daybreak is unavailable");
  assert.equal(document.querySelectorAll("select")[1].querySelector('option[value="daybreakBlue"]'), null);
});

test("a peer sign-out invalidates a delayed Dashboard read but never aborts a pending sign-out", {
  timeout: 5000,
}, async (t) => {
  const delayed = Promise.withResolvers();
  const rechecked = Promise.withResolvers();
  const logout = Promise.withResolvers();
  let logoutSignal;
  let first = true;
  let signedIn = true;
  function Views() {
    return createElement(
      Fragment,
      null,
      createElement(DashboardCodexStatus),
      createElement(CodexAccount),
      createElement(CodexAccount),
    );
  }
  const { status, click } = await mount(t, Views, (path, init) => {
    if (path === "/api/codex/logout") {
      if (!logoutSignal) {
        logoutSignal = init.signal;
        return logout.promise;
      }
      signedIn = false;
      return signedOut;
    }
    if (first) {
      first = false;
      return delayed.promise;
    }
    if (signedIn) return connected("available");
    rechecked.resolve();
    return signedOut;
  });
  await click("Sign out");
  await click("Sign out");
  await act(async () => await rechecked.promise);
  assert.equal(logoutSignal.aborted, false);
  await act(() => logout.resolve(Response.json({}, { status: 409 })));
  await act(() => delayed.resolve(connected("available")));
  assert.deepEqual(status(), ["Signed out", "Daybreak access for the default Codex model: Unknown"]);
});

// Deliver broadcast messages explicitly to control their ordering with the POST reply.
function mockAccountChannel(t) {
  const original = Object.getOwnPropertyDescriptor(globalThis, "BroadcastChannel");
  const channels = new Set();
  const messages = [];
  class AccountChannel {
    constructor() {
      channels.add(this);
    }

    postMessage(data) {
      assert.equal(data, null);
      for (const channel of channels) {
        if (channel !== this) messages.push(channel);
      }
    }

    close() {
      channels.delete(this);
    }
  }
  Object.defineProperty(globalThis, "BroadcastChannel", { value: AccountChannel, configurable: true });
  t.after(() => Object.defineProperty(globalThis, "BroadcastChannel", original));
  return {
    notify() {
      const sender = new AccountChannel();
      sender.postMessage(null);
      sender.close();
    },
    async deliver(expectedMessages) {
      assert.equal(messages.length, expectedMessages);
      await act(() => {
        for (const channel of messages.splice(0)) channel.onmessage({ data: null });
      });
    },
  };
}

for (const order of ["before", "after"]) {
  test(`a peer cancellation cannot restore a code with the signal ${order} the sign-in reply`, async (t) => {
    const channel = mockAccountChannel(t);
    const login = Promise.withResolvers();
    let response = signedOut;
    function Views() {
      return createElement(Fragment, null, createElement(CodexAccount), createElement(CodexAccount));
    }
    const { click, document, focus, status } = await mount(t, Views, (path) => {
      switch (path) {
        case "/api/codex/login":
          response = pending;
          return login.promise;
        case "/api/codex/cancel":
          response = signedOut;
          return response;
        case "/api/codex/account":
          return response;
        default:
          assert.fail(path);
      }
    });
    await click("Sign in with ChatGPT");
    await focus(); // The second view discovers the pending login without a code.
    await click("Cancel sign-in");
    if (order === "before") await channel.deliver(1);
    await act(() => login.resolve({ ...pending, user_code: "ABCD-1234" }));

    const signedOutWithoutCode = () => {
      assert.equal(
        document.querySelector("code")?.textContent ?? null,
        null,
        "the cancelled login must not show a code",
      );
      assert.deepEqual(status(), ["Signed out", "Daybreak access for the default Codex model: Unknown"]);
    };
    signedOutWithoutCode();
    if (order === "after") {
      await channel.deliver(1);
      signedOutWithoutCode();
    }
  });
}

for (const [revision, expectedCodes] of [
  ["first", ["ABCD-1234"]],
  ["second", []],
]) {
  test(`repeated peer signals preserve a device code only for the confirmed revision (${revision})`, async (t) => {
    const channel = mockAccountChannel(t);
    const login = Promise.withResolvers();
    const firstCheck = Promise.withResolvers();
    let response = signedOut;
    const { click, document, status } = await mount(t, CodexAccount, (path) =>
      path === "/api/codex/login" ? login.promise : response,
    );
    const codes = () => Array.from(document.querySelectorAll("code"), (code) => code.textContent);
    await click("Sign in with ChatGPT");
    channel.notify();
    await channel.deliver(1);
    response = firstCheck.promise;
    await act(() => login.resolve({ ...pending, user_code: "ABCD-1234" }));
    assert.deepEqual(codes(), [], "the POST code must wait for the local status check");

    response = { ...pending, revision, user_code: "IGNORED-GET-CODE" };
    channel.notify();
    await channel.deliver(1);
    await act(() => firstCheck.resolve(pending));

    assert.deepEqual(codes(), expectedCodes);
    assert.deepEqual(status(), ["Sign-in pending", "Daybreak access for the default Codex model: Unknown"]);
  });
}

test("a newly opened view that observes expiry invalidates an older account read", { timeout: 5000 }, async (t) => {
  const delayed = Promise.withResolvers();
  const rechecked = Promise.withResolvers();
  let reads = 0;
  function Views() {
    return createElement(Fragment, null, createElement(DashboardCodexStatus), createElement(CodexAccount));
  }
  const { status } = await mount(t, Views, () => {
    if (++reads === 1) return delayed.promise;
    if (reads === 3) rechecked.resolve();
    return { state: "expired", revision: "", daybreak: "unknown" };
  });
  await act(async () => await rechecked.promise);
  await act(() => delayed.resolve(connected("available")));
  assert.deepEqual(status(), ["Sign in again", "Daybreak access for the default Codex model: Unknown"]);
});

test("missing access data is not a denial or a Codex outage, and sign-out hides the old catalogue immediately", async (t) => {
  const logout = Promise.withResolvers();
  let response = { state: "connected", revision: "first" };
  const { click, status, document } = await mount(t, CodexAccount, (path) =>
    path === "/api/codex/logout" ? logout.promise : response,
  );
  assert.deepEqual(status(), ["Connected", "Daybreak access for the default Codex model: Unknown"]);
  response = connected("available");
  await click("Check connection");
  assert.equal(status()[1], "Daybreak access for the default Codex model: Available");
  assert.equal(document.querySelector("select").value, "", "a delayed catalogue must not change the selection");
  await click("Sign out");
  assert.equal(status()[1], "Daybreak access for the default Codex model: Unknown");
  assert.equal(document.querySelector("select"), null);
  await act(() => logout.resolve(signedOut));
  assert.deepEqual(status(), ["Signed out", "Daybreak access for the default Codex model: Unknown"]);
});

test("Dashboard reports only ChatGPT connection and default Daybreak access, never login data or service errors", async (t) => {
  const logged = [];
  for (const method of ["log", "info", "warn", "error", "debug"]) {
    t.mock.method(console, method, (...args) => logged.push(args));
  }
  const calls = [];
  let response = { ...pending, user_code: "ABCD-1234", access_token: "private-token" };
  const { status, document, focus } = await mount(t, DashboardCodexStatus, (path, init) => {
    calls.push([path, init.method, init.cache]);
    return response;
  });
  const check = (state, access) => {
    assert.deepEqual(status(), [state, `Daybreak access for the default Codex model: ${access}`]);
    assert.match(document.body.textContent, /ChatGPT/);
    assert.doesNotMatch(document.body.textContent, /private|ABCD|api key|provider/i);
    assert.equal(document.querySelector("input, code, button"), null);
  };
  check("Sign-in pending", "Unknown");
  response = { ...connected("available"), email: "private@example.invalid" };
  await focus();
  check("Connected", "Available");
  response = Response.json({ error: "private outage details" }, { status: 503 });
  await focus();
  check("Codex unavailable", "Unknown");
  response = signedOut;
  await focus();
  check("Signed out", "Unknown");
  assert.doesNotMatch(JSON.stringify(logged), /private|ABCD-1234/);
  assert.deepEqual(calls, Array(4).fill(["/api/codex/account", "GET", "no-store"]));
});

test("the account card can show explicit default access without a model list but never applies it to a removed model", async (t) => {
  let response = { state: "connected", revision: "first", daybreak: "unavailable" };
  const { status, click } = await mount(t, CodexAccount, () => response);
  assert.equal(status()[1], "Daybreak access for the default Codex model: Unavailable");
  response = connected("available", "next");
  await click("Check connection");
  assert.equal(status()[1], "Daybreak access for selected Codex model: Available");
  response = { ...response, models: [] };
  await click("Check connection");
  assert.equal(status()[1], "Daybreak access for selected Codex model: Unknown");
});
