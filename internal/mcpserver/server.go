package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"projmem/internal/projmem"
)

const (
	serverName    = "projmem"
	serverVersion = "0.1.0"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type callParams struct {
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
	Meta      map[string]any `json:"_meta"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	Content []textContent `json:"content"`
	IsError bool          `json:"isError,omitempty"`
}

type server struct {
	out  io.Writer
	home string
}

// Serve runs a line-delimited JSON-RPC MCP server over in/out.
func Serve(ctx context.Context, in io.Reader, out io.Writer, home string) error {
	s := &server{out: out, home: home}
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			resp := rpcResponse{JSONRPC: "2.0", Error: &rpcError{Code: -32700, Message: "parse error"}}
			if err := enc.Encode(resp); err != nil {
				return err
			}
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			// Notification; still handle initialized silently.
			continue
		}
		resp := s.handle(req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return nil
}

func (s *server) handle(req rpcRequest) rpcResponse {
	resp := rpcResponse{JSONRPC: "2.0", ID: req.ID}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		version := p.ProtocolVersion
		if version == "" {
			version = "2025-06-18"
		}
		resp.Result = map[string]any{
			"protocolVersion": version,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
			"instructions": "Project memory is indexed by Git repository URL. Use memory_search or memory_digest only when prior project context is needed. " +
				"Store only durable, reusable knowledge: documentation entry points (AGENTS.md, README.md, docs paths), repository/workspace layout and conventions (for example multiple directories belonging to the same repository), business context, constraints, pitfalls, conventions and key decisions. " +
				"Never store current branch/commit state, temporary logs, one-off task details, transcripts or secrets. " +
				"Record durable facts during the task with memory_add/memory_update/memory_delete; end-of-task review runs automatically in the background.",
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		resp.Result = map[string]any{"tools": toolDefinitions()}
	case "tools/call":
		var p callParams
		if err := json.Unmarshal(req.Params, &p); err != nil {
			resp.Result = toolError("invalid tools/call params: " + err.Error())
			return resp
		}
		resp.Result = s.callTool(p)
	default:
		resp.Error = &rpcError{Code: -32601, Message: "method not found: " + req.Method}
	}
	return resp
}

func toolError(msg string) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: msg}}, IsError: true}
}

func toolText(msg string) toolResult {
	return toolResult{Content: []textContent{{Type: "text", Text: msg}}}
}

func toolDefinitions() []map[string]any {
	categoryEnum := projmem.Categories
	commonPath := map[string]any{"type": "string", "description": "Repository directory to resolve (defaults to server working directory)."}
	return []map[string]any{
		{
			"name": "memory_search",
			"description": "Search active project memory for prior business context, constraints, pitfalls, conventions, or decisions. " +
				"Call when the task depends on historical project context; skip for simple tasks that do not need it.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":            map[string]any{"type": "string", "description": "Keyword or phrase to search for."},
					"category":         map[string]any{"type": "string", "enum": categoryEnum},
					"include_inactive": map[string]any{"type": "boolean", "description": "Include superseded/retired entries."},
					"limit":            map[string]any{"type": "integer", "minimum": 1},
					"path":             commonPath,
				},
				"additionalProperties": false,
			},
		},
		{
			"name":        "memory_digest",
			"description": "Read a bounded markdown overview of active project memory. Use when a broad overview is needed; detailed reading is available via memory_search.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"max_chars": map[string]any{"type": "integer", "minimum": 100},
					"path":      commonPath,
				},
				"additionalProperties": false,
			},
		},
		{
			"name":        "memory_add",
			"description": "Add one durable, reusable project memory entry. Store documentation entry points (AGENTS.md, README.md, docs paths), repository/workspace layout and conventions (for example multiple directories belonging to the same repository), business direction, constraints, pitfalls, conventions or key decisions — not current branch/commit state, task logs, transient details, transcripts or secrets. Duplicate active text is rejected.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"category": map[string]any{"type": "string", "enum": categoryEnum},
					"text":     map[string]any{"type": "string"},
					"tags":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"source":   map[string]any{"type": "string"},
					"origin":   map[string]any{"type": "string", "enum": []string{projmem.OriginManual, projmem.OriginLive, projmem.OriginBackfill}},
					"path":     commonPath,
				},
				"required":             []string{"category", "text"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "memory_update",
			"description": "Update an active project memory by creating a replacement revision and marking the old entry superseded. Use to correct or refine existing memory instead of adding a duplicate.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":       map[string]any{"type": "string"},
					"text":     map[string]any{"type": "string"},
					"category": map[string]any{"type": "string", "enum": categoryEnum},
					"tags":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"reason":   map[string]any{"type": "string"},
					"source":   map[string]any{"type": "string"},
					"origin":   map[string]any{"type": "string", "enum": []string{projmem.OriginManual, projmem.OriginLive, projmem.OriginBackfill}},
					"path":     commonPath,
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "memory_delete",
			"description": "Retire (soft-delete) an active project memory entry that is no longer true or useful. History is retained for audit; provide a reason.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"id":     map[string]any{"type": "string"},
					"reason": map[string]any{"type": "string"},
					"path":   commonPath,
				},
				"required":             []string{"id"},
				"additionalProperties": false,
			},
		},
		{
			"name":        "memory_finish_review",
			"description": "Optional manual end-of-task project memory review marker. The OpenCode plugin normally reviews sessions automatically in the background, so use this only when the user asks or you have already completed the review yourself. Before deciding, check the turn for durable knowledge including documentation entry points, repository/workspace layout and conventions (for example multiple directories belonging to the same repository), business context, constraints, pitfalls, conventions and key decisions. Record changes first, then call this; or call with decision=no_changes and a short note explaining why nothing durable was learned.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"decision": map[string]any{"type": "string", "enum": []string{"no_changes", "recorded"}, "default": "no_changes"},
					"note":     map[string]any{"type": "string", "description": "Brief note; when decision=no_changes, explain why nothing durable was learned."},
					"path":     commonPath,
				},
				"additionalProperties": false,
			},
		},
	}
}

func argString(args map[string]any, key string) string {
	v, ok := args[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func argInt(args map[string]any, key string, def int) int {
	v, ok := args[key]
	if !ok || v == nil {
		return def
	}
	switch n := v.(type) {
	case float64:
		return int(n)
	case int:
		return n
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return def
}

func argBool(args map[string]any, key string) bool {
	v, ok := args[key]
	if !ok || v == nil {
		return false
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func argStrings(args map[string]any, key string) ([]string, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return nil, false
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, true
	}
	var out []string
	for _, x := range arr {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out, true
}

func (s *server) openProject(args map[string]any) (*projmem.ProjectStore, error) {
	dir := strings.TrimSpace(argString(args, "path"))
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = wd
	}
	return projmem.OpenProject(projmem.NewStore(s.home), dir)
}

func sessionIDFromMeta(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if s, ok := meta["ai.opencode/sessionID"].(string); ok {
		return s
	}
	return ""
}

func (s *server) markReviewed(p callParams, ps *projmem.ProjectStore, decision, note string) {
	sid := sessionIDFromMeta(p.Meta)
	if sid == "" {
		return
	}
	_ = projmem.MarkSessionReviewed(projmem.NewStore(s.home), sid, ps.Project.Key, decision, note)
}

func marshalText(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func (s *server) callTool(p callParams) toolResult {
	args := p.Arguments
	if args == nil {
		args = map[string]any{}
	}
	switch p.Name {
	case "memory_search":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		entries, err := projmem.SearchEntries(ps, projmem.SearchOptions{
			Query:           argString(args, "query"),
			Category:        argString(args, "category"),
			IncludeInactive: argBool(args, "include_inactive"),
			Limit:           argInt(args, "limit", 0),
		})
		if err != nil {
			return toolError(err.Error())
		}
		return toolText(marshalText(entries))

	case "memory_digest":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		out, err := projmem.BuildDigest(ps, argInt(args, "max_chars", 6000))
		if err != nil {
			return toolError(err.Error())
		}
		if strings.TrimSpace(out) == "" {
			return toolText("No active project memory recorded yet.")
		}
		return toolText(out)

	case "memory_add":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		tags, _ := argStrings(args, "tags")
		e, err := projmem.AddEntry(ps, projmem.AddOptions{
			Category: argString(args, "category"),
			Text:     argString(args, "text"),
			Tags:     tags,
			Source:   argString(args, "source"),
			Origin:   defaultOrigin(argString(args, "origin")),
		})
		if err != nil {
			return toolError(err.Error())
		}
		s.markReviewed(p, ps, "recorded", "memory_add "+e.ID)
		return toolText(marshalText(e))

	case "memory_update":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		opts := projmem.UpdateOptions{
			ID:     argString(args, "id"),
			Reason: argString(args, "reason"),
			Source: argString(args, "source"),
			Origin: defaultOrigin(argString(args, "origin")),
		}
		if _, ok := args["text"]; ok {
			t := argString(args, "text")
			opts.Text = &t
		}
		if _, ok := args["category"]; ok {
			c := argString(args, "category")
			opts.Category = &c
		}
		if tags, ok := argStrings(args, "tags"); ok {
			opts.Tags = tags
			opts.TagsSet = true
		}
		e, err := projmem.UpdateEntry(ps, opts)
		if err != nil {
			return toolError(err.Error())
		}
		s.markReviewed(p, ps, "recorded", "memory_update "+e.ID)
		return toolText(marshalText(e))

	case "memory_delete":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		e, err := projmem.DeleteEntry(ps, projmem.DeleteOptions{
			ID:     argString(args, "id"),
			Reason: argString(args, "reason"),
		})
		if err != nil {
			return toolError(err.Error())
		}
		s.markReviewed(p, ps, "recorded", "memory_delete "+e.ID)
		return toolText(marshalText(e))

	case "memory_finish_review":
		ps, err := s.openProject(args)
		if err != nil {
			return toolError(err.Error())
		}
		decision := argString(args, "decision")
		if decision == "" {
			decision = "no_changes"
		}
		if decision != "no_changes" && decision != "recorded" {
			return toolError("invalid decision: " + decision)
		}
		note := argString(args, "note")
		sid := sessionIDFromMeta(p.Meta)
		if sid != "" {
			if err := projmem.MarkSessionReviewed(projmem.NewStore(s.home), sid, ps.Project.Key, decision, note); err != nil {
				return toolError(err.Error())
			}
			return toolText("project memory review marked " + decision)
		}
		return toolText("project memory review noted (no session metadata; no marker written)")

	default:
		return toolError("unknown tool: " + p.Name)
	}
}

func defaultOrigin(s string) string {
	if strings.TrimSpace(s) == "" {
		return projmem.OriginManual
	}
	return s
}

// ExtractSessionID is also used by tests and adapters.
func ExtractSessionID(meta map[string]any) string { return sessionIDFromMeta(meta) }
