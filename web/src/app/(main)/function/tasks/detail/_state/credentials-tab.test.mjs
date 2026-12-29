import { act, createElement } from "react";

import { JSDOM } from "jsdom";

import assert from "node:assert/strict";
import { test } from "node:test";

const fixtureAccount = {
  domain: "bb31-domain.invalid",
  username: "bb31-user-fixture",
  password: "bb31-password-fixture",
  note: "bb31-note-fixture",
};

test("switching and reopening accounts hides write-only values and ignores a retired task response", async (t) => {
  const { window } = new JSDOM("<div id='root'></div>", {
    url: "https://app.test/function/tasks/detail?id=7",
    pretendToBeVisual: true,
  });
  const { document } = window;
  const previousTask = Promise.withResolvers();
  let previousSignal;
  let submitted;
  let reads = 0;
  let removed = false;
  const globals = {
    window,
    document,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: async (path, request) => {
      if (path === "/api/tasks/7/credentials") {
        previousSignal = request.signal;
        return previousTask.promise;
      }
      if (path === "/api/tasks/8/credentials/19" && request.method === "DELETE") {
        removed = true;
        return Response.json({ ok: true });
      }
      assert.equal(path, "/api/tasks/8/credentials");
      if (request.method === "POST") {
        submitted = JSON.parse(request.body);
        return Response.json({ error: "bb31-response-message-fixture" }, { status: 400 });
      }
      reads++;
      return Response.json(
        removed ? [] : [{ ...fixtureAccount, id: 19, task_id: 8, source: "user", has_password: true }],
      );
    },
  };
  const existing = Object.keys(globals).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  const { createRoot } = await import("react-dom/client");
  const { CredentialsTab } = await import("../_tabs/credentials-tab.tsx");
  const container = document.querySelector("#root");
  const root = createRoot(container);
  t.after(async () => {
    await act(() => root.unmount());
    window.close();
    for (const [name, descriptor] of existing) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else Reflect.deleteProperty(globalThis, name);
    }
  });

  async function render(taskId) {
    await act(() => root.render(taskId ? createElement(CredentialsTab, { taskId }) : null));
  }

  await render("7");
  assert.ok(previousSignal);
  await render("8");
  assert.equal(previousSignal.aborted, true);
  assert.match(container.textContent, /#19/);
  assert.doesNotMatch(container.innerHTML, /bb31-/);
  await act(async () => previousTask.resolve(Response.json([{ id: 88, task_id: 7, source: "user" }])));
  assert.doesNotMatch(container.textContent, /#88/);

  const setValue = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, "value").set;
  await act(() => {
    const values = Object.values(fixtureAccount);
    for (const [i, input] of Array.from(container.querySelectorAll("input")).entries()) {
      setValue.call(input, values[i]);
      input.dispatchEvent(new window.Event("input", { bubbles: true }));
    }
  });
  const add = Array.from(container.querySelectorAll("button")).find((button) => button.textContent.trim() === "Add");
  assert.equal(add.disabled, false);
  await act(() => add.click());
  assert.deepEqual(submitted, fixtureAccount);
  assert.match(container.querySelector('[role="alert"]').textContent, /Failed to save/);
  assert.doesNotMatch(container.innerHTML, /bb31-/);
  assert.ok(Array.from(container.querySelectorAll("input")).every((input) => input.value === ""));

  await render(null);
  await render("8");
  assert.equal(reads, 2);
  assert.equal(container.querySelector('[role="alert"]'), null);
  assert.match(container.textContent, /#19/);
  assert.doesNotMatch(container.innerHTML, /bb31-/);
  await act(() => container.querySelector('[aria-label="Delete credential"]').click());
  assert.equal(removed, true);
  assert.doesNotMatch(container.textContent, /#19/);
});
