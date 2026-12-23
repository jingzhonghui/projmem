package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"projmem/internal/projmem"
)

func inTempProject(t *testing.T) {
	t.Helper()
	t.Setenv("PROJMEM_HOME", t.TempDir())
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
}

func runCLI(args ...string) (int, string, string) {
	var out, err bytes.Buffer
	code := Run(args, &out, &err)
	return code, out.String(), err.String()
}

func TestCLIAddSearchUpdateDeleteDigest(t *testing.T) {
	inTempProject(t)

	code, out, errOut := runCLI("add", "--category", "pitfall", "--text", "Avoid editing AGENTS.md", "--tag", "rules", "--json")
	if code != 0 {
		t.Fatalf("add failed code=%d stderr=%s", code, errOut)
	}
	var added projmem.Entry
	if err := json.Unmarshal([]byte(out), &added); err != nil {
		t.Fatal(err)
	}
	if added.ID == "" || added.Category != "pitfall" {
		t.Fatalf("unexpected added entry: %+v", added)
	}

	code, out, errOut = runCLI("search", "AGENTS", "--json")
	if code != 0 || !strings.Contains(out, added.ID) {
		t.Fatalf("search code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI("digest")
	if code != 0 || !strings.Contains(out, "Avoid editing AGENTS.md") {
		t.Fatalf("digest code=%d out=%s err=%s", code, out, errOut)
	}

	code, out, errOut = runCLI("update", added.ID, "--text", "Never modify AGENTS.md", "--reason", "clarified", "--json")
	if code != 0 {
		t.Fatalf("update failed code=%d err=%s", code, errOut)
	}
	var updated projmem.Entry
	if err := json.Unmarshal([]byte(out), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.ID == added.ID || updated.Supersedes != added.ID {
		t.Fatalf("unexpected updated entry: %+v", updated)
	}

	code, out, errOut = runCLI("get", added.ID, "--json")
	if code != 0 || !strings.Contains(out, `"status": "superseded"`) {
		t.Fatalf("get old code=%d out=%s err=%s", code, out, errOut)
	}

	code, _, errOut = runCLI("delete", updated.ID, "--reason", "obsolete")
	if code != 0 {
		t.Fatalf("delete failed code=%d err=%s", code, errOut)
	}
	code, out, _ = runCLI("list", "--json")
	if code != 0 || strings.TrimSpace(out) != "[]" {
		t.Fatalf("expected empty active list, got code=%d out=%s", code, out)
	}
	code, out, _ = runCLI("list", "--all", "--json")
	if code != 0 || !strings.Contains(out, "superseded") || !strings.Contains(out, "retired") {
		t.Fatalf("expected inactive entries, got code=%d out=%s", code, out)
	}
}

func TestCLIReviewCommands(t *testing.T) {
	inTempProject(t)
	code, _, _ := runCLI("review-status", "--session-id", "ses_test")
	if code == 0 {
		t.Fatal("expected unreviewed status to fail")
	}
	code, out, errOut := runCLI("mark-reviewed", "--session-id", "ses_test", "--decision", "no_changes", "--note", "nothing durable")
	if code != 0 {
		t.Fatalf("mark-reviewed failed code=%d err=%s", code, errOut)
	}
	if !strings.Contains(out, "ses_test") {
		t.Fatalf("unexpected output: %s", out)
	}
	code, out, errOut = runCLI("review-status", "--session-id", "ses_test")
	if code != 0 || !strings.Contains(out, "no_changes") {
		t.Fatalf("review-status code=%d out=%s err=%s", code, out, errOut)
	}
}

func TestCLIExportAndMigrate(t *testing.T) {
	inTempProject(t)
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	store := projmem.NewStore("")
	ps, err := projmem.OpenProject(store, wd)
	if err != nil {
		t.Fatal(err)
	}
	legacy := projmem.EntriesFile{
		Version: 1,
		Entries: []projmem.Entry{{
			ID: "e-legacy-1", Category: projmem.CategoryReference,
			Text: "Legacy docs entry", Status: projmem.StatusActive,
		}},
	}
	b, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ps.Dir, "memories.json"), b, 0600); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCLI("migrate", "--json")
	if code != 0 {
		t.Fatalf("migrate failed code=%d stderr=%s", code, errOut)
	}
	var results []projmem.MigrationResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].Migrated || results[0].Entries != 1 {
		t.Fatalf("unexpected migrate results: %+v", results)
	}
	if _, err := os.Stat(filepath.Join(ps.Dir, "memory.db")); err != nil {
		t.Fatalf("memory.db missing: %v", err)
	}

	code, out, errOut = runCLI("export")
	if code != 0 {
		t.Fatalf("export failed code=%d stderr=%s", code, errOut)
	}
	var exported projmem.EntriesFile
	if err := json.Unmarshal([]byte(out), &exported); err != nil {
		t.Fatal(err)
	}
	if exported.Version != 1 || len(exported.Entries) != 1 || exported.Entries[0].ID != "e-legacy-1" {
		t.Fatalf("unexpected export: %+v", exported)
	}
}

func TestCLIUsageErrors(t *testing.T) {
	if code, _, _ := runCLI("unknown"); code != 2 {
		t.Fatalf("unknown command code=%d want 2", code)
	}
	if code, _, _ := runCLI("add"); code != 2 {
		t.Fatalf("missing add args code=%d want 2", code)
	}
}
