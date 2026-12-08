// Rendering of diff reports: terminal with family colors and
// markdown for wikis/incident logs. Both take a *diff.Report so the
// computation stays decoupled from presentation.
package diff

import (
	"fmt"
	"strings"
)

// ANSI color codes, family style (see kubecontext, go-clustercheck).
const (
	colReset string = "\033[0m"
	colBold  string = "\033[1m"
	colRed   string = "\033[38;5;203m"
	colGreen string = "\033[38;5;114m"
	colBlue  string = "\033[38;5;110m"
	colDim   string = "\033[2m"
)

// RenderTerminal renders the report for interactive use.
func (r Report) RenderTerminal() string {
	var b strings.Builder

	if r.ContextMismatch() {
		fmt.Fprintf(&b, "%s%sWARNING:%s comparing context %q against %q\n",
			colBold, colRed, colReset, r.OldContext, r.NewContext)
	}

	fmt.Fprintf(&b, "%s%sdiff %s -> %s%s\n",
		colBold, colBlue, r.OldAt, r.NewAt, colReset)

	if !r.HasChanges() {
		fmt.Fprintf(&b, "%sno changes — clusters are identical%s\n",
			colGreen, colReset)
		return b.String()
	}

	for _, kind := range r.Kinds {
		if !kind.HasChanges() {
			continue
		}
		fmt.Fprintf(&b, "\n%s%s%s (%s%d changes%s)\n",
			colBold, kind.Kind, colReset,
			colDim, countKind(kind), colReset)

		for _, id := range kind.Added {
			fmt.Fprintf(&b, "  %s+ %s%s\n", colGreen, id, colReset)
		}
		for _, id := range kind.Removed {
			fmt.Fprintf(&b, "  %s- %s%s\n", colRed, id, colReset)
		}
		for _, obj := range kind.Changed {
			fmt.Fprintf(&b, "  %s~ %s%s\n", colBlue, obj.ID(), colReset)
			for _, f := range obj.Fields {
				fmt.Fprintf(&b, "      %s%s%s\n", colDim, f.String(), colReset)
			}
		}
	}

	fmt.Fprintf(&b, "\n%s%d changes: %s%s\n",
		colBold, totalChanges(r), r.SummaryLine(), colReset)
	return b.String()
}

// RenderMarkdown renders the same report as a wikis/obsidian-friendly
// document. Colors become symbols, structure becomes headings/lists.
func (r Report) RenderMarkdown() string {
	var b strings.Builder

	fmt.Fprintf(&b, "# kubediff report\n\n")
	fmt.Fprintf(&b, "**%s** -> **%s**\n\n", r.OldAt, r.NewAt)

	if r.ContextMismatch() {
		fmt.Fprintf(&b, "> ⚠️ Comparing context `%s` against `%s`\n\n",
			r.OldContext, r.NewContext)
	}

	if !r.HasChanges() {
		fmt.Fprintf(&b, "**No changes** — clusters are identical.\n")
		return b.String()
	}

	fmt.Fprintf(&b, "**Summary:** %s\n\n", r.SummaryLine())

	for _, kind := range r.Kinds {
		if !kind.HasChanges() {
			continue
		}
		fmt.Fprintf(&b, "## %s\n\n", kind.Kind)

		if len(kind.Added) > 0 {
			fmt.Fprintf(&b, "**Added**\n\n")
			for _, id := range kind.Added {
				fmt.Fprintf(&b, "- `+ %s`\n", id)
			}
			b.WriteString("\n")
		}
		if len(kind.Removed) > 0 {
			fmt.Fprintf(&b, "**Removed**\n\n")
			for _, id := range kind.Removed {
				fmt.Fprintf(&b, "- `- %s`\n", id)
			}
			b.WriteString("\n")
		}
		if len(kind.Changed) > 0 {
			fmt.Fprintf(&b, "**Modified**\n\n")
			for _, obj := range kind.Changed {
				fmt.Fprintf(&b, "- `%s`\n", obj.ID())
				for _, f := range obj.Fields {
					fmt.Fprintf(&b, "  - `%s`\n", f.String())
				}
			}
			b.WriteString("\n")
		}
	}

	return b.String()
}

// countKind aggregates one kind's change count for headers.
func countKind(k KindResult) int {
	return len(k.Added) + len(k.Removed) + len(k.Changed)
}

// totalChanges aggregates the whole report.
func totalChanges(r Report) int {
	n := 0
	for _, k := range r.Kinds {
		n += countKind(k)
	}
	return n
}
