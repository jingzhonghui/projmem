package backfill

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"projmem/internal/projmem"
)

type rawCandidate struct {
	Op             string   `json:"op"`
	ID             string   `json:"id,omitempty"`
	Category       string   `json:"category,omitempty"`
	Text           string   `json:"text,omitempty"`
	Tags           []string `json:"tags,omitempty"`
	Reason         string   `json:"reason,omitempty"`
	SourceSessions []string `json:"source_sessions,omitempty"`
}

func truncateRunes(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func formatTranscript(lines []TranscriptLine) string {
	var b strings.Builder
	for _, l := range lines {
		text := strings.TrimSpace(l.Text)
		if text == "" {
			continue
		}
		if utf8.RuneCountInString(text) > 4000 {
			text = truncateRunes(text, 4000) + "\n...[truncated]"
		}
		b.WriteString(l.Speaker)
		b.WriteString(": ")
		b.WriteString(text)
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

func splitBatches(text string, maxChars int) []string {
	if maxChars <= 0 {
		maxChars = 12000
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if utf8.RuneCountInString(text) <= maxChars {
		return []string{text}
	}
	var batches []string
	var cur strings.Builder
	curLen := 0
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		batches = append(batches, strings.TrimRight(cur.String(), "\n"))
		cur.Reset()
		curLen = 0
	}
	for _, line := range strings.Split(text, "\n") {
		lineLen := utf8.RuneCountInString(line) + 1
		if lineLen > maxChars {
			flush()
			rs := []rune(line)
			for len(rs) > 0 {
				n := maxChars
				if len(rs) < n {
					n = len(rs)
				}
				batches = append(batches, string(rs[:n]))
				rs = rs[n:]
			}
			continue
		}
		if curLen+lineLen > maxChars {
			flush()
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		curLen += lineLen
	}
	flush()
	return batches
}

func buildPrompt(project *projmem.Project, existing []projmem.Entry, session Session, batch string) string {
	var memWrap strings.Builder
	used := 0
	for _, e := range existing {
		line := fmt.Sprintf("- [%s] (%s) %s", e.ID, e.Category, strings.ReplaceAll(e.Text, "\n", " "))
		if len(e.Tags) > 0 {
			line += " tags:" + strings.Join(e.Tags, ",")
		}
		if used+utf8.RuneCountInString(line)+1 > 6000 {
			memWrap.WriteString("- ... (more existing entries omitted; avoid creating duplicates of the project's active memories)\n")
			break
		}
		memWrap.WriteString(line)
		memWrap.WriteByte('\n')
		used += utf8.RuneCountInString(line) + 1
	}
	existingText := strings.TrimSpace(memWrap.String())
	if existingText == "" {
		existingText = "(none)"
	}
	updated := ""
	if session.Updated > 0 {
		updated = time.UnixMilli(session.Updated).UTC().Format(time.RFC3339)
	}
	return fmt.Sprintf(`You are mining durable project memory from historical OpenCode sessions.

Project: %s
Repo: %s
Historical session: %s (updated: %s)

Existing active memories:
%s

Only keep knowledge that is genuinely reusable across future tasks:
- categories allowed: business, constraint, pitfall, convention, decision, reference
- record business direction, constraints/requirements, pitfalls, conventions, key decisions, or reference pointers
- do NOT record transient task details, command logs, generic programming advice, speculation, secrets/tokens/credentials, or facts contradicted by newer context
- do NOT duplicate existing active memories; use update only with an existing entry id to correct/refine it; use delete only with an existing entry id to retire clearly obsolete/wrong memory

Return ONLY a JSON object in this exact shape:
{"operations":[{"op":"add","category":"pitfall","text":"...","tags":["..."],"reason":"..."},{"op":"update","id":"e-...","text":"...","reason":"..."},{"op":"delete","id":"e-...","reason":"..."}]}
If nothing durable was learned, return {"operations":[]}.

Conversation:
%s`, project.Name, project.CanonicalURL, session.ID, updated, existingText, batch)
}

func cleanTags(tags []string) []string {
	seen := map[string]bool{}
	out := []string{}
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

func parseCandidates(text string) ([]rawCandidate, error) {
	s := strings.TrimSpace(strings.TrimPrefix(text, "\uFEFF"))
	if strings.HasPrefix(s, "```") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			s = s[i+1:]
		} else {
			s = strings.TrimPrefix(s, "```")
		}
		s = strings.TrimSpace(s)
		if strings.HasSuffix(s, "```") {
			s = strings.TrimSpace(strings.TrimSuffix(s, "```"))
		}
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end < start {
		return nil, fmt.Errorf("extractor output is not JSON")
	}
	s = s[start : end+1]
	var payload struct {
		Operations []rawCandidate `json:"operations"`
	}
	if err := json.Unmarshal([]byte(s), &payload); err != nil {
		return nil, fmt.Errorf("parse extractor JSON: %w", err)
	}
	out := make([]rawCandidate, 0, len(payload.Operations))
	for i, c := range payload.Operations {
		c.Op = strings.ToLower(strings.TrimSpace(c.Op))
		c.ID = strings.TrimSpace(c.ID)
		c.Category = strings.TrimSpace(c.Category)
		c.Text = strings.TrimSpace(c.Text)
		c.Reason = strings.TrimSpace(c.Reason)
		if c.Tags != nil {
			c.Tags = cleanTags(c.Tags)
		}
		switch c.Op {
		case "add":
			if !projmem.ValidCategory(c.Category) {
				return nil, fmt.Errorf("operation %d: invalid category %q", i, c.Category)
			}
			if c.Text == "" {
				return nil, fmt.Errorf("operation %d: add text is required", i)
			}
		case "update":
			if c.ID == "" {
				return nil, fmt.Errorf("operation %d: update id is required", i)
			}
			if c.Category != "" && !projmem.ValidCategory(c.Category) {
				return nil, fmt.Errorf("operation %d: invalid category %q", i, c.Category)
			}
			if c.Text == "" && c.Category == "" && c.Tags == nil {
				return nil, fmt.Errorf("operation %d: update has no changes", i)
			}
		case "delete":
			if c.ID == "" {
				return nil, fmt.Errorf("operation %d: delete id is required", i)
			}
		default:
			return nil, fmt.Errorf("operation %d: unknown op %q", i, c.Op)
		}
		out = append(out, c)
	}
	return out, nil
}
