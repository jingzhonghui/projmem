import { execFile } from "node:child_process";
import { promisify } from "node:util";

const execFileAsync = promisify(execFile);

const PROJMEM_BIN = process.env.PROJMEM_BIN || "__PROJMEM_BIN__";
const PROJMEM_MCP_BIN = process.env.PROJMEM_MCP_BIN || "__PROJMEM_MCP_BIN__";

const DURABLE_GUIDANCE =
  "Durable project knowledge includes documentation entry points (AGENTS.md, README.md, docs paths), " +
  "repository/workspace layout and conventions (for example multiple directories belonging to the same repository), " +
  "business context, business direction, constraints, pitfalls, conventions and key decisions. " +
  "Do not store current branch/commit state, temporary logs, one-off task details, transcripts or secrets.";

const REVIEW_SOURCE = "background-review";
const REVIEW_CATEGORIES = new Set(["business", "constraint", "pitfall", "convention", "decision", "reference"]);
const MAX_REVIEW_ACTIONS = 20;
const MAX_EXISTING_ENTRY_CHARS = 6000;

function runeLength(s) {
  return Array.from(String(s)).length;
}

function truncate(s, max) {
  const chars = Array.from(String(s));
  return chars.length <= max ? chars.join("") : chars.slice(0, max).join("");
}

function formatExistingEntries(entries) {
  const lines = [];
  let used = 0;
  for (const entry of entries) {
    if (!entry || (entry.status && entry.status !== "active")) continue;
    const id = String(entry.id || "").trim();
    const category = String(entry.category || "").trim();
    const text = String(entry.text || "").replace(/\s+/g, " ").trim();
    if (!id || !text) continue;
    let line = "- [" + id + "] (" + category + ") " + text;
    if (Array.isArray(entry.tags) && entry.tags.length > 0) {
      line += " tags:" + entry.tags.join(",");
    }
    const len = runeLength(line) + 1;
    if (used + len > MAX_EXISTING_ENTRY_CHARS) {
      lines.push("- ... (more active entries omitted; avoid creating duplicates)");
      break;
    }
    lines.push(line);
    used += len;
  }
  return lines.length > 0 ? lines.join("\n") : "(none)";
}

function buildReviewPrompt(entries) {
  return (
    "You are performing a silent background project-memory review after a completed task turn. " +
    "Check the current conversation for durable, reusable project knowledge before deciding. " +
    DURABLE_GUIDANCE +
    " Only record knowledge that was actually learned in this conversation; do not invent or speculate. " +
    "Existing active memories:\n" +
    formatExistingEntries(entries) +
    "\n\n" +
    "Do not duplicate existing active memories. Use update with an existing entry id to correct or refine it, " +
    "and delete with an existing entry id only to retire clearly obsolete or wrong memory. " +
    "At most " + MAX_REVIEW_ACTIONS + " actions. " +
    "Return ONLY one JSON object with no markdown fences or extra prose, in this exact shape:\n" +
    '{"decision":"no_changes|recorded","note":"short explanation","actions":[' +
    '{"op":"add","category":"business|constraint|pitfall|convention|decision|reference","text":"...","tags":["..."]},' +
    '{"op":"update","id":"e-...","text":"...","category":"...","tags":["..."],"reason":"..."},' +
    '{"op":"delete","id":"e-...","reason":"..."}' +
    "]}\n" +
    'If nothing durable was learned, return {"decision":"no_changes","note":"...","actions":[]}.'
  );
}

function parseReviewResult(raw) {
  let s = String(raw ?? "").trim().replace(/^\uFEFF/, "");
  if (s.startsWith("```")) {
    const nl = s.indexOf("\n");
    s = nl >= 0 ? s.slice(nl + 1) : s.slice(3);
    s = s.trim();
    if (s.endsWith("```")) s = s.slice(0, -3).trim();
  }
  const start = s.indexOf("{");
  const end = s.lastIndexOf("}");
  if (start < 0 || end < start) {
    throw new Error("background review output is not JSON");
  }
  const parsed = JSON.parse(s.slice(start, end + 1));
  if (!parsed || typeof parsed !== "object" || Array.isArray(parsed)) {
    throw new Error("background review output is not a JSON object");
  }
  return {
    decision: typeof parsed.decision === "string" ? parsed.decision.trim() : "",
    note: typeof parsed.note === "string" ? parsed.note.trim() : "",
    actions: Array.isArray(parsed.actions) ? parsed.actions.slice(0, MAX_REVIEW_ACTIONS) : [],
  };
}

function cleanStringList(value) {
  if (!Array.isArray(value)) return null;
  const out = [];
  for (const item of value) {
    if (typeof item !== "string") continue;
    const v = item.trim();
    if (v && !out.includes(v)) out.push(v);
  }
  return out;
}

async function applyReviewAction(action, cwd) {
  if (!action || typeof action !== "object") return false;
  const op = String(action.op || "").trim().toLowerCase();
  const reason = typeof action.reason === "string" ? action.reason.trim() : "";
  if (op === "add") {
    const category = String(action.category || "").trim();
    const text = typeof action.text === "string" ? action.text.trim() : "";
    if (!REVIEW_CATEGORIES.has(category) || !text) return false;
    const args = [
      "add",
      "--category",
      category,
      "--text",
      text,
      "--origin",
      "live",
      "--source",
      REVIEW_SOURCE,
    ];
    for (const tag of cleanStringList(action.tags) || []) {
      args.push("--tag", tag);
    }
    args.push("--json");
    await runCli(args, cwd);
    return true;
  }
  if (op === "update") {
    const id = String(action.id || "").trim();
    if (!id) return false;
    const args = ["update", id];
    let changed = false;
    if (typeof action.text === "string" && action.text.trim()) {
      args.push("--text", action.text.trim());
      changed = true;
    }
    if (action.category !== undefined && action.category !== null && String(action.category).trim()) {
      const category = String(action.category).trim();
      if (!REVIEW_CATEGORIES.has(category)) return false;
      args.push("--category", category);
      changed = true;
    }
    const tags = cleanStringList(action.tags);
    if (tags && tags.length > 0) {
      for (const tag of tags) args.push("--tag", tag);
      changed = true;
    }
    if (!changed) return false;
    args.push("--reason", reason || "background review", "--source", REVIEW_SOURCE, "--json");
    await runCli(args, cwd);
    return true;
  }
  if (op === "delete") {
    const id = String(action.id || "").trim();
    if (!id) return false;
    await runCli(["delete", id, "--reason", reason || "background review", "--json"], cwd);
    return true;
  }
  return false;
}

async function applyReviewActions(actions, cwd) {
  let applied = 0;
  for (const action of actions) {
    try {
      if (await applyReviewAction(action, cwd)) applied++;
    } catch (err) {
      console.error("[projmem] background review action skipped:", err?.message || err);
    }
  }
  return applied;
}

async function loadActiveEntries(cwd) {
  try {
    const out = await runCli(["list", "--json"], cwd);
    const parsed = JSON.parse(out);
    return Array.isArray(parsed) ? parsed : [];
  } catch (err) {
    return [];
  }
}

async function runCli(args, cwd) {
  const { stdout } = await execFileAsync(PROJMEM_BIN, args, {
    cwd,
    maxBuffer: 4 * 1024 * 1024,
    timeout: 20000,
  });
  return stdout;
}

function extractSessionID(event) {
  if (!event || typeof event !== "object") return "";
  const candidates = [
    event.sessionID,
    event.sessionId,
    event.data?.sessionID,
    event.data?.sessionId,
    event.data?.info?.id,
    event.data?.session?.id,
    event.properties?.sessionID,
    event.properties?.sessionId,
    event.event?.sessionID,
  ];
  for (const c of candidates) {
    if (typeof c === "string" && c.trim()) return c.trim();
  }
  return "";
}

function parentIDOf(info) {
  if (!info || typeof info !== "object") return "";
  const candidates = [
    info.parentID,
    info.parentId,
    info.parent_id,
    info.data?.parentID,
    info.data?.parentId,
    info.info?.parentID,
  ];
  for (const c of candidates) {
    if (typeof c === "string" && c.trim()) return c.trim();
  }
  return "";
}

export async function setup(ctx) {
  const directory =
    (ctx && ctx.location && (ctx.location.directory || ctx.location.project?.canonical)) ||
    process.cwd();
  const disposers = [];

  // Register the local MCP server so agents see the memory tools.
  try {
    if (ctx?.mcp?.transform) {
      await ctx.mcp.transform((editor) => {
        if (typeof editor.get === "function" && editor.get("projmem")) return;
        editor.set("projmem", { type: "local", command: [PROJMEM_MCP_BIN] });
      });
    }
  } catch (err) {
    console.error("[projmem] register mcp failed:", err?.message || err);
  }

  const started = new Set();
  const fallbackContext = new Map();
  const reviewPrompted = new Set();

  // Fallback for OpenCode versions where instructions.entry.put is unavailable.
  try {
    if (ctx?.session?.hook) {
      const reg = await ctx.session.hook("context", async (event) => {
        const text = fallbackContext.get(event?.sessionID);
        if (text && event?.system && typeof event.system.push === "function") {
          event.system.push({ type: "text", text });
        }
      });
      if (reg) disposers.push(reg);
    }
  } catch (err) {
    console.error("[projmem] context hook failed:", err?.message || err);
  }

  // Start-of-session: inject a bounded digest once per session.
  try {
    if (ctx?.session?.hook) {
      const reg = await ctx.session.hook("prompt", async (event) => {
        const sid = event?.sessionID;
        if (!sid || started.has(sid)) return;
        started.add(sid);
        let digest = "";
        try {
          digest = await runCli(["digest", "--max-chars", "4000"], directory);
        } catch (err) {
          // No project memory or project unavailable: remain silent.
          return;
        }
        const memoryBlock =
          digest && digest.trim()
            ? "<project-memory>\n" + digest.trim() + "\n</project-memory>"
            : "<project-memory>\nNo active project memory recorded yet for this repository.\n</project-memory>";
        const block =
          memoryBlock +
          "\n\n" +
          "Project memory is historical context; current repository files and rules always take precedence. " +
          "Use the projmem MCP tools (memory_search/memory_digest) only when you need more detail. " +
          DURABLE_GUIDANCE +
          " At task end, record durable facts you directly learned with the projmem MCP tools (memory_add/memory_update/memory_delete). " +
          "The plugin also performs a silent background memory review automatically.";
        try {
          if (ctx?.session?.instructions?.entry?.put) {
            await ctx.session.instructions.entry.put({ sessionID: sid, key: "projmem", value: block });
          } else {
            fallbackContext.set(sid, block);
          }
        } catch (err) {
          fallbackContext.set(sid, block);
        }
      });
      if (reg) disposers.push(reg);
    }
  } catch (err) {
    console.error("[projmem] prompt hook failed:", err?.message || err);
  }

  const handleEnd = async (event) => {
    const sid = extractSessionID(event);
    if (!sid || reviewPrompted.has(sid)) return;
    if (!started.has(sid)) return;
    let info = null;
    try {
      info = await ctx.session.get({ sessionID: sid });
    } catch (err) {
      // Continue if info lookup fails; still try review check.
    }
    if (parentIDOf(info)) return; // Subagent: parent session consolidates.
    let reviewed = false;
    try {
      await runCli(["review-status", "--session-id", sid], directory);
      reviewed = true;
    } catch (err) {
      reviewed = false;
    }
    if (reviewed) return;
    reviewPrompted.add(sid);
    if (typeof ctx?.session?.generate !== "function") {
      console.error("[projmem] background review unavailable: session.generate is missing");
      return;
    }
    try {
      const entries = await loadActiveEntries(directory);
      const generated = await ctx.session.generate({
        sessionID: sid,
        prompt: buildReviewPrompt(entries),
      });
      const raw = typeof generated === "string" ? generated : generated?.text;
      const result = parseReviewResult(raw);
      const applied = await applyReviewActions(result.actions, directory);
      const decision = applied > 0 ? "recorded" : "no_changes";
      const fallbackNote =
        decision === "recorded"
          ? "recorded " + applied + " memory action(s)"
          : "nothing durable learned";
      const note = truncate(result.note || fallbackNote, 500);
      await runCli(
        ["mark-reviewed", "--session-id", sid, "--decision", decision, "--note", note],
        directory,
      );
    } catch (err) {
      console.error("[projmem] background review failed:", err?.message || err);
    }
  };

  // End-of-session: check review state and nudge at most once.
  let controller = null;
  try {
    if (ctx?.event?.subscribe) {
      controller = new AbortController();
      const stream = ctx.event.subscribe({
        types: ["session.execution.succeeded"],
        signal: controller.signal,
      });
      void (async () => {
        try {
          for await (const event of stream) {
            void handleEnd(event).catch((err) => {
              console.error("[projmem] background review failed:", err?.message || err);
            });
          }
        } catch (err) {
          if (!controller.signal.aborted) {
            console.error("[projmem] event loop failed:", err?.message || err);
          }
        }
      })();
    }
  } catch (err) {
    console.error("[projmem] subscribe events failed:", err?.message || err);
  }

  return async () => {
    try {
      controller?.abort();
    } catch (err) {
      // ignore
    }
    for (const reg of disposers.splice(0)) {
      try {
        await reg.dispose?.();
      } catch (err) {
        // ignore
      }
    }
  };
}

export default { id: "projmem", setup };
