import { act, createElement, useSyncExternalStore } from "react";

import { JSDOM } from "jsdom";

import { getToken, SESSION_ENDED, setToken } from "@/lib/auth";
import { NAVIGATION_EVENT } from "@/lib/navigation";

import assert from "node:assert/strict";
import { test } from "node:test";

const directory = [
  { id: 1, name: "Program A", asset_count: 0, scope: [] },
  { id: 2, name: "Program B", asset_count: 0, scope: [] },
];

function installGlobals(values) {
  const originals = Object.keys(values).map((name) => [name, Object.getOwnPropertyDescriptor(globalThis, name)]);
  for (const [name, value] of Object.entries(values)) {
    Object.defineProperty(globalThis, name, { value, writable: true, configurable: true });
  }
  return () => {
    for (const [name, original] of originals) {
      if (original) Object.defineProperty(globalThis, name, original);
      else Reflect.deleteProperty(globalThis, name);
    }
  };
}

async function setup(t, respond) {
  const { window } = new JSDOM("<div id='root'></div>", { url: "https://app.test/chat/" });
  const { document } = window;
  const restore = installGlobals({
    window,
    document,
    localStorage: window.localStorage,
    Event: window.Event,
    IS_REACT_ACT_ENVIRONMENT: true,
    fetch(path, init) {
      if (path === "/api/companies") return Promise.resolve(Response.json(directory));
      assert.match(path, /^\/api\/programs\/[12]\/chats(?:\/\d+)?$/);
      return respond(path, init);
    },
  });
  const { createRoot } = await import("react-dom/client");
  const { useCompanyStore } = await import("@/stores/company/company-store");
  const { ProgramChat } = await import("../../chat/program-chat.tsx");
  function subscribe(notify) {
    window.addEventListener(NAVIGATION_EVENT, notify);
    window.addEventListener("popstate", notify);
    return () => {
      window.removeEventListener(NAVIGATION_EVENT, notify);
      window.removeEventListener("popstate", notify);
    };
  }
  function ChatPage() {
    const search = useSyncExternalStore(subscribe, () => window.location.search);
    return createElement(ProgramChat, { search });
  }
  const container = document.querySelector("#root");
  let root = createRoot(container);
  useCompanyStore.setState(useCompanyStore.getInitialState(), true);
  setToken("workspace-token");
  t.after(async () => {
    await act(() => root.unmount());
    useCompanyStore.setState(useCompanyStore.getInitialState(), true);
    window.close();
    restore();
  });
  await act(() => root.render(createElement(ChatPage)));

  function field(name) {
    const found =
      Array.from(document.querySelectorAll("label")).find((item) => item.textContent.trim() === name)?.control ??
      Array.from(document.querySelectorAll("textarea, select")).find(
        (item) => item.getAttribute("aria-label") === name,
      );
    assert.ok(found, `field: ${name}`);
    return found;
  }

  return {
    document,
    window,
    field,
    async switchProgram(id) {
      await act(() => {
        const picker = field("Switch program");
        picker.value = String(id);
        picker.dispatchEvent(new window.Event("change", { bubbles: true }));
      });
    },
    async click(label) {
      const button = Array.from(document.querySelectorAll("button")).find((node) => node.textContent.trim() === label);
      assert.ok(button, `button: ${label}`);
      assert.equal(button.disabled, false);
      await act(() => button.click());
    },
    async enter(message) {
      const control = field("Message");
      await act(() => {
        Object.getOwnPropertyDescriptor(window.HTMLTextAreaElement.prototype, "value").set.call(control, message);
        control.dispatchEvent(new window.Event("input", { bubbles: true }));
      });
    },
    async reload() {
      await act(() => root.unmount());
      root = createRoot(container);
      await act(() => root.render(createElement(ChatPage)));
    },
  };
}

test("program chat preserves Russian history and never moves a draft or delayed reply across programs", async (t) => {
  const a = "/api/programs/1/chats";
  const b = "/api/programs/2/chats";
  const first = { id: 11, company_id: 1, title: "Беседа A", revision: 1 };
  const second = { id: 22, company_id: 2, title: "Беседа B", revision: 1 };
  const russian = "  Вопрос на русском\n\nПродолжение?  ";
  const draftB = "Несохранённая реплика только B";
  const delayed = 'Запоздалый ответ A <img src="https://example.invalid/track">';
  const olderA = { user: "Первое сообщение A", assistant: "Первый ответ A", remember: false };
  const olderB = { user: "Первое сообщение B", assistant: "Первый ответ B", remember: false };
  const updated = { ...first, revision: 2 };
  const waiting = Promise.withResolvers();
  let deliver = false;
  const requests = [];
  const ui = await setup(t, async (path, init) => {
    if (init.method === "POST") {
      requests.push([path, JSON.parse(init.body)]);
      await waiting.promise;
      deliver = true;
      return Response.json({ ...updated, turns: [olderA, { user: russian, assistant: delayed, remember: true }] });
    }
    if (path === a) return Response.json([deliver ? updated : first]);
    if (path === b) return Response.json([second]);
    if (path === `${a}/11`) {
      return Response.json(
        deliver
          ? { ...updated, turns: [olderA, { user: russian, assistant: delayed, remember: true }] }
          : { ...first, turns: [olderA] },
      );
    }
    assert.equal(path, `${b}/22`);
    return Response.json({ ...second, turns: [olderB] });
  });

  await ui.switchProgram(1);
  assert.match(ui.document.body.textContent, /Первое сообщение A/);
  await ui.enter(russian);
  await act(() => ui.field("Remember for this program").click());
  await ui.click("Send");
  assert.deepEqual(requests, [[`${a}/11`, { message: russian, remember: true, expected_revision: 1 }]]);

  await ui.switchProgram(2);
  assert.equal(ui.field("Message").value, "");
  assert.equal(ui.field("Remember for this program").checked, false);
  assert.match(ui.document.body.textContent, /Первое сообщение B/);
  assert.doesNotMatch(ui.document.body.textContent, /Беседа A|Первое сообщение A/);
  await ui.enter(draftB);

  await act(() => waiting.resolve());
  assert.doesNotMatch(ui.document.body.textContent, /Запоздалый ответ A/);
  assert.equal(ui.field("Message").value, draftB);
  await ui.switchProgram(1);
  assert.equal(ui.field("Message").value, "");
  assert.match(ui.document.body.textContent, /Запоздалый ответ A/);
  assert.doesNotMatch(ui.document.body.textContent, /Беседа B|Первое сообщение B/);
  assert.equal(ui.document.querySelector("img"), null);
  await ui.reload();
  assert.ok(ui.document.body.textContent.includes(russian), "Russian text and line breaks survive reopening");
  assert.ok(ui.document.body.textContent.includes(delayed));
});

test("returning before a delayed reply refreshes the original history and does not replace a new draft", async (t) => {
  const a = "/api/programs/1/chats";
  const b = "/api/programs/2/chats";
  const message = "Первое сообщение новой беседы";
  const draft = "Черновик для другой беседы";
  const delayed = "Ответ на первое сообщение";
  const created = { id: 33, company_id: 1, title: "Новая беседа A", revision: 1 };
  const full = { ...created, turns: [{ user: message, assistant: delayed, remember: false }] };
  const waiting = Promise.withResolvers();
  let deliver = false;
  const ui = await setup(t, async (path, init) => {
    if (init.method === "POST") {
      assert.equal(path, a);
      assert.deepEqual(JSON.parse(init.body), { message, remember: false, expected_revision: 0 });
      assert.equal(init.signal, undefined, "a navigation must not cancel an already submitted turn");
      await waiting.promise;
      deliver = true;
      return Response.json(full, { status: 201 });
    }
    if (path === a) return Response.json(deliver ? [created] : []);
    if (path === b) return Response.json([]);
    assert.equal(path, `${a}/33`);
    return Response.json(full);
  });

  await ui.switchProgram(1);
  await ui.enter(message);
  await ui.click("Send");

  await ui.switchProgram(2);
  assert.equal(ui.field("Message").value, "");
  await ui.switchProgram(1);
  assert.equal(ui.field("Message").value, "");
  await ui.click("New conversation");
  await ui.enter(draft);
  await act(() => waiting.resolve());
  assert.equal(ui.field("Message").value, draft);
  assert.doesNotMatch(ui.document.body.textContent, new RegExp(delayed));

  await ui.click(created.title);
  assert.equal(ui.field("Message").value, "");
  assert.match(ui.document.body.textContent, new RegExp(delayed));
});

test("a response for another program is not rendered as history", async (t) => {
  const foreign = {
    id: 11,
    company_id: 2,
    title: "Чужая беседа",
    revision: 1,
    turns: [{ user: "Чужое сообщение", assistant: "Чужой ответ", remember: true }],
  };
  const ui = await setup(t, async (path) => {
    if (path === "/api/programs/1/chats") {
      return Response.json([{ id: 11, company_id: 1, revision: 1, title: "Своя беседа" }]);
    }
    assert.equal(path, "/api/programs/1/chats/11");
    return Response.json(foreign);
  });
  await ui.switchProgram(1);
  assert.equal(
    ui.document.querySelector("[role=alert]").textContent,
    "The local service did not return a valid response.",
  );
  assert.doesNotMatch(ui.document.body.textContent, /Чужая беседа|Чужое сообщение|Чужой ответ/);
  assert.equal(
    Array.from(ui.document.querySelectorAll("button")).find((item) => item.textContent.trim() === "Send").disabled,
    true,
  );
});

test("a reply committed after leaving the page refreshes an already reopened conversation", async (t) => {
  const collection = "/api/programs/1/chats";
  const head = { id: 11, company_id: 1, title: "Беседа A", revision: 1 };
  const first = { user: "Исходное сообщение", assistant: "Исходный ответ", remember: false };
  const turn = { user: "Новый вопрос", assistant: "Ответ после возврата", remember: false };
  const saved = { ...head, revision: 2, turns: [first, turn] };
  const waiting = Promise.withResolvers();
  let deliver = false;
  const ui = await setup(t, async (path, init) => {
    if (path === collection) return Response.json([{ ...head, revision: deliver ? 2 : 1 }]);
    assert.equal(path, `${collection}/11`);
    if (init.method === "POST") {
      assert.deepEqual(JSON.parse(init.body), { message: turn.user, remember: false, expected_revision: 1 });
      await waiting.promise;
      deliver = true;
      return Response.json(saved);
    }
    return Response.json(deliver ? saved : { ...head, turns: [first] });
  });

  await ui.switchProgram(1);
  await ui.enter(turn.user);
  await ui.click("Send");

  // The SPA can unmount the entire page while the HTTP request is still in flight.
  await ui.reload();
  assert.match(ui.document.body.textContent, /Исходный ответ/);
  assert.doesNotMatch(ui.document.body.textContent, /Ответ после возврата/);
  assert.equal(ui.field("Message").value, "");

  await act(() => waiting.resolve());
  assert.match(ui.document.body.textContent, /Ответ после возврата/);
  assert.equal(ui.field("Message").value, "");
});

test("an earlier session's delayed response does not refresh the reopened chat", async (t) => {
  const collection = "/api/programs/1/chats";
  const head = { id: 11, company_id: 1, title: "Беседа A", revision: 1 };
  const first = { user: "Исходное сообщение", assistant: "Исходный ответ", remember: false };
  const turn = { user: "Новый вопрос", assistant: "Ответ старой сессии", remember: false };
  const waiting = Promise.withResolvers();
  let reopenedReads = 0;
  const ui = await setup(t, async (path, init) => {
    if (init.headers.Authorization === "Bearer renewed-workspace") reopenedReads++;
    if (path === collection) return Response.json([head]);
    assert.equal(path, `${collection}/11`);
    if (init.method === "POST") {
      assert.equal(init.headers.Authorization, "Bearer workspace-token");
      await waiting.promise;
      return Response.json({ ...head, revision: 2, turns: [first, turn] });
    }
    return Response.json({ ...head, turns: [first] });
  });

  await ui.switchProgram(1);
  await ui.enter(turn.user);
  await ui.click("Send");

  setToken("renewed-workspace");
  await ui.reload();
  const before = reopenedReads;
  assert.ok(before > 0);
  assert.match(ui.document.body.textContent, /Исходный ответ/);
  await ui.enter("Черновик новой сессии");

  await act(() => waiting.resolve());
  assert.equal(reopenedReads, before);
  assert.doesNotMatch(ui.document.body.textContent, /Ответ старой сессии/);
  assert.equal(ui.field("Message").value, "Черновик новой сессии");
});

test("a delayed unauthorized send ends only the session that sent it", async (t) => {
  for (const renew of [false, true]) {
    await t.test(renew ? "older session" : "current session", async (t) => {
      const waiting = Promise.withResolvers();
      const ui = await setup(t, async (path, init) => {
        if (init.method === "POST") {
          assert.equal(path, "/api/programs/1/chats");
          assert.equal(init.headers.Authorization, "Bearer workspace-token");
          await waiting.promise;
          return new Response(null, { status: 401 });
        }
        return Response.json([]);
      });
      let ended = 0;
      ui.window.addEventListener(SESSION_ENDED, () => ended++);

      await ui.switchProgram(1);
      await ui.enter("Вопрос до перехода");
      await ui.click("Send");
      await ui.switchProgram(2);
      if (renew) setToken("renewed-workspace");

      await act(() => waiting.resolve());
      assert.equal(getToken(), renew ? "renewed-workspace" : null);
      assert.equal(ended, renew ? 0 : 1);
    });
  }
});
