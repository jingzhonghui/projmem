package cli

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"projmem/internal/backfill"
)

func printApplySummary(stdout io.Writer, s backfill.ApplySummary, asJSON bool) int {
	if asJSON {
		if err := writeJSON(stdout, s); err != nil {
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "applied: added=%d updated=%d deleted=%d skipped=%d sessions=%d\n",
		s.Added, s.Updated, s.Deleted, s.Skipped, s.SessionsMarked)
	return 0
}

func runBackfillImpl(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("backfill", flag.ContinueOnError)
	fs.SetOutput(stderr)
	source := fs.String("source", "opencode", "history source (opencode)")
	apply := fs.Bool("apply", false, "apply the pending preview")
	auto := fs.Bool("auto", false, "generate preview and apply immediately")
	full := fs.Bool("full", false, "reprocess all sessions, ignoring import state")
	model := fs.String("model", "", "model for extraction, provider/model#variant")
	batchChars := fs.Int("batch-chars", 12000, "maximum characters per extraction batch")
	asJSON := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *apply && *auto {
		fmt.Fprintln(stderr, "cannot combine --apply and --auto")
		return 2
	}
	ps, code := openProject(stderr)
	if code != 0 {
		return code
	}
	if *apply {
		summary, err := backfill.ApplyPreview(ps)
		if err != nil {
			fmt.Fprintf(stderr, "error: apply backfill preview: %v\n", err)
			return 1
		}
		if printApplySummary(stdout, summary, *asJSON) != 0 {
			fmt.Fprintln(stderr, "error: encode JSON")
			return 1
		}
		return 0
	}
	client := &backfill.ExecClient{}
	preview, err := backfill.RunBackfill(context.Background(), ps, client, backfill.Options{
		Source:     *source,
		Full:       *full,
		Model:      *model,
		BatchChars: *batchChars,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: backfill: %v\n", err)
		return 1
	}
	if *auto {
		summary, err := backfill.ApplyPreview(ps)
		if err != nil {
			fmt.Fprintf(stderr, "error: apply backfill preview: %v\n", err)
			return 1
		}
		if printApplySummary(stdout, summary, *asJSON) != 0 {
			fmt.Fprintln(stderr, "error: encode JSON")
			return 1
		}
		return 0
	}
	if *asJSON {
		if err := writeJSON(stdout, preview); err != nil {
			fmt.Fprintf(stderr, "error: encode JSON: %v\n", err)
			return 1
		}
		return 0
	}
	fmt.Fprintf(stdout, "backfill preview: %d sessions, %d operations\n", len(preview.Sessions), len(preview.Operations))
	for _, op := range preview.Operations {
		line := fmt.Sprintf("- %s", op.Op)
		if op.ID != "" {
			line += " " + op.ID
		}
		if op.Category != "" {
			line += " [" + op.Category + "]"
		}
		if op.Text != "" {
			line += " " + strings.ReplaceAll(op.Text, "\n", " ")
		}
		if len(op.Provenance) > 0 {
			var sids []string
			for _, p := range op.Provenance {
				if p.SessionID != "" {
					sids = append(sids, p.SessionID)
				}
			}
			if len(sids) > 0 {
				line += " (sessions: " + strings.Join(sids, ", ") + ")"
			}
		}
		fmt.Fprintln(stdout, line)
	}
	fmt.Fprintf(stdout, "preview saved to %s\n", backfill.PreviewPath(ps))
	fmt.Fprintln(stdout, "run 'projmem backfill --apply' to confirm and write to project memory")
	return 0
}
