import assert from "node:assert/strict";
import { test } from "node:test";
import { setTimeout as sleep } from "node:timers/promises";
import extension from "./jumpmux-status.ts";

function startPi() {
  const handlers = new Map();
  let onBackground;
  const pi = {
    idle: true,
    calls: [],
    exec: async () => {},
    statuses: () => pi.calls.map(({ args }) => args[1]),
    emit: (name, event = {}) => handlers.get(name)(event, ctx),
    background: (active) => onBackground({ active }),
  };
  const ctx = {
    cwd: "/repo",
    isIdle: () => pi.idle,
    sessionManager: { getSessionId: () => "id", getSessionFile: () => "/sessions/id.jsonl" },
  };
  extension({
    on: (name, handler) => handlers.set(name, handler),
    events: {
      on: (name, handler) => {
        assert.equal(name, "subagent:background");
        onBackground = handler;
      },
    },
    getSessionName: () => "title",
    exec: (command, args, options) => {
      pi.calls.push({ command, args, options });
      return pi.exec();
    },
  });
  return pi;
}

const settleTimers = () => sleep(20);

async function startTurn(pi) {
  pi.idle = false;
  await pi.emit("agent_start");
}

async function settleTurn(pi) {
  pi.idle = true;
  await pi.emit("agent_settled");
}

async function settleWithBackgroundRun(pi) {
  await startTurn(pi);
  pi.background(1);
  await settleTurn(pi);
  assert.deepEqual(pi.statuses(), ["working", "working"]);
  pi.calls.length = 0;
}

test("reports a session from start to shutdown", async () => {
  const pi = startPi();
  await pi.emit("session_start");
  await startTurn(pi);
  await settleTurn(pi);
  await pi.emit("session_info_changed", { name: "renamed" });
  await pi.emit("session_shutdown");
  const call = (status, title = "title") => ({
    command: "jumpmux",
    args: ["agent-status", status, "id", "/sessions/id.jsonl", "/repo", title],
    options: { timeout: 30000 },
  });
  assert.deepEqual(pi.calls, [call("started"), call("working"), call("done"), call("update", "renamed"), call("closed")]);
});

test("keeps reporting in order after a report fails", async () => {
  const pi = startPi();
  pi.exec = async () => {
    throw new Error("jumpmux not found");
  };
  await startTurn(pi);
  await settleTurn(pi);
  assert.deepEqual(pi.statuses(), ["working", "done"]);
});

test("reports a question until the prompt closes", async () => {
  const pi = startPi();
  await startTurn(pi);
  await pi.emit("ui_prompt_start");
  await pi.emit("ui_prompt_end");
  assert.deepEqual(pi.statuses(), ["working", "question", "working"]);
  await settleTurn(pi);
  await pi.emit("ui_prompt_start");
  await pi.emit("ui_prompt_end");
  assert.deepEqual(pi.statuses().slice(3), ["done", "question", "done"]);
});

test("stays working until the last background run ends", async () => {
  const pi = startPi();
  await startTurn(pi);
  pi.background(2);
  await settleTurn(pi);
  pi.background(1);
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["working", "working"]);
  pi.background(0);
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["working", "working", "done"]);
});

test("a rename does not hide the end of a background run", async () => {
  const pi = startPi();
  await settleWithBackgroundRun(pi);
  pi.background(0);
  await pi.emit("session_info_changed", { name: "renamed" });
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["update", "done"]);
});

test("keeps the question when a background run ends during a prompt", async () => {
  const pi = startPi();
  await settleWithBackgroundRun(pi);
  await pi.emit("ui_prompt_start");
  pi.background(0);
  await settleTimers();
  await pi.emit("agent_settled");
  assert.deepEqual(pi.statuses(), ["question", "question"]);
  await pi.emit("ui_prompt_end");
  assert.deepEqual(pi.statuses(), ["question", "question", "done"]);
});

test("reports done once when the turn settles as a background run ends", async () => {
  const pi = startPi();
  await settleWithBackgroundRun(pi);
  pi.background(0);
  await pi.emit("agent_settled");
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["done"]);
});

test("does not report done before a queued result turn starts", async () => {
  const pi = startPi();
  await startTurn(pi);
  pi.background(1);
  let finishReport;
  pi.exec = () => new Promise((resolve) => (finishReport = resolve));
  pi.idle = true;
  const settled = pi.emit("agent_settled");
  await settleTimers();
  pi.background(0);
  await settleTimers();
  pi.exec = async () => {};
  finishReport();
  await settled;
  await startTurn(pi);
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["working", "working", "working"]);
  await settleTurn(pi);
  assert.deepEqual(pi.statuses().slice(3), ["done"]);
});

for (const ended of ["session_compact", "session_compact_failed"]) {
  test(`reports done after manual compaction ends with ${ended}`, async () => {
    const pi = startPi();
    await settleWithBackgroundRun(pi);
    pi.idle = false;
    pi.background(0);
    await settleTimers();
    assert.deepEqual(pi.statuses(), []);
    await pi.emit(ended, { reason: "manual" });
    pi.idle = true;
    await settleTimers();
    assert.deepEqual(pi.statuses(), ["done"]);
    await pi.emit(ended, { reason: "manual" });
    await settleTimers();
    assert.deepEqual(pi.statuses(), ["done"]);
  });
}

test("leaves automatic compaction to the turn that settles", async () => {
  const pi = startPi();
  await settleWithBackgroundRun(pi);
  pi.idle = false;
  pi.background(0);
  await settleTimers();
  await pi.emit("session_compact", { reason: "threshold" });
  pi.idle = true;
  await settleTimers();
  assert.deepEqual(pi.statuses(), []);
  await pi.emit("agent_settled");
  assert.deepEqual(pi.statuses(), ["done"]);
});

test("reports nothing after shutdown", async () => {
  const pi = startPi();
  await settleWithBackgroundRun(pi);
  await pi.emit("session_shutdown");
  pi.background(0);
  await settleTimers();
  assert.deepEqual(pi.statuses(), ["closed"]);
});
