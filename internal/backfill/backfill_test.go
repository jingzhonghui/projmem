package backfill

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"projmem/internal/projmem"
)

type fakeClient struct {
	sessions   []Session
	messages   map[string][]TranscriptLine
	generateFn func(prompt, model string) (string, error)
	listErr    error
	msgErr     error
	msgCalls   int
	genCalls   int
	prompts    []string
}

func (f *fakeClient) ListSessions(ctx context.Context) ([]Session, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	return append([]Session{}, f.sessions...), nil
}

func (f *fakeClient) Messages(ctx context.Context, sessionID string) ([]TranscriptLine, error) {
	f.msgCalls++
	if f.msgErr != nil {
		return nil, f.msgErr
	}
	return f.messages[sessionID], nil
}

func (f *fakeClient) Generate(ctx context.Context, prompt, model string) (string, error) {
	f.genCalls++
	f.prompts = append(f.prompts, prompt)
	if f.generateFn != nil {
		return f.generateFn(prompt, model)
	}
	return `{"operations":[]}`, nil
}

func newTestProject(t *testing.T) (*projmem.ProjectStore, string) {
	t.Helper()
	dir := t.TempDir()
	store := projmem.NewStore(t.TempDir())
	ps, err := projmem.OpenProject(store, dir)
	if err != nil {
		t.Fatal(err)
	}
	return ps, dir
}

func TestRunBackfillPreviewApplyAndIncremental(t *testing.T) {
	ps, target := newTestProject(t)
	other := t.TempDir()
	client := &fakeClient{
		sessions: []Session{
			{ID: "ses_1", Directory: target, Title: "first", Created: 100, Updated: 1000},
			{ID: "ses_2", Directory: target, Title: "second", Created: 200, Updated: 2000},
			{ID: "ses_other", Directory: other, Title: "other", Created: 150, Updated: 1500},
		},
		messages: map[string][]TranscriptLine{
			"ses_1":     {{Speaker: "User", Text: "We learned to use atomic writes."}, {Speaker: "Assistant", Text: "Understood."}},
			"ses_2":     {{Speaker: "User", Text: "Keep project memory concise."}},
			"ses_other": {{Speaker: "User", Text: "Should not be mined."}},
		},
	}
	client.generateFn = func(prompt, model string) (string, error) {
		switch {
		case strings.Contains(prompt, "Historical session: ses_1"):
			return `{"operations":[{"op":"add","category":"pitfall","text":"Use atomic writes","tags":["storage"],"reason":"durability"}]}`, nil
		case strings.Contains(prompt, "Historical session: ses_2"):
			return "```json\n{\"operations\":[{\"op\":\"add\",\"category\":\"constraint\",\"text\":\"Keep memory concise\"}]}\n```", nil
		default:
			return `{"operations":[]}`, nil
		}
	}
	preview, err := RunBackfill(context.Background(), ps, client, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Sessions) != 2 || preview.Sessions[0].ID != "ses_1" || preview.Sessions[1].ID != "ses_2" {
		t.Fatalf("unexpected sessions in preview: %+v", preview.Sessions)
	}
	if len(preview.Operations) != 2 {
		t.Fatalf("unexpected operations: %+v", preview.Operations)
	}
	if client.msgCalls != 2 || client.genCalls != 2 {
		t.Fatalf("unexpected client calls msg=%d gen=%d", client.msgCalls, client.genCalls)
	}
	active, _ := projmem.ListEntries(ps, projmem.ListOptions{})
	if len(active) != 0 {
		t.Fatalf("preview must not write active memory: %+v", active)
	}
	if _, err := os.Stat(PreviewPath(ps)); err != nil {
		t.Fatalf("preview file missing: %v", err)
	}
	if preview.Operations[0].Provenance[0].SessionID != "ses_1" || preview.Operations[1].Provenance[0].SessionID != "ses_2" {
		t.Fatalf("missing provenance: %+v", preview.Operations)
	}

	summary, err := ApplyPreview(ps)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Added != 2 || summary.SessionsMarked != 2 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	active, _ = projmem.ListEntries(ps, projmem.ListOptions{})
	if len(active) != 2 {
		t.Fatalf("expected 2 active entries, got %+v", active)
	}
	for _, e := range active {
		if e.Origin != projmem.OriginBackfill || len(e.Provenance) != 1 {
			t.Fatalf("expected backfill origin/provenance: %+v", e)
		}
	}
	if _, err := os.Stat(PreviewPath(ps)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview should be removed after apply, err=%v", err)
	}
	st, err := loadImportState(ps)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Sessions) != 2 || st.Sessions["ses_1"].Fingerprint != "1000" || st.Sessions["ses_2"].Fingerprint != "2000" {
		t.Fatalf("unexpected import state: %+v", st.Sessions)
	}

	// Incremental rerun skips already processed sessions.
	client.msgCalls, client.genCalls = 0, 0
	preview2, err := RunBackfill(context.Background(), ps, client, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview2.Sessions) != 0 || len(preview2.Operations) != 0 || client.msgCalls != 0 || client.genCalls != 0 {
		t.Fatalf("incremental rerun should skip sessions: preview=%+v msg=%d gen=%d", preview2, client.msgCalls, client.genCalls)
	}

	// Full rerun processes again; duplicate add is skipped, a new add is accepted.
	client.generateFn = func(prompt, model string) (string, error) {
		if strings.Contains(prompt, "Historical session: ses_2") {
			return `{"operations":[{"op":"add","category":"decision","text":"Use preview before backfill writes"}]}`, nil
		}
		return `{"operations":[{"op":"add","category":"pitfall","text":"Use atomic writes"}]}`, nil
	}
	preview3, err := RunBackfill(context.Background(), ps, client, Options{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview3.Sessions) != 2 || len(preview3.Operations) != 1 {
		t.Fatalf("full rerun preview unexpected: %+v", preview3)
	}
	summary3, err := ApplyPreview(ps)
	if err != nil {
		t.Fatal(err)
	}
	if summary3.Added != 1 {
		t.Fatalf("expected one new entry, got %+v", summary3)
	}
}

func TestRunBackfillNonJSONDoesNotWrite(t *testing.T) {
	ps, target := newTestProject(t)
	client := &fakeClient{
		sessions: []Session{{ID: "ses_bad", Directory: target, Created: 1, Updated: 2}},
		messages: map[string][]TranscriptLine{"ses_bad": {{Speaker: "User", Text: "hello"}}},
		generateFn: func(string, string) (string, error) {
			return "not json at all", nil
		},
	}
	_, err := RunBackfill(context.Background(), ps, client, Options{})
	if err == nil {
		t.Fatal("expected parse error")
	}
	if _, statErr := os.Stat(PreviewPath(ps)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("preview must not be written on failure: %v", statErr)
	}
	if _, statErr := os.Stat(ImportStatePath(ps)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("import state must not be written on failure: %v", statErr)
	}
	active, _ := projmem.ListEntries(ps, projmem.ListOptions{})
	if len(active) != 0 {
		t.Fatal("memory must not be written on failure")
	}
}

func TestRunBackfillDedupesAcrossBatchesAndExistingText(t *testing.T) {
	ps, target := newTestProject(t)
	existing, err := projmem.AddEntry(ps, projmem.AddOptions{Category: projmem.CategoryConstraint, Text: "Existing rule"})
	if err != nil {
		t.Fatal(err)
	}
	lines := []TranscriptLine{}
	for i := 0; i < 8; i++ {
		lines = append(lines, TranscriptLine{Speaker: "User", Text: strings.Repeat("content ", 20) + string(rune('a'+i))})
	}
	client := &fakeClient{
		sessions: []Session{{ID: "ses_long", Directory: target, Created: 5, Updated: 10}},
		messages: map[string][]TranscriptLine{"ses_long": lines},
		generateFn: func(prompt, model string) (string, error) {
			return `{"operations":[{"op":"add","category":"constraint","text":"Existing rule"},{"op":"add","category":"pitfall","text":"New repeated rule"}]}`, nil
		},
	}
	preview, err := RunBackfill(context.Background(), ps, client, Options{BatchChars: 200})
	if err != nil {
		t.Fatal(err)
	}
	if client.genCalls < 2 {
		t.Fatalf("expected multiple batches, got %d", client.genCalls)
	}
	if len(preview.Operations) != 1 || preview.Operations[0].Text != "New repeated rule" {
		t.Fatalf("expected one deduped add, got %+v", preview.Operations)
	}
	// Update existing memory and delete it via a second preview.
	client.generateFn = func(prompt, model string) (string, error) {
		out := map[string]any{"operations": []map[string]any{
			{"op": "update", "id": existing.ID, "text": "Existing rule revised", "reason": "refined"},
		}}
		b, _ := json.Marshal(out)
		return string(b), nil
	}
	client.sessions = []Session{{ID: "ses_update", Directory: target, Created: 6, Updated: 11}}
	client.messages = map[string][]TranscriptLine{"ses_update": {{Speaker: "User", Text: "refine rule"}}}
	p2, err := RunBackfill(context.Background(), ps, client, Options{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p2.Operations) != 1 || p2.Operations[0].Op != "update" || p2.Operations[0].ID != existing.ID {
		t.Fatalf("unexpected update preview: %+v", p2.Operations)
	}
	if _, err := ApplyPreview(ps); err != nil {
		t.Fatal(err)
	}
	active, _ := projmem.ListEntries(ps, projmem.ListOptions{})
	var revised string
	for _, e := range active {
		if e.Text == "Existing rule revised" {
			revised = e.ID
		}
	}
	if revised == "" {
		t.Fatalf("update was not applied: %+v", active)
	}
	client.generateFn = func(prompt, model string) (string, error) {
		b, _ := json.Marshal(map[string]any{"operations": []map[string]any{{"op": "delete", "id": revised, "reason": "obsolete"}}})
		return string(b), nil
	}
	client.sessions = []Session{{ID: "ses_delete", Directory: target, Created: 7, Updated: 12}}
	client.messages = map[string][]TranscriptLine{"ses_delete": {{Speaker: "User", Text: "remove rule"}}}
	p3, err := RunBackfill(context.Background(), ps, client, Options{Full: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(p3.Operations) != 1 || p3.Operations[0].Op != "delete" {
		t.Fatalf("unexpected delete preview: %+v", p3.Operations)
	}
	if _, err := ApplyPreview(ps); err != nil {
		t.Fatal(err)
	}
	if e, _ := projmem.GetEntry(ps, revised); e.Status != projmem.StatusRetired {
		t.Fatalf("expected retired entry, got %+v", e)
	}
}

func TestParseCandidatesAndSplitBatches(t *testing.T) {
	cands, err := parseCandidates("```json\n{\"operations\":[{\"op\":\"add\",\"category\":\"pitfall\",\"text\":\" x \",\"tags\":[\"a\",\"a\",\"\"]}]}\n```")
	if err != nil || len(cands) != 1 || cands[0].Text != "x" || len(cands[0].Tags) != 1 {
		t.Fatalf("parse candidates = %+v err=%v", cands, err)
	}
	if _, err := parseCandidates("no json"); err == nil {
		t.Fatal("expected non-json error")
	}
	if _, err := parseCandidates(`{"operations":[{"op":"add","category":"bad","text":"x"}]}`); err == nil {
		t.Fatal("expected invalid category error")
	}
	if _, err := parseCandidates(`{"operations":[{"op":"update","id":"e-1"}]}`); err == nil {
		t.Fatal("expected empty update error")
	}
	batches := splitBatches("line1\nline2\nline3", 10)
	if len(batches) < 2 {
		t.Fatalf("expected split batches, got %v", batches)
	}
	if formatTranscript([]TranscriptLine{{Speaker: "User", Text: ""}, {Speaker: "User", Text: " hi "}}) != "User: hi" {
		t.Fatal("unexpected transcript formatting")
	}
}

func TestExecClientOpenCodeAPI(t *testing.T) {
	var calls [][]string
	client := &ExecClient{Run: func(ctx context.Context, args []string) ([]byte, error) {
		calls = append(calls, append([]string{}, args...))
		switch {
		case len(args) >= 3 && args[1] == "get" && args[2] == "/api/session":
			if strings.Contains(strings.Join(args, " "), "cursor=c1") {
				return []byte(`{"data":[{"id":"s2","location":{"directory":"/b"},"time":{"created":3,"updated":4}}],"cursor":{}}`), nil
			}
			return []byte(`{"data":[{"id":"s1","parentID":"p","title":"t","location":{"directory":"/a"},"time":{"created":1,"updated":2}}],"cursor":{"next":"c1"}}`), nil
		case len(args) >= 3 && args[1] == "get" && strings.HasSuffix(args[2], "/message"):
			return []byte(`{"data":[{"type":"user","text":"hello"},{"type":"assistant","content":[{"type":"text","text":"world"},{"type":"reasoning","text":"skip"}]},{"type":"idle"}],"cursor":{}}`), nil
		case len(args) >= 3 && args[1] == "post" && args[2] == "/api/experimental/generate/text":
			return []byte(`{"data":{"text":"{\"operations\":[]}"}}`), nil
		default:
			return nil, errors.New("unexpected args: " + strings.Join(args, " "))
		}
	}}
	sessions, err := client.ListSessions(context.Background())
	if err != nil || len(sessions) != 2 || sessions[0].ID != "s1" || sessions[0].ParentID != "p" || sessions[1].ID != "s2" {
		t.Fatalf("sessions = %+v err=%v", sessions, err)
	}
	lines, err := client.Messages(context.Background(), "s1")
	if err != nil || len(lines) != 2 || lines[0].Speaker != "User" || lines[0].Text != "hello" || lines[1].Speaker != "Assistant" || lines[1].Text != "world" {
		t.Fatalf("lines = %+v err=%v", lines, err)
	}
	out, err := client.Generate(context.Background(), "prompt", "provider/model#v")
	if err != nil || out != `{"operations":[]}` {
		t.Fatalf("generate out=%q err=%v", out, err)
	}
	last := calls[len(calls)-1]
	joined := strings.Join(last, " ")
	if !strings.Contains(joined, "--data") || !strings.Contains(joined, `"providerID":"provider"`) || !strings.Contains(joined, `"id":"model"`) || !strings.Contains(joined, `"variant":"v"`) {
		t.Fatalf("unexpected generate args: %s", joined)
	}
	if _, err := parseModelRef("bad"); err == nil {
		t.Fatal("expected model format error")
	}
}
