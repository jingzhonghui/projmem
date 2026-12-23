package backfill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"projmem/internal/projmem"
)

type Options struct {
	Source     string
	Full       bool
	Model      string
	BatchChars int
	Now        time.Time
}

type ImportSessionState struct {
	Fingerprint string    `json:"fingerprint"`
	ProcessedAt time.Time `json:"processed_at"`
}

type ImportState struct {
	Source   string                        `json:"source,omitempty"`
	Sessions map[string]ImportSessionState `json:"sessions"`
}

type PlanSession struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Title       string `json:"title,omitempty"`
	Updated     int64  `json:"updated,omitempty"`
}

type Operation struct {
	Op         string               `json:"op"`
	ID         string               `json:"id,omitempty"`
	Category   string               `json:"category,omitempty"`
	Text       string               `json:"text,omitempty"`
	Tags       []string             `json:"tags,omitempty"`
	TagsSet    bool                 `json:"tags_set,omitempty"`
	Reason     string               `json:"reason,omitempty"`
	Provenance []projmem.Provenance `json:"provenance,omitempty"`
}

type Preview struct {
	CreatedAt  time.Time     `json:"created_at"`
	ProjectKey string        `json:"project_key"`
	Source     string        `json:"source"`
	Sessions   []PlanSession `json:"sessions"`
	Operations []Operation   `json:"operations"`
}

type ApplySummary struct {
	Added          int `json:"added"`
	Updated        int `json:"updated"`
	Deleted        int `json:"deleted"`
	Skipped        int `json:"skipped"`
	SessionsMarked int `json:"sessions_marked"`
}

func PreviewPath(ps *projmem.ProjectStore) string {
	return filepath.Join(ps.Dir, "backfill_preview.json")
}

func ImportStatePath(ps *projmem.ProjectStore) string {
	return filepath.Join(ps.Dir, "import_state.json")
}

func writeJSONAtomic(path string, v any, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	tmp, err := os.CreateTemp(dir, ".tmp-backfill-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() {
		_ = tmp.Close()
		_ = os.Remove(name)
	}()
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func loadImportState(ps *projmem.ProjectStore) (*ImportState, error) {
	b, err := os.ReadFile(ImportStatePath(ps))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &ImportState{Source: "opencode", Sessions: map[string]ImportSessionState{}}, nil
		}
		return nil, err
	}
	var st ImportState
	if err := json.Unmarshal(b, &st); err != nil {
		return nil, fmt.Errorf("decode import state: %w", err)
	}
	if st.Sessions == nil {
		st.Sessions = map[string]ImportSessionState{}
	}
	if st.Source == "" {
		st.Source = "opencode"
	}
	return &st, nil
}

func ReadPreview(ps *projmem.ProjectStore) (*Preview, error) {
	b, err := os.ReadFile(PreviewPath(ps))
	if err != nil {
		return nil, err
	}
	var p Preview
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("decode backfill preview: %w", err)
	}
	return &p, nil
}

func fingerprintSession(s Session) string {
	v := s.Updated
	if v == 0 {
		v = s.Created
	}
	return fmt.Sprintf("%d", v)
}

func sessionTime(s Session, fallback time.Time) time.Time {
	v := s.Updated
	if v == 0 {
		v = s.Created
	}
	if v == 0 {
		return fallback
	}
	return time.UnixMilli(v).UTC()
}

func normalizeText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

type pendingCandidate struct {
	raw     rawCandidate
	session Session
	at      time.Time
}

func hasProvenance(provs []projmem.Provenance, p projmem.Provenance) bool {
	for _, x := range provs {
		if x.Source == p.Source && x.SessionID == p.SessionID {
			return true
		}
	}
	return false
}

func appendProvenance(provs []projmem.Provenance, p projmem.Provenance) []projmem.Provenance {
	if hasProvenance(provs, p) {
		return provs
	}
	return append(provs, p)
}

// RunBackfill mines eligible historical sessions, writes a preview file and
// does not modify active memory until ApplyPreview is called.
func RunBackfill(ctx context.Context, ps *projmem.ProjectStore, client Client, opts Options) (*Preview, error) {
	source := strings.TrimSpace(opts.Source)
	if source == "" {
		source = "opencode"
	}
	if source != "opencode" {
		return nil, fmt.Errorf("unsupported backfill source: %s", source)
	}
	batchChars := opts.BatchChars
	if batchChars <= 0 {
		batchChars = 12000
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	state, err := loadImportState(ps)
	if err != nil {
		return nil, err
	}
	allSessions, err := client.ListSessions(ctx)
	if err != nil {
		return nil, err
	}
	var selected []Session
	for _, s := range allSessions {
		if strings.TrimSpace(s.Directory) == "" || s.ID == "" {
			continue
		}
		ident, err := projmem.DetectRepo(s.Directory)
		if err != nil {
			continue
		}
		if !projmem.RepoMatches(ident, *ps.Project) {
			continue
		}
		fp := fingerprintSession(s)
		if !opts.Full && state.Sessions[s.ID].Fingerprint == fp {
			continue
		}
		selected = append(selected, s)
	}
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Created != selected[j].Created {
			return selected[i].Created < selected[j].Created
		}
		if selected[i].Updated != selected[j].Updated {
			return selected[i].Updated < selected[j].Updated
		}
		return selected[i].ID < selected[j].ID
	})
	existing, err := projmem.ListEntries(ps, projmem.ListOptions{})
	if err != nil {
		return nil, err
	}
	planSessions := []PlanSession{}
	var pending []pendingCandidate
	for _, s := range selected {
		fp := fingerprintSession(s)
		planSessions = append(planSessions, PlanSession{ID: s.ID, Fingerprint: fp, Title: s.Title, Updated: s.Updated})
		lines, err := client.Messages(ctx, s.ID)
		if err != nil {
			return nil, fmt.Errorf("read session %s: %w", s.ID, err)
		}
		transcript := formatTranscript(lines)
		if transcript == "" {
			continue
		}
		at := sessionTime(s, now)
		for _, batch := range splitBatches(transcript, batchChars) {
			prompt := buildPrompt(ps.Project, existing, s, batch)
			out, err := client.Generate(ctx, prompt, opts.Model)
			if err != nil {
				return nil, fmt.Errorf("extract session %s: %w", s.ID, err)
			}
			cands, err := parseCandidates(out)
			if err != nil {
				return nil, fmt.Errorf("extract session %s: %w", s.ID, err)
			}
			for _, c := range cands {
				pending = append(pending, pendingCandidate{raw: c, session: s, at: at})
			}
		}
	}

	entriesByID := map[string]projmem.Entry{}
	normToID := map[string]string{}
	for _, e := range existing {
		if e.Status != projmem.StatusActive {
			continue
		}
		entriesByID[e.ID] = e
		normToID[normalizeText(e.Text)] = e.ID
	}
	addIndexByNorm := map[string]int{}
	touched := map[string]bool{}
	ops := []Operation{}
	for _, pc := range pending {
		c := pc.raw
		prov := projmem.Provenance{Source: "opencode", SessionID: pc.session.ID, At: pc.at}
		switch c.Op {
		case "add":
			norm := normalizeText(c.Text)
			if norm == "" {
				continue
			}
			if _, exists := normToID[norm]; exists {
				if idx, ok := addIndexByNorm[norm]; ok {
					ops[idx].Provenance = appendProvenance(ops[idx].Provenance, prov)
				}
				continue
			}
			op := Operation{
				Op:         "add",
				Category:   c.Category,
				Text:       c.Text,
				Tags:       c.Tags,
				Reason:     c.Reason,
				Provenance: []projmem.Provenance{prov},
			}
			ops = append(ops, op)
			idx := len(ops) - 1
			addIndexByNorm[norm] = idx
			normToID[norm] = fmt.Sprintf("preview-add:%d", idx)
		case "update":
			if touched[c.ID] {
				continue
			}
			old, ok := entriesByID[c.ID]
			if !ok {
				continue
			}
			if c.Category != "" && !projmem.ValidCategory(c.Category) {
				return nil, fmt.Errorf("invalid update category %q", c.Category)
			}
			newNorm := normalizeText(c.Text)
			if c.Text != "" {
				if otherID, ok := normToID[newNorm]; ok && otherID != c.ID {
					continue
				}
			}
			op := Operation{
				Op:         "update",
				ID:         c.ID,
				Category:   c.Category,
				Text:       c.Text,
				Reason:     c.Reason,
				Provenance: []projmem.Provenance{prov},
			}
			if c.Tags != nil {
				op.Tags = c.Tags
				op.TagsSet = true
			}
			ops = append(ops, op)
			touched[c.ID] = true
			oldNorm := normalizeText(old.Text)
			if oldNorm != "" && normToID[oldNorm] == c.ID {
				delete(normToID, oldNorm)
			}
			if c.Text != "" {
				normToID[newNorm] = c.ID
				old.Text = c.Text
			}
			if c.Category != "" {
				old.Category = c.Category
			}
			if c.Tags != nil {
				old.Tags = c.Tags
			}
			entriesByID[c.ID] = old
		case "delete":
			if touched[c.ID] {
				continue
			}
			old, ok := entriesByID[c.ID]
			if !ok {
				continue
			}
			ops = append(ops, Operation{
				Op:         "delete",
				ID:         c.ID,
				Reason:     c.Reason,
				Provenance: []projmem.Provenance{prov},
			})
			touched[c.ID] = true
			oldNorm := normalizeText(old.Text)
			if oldNorm != "" && normToID[oldNorm] == c.ID {
				delete(normToID, oldNorm)
			}
			delete(entriesByID, c.ID)
		}
	}
	preview := &Preview{
		CreatedAt:  now,
		ProjectKey: ps.Project.Key,
		Source:     source,
		Sessions:   planSessions,
		Operations: ops,
	}
	if err := writeJSONAtomic(PreviewPath(ps), preview, 0600); err != nil {
		return nil, err
	}
	return preview, nil
}

// ApplyPreview applies a pending preview to active memory and advances
// incremental import state. It removes the preview file after success.
func ApplyPreview(ps *projmem.ProjectStore) (ApplySummary, error) {
	var summary ApplySummary
	preview, err := ReadPreview(ps)
	if err != nil {
		return summary, err
	}
	if preview.ProjectKey != "" && preview.ProjectKey != ps.Project.Key {
		return summary, fmt.Errorf("preview belongs to another project")
	}
	existing, err := projmem.ListEntries(ps, projmem.ListOptions{})
	if err != nil {
		return summary, err
	}
	activeIDs := map[string]bool{}
	for _, e := range existing {
		if e.Status == projmem.StatusActive {
			activeIDs[e.ID] = true
		}
	}
	seenTarget := map[string]bool{}
	for i, op := range preview.Operations {
		switch op.Op {
		case "add":
			if !projmem.ValidCategory(op.Category) || strings.TrimSpace(op.Text) == "" {
				return summary, fmt.Errorf("preview operation %d: invalid add", i)
			}
		case "update":
			if op.ID == "" || (op.Category != "" && !projmem.ValidCategory(op.Category)) {
				return summary, fmt.Errorf("preview operation %d: invalid update", i)
			}
			if !activeIDs[op.ID] {
				return summary, fmt.Errorf("preview operation %d: active entry not found: %s", i, op.ID)
			}
			if seenTarget[op.ID] {
				return summary, fmt.Errorf("preview operation %d: entry already changed: %s", i, op.ID)
			}
			seenTarget[op.ID] = true
		case "delete":
			if op.ID == "" || !activeIDs[op.ID] {
				return summary, fmt.Errorf("preview operation %d: active entry not found: %s", i, op.ID)
			}
			if seenTarget[op.ID] {
				return summary, fmt.Errorf("preview operation %d: entry already changed: %s", i, op.ID)
			}
			seenTarget[op.ID] = true
		default:
			return summary, fmt.Errorf("preview operation %d: unknown op %q", i, op.Op)
		}
	}
	for _, op := range preview.Operations {
		switch op.Op {
		case "add":
			_, err := projmem.AddEntry(ps, projmem.AddOptions{
				Category:   op.Category,
				Text:       op.Text,
				Tags:       op.Tags,
				Origin:     projmem.OriginBackfill,
				Source:     "opencode backfill",
				Provenance: op.Provenance,
			})
			if err != nil {
				if errors.Is(err, projmem.ErrDuplicate) {
					summary.Skipped++
					continue
				}
				return summary, err
			}
			summary.Added++
		case "update":
			uopts := projmem.UpdateOptions{
				ID:         op.ID,
				Reason:     op.Reason,
				Origin:     projmem.OriginBackfill,
				Source:     "opencode backfill",
				Provenance: op.Provenance,
			}
			if strings.TrimSpace(op.Text) != "" {
				t := op.Text
				uopts.Text = &t
			}
			if strings.TrimSpace(op.Category) != "" {
				c := op.Category
				uopts.Category = &c
			}
			if op.TagsSet {
				uopts.TagsSet = true
				uopts.Tags = op.Tags
			}
			if _, err := projmem.UpdateEntry(ps, uopts); err != nil {
				return summary, err
			}
			summary.Updated++
		case "delete":
			if _, err := projmem.DeleteEntry(ps, projmem.DeleteOptions{ID: op.ID, Reason: op.Reason}); err != nil {
				return summary, err
			}
			summary.Deleted++
		}
	}
	if len(preview.Sessions) > 0 {
		state, err := loadImportState(ps)
		if err != nil {
			return summary, err
		}
		state.Source = preview.Source
		if state.Source == "" {
			state.Source = "opencode"
		}
		if state.Sessions == nil {
			state.Sessions = map[string]ImportSessionState{}
		}
		now := time.Now().UTC()
		for _, s := range preview.Sessions {
			state.Sessions[s.ID] = ImportSessionState{Fingerprint: s.Fingerprint, ProcessedAt: now}
		}
		if err := writeJSONAtomic(ImportStatePath(ps), state, 0600); err != nil {
			return summary, err
		}
	}
	summary.SessionsMarked = len(preview.Sessions)
	if err := os.Remove(PreviewPath(ps)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return summary, err
	}
	return summary, nil
}
