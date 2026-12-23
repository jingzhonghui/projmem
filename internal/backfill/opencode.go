package backfill

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
)

type Session struct {
	ID        string `json:"id"`
	ParentID  string `json:"parentID,omitempty"`
	Title     string `json:"title,omitempty"`
	Directory string `json:"directory,omitempty"`
	Created   int64  `json:"created,omitempty"`
	Updated   int64  `json:"updated,omitempty"`
}

type TranscriptLine struct {
	Speaker string
	Text    string
}

type Client interface {
	ListSessions(ctx context.Context) ([]Session, error)
	Messages(ctx context.Context, sessionID string) ([]TranscriptLine, error)
	Generate(ctx context.Context, prompt, model string) (string, error)
}

type CommandRunner func(ctx context.Context, args []string) ([]byte, error)

// ExecClient reads OpenCode sessions through `opencode api` and uses
// /api/experimental/generate/text for extraction.
type ExecClient struct {
	Bin string
	Run CommandRunner
}

func (c *ExecClient) run(ctx context.Context, args ...string) ([]byte, error) {
	if c.Run != nil {
		return c.Run(ctx, args)
	}
	bin := c.Bin
	if bin == "" {
		bin = "opencode"
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("opencode %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.Bytes(), nil
}

type sessionPage struct {
	Data []struct {
		ID       string `json:"id"`
		ParentID string `json:"parentID"`
		Title    string `json:"title"`
		Location struct {
			Directory string `json:"directory"`
		} `json:"location"`
		Time struct {
			Created float64 `json:"created"`
			Updated float64 `json:"updated"`
		} `json:"time"`
	} `json:"data"`
	Cursor struct {
		Next string `json:"next"`
	} `json:"cursor"`
}

func (c *ExecClient) ListSessions(ctx context.Context) ([]Session, error) {
	var out []Session
	seen := map[string]bool{}
	cursor := ""
	seenCursors := map[string]bool{}
	for {
		args := []string{"api", "get", "/api/session", "--param", "limit=100", "--param", "order=asc"}
		if cursor != "" {
			args = append(args, "--param", "cursor="+cursor)
		}
		b, err := c.run(ctx, args...)
		if err != nil {
			return nil, err
		}
		var page sessionPage
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, fmt.Errorf("decode sessions: %w", err)
		}
		for _, s := range page.Data {
			if seen[s.ID] {
				continue
			}
			seen[s.ID] = true
			out = append(out, Session{
				ID:        s.ID,
				ParentID:  s.ParentID,
				Title:     s.Title,
				Directory: s.Location.Directory,
				Created:   int64(s.Time.Created),
				Updated:   int64(s.Time.Updated),
			})
		}
		next := page.Cursor.Next
		if next == "" || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return out, nil
}

type messagePage struct {
	Data   []json.RawMessage `json:"data"`
	Cursor struct {
		Next string `json:"next"`
	} `json:"cursor"`
}

func (c *ExecClient) Messages(ctx context.Context, sessionID string) ([]TranscriptLine, error) {
	var out []TranscriptLine
	cursor := ""
	seenCursors := map[string]bool{}
	for {
		args := []string{"api", "get", "/api/session/" + sessionID + "/message", "--param", "limit=200", "--param", "order=asc"}
		if cursor != "" {
			args = append(args, "--param", "cursor="+cursor)
		}
		b, err := c.run(ctx, args...)
		if err != nil {
			return nil, err
		}
		var page messagePage
		if err := json.Unmarshal(b, &page); err != nil {
			return nil, fmt.Errorf("decode messages for %s: %w", sessionID, err)
		}
		for _, raw := range page.Data {
			var m struct {
				Type    string `json:"type"`
				Text    string `json:"text"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			}
			if err := json.Unmarshal(raw, &m); err != nil {
				continue
			}
			switch m.Type {
			case "user":
				if t := strings.TrimSpace(m.Text); t != "" {
					out = append(out, TranscriptLine{Speaker: "User", Text: t})
				}
			case "assistant":
				var parts []string
				for _, item := range m.Content {
					if item.Type == "text" && strings.TrimSpace(item.Text) != "" {
						parts = append(parts, strings.TrimSpace(item.Text))
					}
				}
				if len(parts) > 0 {
					out = append(out, TranscriptLine{Speaker: "Assistant", Text: strings.Join(parts, "\n")})
				}
			}
		}
		next := page.Cursor.Next
		if next == "" || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return out, nil
}

func parseModelRef(model string) (map[string]any, error) {
	model = strings.TrimSpace(model)
	if model == "" {
		return nil, nil
	}
	variant := ""
	if i := strings.Index(model, "#"); i >= 0 {
		variant = model[i+1:]
		model = model[:i]
	}
	parts := strings.SplitN(model, "/", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return nil, fmt.Errorf("model must be provider/model (got %q)", model)
	}
	ref := map[string]any{"providerID": strings.TrimSpace(parts[0]), "id": strings.TrimSpace(parts[1])}
	if variant != "" {
		ref["variant"] = variant
	}
	return ref, nil
}

func (c *ExecClient) Generate(ctx context.Context, prompt, model string) (string, error) {
	body := map[string]any{"prompt": prompt}
	if strings.TrimSpace(model) != "" {
		ref, err := parseModelRef(model)
		if err != nil {
			return "", err
		}
		body["model"] = ref
	}
	b, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	out, err := c.run(ctx, "api", "post", "/api/experimental/generate/text", "--data", string(b))
	if err != nil {
		return "", err
	}
	var resp struct {
		Data struct {
			Text string `json:"text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out, &resp); err != nil {
		return "", fmt.Errorf("decode generate response: %w", err)
	}
	return resp.Data.Text, nil
}
