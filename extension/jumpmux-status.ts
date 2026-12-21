import type { ExtensionAPI, ExtensionContext } from "@earendil-works/pi-coding-agent";

export default function (pi: ExtensionAPI) {
  let pending = Promise.resolve();
  // Background subagent runs keep the session busy after its own turn settles.
  let backgroundRuns = 0;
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

  const idleStatus = () => (backgroundRuns > 0 ? "working" : "done");

  pi.events.on("subagent:background", (data) => {
    const active = (data as { active?: unknown } | undefined)?.active;
    if (typeof active !== "number") return;
    const finished = backgroundRuns > 0 && active === 0;
    backgroundRuns = active;
    // Runs that end without starting a turn (cancelled, or left on another branch) still settle the session.
    try {
      if (finished && lastCtx?.isIdle()) void report("done", lastCtx);
    } catch {} // A replaced session's context throws; its successor reports for itself.
  });

  pi.on("session_start", async (_event, ctx) => report("started", ctx));
  pi.on("agent_start", async (_event, ctx) => report("working", ctx));
  pi.on("ui_prompt_start", async (_event, ctx) => report("question", ctx));
  pi.on("ui_prompt_end", async (_event, ctx) => report(ctx.isIdle() ? idleStatus() : "working", ctx));
  pi.on("agent_settled", async (_event, ctx) => report(idleStatus(), ctx));
  pi.on("session_info_changed", async (event, ctx) => report("update", ctx, event.name ?? ""));
  pi.on("session_shutdown", async (_event, ctx) => report("closed", ctx));
}
