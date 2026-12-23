package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"projmem/internal/projmem"
)

const version = "0.1.0"

func Run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}
	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	case "version", "--version":
		fmt.Fprintln(stdout, version)
		return 0
	case "digest":
		return runDigest(rest, stdout, stderr)
	case "search":
		return runSearch(rest, stdout, stderr)
	case "list":
		return runList(rest, stdout, stderr)
	case "get":
		return runGet(rest, stdout, stderr)
	case "add":
		return runAdd(rest, stdout, stderr)
	case "update":
		return runUpdate(rest, stdout, stderr)
	case "delete":
		return runDelete(rest, stdout, stderr)
	case "review-status":
		return runReviewStatus(rest, stdout, stderr)
	case "mark-reviewed":
		return runMarkReviewed(rest, stdout, stderr)
	case "export":
		return runExport(rest, stdout, stderr)
	case "migrate":
		return runMigrate(rest, stdout, stderr)
	case "install":
		return runInstall(rest, stdout, stderr)
	case "backfill":
		return runBackfill(rest, stdout, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command: %s\n", cmd)
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `projmem - 本机全局项目记忆

用法:
  projmem digest [--max-chars N]
  projmem search [query] [--category C] [--all] [--limit N] [--json]
  projmem list [--category C] [--all] [--json]
  projmem get <id> [--json]
  projmem add --category C --text T [--tag T] [--source S] [--origin O] [--json]
  projmem update <id> [--text T] [--category C] [--tag T] [--reason R] [--json]
  projmem delete <id> [--reason R] [--json]
  projmem review-status --session-id ID
  projmem mark-reviewed --session-id ID [--decision recorded|no_changes] [--note N] [--project-key K]
  projmem export
  projmem migrate [--json]
  projmem install
  projmem backfill [--source opencode] [--apply] [--auto] [--full] [--model M] [--batch-chars N]
  projmem version

说明:
  - 项目按 Git 仓库远端地址识别；没有远端时按本地路径回退。
  - 档案保存在 ~/.projmem（可用 PROJMEM_HOME 覆盖）。
  - 日常任务只应记录长期可复用的业务、约束、踩坑、约定和关键决定。`)
}

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// splitFlags allows flags to appear before or after positional arguments,
// since the standard flag package stops at the first positional argument.
func splitFlags(args []string, valueFlags map[string]bool) (flagArgs, posArgs []string) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posArgs = append(posArgs, args[i+1:]...)
			break
		}
		if strings.HasPrefix(a, "-") && a != "-" {
			name := strings.TrimLeft(a, "-")
			flagArgs = append(flagArgs, a)
			if strings.Contains(name, "=") {
				continue
			}
			if valueFlags[name] && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		posArgs = append(posArgs, a)
	}
	return flagArgs, posArgs
}

func openProject(stderr io.Writer) (*projmem.ProjectStore, int) {
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "error: getcwd: %v\n", err)
		return nil, 1
	}
	ps, err := projmem.OpenProject(projmem.NewStore(""), wd)
	if err != nil {
		fmt.Fprintf(stderr, "error: open project: %v\n", err)
		return nil, 1
	}
	return ps, 0
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func printEntry(e projmem.Entry) {
	fmt.Printf("- %s [%s] %s\n", e.ID, e.Category, e.Text)
}

func formatEntries(w io.Writer, entries []projmem.Entry) {
	for _, e := range entries {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.ID, e.Category, e.Status, strings.ReplaceAll(e.Text, "\n", " "))
		if len(e.Tags) > 0 {
			fmt.Fprintf(w, "  tags: %s\n", strings.Join(e.Tags, ", "))
		}
		if e.Source != "" {
			fmt.Fprintf(w, "  source: %s\n", e.Source)
		}
		if e.Supersedes != "" {
			fmt.Fprintf(w, "  supersedes: %s\n", e.Supersedes)
		}
		if e.RetiredReason != "" {
			fmt.Fprintf(w, "  reason: %s\n", e.RetiredReason)
		}
	}
}

func runDigest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("digest", flag.ContinueOnError)
	fs.SetOutput(stderr)
	maxChars := fs.Int("max-chars", 6000, "maximum characters in digest")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	out, err := projmem.BuildDigest(ps, *maxChars)
	if err != nil {
		fmt.Fprintf(stderr, "error: digest: %v\n", err)
		return 1
	}
	fmt.Fprint(stdout, out)
	return 0
}

func runSearch(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(stderr)
	category := fs.String("category", "", "filter category")
	all := fs.Bool("all", false, "include inactive entries")
	limit := fs.Int("limit", 0, "maximum results")
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, posArgs := splitFlags(args, map[string]bool{"category": true, "limit": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	query := strings.Join(posArgs, " ")
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	entries, err := projmem.SearchEntries(ps, projmem.SearchOptions{
		Query: query, Category: *category, IncludeInactive: *all, Limit: *limit,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: search: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, entries); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	if len(entries) == 0 {
		fmt.Fprintln(stderr, "no matching memories")
		return 0
	}
	formatEntries(stdout, entries)
	return 0
}

func runList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(stderr)
	category := fs.String("category", "", "filter category")
	all := fs.Bool("all", false, "include inactive entries")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	entries, err := projmem.ListEntries(ps, projmem.ListOptions{IncludeInactive: *all, Category: *category})
	if err != nil {
		fmt.Fprintf(stderr, "error: list: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, entries); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "no memories")
		return 0
	}
	formatEntries(stdout, entries)
	return 0
}

func runGet(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("get", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, posArgs := splitFlags(args, map[string]bool{})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(posArgs) != 1 {
		fmt.Fprintln(stderr, "usage: projmem get <id> [--json]")
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	e, err := projmem.GetEntry(ps, posArgs[0])
	if err != nil {
		fmt.Fprintf(stderr, "error: get: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, e); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	formatEntries(stdout, []projmem.Entry{e})
	return 0
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(stderr)
	category := fs.String("category", "", "business|constraint|pitfall|convention|decision|reference")
	text := fs.String("text", "", "memory text")
	source := fs.String("source", "", "source description")
	origin := fs.String("origin", projmem.OriginManual, "manual|live|backfill")
	asJSON := fs.Bool("json", false, "output JSON")
	var tags multiFlag
	fs.Var(&tags, "tag", "tag (repeatable)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*category) == "" || strings.TrimSpace(*text) == "" {
		fmt.Fprintln(stderr, "usage: projmem add --category C --text T [--tag T] [--source S] [--origin O] [--json]")
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	e, err := projmem.AddEntry(ps, projmem.AddOptions{
		Category: *category, Text: *text, Tags: tags, Source: *source, Origin: *origin,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: add: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, e); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "added %s [%s] %s\n", e.ID, e.Category, e.Text)
	return 0
}

func runUpdate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(stderr)
	text := fs.String("text", "", "new text")
	category := fs.String("category", "", "new category")
	reason := fs.String("reason", "", "why superseding")
	source := fs.String("source", "", "source description")
	origin := fs.String("origin", "", "manual|live|backfill")
	asJSON := fs.Bool("json", false, "output JSON")
	var tags multiFlag
	fs.Var(&tags, "tag", "tag (repeatable)")
	flagArgs, posArgs := splitFlags(args, map[string]bool{
		"text": true, "category": true, "tag": true, "reason": true, "source": true, "origin": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(posArgs) != 1 {
		fmt.Fprintln(stderr, "usage: projmem update <id> [--text T] [--category C] [--tag T] [--reason R] [--json]")
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	opts := projmem.UpdateOptions{ID: posArgs[0], Reason: *reason, Source: *source, Origin: *origin, Tags: tags}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "text":
			t := *text
			opts.Text = &t
		case "category":
			c := *category
			opts.Category = &c
		case "tag":
			opts.TagsSet = true
		}
	})
	e, err := projmem.UpdateEntry(ps, opts)
	if err != nil {
		fmt.Fprintf(stderr, "error: update: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, e); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "updated %s (supersedes %s) [%s] %s\n", e.ID, e.Supersedes, e.Category, e.Text)
	return 0
}

func runDelete(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("delete", flag.ContinueOnError)
	fs.SetOutput(stderr)
	reason := fs.String("reason", "", "reason for retiring")
	asJSON := fs.Bool("json", false, "output JSON")
	flagArgs, posArgs := splitFlags(args, map[string]bool{"reason": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 2
	}
	if len(posArgs) != 1 {
		fmt.Fprintln(stderr, "usage: projmem delete <id> [--reason R] [--json]")
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	e, err := projmem.DeleteEntry(ps, projmem.DeleteOptions{ID: posArgs[0], Reason: *reason})
	if err != nil {
		fmt.Fprintf(stderr, "error: delete: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, e); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "deleted %s [%s] %s\n", e.ID, e.Category, e.Text)
	return 0
}

func runExport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	exported, err := projmem.ExportEntries(ps)
	if err != nil {
		fmt.Fprintf(stderr, "error: export: %v\n", err)
		return 1
	}
	if err := writeJSON(stdout, exported); err != nil {
		fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
		return 1
	}
	return 0
}

func runMigrate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(stderr)
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	results, err := projmem.NewStore("").MigrateAll()
	if err != nil {
		fmt.Fprintf(stderr, "error: migrate: %v\n", err)
		return 1
	}
	if *asJSON {
		if err := writeJSON(stdout, results); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	migrated := 0
	for _, r := range results {
		status := "unchanged"
		if r.Migrated {
			status = "migrated"
			migrated++
		}
		fmt.Fprintf(stdout, "%s\t%s\t%d entries\t%s\n", r.ProjectKey, r.Name, r.Entries, status)
	}
	if len(results) == 0 {
		fmt.Fprintln(stdout, "no projects")
	} else {
		fmt.Fprintf(stdout, "migrated %d project(s)\n", migrated)
	}
	return 0
}

func runReviewStatus(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("review-status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	sessionID := fs.String("session-id", "", "session id")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *sessionID == "" {
		fmt.Fprintln(stderr, "usage: projmem review-status --session-id ID")
		return 2
	}
	ok, rec, err := projmem.IsSessionReviewed(projmem.NewStore(""), *sessionID)
	if err != nil {
		fmt.Fprintf(stderr, "error: review-status: %v\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stderr, "not reviewed")
		return 1
	}
	if rec != nil {
		fmt.Fprintf(stdout, "%s %s %s\n", rec.SessionID, rec.Decision, rec.ReviewedAt.Format(time.RFC3339))
	}
	return 0
}

func runMarkReviewed(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mark-reviewed", flag.ContinueOnError)
	fs.SetOutput(stderr)
	sessionID := fs.String("session-id", "", "session id")
	decision := fs.String("decision", "no_changes", "recorded|no_changes")
	note := fs.String("note", "", "optional note")
	projectKey := fs.String("project-key", "", "project key")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *sessionID == "" {
		fmt.Fprintln(stderr, "usage: projmem mark-reviewed --session-id ID [--decision recorded|no_changes]")
		return 2
	}
	if err := projmem.MarkSessionReviewed(projmem.NewStore(""), *sessionID, *projectKey, *decision, *note); err != nil {
		fmt.Fprintf(stderr, "error: mark-reviewed: %v\n", err)
		return 1
	}
	fmt.Fprintf(stdout, "marked %s reviewed (%s)\n", *sessionID, *decision)
	return 0
}

// Placeholder implementations are filled in by install/backfill files.
func runInstall(args []string, stdout, stderr io.Writer) int {
	return runInstallImpl(args, stdout, stderr)
}
func runBackfill(args []string, stdout, stderr io.Writer) int {
	return runBackfillImpl(args, stdout, stderr)
}
func currentDir() string {
	wd, err := os.Getwd()
	if err != nil {
		return "."
	}
	if abs, err := filepath.Abs(wd); err == nil {
		return abs
	}
	return wd
}
