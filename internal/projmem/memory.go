package projmem

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

var categoryLabels = map[string]string{
	CategoryBusiness:   "业务方向",
	CategoryConstraint: "约束要求",
	CategoryPitfall:    "踩坑经验",
	CategoryConvention: "项目约定",
	CategoryDecision:   "关键决定",
	CategoryReference:  "资料入口",
}

func categoryOrder() []string {
	return []string{
		CategoryBusiness,
		CategoryConstraint,
		CategoryPitfall,
		CategoryConvention,
		CategoryDecision,
		CategoryReference,
	}
}

func normalizeText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(s))), " ")
}

func cleanTags(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tags {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

func generateEntryID(tx *sql.Tx) (string, error) {
	for i := 0; i < 20; i++ {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return "", err
		}
		id := "e-" + hex.EncodeToString(b[:])
		var count int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM entries WHERE id = ?`, id).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return id, nil
		}
	}
	return "", errors.New("could not generate unique entry id")
}

func findDuplicateActiveID(tx *sql.Tx, textNorm, excludeID string) (string, bool, error) {
	var id string
	var err error
	if excludeID == "" {
		err = tx.QueryRow(
			`SELECT id FROM entries WHERE status = ? AND text_norm = ? LIMIT 1`,
			StatusActive, textNorm,
		).Scan(&id)
	} else {
		err = tx.QueryRow(
			`SELECT id FROM entries WHERE status = ? AND text_norm = ? AND id <> ? LIMIT 1`,
			StatusActive, textNorm, excludeID,
		).Scan(&id)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

func nowOr(opts time.Time) time.Time {
	if opts.IsZero() {
		return time.Now().UTC()
	}
	return opts.UTC()
}

// AddEntry creates a new active memory. Identical active text is rejected to
// avoid unbounded, low-value memory growth.
func AddEntry(ps *ProjectStore, opts AddOptions) (Entry, error) {
	opts.Category = strings.TrimSpace(opts.Category)
	opts.Text = strings.TrimSpace(opts.Text)
	if !ValidCategory(opts.Category) {
		return Entry{}, fmt.Errorf("invalid category %q (valid: %s)", opts.Category, strings.Join(Categories, ", "))
	}
	if opts.Text == "" {
		return Entry{}, errors.New("text is required")
	}
	if opts.Origin == "" {
		opts.Origin = OriginManual
	}
	now := nowOr(opts.Now)
	var created Entry
	err := ps.Store.withWriteTx(ps.Project.Key, func(tx *sql.Tx) error {
		if dup, ok, err := findDuplicateActiveID(tx, normalizeText(opts.Text), ""); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("%w: %s", ErrDuplicate, dup)
		}
		id, err := generateEntryID(tx)
		if err != nil {
			return err
		}
		created = Entry{
			ID:         id,
			Category:   opts.Category,
			Text:       opts.Text,
			Tags:       cleanTags(opts.Tags),
			Origin:     opts.Origin,
			Source:     strings.TrimSpace(opts.Source),
			Status:     StatusActive,
			CreatedAt:  now,
			UpdatedAt:  now,
			Provenance: append([]Provenance{}, opts.Provenance...),
		}
		return insertEntry(tx, created)
	})
	if err != nil {
		return Entry{}, err
	}
	return created, nil
}

// UpdateEntry creates a new revision and marks the previous entry superseded.
func UpdateEntry(ps *ProjectStore, opts UpdateOptions) (Entry, error) {
	opts.ID = strings.TrimSpace(opts.ID)
	if opts.ID == "" {
		return Entry{}, errors.New("id is required")
	}
	if opts.Category != nil {
		c := strings.TrimSpace(*opts.Category)
		if !ValidCategory(c) {
			return Entry{}, fmt.Errorf("invalid category %q (valid: %s)", c, strings.Join(Categories, ", "))
		}
		opts.Category = &c
	}
	if opts.Text != nil {
		t := strings.TrimSpace(*opts.Text)
		if t == "" {
			return Entry{}, errors.New("text is required")
		}
		opts.Text = &t
	}
	now := nowOr(opts.Now)
	var created Entry
	err := ps.Store.withWriteTx(ps.Project.Key, func(tx *sql.Tx) error {
		row := tx.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE id = ?`, opts.ID)
		old, err := scanEntry(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, opts.ID)
		}
		if err != nil {
			return err
		}
		if old.Status != StatusActive {
			return fmt.Errorf("entry %s is not active (status=%s)", old.ID, old.Status)
		}
		newText := old.Text
		if opts.Text != nil {
			newText = *opts.Text
		}
		newCategory := old.Category
		if opts.Category != nil {
			newCategory = *opts.Category
		}
		if dup, ok, err := findDuplicateActiveID(tx, normalizeText(newText), old.ID); err != nil {
			return err
		} else if ok {
			return fmt.Errorf("%w: %s", ErrDuplicate, dup)
		}
		newTags := append([]string{}, old.Tags...)
		if opts.TagsSet {
			newTags = cleanTags(opts.Tags)
		}
		newOrigin := old.Origin
		if opts.Origin != "" {
			newOrigin = opts.Origin
		}
		newSource := old.Source
		if opts.Source != "" {
			newSource = strings.TrimSpace(opts.Source)
		}
		id, err := generateEntryID(tx)
		if err != nil {
			return err
		}
		nowText := formatTimestamp(now)
		if _, err := tx.Exec(
			`UPDATE entries SET status = ?, superseded_by = ?, superseded_reason = ?, updated_at = ? WHERE id = ?`,
			StatusSuperseded, id, strings.TrimSpace(opts.Reason), nowText, old.ID,
		); err != nil {
			return err
		}
		created = Entry{
			ID:         id,
			Category:   newCategory,
			Text:       newText,
			Tags:       newTags,
			Origin:     newOrigin,
			Source:     newSource,
			Status:     StatusActive,
			CreatedAt:  now,
			UpdatedAt:  now,
			Supersedes: old.ID,
			Provenance: append(append([]Provenance{}, old.Provenance...), opts.Provenance...),
		}
		return insertEntry(tx, created)
	})
	if err != nil {
		return Entry{}, err
	}
	return created, nil
}

// DeleteEntry soft-deletes (retires) an active entry while retaining history.
func DeleteEntry(ps *ProjectStore, opts DeleteOptions) (Entry, error) {
	opts.ID = strings.TrimSpace(opts.ID)
	if opts.ID == "" {
		return Entry{}, errors.New("id is required")
	}
	now := nowOr(opts.Now)
	var retired Entry
	err := ps.Store.withWriteTx(ps.Project.Key, func(tx *sql.Tx) error {
		row := tx.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE id = ?`, opts.ID)
		e, err := scanEntry(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, opts.ID)
		}
		if err != nil {
			return err
		}
		if e.Status != StatusActive {
			return fmt.Errorf("entry %s is not active (status=%s)", e.ID, e.Status)
		}
		e.Status = StatusRetired
		e.RetiredReason = strings.TrimSpace(opts.Reason)
		e.UpdatedAt = now
		if _, err := tx.Exec(
			`UPDATE entries SET status = ?, retired_reason = ?, updated_at = ? WHERE id = ?`,
			e.Status, e.RetiredReason, formatTimestamp(e.UpdatedAt), e.ID,
		); err != nil {
			return err
		}
		retired = e
		return nil
	})
	if err != nil {
		return Entry{}, err
	}
	return retired, nil
}

func GetEntry(ps *ProjectStore, id string) (Entry, error) {
	db, err := ps.Store.openReadDB(ps.Project.Key)
	if err != nil {
		return Entry{}, err
	}
	if db == nil {
		return Entry{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	defer db.Close()
	row := db.QueryRow(`SELECT `+entryColumns+` FROM entries WHERE id = ?`, id)
	e, err := scanEntry(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Entry{}, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return Entry{}, err
	}
	return e, nil
}

func queryEntries(db *sql.DB, where []string, args []any, limit int) ([]Entry, error) {
	query := `SELECT ` + entryColumns + ` FROM entries`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, ` AND `)
	}
	query += ` ORDER BY rowid`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(append([]any{}, args...), limit)
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Entry{}
	for rows.Next() {
		e, err := scanEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func ListEntries(ps *ProjectStore, opts ListOptions) ([]Entry, error) {
	db, err := ps.Store.openReadDB(ps.Project.Key)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return []Entry{}, nil
	}
	defer db.Close()
	var where []string
	var args []any
	if !opts.IncludeInactive {
		where = append(where, `status = ?`)
		args = append(args, StatusActive)
	}
	if opts.Category != "" {
		where = append(where, `category = ?`)
		args = append(args, opts.Category)
	}
	return queryEntries(db, where, args, 0)
}

func SearchEntries(ps *ProjectStore, opts SearchOptions) ([]Entry, error) {
	if opts.Category != "" && !ValidCategory(opts.Category) {
		return nil, fmt.Errorf("invalid category %q", opts.Category)
	}
	db, err := ps.Store.openReadDB(ps.Project.Key)
	if err != nil {
		return nil, err
	}
	if db == nil {
		return []Entry{}, nil
	}
	defer db.Close()
	q := strings.ToLower(strings.TrimSpace(opts.Query))
	var where []string
	var args []any
	if !opts.IncludeInactive {
		where = append(where, `status = ?`)
		args = append(args, StatusActive)
	}
	if opts.Category != "" {
		where = append(where, `category = ?`)
		args = append(args, opts.Category)
	}
	if q != "" {
		where = append(where, `instr(search_text, ?) > 0`)
		args = append(args, q)
	}
	return queryEntries(db, where, args, opts.Limit)
}

// ExportEntries returns all entries (including inactive history) as a readable
// JSON-compatible snapshot.
func ExportEntries(ps *ProjectStore) (*EntriesFile, error) {
	entries, err := ListEntries(ps, ListOptions{IncludeInactive: true})
	if err != nil {
		return nil, err
	}
	return &EntriesFile{Version: 1, Entries: entries}, nil
}

// BuildDigest returns a bounded markdown summary of active memories. It
// returns an empty string when there are no active entries.
func BuildDigest(ps *ProjectStore, maxChars int) (string, error) {
	if maxChars <= 0 {
		maxChars = 6000
	}
	active, err := ListEntries(ps, ListOptions{})
	if err != nil {
		return "", err
	}
	if len(active) == 0 {
		return "", nil
	}
	var lines []string
	lines = append(lines, "# Project Memory: "+ps.Project.Name)
	if ps.Project.CanonicalURL != "" {
		lines = append(lines, "Repo: "+ps.Project.CanonicalURL)
	}
	omitted := 0
	addLine := func(line string) bool {
		candidate := strings.Join(append(append([]string{}, lines...), line), "\n")
		if utf8.RuneCountInString(candidate) > maxChars {
			return false
		}
		lines = append(lines, line)
		return true
	}
	full := false
	for _, cat := range categoryOrder() {
		var group []Entry
		for _, e := range active {
			if e.Category == cat {
				group = append(group, e)
			}
		}
		if len(group) == 0 {
			continue
		}
		if full {
			omitted += len(group) + 1
			continue
		}
		heading := "\n## " + categoryLabels[cat] + " (" + cat + ")"
		if !addLine(heading) {
			omitted += len(group) + 1
			full = true
			continue
		}
		for _, e := range group {
			line := "- [" + e.ID + "] " + strings.ReplaceAll(e.Text, "\n", " ")
			if !addLine(line) {
				omitted++
				full = true
			}
		}
	}
	out := strings.Join(lines, "\n")
	if omitted > 0 {
		note := fmt.Sprintf("\n... (%d more entries omitted; use memory_search)", omitted)
		if utf8.RuneCountInString(out+note) <= maxChars {
			out += note
		}
	}
	return out + "\n", nil
}
