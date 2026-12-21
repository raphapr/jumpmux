import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  let pending = Promise.resolve();
  // Background subagent runs keep the session busy after its own turn settles.
  let backgroundRuns = 0;
  let promptOpen = false;
  // The last run ended while Pi was busy; manual compaction ends without agent_settled.
  let unsettled = false;
  let lastCtx: ExtensionContext | undefined;

  function report(status: "started" | "working" | "question" | "done" | "update" | "closed", ctx: ExtensionContext, title = pi.getSessionName() ?? "") {
    lastCtx = status === "closed" ? undefined : ctx;
    pending = pending.then(() =>
      pi.exec("jumpmux", [
        "agent-status", status, ctx.sessionManager.getSessionId(), ctx.sessionManager.getSessionFile() ?? "", ctx.cwd, title,
      ], { timeout: 30000 }).then(() => undefined),
    ).catch(() => {});
    return pending;
  }

  const idleStatus = () => (promptOpen ? "question" : backgroundRuns > 0 ? "working" : "done");
  const reportIdle = (ctx: ExtensionContext) => {
    unsettled = false;
    return report(idleStatus(), ctx);
  };

  pi.events.on("subagent:background", (data) => {
    const active = (data as { active?: unknown } | undefined)?.active;
    if (typeof active !== "number") return;
    const finished = backgroundRuns > 0 && active === 0;
    backgroundRuns = active;
    if (!finished) return;
    // Pi starts a result turn only after agent_settled handlers return, including this extension's pending report.
    void pending.then(() => setTimeout(() => {
      if (!lastCtx) return;
      if (!lastCtx.isIdle()) unsettled = true;
      else if (!promptOpen) void reportIdle(lastCtx);
    }));
  });

  // Automatic compaction runs inside a turn that still settles.
  const compactionEnded = async (event: { reason: string }, ctx: ExtensionContext) => {
    if (event.reason === "manual" && unsettled) return reportIdle(ctx);
  };

  pi.on("session_start", async (_event, ctx) => report("started", ctx));
  pi.on("agent_start", async (_event, ctx) => report("working", ctx));
  pi.on("ui_prompt_start", async (_event, ctx) => {
    promptOpen = true;
    return report("question", ctx);
  });
  pi.on("ui_prompt_end", async (_event, ctx) => {
    promptOpen = false;
    return ctx.isIdle() ? reportIdle(ctx) : report("working", ctx);
  });
  pi.on("agent_settled", async (_event, ctx) => reportIdle(ctx));
  pi.on("session_compact", compactionEnded);
  pi.on("session_compact_failed", compactionEnded);
  pi.on("session_info_changed", async (event, ctx) => report("update", ctx, event.name ?? ""));
  pi.on("session_shutdown", async (_event, ctx) => report("closed", ctx));
}
