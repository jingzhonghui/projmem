package opencodeplugin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writePluginTestFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatal(err)
	}
}

func TestPluginBackgroundReviewAndNoVisiblePrompt(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	tmp := t.TempDir()
	cliLog := filepath.Join(tmp, "cli.log")
	fakeProjmem := filepath.Join(tmp, "fake-projmem")
	writePluginTestFile(t, fakeProjmem, `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_CLI_LOG"
case "$1" in
  digest)
    printf '%s' "${FAKE_DIGEST:-}"
    exit 0
    ;;
  list)
    printf '%s' "${FAKE_LIST:-[]}"
    exit 0
    ;;
  review-status)
    exit 1
    ;;
  add)
    if [ -n "${FAKE_FAIL_ADD:-}" ]; then
      exit 1
    fi
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
`, 0755)
	fakeMCP := filepath.Join(tmp, "fake-projmem-mcp")
	writePluginTestFile(t, fakeMCP, "#!/bin/sh\nexit 0\n", 0755)

	rendered, err := Render(fakeProjmem, fakeMCP)
	if err != nil {
		t.Fatal(err)
	}
	pluginPath := filepath.Join(tmp, "projmem.js")
	writePluginTestFile(t, pluginPath, string(rendered), 0644)

	nodeScript := filepath.Join(tmp, "plugin_behavior.mjs")
	writePluginTestFile(t, nodeScript, `
import { readFileSync, existsSync } from "node:fs";
import { pathToFileURL } from "node:url";

const sid = "ses_plugin_behavior";
const expectEmpty = process.env.EXPECT_EMPTY === "1";
const expectMarked = process.env.EXPECT_MARKED === "1";
const expectGenerated = process.env.EXPECT_GENERATED === "1";
const mod = await import(pathToFileURL(process.env.PLUGIN_PATH).href);

const hooks = {};
let injected = null;
let mcpSet = null;
const prompted = [];
const generated = [];
let allowEventResolve;
const allowEvent = new Promise((resolve) => { allowEventResolve = resolve; });
let releaseLoopResolve;
const releaseLoop = new Promise((resolve) => { releaseLoopResolve = resolve; });

const ctx = {
  location: { directory: process.env.TARGET_DIR },
  mcp: {
    transform: async (cb) => {
      cb({
        get: () => null,
        set: (name, cfg) => { mcpSet = [name, cfg]; },
      });
    },
  },
  session: {
    hook: async (name, cb) => {
      hooks[name] = cb;
      return { dispose: async () => {} };
    },
    get: async () => ({ id: sid, parentID: null }),
    prompt: async (p) => { prompted.push(p); },
    generate: async (p) => {
      generated.push(p);
      return { text: process.env.FAKE_GENERATE_TEXT || "" };
    },
    instructions: {
      entry: {
        put: async (e) => { injected = e; },
      },
    },
  },
  event: {
    subscribe: () => ({
      [Symbol.asyncIterator]: async function* () {
        await allowEvent;
        yield { sessionID: sid };
        await releaseLoop;
      },
    }),
  },
};

const fail = (msg) => { throw new Error(msg); };
const waitFor = async (predicate, label, timeoutMs = 3000) => {
  const deadline = Date.now() + timeoutMs;
  while (!predicate() && Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 20));
  }
  if (!predicate()) fail("timeout waiting for " + label);
};
const readLog = () => existsSync(process.env.FAKE_CLI_LOG) ? readFileSync(process.env.FAKE_CLI_LOG, "utf8") : "";

const cleanup = await mod.default.setup(ctx);
if (!mcpSet || mcpSet[0] !== "projmem") fail("mcp not registered: " + JSON.stringify(mcpSet));
if (!hooks.prompt) fail("prompt hook missing");

await hooks.prompt({ sessionID: sid });
if (!injected || injected.key !== "projmem" || typeof injected.value !== "string") {
  fail("instructions not injected: " + JSON.stringify(injected));
}
const injectedText = injected.value;
if (expectEmpty) {
  if (!injectedText.includes("No active project memory")) {
    fail("empty memory onboarding missing: " + injectedText);
  }
} else if (!injectedText.includes("known durable memory")) {
  fail("digest missing: " + injectedText);
}
for (const needle of ["AGENTS.md", "same repository", "business context", "secrets", "background memory review"]) {
  if (!injectedText.includes(needle)) {
    fail("injected guidance missing " + needle + ": " + injectedText);
  }
}

allowEventResolve();
await waitFor(() => generated.length > 0 || prompted.length > 0, "background review call");
if (prompted.length !== 0) fail("visible review prompt must not be sent: " + JSON.stringify(prompted));
if (expectGenerated) {
  if (generated.length !== 1) fail("expected one background generate, got " + JSON.stringify(generated));
  if (generated[0].sessionID !== sid) fail("wrong review session: " + JSON.stringify(generated[0]));
  const prompt = generated[0].prompt || "";
  for (const needle of ["AGENTS.md", "same repository", "branch", "commit", "JSON", "actions", "update", "delete"]) {
    if (!prompt.includes(needle)) fail("background prompt missing " + needle + ": " + prompt);
  }
  if (process.env.FAKE_LIST && process.env.FAKE_LIST.includes("e-active-1") && !prompt.includes("e-active-1")) {
    fail("background prompt missing active memory id: " + prompt);
  }
  if (expectMarked) await waitFor(() => readLog().includes("mark-reviewed"), "mark-reviewed");
  else await new Promise((r) => setTimeout(r, 150));
}

const log = readLog();
if (!expectMarked && log.includes("mark-reviewed")) fail("mark-reviewed should be absent: " + log);
for (const expected of (process.env.EXPECT_CLI || "").split("\n").filter(Boolean)) {
  if (!log.includes(expected)) fail("CLI log missing " + expected + ": " + log);
}
for (const forbidden of (process.env.FORBID_CLI || "").split("\n").filter(Boolean)) {
  if (log.includes(forbidden)) fail("CLI log should not contain " + forbidden + ": " + log);
}

releaseLoopResolve();
await cleanup();
console.log("PLUGIN_BEHAVIOR_OK");
`, 0644)

	cases := []struct {
		name         string
		digest       string
		expectEmpty  string
		fakeList     string
		generateText string
		expectMarked string
		expectCLI    string
		forbidCLI    string
		failAdd      string
	}{
		{
			name:         "empty_memory_no_changes",
			digest:       "",
			expectEmpty:  "1",
			fakeList:     "[]",
			generateText: `{"decision":"no_changes","note":"nothing durable learned","actions":[]}`,
			expectMarked: "1",
			expectCLI:    "list --json\nmark-reviewed --session-id ses_plugin_behavior --decision no_changes --note nothing durable learned",
			forbidCLI:    "add --category",
		},
		{
			name:         "existing_memory_records_add",
			digest:       "# Project Memory: demo\n- known durable memory\n",
			expectEmpty:  "0",
			fakeList:     `[{"id":"e-active-1","category":"convention","text":"Use pnpm","status":"active"}]`,
			generateText: "```json\n{\"decision\":\"recorded\",\"note\":\"captured convention\",\"actions\":[{\"op\":\"add\",\"category\":\"convention\",\"text\":\"Use pnpm 9.3.0\",\"tags\":[\"node\"]}]}\n```",
			expectMarked: "1",
			expectCLI:    "add --category convention --text Use pnpm 9.3.0 --origin live --source background-review --tag node --json\nmark-reviewed --session-id ses_plugin_behavior --decision recorded --note captured convention",
		},
		{
			name:         "existing_memory_updates_and_deletes",
			digest:       "# Project Memory: demo\n- known durable memory\n",
			expectEmpty:  "0",
			fakeList:     `[{"id":"e-active-1","category":"convention","text":"Use pnpm","status":"active"},{"id":"e-active-2","category":"pitfall","text":"Old workaround","status":"active"}]`,
			generateText: `{"decision":"recorded","note":"refined and retired","actions":[{"op":"update","id":"e-active-1","text":"Use pnpm 9.3.0","tags":["node"],"reason":"version clarified"},{"op":"delete","id":"e-active-2","reason":"no longer needed"}]}`,
			expectMarked: "1",
			expectCLI:    "update e-active-1 --text Use pnpm 9.3.0 --tag node --reason version clarified --source background-review --json\ndelete e-active-2 --reason no longer needed --json\nmark-reviewed --session-id ses_plugin_behavior --decision recorded --note refined and retired",
		},
		{
			name:         "failed_action_marks_no_changes",
			digest:       "# Project Memory: demo\n- known durable memory\n",
			expectEmpty:  "0",
			fakeList:     "[]",
			generateText: `{"decision":"recorded","note":"attempted add","actions":[{"op":"add","category":"convention","text":"Use pnpm 9.3.0"}]}`,
			expectMarked: "1",
			expectCLI:    "add --category convention --text Use pnpm 9.3.0 --origin live --source background-review --json\nmark-reviewed --session-id ses_plugin_behavior --decision no_changes --note attempted add",
			failAdd:      "1",
		},
		{
			name:         "invalid_model_json_stays_silent",
			digest:       "# Project Memory: demo\n- known durable memory\n",
			expectEmpty:  "0",
			fakeList:     "[]",
			generateText: "not valid json",
			expectMarked: "0",
			forbidCLI:    "mark-reviewed\nadd --category",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.RemoveAll(cliLog); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(node, nodeScript)
			cmd.Env = append(os.Environ(),
				"PLUGIN_PATH="+pluginPath,
				"TARGET_DIR="+tmp,
				"FAKE_CLI_LOG="+cliLog,
				"FAKE_DIGEST="+tc.digest,
				"FAKE_LIST="+tc.fakeList,
				"FAKE_GENERATE_TEXT="+tc.generateText,
				"EXPECT_EMPTY="+tc.expectEmpty,
				"EXPECT_MARKED="+tc.expectMarked,
				"EXPECT_GENERATED=1",
				"EXPECT_CLI="+tc.expectCLI,
				"FORBID_CLI="+tc.forbidCLI,
				"FAKE_FAIL_ADD="+tc.failAdd,
			)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("node behavior test failed: %v\n%s", err, out)
			}
			if !strings.Contains(string(out), "PLUGIN_BEHAVIOR_OK") {
				t.Fatalf("unexpected output: %s", out)
			}
		})
	}
}
