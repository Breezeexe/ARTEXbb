import { act, createElement, useReducer } from "react";

import { JSDOM } from "jsdom";

import { initialTaskDetailState, taskDetailReducer } from "../_state/task-detail.reducer.ts";
import assert from "node:assert/strict";
import { test } from "node:test";

const savedResult = { id: "17", paused: false, queued: false, status: "stopped", stop_reason: "operator_stop" };

async function setup(t, respond) {
  const { window } = new JSDOM("<div id='root'></div>", {
    url: "https://app.test/function/tasks/detail?id=17",
    pretendToBeVisual: true,
  });
  const { document } = window;
  window.HTMLElement.prototype.scrollIntoView = () => undefined;
  const globals = {
    window,
    document,
    MutationObserver: window.MutationObserver,
    NodeFilter: window.NodeFilter,
    HTMLElement: window.HTMLElement,
    CustomEvent: window.CustomEvent,
    Event: window.Event,
    getComputedStyle: window.getComputedStyle.bind(window),
    requestAnimationFrame: window.requestAnimationFrame.bind(window),
    cancelAnimationFrame: window.cancelAnimationFrame.bind(window),
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch: respond,
  };
  const existing = Object.keys(globals).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(globals)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  const { createRoot } = await import("react-dom/client");
  const { TaskStopControl, TaskStopNotice } = await import("./task-stop-control.tsx");
  const container = document.querySelector("#root");
  let root = createRoot(container);
  t.after(async () => {
    await act(() => root.unmount());
    window.close();
    for (const [name, descriptor] of existing) {
      if (descriptor) Object.defineProperty(globalThis, name, descriptor);
      else Reflect.deleteProperty(globalThis, name);
    }
  });

  function Workspace({ initial }) {
    const [
      {
        detail: { task },
      },
      dispatch,
    ] = useReducer(taskDetailReducer, {
      ...initialTaskDetailState,
      detail: { task: initial, loaded: true, paused: Boolean(initial.paused) },
    });
    return createElement(
      "main",
      null,
      createElement(TaskStopControl, {
        task,
        onStopped: (id, status) => dispatch({ type: "stopConfirmed", id, status }),
      }),
      createElement(TaskStopNotice, { task }),
    );
  }
  async function reopen(task) {
    await act(() => root.unmount());
    root = createRoot(container);
    await act(() => root.render(createElement(Workspace, { initial: task })));
  }

  function button(label) {
    return Array.from(document.querySelectorAll("button")).find((item) => item.textContent.trim() === label);
  }
  async function click(label) {
    const node = button(label);
    assert.ok(node, `button: ${label}`);
    assert.equal(node.disabled, false);
    await act(() => node.click());
  }

  return { document, reopen, button, click };
}

test("Stop requires confirmation and only a confirmed stopped state replaces the action", async (t) => {
  const calls = [];
  const response = Promise.withResolvers();
  const { click, button, document, reopen } = await setup(t, (path, request) => {
    calls.push([path, request.method, JSON.parse(request.body)]);
    return response.promise;
  });
  await reopen({ id: "17", status: "queued" });
  await click("Stop");
  assert.ok(document.querySelector('[role="alertdialog"]'));
  assert.deepEqual(calls, []);
  await click("Cancel");
  assert.deepEqual(calls, []);
  await click("Stop");
  await click("Confirm stop");
  assert.deepEqual(calls, [["/api/tasks/17/control", "POST", { action: "stop" }]]);
  assert.equal(button("Stop").disabled, true);
  assert.doesNotMatch(document.querySelector("main").textContent, /Stopped by operator/);

  await act(async () => response.resolve(Response.json(savedResult)));
  assert.match(document.querySelector("main").textContent, /Stopped by operator/);
  assert.match(document.querySelector("main").textContent, /unrecorded outcomes are unknown/i);
  assert.equal(button("Stop"), undefined);

  await reopen(savedResult);
  assert.match(document.querySelector("main").textContent, /Stopped by operator/);
  assert.equal(calls.length, 1, "reopening the task does not repeat Stop");
});

test("a non-confirming response neither claims Stop nor disables a retry", async (t) => {
  const { click, button, document, reopen } = await setup(t, async () =>
    Response.json({ ...savedResult, paused: true }),
  );
  await reopen({ id: "17", status: "paused", paused: true });
  await click("Stop");
  await click("Confirm stop");
  assert.doesNotMatch(document.querySelector("main").textContent, /Stopped by operator/);
  assert.match(document.querySelector('[role="alert"]').textContent, /Stop was not confirmed/);
  assert.equal(button("Stop").disabled, false);
});

test("unconfirmed process cleanup is visible after reopening and can be retried", async (t) => {
  const calls = [];
  const { click, button, document, reopen } = await setup(t, async (path, request) => {
    calls.push([path, request.method, JSON.parse(request.body)]);
    return Response.json(savedResult);
  });
  await reopen({ ...savedResult, stop_cleanup_pending: true });
  assert.match(document.querySelector("main").textContent, /New actions are blocked. Process cleanup is unconfirmed./);
  assert.equal(button("Stop"), undefined);
  await click("Retry stop");
  await click("Confirm stop");
  assert.deepEqual(calls, [["/api/tasks/17/control", "POST", { action: "stop" }]]);
  assert.match(document.querySelector("main").textContent, /Stopped by operator/);
  assert.doesNotMatch(document.querySelector("main").textContent, /Process cleanup is unconfirmed/);
  assert.equal(button("Retry stop"), undefined);
});

test("Stop fences follow-ups without discarding the completed task outcome", async (t) => {
  const { click, button, document, reopen } = await setup(t, async () =>
    Response.json({ ...savedResult, status: "done" }),
  );
  await reopen({ id: "17", status: "done" });
  await click("Stop");
  await click("Confirm stop");
  assert.match(document.querySelector("main").textContent, /External actions stopped by operator/);
  assert.equal(button("Stop"), undefined);
  await reopen({ ...savedResult, status: "done" });
  assert.match(document.querySelector("main").textContent, /External actions stopped by operator/);
  assert.equal(button("Stop"), undefined);
});
