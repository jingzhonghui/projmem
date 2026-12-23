package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"projmem/internal/projmem"
)

type testResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func runLines(t *testing.T, home, input string) []testResp {
	t.Helper()
	var out bytes.Buffer
	if err := Serve(context.Background(), strings.NewReader(input), &out, home); err != nil {
		t.Fatal(err)
	}
	var resps []testResp
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r testResp
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		resps = append(resps, r)
	}
	return resps
}

func TestMCPInitializeToolsListAndPing(t *testing.T) {
	home := t.TempDir()
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
		`{"jsonrpc":"2.0","id":3,"method":"ping"}`,
	}, "\n") + "\n"
	resps := runLines(t, home, input)
	if len(resps) != 3 {
		t.Fatalf("got %d responses, want 3: %+v", len(resps), resps)
	}
	var init map[string]any
	if err := json.Unmarshal(resps[0].Result, &init); err != nil {
		t.Fatal(err)
	}
	if init["protocolVersion"] != "2025-06-18" {
		t.Fatalf("unexpected initialize result: %+v", init)
	}
	info, _ := init["serverInfo"].(map[string]any)
	if info["name"] != "projmem" {
		t.Fatalf("unexpected serverInfo: %+v", info)
	}
	instructions, _ := init["instructions"].(string)
	for _, want := range []string{"documentation entry points", "same repository", "branch/commit", "background"} {
		if !strings.Contains(instructions, want) {
			t.Errorf("initialize instructions missing %q: %s", want, instructions)
		}
	}
	var list struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(resps[1].Result, &list); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	descriptions := map[string]string{}
	for _, tool := range list.Tools {
		name, _ := tool["name"].(string)
		names[name] = true
		desc, _ := tool["description"].(string)
		descriptions[name] = desc
		if desc == "" {
			t.Errorf("tool %v missing description", tool["name"])
		}
	}
	for _, want := range []string{"memory_search", "memory_digest", "memory_add", "memory_update", "memory_delete", "memory_finish_review"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
	for _, want := range []string{"documentation entry points", "same repository", "secrets"} {
		if !strings.Contains(descriptions["memory_add"], want) {
			t.Errorf("memory_add description missing %q: %s", want, descriptions["memory_add"])
		}
	}
	for _, want := range []string{"documentation entry points", "same repository", "no_changes", "note"} {
		if !strings.Contains(descriptions["memory_finish_review"], want) {
			t.Errorf("memory_finish_review description missing %q: %s", want, descriptions["memory_finish_review"])
		}
	}
	if resps[2].Error != nil {
		t.Fatalf("ping error: %+v", resps[2].Error)
	}
}

func callTool(t *testing.T, home, name string, args map[string]any, meta map[string]any) toolResult {
	t.Helper()
	params := map[string]any{"name": name, "arguments": args}
	if meta != nil {
		params["_meta"] = meta
	}
	req := map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": params}
	b, _ := json.Marshal(req)
	resps := runLines(t, home, string(b)+"\n")
	if len(resps) != 1 {
		t.Fatalf("expected 1 response, got %d", len(resps))
	}
	if resps[0].Error != nil {
		t.Fatalf("rpc error: %+v", resps[0].Error)
	}
	var tr toolResult
	if err := json.Unmarshal(resps[0].Result, &tr); err != nil {
		t.Fatalf("decode tool result: %v raw=%s", err, string(resps[0].Result))
	}
	return tr
}

func TestMCPToolsCRUDAndReviewMarker(t *testing.T) {
	home := t.TempDir()
	projectDir := t.TempDir()
	meta := map[string]any{"ai.opencode/sessionID": "ses_mcp_1"}

	add := callTool(t, home, "memory_add", map[string]any{
		"path": projectDir, "category": "pitfall", "text": "Use atomic writes", "tags": []any{"storage"},
	}, meta)
	if add.IsError || len(add.Content) != 1 {
		t.Fatalf("add failed: %+v", add)
	}
	var e projmem.Entry
	if err := json.Unmarshal([]byte(add.Content[0].Text), &e); err != nil {
		t.Fatal(err)
	}
	if e.ID == "" || e.Category != "pitfall" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	store := projmem.NewStore(home)
	if ok, rec, err := projmem.IsSessionReviewed(store, "ses_mcp_1"); err != nil || !ok || rec.ProjectKey == "" {
		t.Fatalf("review marker after add = %v %+v %v", ok, rec, err)
	}

	search := callTool(t, home, "memory_search", map[string]any{"path": projectDir, "query": "atomic"}, nil)
	if search.IsError || !strings.Contains(search.Content[0].Text, e.ID) || !strings.Contains(search.Content[0].Text, "Use atomic writes") {
		t.Fatalf("search result: %+v", search)
	}

	digest := callTool(t, home, "memory_digest", map[string]any{"path": projectDir, "max_chars": 2000}, nil)
	if digest.IsError || !strings.Contains(digest.Content[0].Text, "Use atomic writes") {
		t.Fatalf("digest result: %+v", digest)
	}

	upd := callTool(t, home, "memory_update", map[string]any{
		"path": projectDir, "id": e.ID, "text": "Always use atomic writes", "reason": "clarified",
	}, nil)
	if upd.IsError {
		t.Fatalf("update failed: %+v", upd)
	}
	var newEntry projmem.Entry
	if err := json.Unmarshal([]byte(upd.Content[0].Text), &newEntry); err != nil {
		t.Fatal(err)
	}
	if newEntry.ID == e.ID || newEntry.Supersedes != e.ID {
		t.Fatalf("unexpected updated entry: %+v", newEntry)
	}

	inactive := callTool(t, home, "memory_search", map[string]any{"path": projectDir, "include_inactive": true}, nil)
	if !strings.Contains(inactive.Content[0].Text, "superseded") {
		t.Fatalf("expected inactive search to include old entry: %+v", inactive)
	}

	del := callTool(t, home, "memory_delete", map[string]any{"path": projectDir, "id": newEntry.ID, "reason": "obsolete"}, nil)
	if del.IsError || !strings.Contains(del.Content[0].Text, "retired") {
		t.Fatalf("delete failed: %+v", del)
	}

	finish := callTool(t, home, "memory_finish_review", map[string]any{"path": projectDir, "decision": "no_changes", "note": "nothing durable"},
		map[string]any{"ai.opencode/sessionID": "ses_mcp_2"})
	if finish.IsError {
		t.Fatalf("finish review failed: %+v", finish)
	}
	if ok, rec, err := projmem.IsSessionReviewed(store, "ses_mcp_2"); err != nil || !ok || rec.Decision != "no_changes" {
		t.Fatalf("finish review marker = %v %+v %v", ok, rec, err)
	}

	bad := callTool(t, home, "memory_add", map[string]any{"path": projectDir, "category": "invalid", "text": "x"}, nil)
	if !bad.IsError {
		t.Fatalf("expected invalid category error: %+v", bad)
	}
	if r := callTool(t, home, "memory_finish_review", map[string]any{"path": projectDir, "decision": "bogus"}, nil); !r.IsError {
		t.Fatalf("expected invalid decision error: %+v", r)
	}
}

func TestMCPParseErrorAndUnknownMethod(t *testing.T) {
	home := t.TempDir()
	input := "{bad json\n" + `{"jsonrpc":"2.0","id":9,"method":"unknown"}` + "\n"
	resps := runLines(t, home, input)
	if len(resps) != 2 {
		t.Fatalf("got %d responses", len(resps))
	}
	if resps[0].Error == nil || resps[0].Error.Code != -32700 {
		t.Fatalf("expected parse error, got %+v", resps[0].Error)
	}
	if resps[1].Error == nil || resps[1].Error.Code != -32601 {
		t.Fatalf("expected method not found, got %+v", resps[1].Error)
	}
}
