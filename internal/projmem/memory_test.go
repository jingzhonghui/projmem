package projmem

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func testProjectStore(t *testing.T) *ProjectStore {
	t.Helper()
	store := NewStore(t.TempDir())
	ps, err := OpenProject(store, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return ps
}

func TestAddValidationAndDuplicate(t *testing.T) {
	ps := testProjectStore(t)
	if _, err := AddEntry(ps, AddOptions{Category: "bad", Text: "x"}); err == nil {
		t.Fatal("expected invalid category error")
	}
	if _, err := AddEntry(ps, AddOptions{Category: CategoryPitfall, Text: "  "}); err == nil {
		t.Fatal("expected empty text error")
	}
	e, err := AddEntry(ps, AddOptions{Category: CategoryPitfall, Text: "  Avoid hard-coded passwords  ", Tags: []string{"security", " security ", ""}, Source: "manual"})
	if err != nil {
		t.Fatal(err)
	}
	if e.ID == "" || e.Status != StatusActive || len(e.Tags) != 1 || e.Tags[0] != "security" {
		t.Fatalf("unexpected entry: %+v", e)
	}
	_, err = AddEntry(ps, AddOptions{Category: CategoryConstraint, Text: "avoid   HARD-CODED passwords"})
	if !errors.Is(err, ErrDuplicate) {
		t.Fatalf("expected ErrDuplicate, got %v", err)
	}
}

func TestUpdateSupersedesAndRetainsHistory(t *testing.T) {
	ps := testProjectStore(t)
	old, err := AddEntry(ps, AddOptions{Category: CategoryBusiness, Text: "Original statement", Now: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatal(err)
	}
	newText := "Updated statement"
	newCat := CategoryConstraint
	newEntry, err := UpdateEntry(ps, UpdateOptions{
		ID: old.ID, Text: &newText, Category: &newCat, Reason: "new requirement",
		Now: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatal(err)
	}
	if newEntry.ID == old.ID || newEntry.Supersedes != old.ID || newEntry.Status != StatusActive {
		t.Fatalf("unexpected new entry: %+v", newEntry)
	}
	oldNow, err := GetEntry(ps, old.ID)
	if err != nil {
		t.Fatal(err)
	}
	if oldNow.Status != StatusSuperseded || oldNow.SupersededBy != newEntry.ID || oldNow.SupersededReason != "new requirement" {
		t.Fatalf("unexpected old entry: %+v", oldNow)
	}
	active, err := ListEntries(ps, ListOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].ID != newEntry.ID {
		t.Fatalf("active list = %+v", active)
	}
	all, err := ListEntries(ps, ListOptions{IncludeInactive: true})
	if err != nil || len(all) != 2 {
		t.Fatalf("all list = %+v err=%v", all, err)
	}
	// Duplicate text on update must be rejected.
	other, err := AddEntry(ps, AddOptions{Category: CategoryPitfall, Text: "Another active entry"})
	if err != nil {
		t.Fatal(err)
	}
	dupText := "Updated statement"
	if _, err := UpdateEntry(ps, UpdateOptions{ID: other.ID, Text: &dupText}); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
}

func TestUpdateSameTextOnlyMetadata(t *testing.T) {
	ps := testProjectStore(t)
	e, err := AddEntry(ps, AddOptions{Category: CategoryConvention, Text: "Use pnpm 9.3.0", Tags: []string{"node"}})
	if err != nil {
		t.Fatal(err)
	}
	sameText := "  use   PNPM 9.3.0 "
	updated, err := UpdateEntry(ps, UpdateOptions{
		ID: e.ID, Text: &sameText, Tags: []string{"node", "frontend"}, TagsSet: true, Reason: "add tag",
	})
	if err != nil {
		t.Fatalf("updating metadata with unchanged normalized text failed: %v", err)
	}
	if updated.Supersedes != e.ID || updated.Text != "use   PNPM 9.3.0" {
		t.Fatalf("unexpected updated entry: %+v", updated)
	}
	old, err := GetEntry(ps, e.ID)
	if err != nil || old.Status != StatusSuperseded || old.SupersededBy != updated.ID {
		t.Fatalf("old entry = %+v err=%v", old, err)
	}
	active, err := ListEntries(ps, ListOptions{})
	if err != nil || len(active) != 1 || active[0].ID != updated.ID {
		t.Fatalf("active entries = %+v err=%v", active, err)
	}
}

func TestDeleteIsSoftRetire(t *testing.T) {
	ps := testProjectStore(t)
	e, err := AddEntry(ps, AddOptions{Category: CategoryDecision, Text: "Use SQLite"})
	if err != nil {
		t.Fatal(err)
	}
	retired, err := DeleteEntry(ps, DeleteOptions{ID: e.ID, Reason: "migrated to files"})
	if err != nil {
		t.Fatal(err)
	}
	if retired.Status != StatusRetired || retired.RetiredReason != "migrated to files" {
		t.Fatalf("unexpected retired entry: %+v", retired)
	}
	if _, err := DeleteEntry(ps, DeleteOptions{ID: e.ID}); err == nil {
		t.Fatal("expected deleting non-active entry to fail")
	}
	if got, err := SearchEntries(ps, SearchOptions{Query: "SQLite"}); err != nil || len(got) != 0 {
		t.Fatalf("retired entry should not appear in active search: %+v err=%v", got, err)
	}
	if got, err := SearchEntries(ps, SearchOptions{Query: "migrated", IncludeInactive: true}); err != nil || len(got) != 0 {
		// query does not search retired reason, only text/tags/category/id
		t.Fatalf("unexpected query result: %+v err=%v", got, err)
	}
	got, err := SearchEntries(ps, SearchOptions{Query: "SQLite", IncludeInactive: true})
	if err != nil || len(got) != 1 {
		t.Fatalf("expected inactive search match: %+v err=%v", got, err)
	}
	if _, err := GetEntry(ps, "e-missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestDigestOnlyActiveGroupedAndCapped(t *testing.T) {
	ps := testProjectStore(t)
	if out, err := BuildDigest(ps, 0); err != nil || out != "" {
		t.Fatalf("empty digest = %q err=%v", out, err)
	}
	b, err := AddEntry(ps, AddOptions{Category: CategoryBusiness, Text: "Build a project memory service"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := AddEntry(ps, AddOptions{Category: CategoryPitfall, Text: "Do not edit AGENTS.md"}); err != nil {
		t.Fatal(err)
	}
	retired, err := AddEntry(ps, AddOptions{Category: CategoryDecision, Text: "Retired decision"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteEntry(ps, DeleteOptions{ID: retired.ID, Reason: "old"}); err != nil {
		t.Fatal(err)
	}
	out, err := BuildDigest(ps, 4000)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "# Project Memory:") || !strings.Contains(out, b.ID) || !strings.Contains(out, "业务方向") || !strings.Contains(out, "踩坑经验") {
		t.Fatalf("digest missing expected content:\n%s", out)
	}
	if strings.Contains(out, "Retired decision") {
		t.Fatalf("digest should only include active entries:\n%s", out)
	}

	ps2 := testProjectStore(t)
	for i := 0; i < 30; i++ {
		text := strings.Repeat("detail ", 8) + strconv.Itoa(i)
		if _, err := AddEntry(ps2, AddOptions{Category: CategoryPitfall, Text: strings.TrimSpace(text)}); err != nil {
			t.Fatal(err)
		}
	}
	capped, err := BuildDigest(ps2, 300)
	if err != nil {
		t.Fatal(err)
	}
	if utf8.RuneCountInString(capped) > 300 {
		t.Fatalf("digest length %d > 300:\n%s", utf8.RuneCountInString(capped), capped)
	}
	if strings.Count(capped, "- [e-") >= 30 {
		t.Fatalf("expected digest to omit entries, got %d", strings.Count(capped, "- [e-"))
	}
}

func TestLegacyJSONMigrationToSQLite(t *testing.T) {
	ps := testProjectStore(t)
	created := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	legacy := EntriesFile{
		Version: 1,
		Entries: []Entry{
			{
				ID: "e-old-active", Category: CategoryReference, Text: "Docs live in docs/",
				Tags: []string{"docs"}, Origin: OriginManual, Status: StatusActive,
				CreatedAt: created, UpdatedAt: created,
			},
			{
				ID: "e-old-superseded", Category: CategoryBusiness, Text: "Old statement",
				Origin: OriginLive, Status: StatusSuperseded, SupersededBy: "e-old-active",
				SupersededReason: "updated", CreatedAt: created, UpdatedAt: created.Add(time.Hour),
			},
			{
				ID: "e-old-retired", Category: CategoryPitfall, Text: "Retired pitfall",
				Origin: OriginBackfill, Status: StatusRetired, RetiredReason: "obsolete",
				Provenance: []Provenance{{Source: "opencode", SessionID: "ses_1", At: created}},
				CreatedAt:  created, UpdatedAt: created,
			},
		},
	}
	b, err := json.MarshalIndent(legacy, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(ps.Dir, "memories.json")
	if err := os.WriteFile(legacyPath, append(b, '\n'), 0600); err != nil {
		t.Fatal(err)
	}

	entries, err := ListEntries(ps, ListOptions{IncludeInactive: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("migrated entries = %+v", entries)
	}
	if entries[0].ID != "e-old-active" || entries[1].Status != StatusSuperseded || entries[2].RetiredReason != "obsolete" {
		t.Fatalf("migration did not preserve entries/order: %+v", entries)
	}
	if len(entries[2].Provenance) != 1 || entries[2].Provenance[0].SessionID != "ses_1" {
		t.Fatalf("provenance not preserved: %+v", entries[2].Provenance)
	}
	dbInfo, err := os.Stat(filepath.Join(ps.Dir, "memory.db"))
	if err != nil {
		t.Fatalf("memory.db missing: %v", err)
	}
	if dbInfo.Mode().Perm() != 0600 {
		t.Fatalf("memory.db mode = %o, want 0600", dbInfo.Mode().Perm())
	}
	if _, err := os.Stat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy memories.json should be renamed after migration: %v", err)
	}
	if _, err := os.Stat(legacyPath + ".migrated"); err != nil {
		t.Fatalf("migrated backup missing: %v", err)
	}

	// Repeated access must be idempotent.
	again, err := ListEntries(ps, ListOptions{IncludeInactive: true})
	if err != nil || len(again) != 3 {
		t.Fatalf("second read = %+v err=%v", again, err)
	}
	added, err := AddEntry(ps, AddOptions{Category: CategoryConvention, Text: "Use SQLite memory.db"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := GetEntry(ps, added.ID)
	if err != nil || got.Text != "Use SQLite memory.db" {
		t.Fatalf("added entry not persisted: %+v err=%v", got, err)
	}
}

func TestExportEntriesIncludesHistory(t *testing.T) {
	ps := testProjectStore(t)
	e, err := AddEntry(ps, AddOptions{Category: CategoryDecision, Text: "Use SQLite"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DeleteEntry(ps, DeleteOptions{ID: e.ID, Reason: "changed"}); err != nil {
		t.Fatal(err)
	}
	exported, err := ExportEntries(ps)
	if err != nil {
		t.Fatal(err)
	}
	if exported.Version != 1 || len(exported.Entries) != 1 || exported.Entries[0].Status != StatusRetired {
		t.Fatalf("unexpected export: %+v", exported)
	}
}

func TestSessionReviewState(t *testing.T) {
	store := NewStore(t.TempDir())
	if ok, rec, err := IsSessionReviewed(store, "ses_abc"); err != nil || ok || rec != nil {
		t.Fatalf("initial review state = %v,%v,%v", ok, rec, err)
	}
	if err := MarkSessionReviewed(store, "ses_abc", "proj1", "", "no durable knowledge"); err != nil {
		t.Fatal(err)
	}
	ok, rec, err := IsSessionReviewed(store, "ses_abc")
	if err != nil || !ok || rec == nil || rec.Decision != "recorded" || rec.ProjectKey != "proj1" {
		t.Fatalf("review state = %v,%+v,%v", ok, rec, err)
	}
	path, err := sessionReviewPath(store, "../escape")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(path) != store.SessionsDir() {
		t.Fatalf("session path escaped sessions dir: %s", path)
	}
	if _, err := safeSessionName(""); err == nil {
		t.Fatal("expected empty session id error")
	}
	info, err := os.Stat(filepath.Join(store.SessionsDir(), "ses_abc.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0600 {
		t.Fatalf("session marker mode = %o", info.Mode().Perm())
	}
}
