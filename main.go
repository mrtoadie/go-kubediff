// kubediff captures point-in-time snapshots of Kubernetes resources
// and diffs them — answering "what changed in my cluster?".
//
// Storage: snapshots (JSON + Markdown) and HTML reports live per
// cluster context under ~/kubetools/kubediff/<context>/.
// The root can be overridden with $KUBEDIFF_HOME.
//
// Usage:
//
//	kubediff snapshot [flags]
//	kubediff diff [-context name] [-md|-html] [-open] [old.json new.json]
//	kubediff timeline [-context name] [-last 10] [-html] [-open]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/mrtoadie/go-kubediff/internal/diff"
	"github.com/mrtoadie/go-kubediff/internal/kube"
	"github.com/mrtoadie/go-kubediff/internal/snapshot"
)

var version = "dev" // overridden via -ldflags "-X main.version=..."

// ANSI color codes, family style (see kubecontext, go-clustercheck).
// Explicitly typed: untyped string constants break concatenation.
const (
	colReset string = "\033[0m"
	colBold  string = "\033[1m"
	colRed   string = "\033[38;5;203m"
	colGreen string = "\033[38;5;114m"
	colBlue  string = "\033[38;5;110m"
	colDim   string = "\033[2m"
)

const usage = `kubediff — what changed in my cluster?

Take snapshots of your cluster, diff them, see what drifted.

storage:
  snapshots (JSON + Markdown) and HTML reports live per cluster context in
  ~/kubetools/kubediff/<context>/ — override the root with $KUBEDIFF_HOME

usage:
  kubediff snapshot [flags]        capture all resources (JSON + Markdown)
  kubediff diff [old new] [flags]  compare two snapshots, field-precise
  kubediff timeline [flags]        object counts across your snapshots
  kubediff -version               print version

snapshot:
  -kinds deployments,services     comma list; default: all supported
  -exclude kube-system,kube-public comma list of namespaces to skip;
                                    recorded in the snapshot header
  -out file                       custom output path (default: context dir,
                                  snap-<context>-<timestamp>.json/.md)

diff:
  with no arguments: compares the two newest snapshots of the same
  cluster context in its context directory ("diff what changed last").
  with two files: compares old against new, field by field.
  -md                             render as markdown instead of terminal
  -html                           write a standalone HTML report into the
                                  context directory, print its path
  -open                           open the HTML output in the browser
  -context name                   pick a stored context (default: the one
                                  with the newest snapshot)
  -kind deployments,services      restrict to these kinds
  -namespace monitoring,default   restrict to these namespaces

timeline:
  -last 10                        how many snapshots to include
  -context name                   pick a stored context
  -html                           write a standalone HTML timeline into the
                                  context directory
  -open                           open the HTML output in the browser

environment:
  KUBEDIFF_HOME   storage root (default: ~/kubetools/kubediff)
  KUBEDIFF_OPEN   set to 1 to open HTML output in the browser by default

daily driver:
  kubediff snapshot -exclude kube-system   # e.g. via cron or systemd timer
  kubediff diff            # in the morning: what happened overnight?

examples:
  kubediff snapshot -kinds deployments,services
  kubediff snapshot -exclude kube-system,kube-public,kube-node-lease
  kubediff diff
  kubediff diff -context minikube -md > report.md
  kubediff diff -html -open        # writes report-<context>-<timestamp>.html
  kubediff diff -namespace monitoring -kind deployments
  kubediff timeline -last 5
  kubediff timeline -html -open    # writes timeline-<context>-<timestamp>.html

https://github.com/mrtoadie/go-kubediff
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}

	switch os.Args[1] {
	case "-version", "--version":
		fmt.Printf("kubediff %s\n", version)
		return

	case "-h", "--help", "help":
		fmt.Print(usage)
		return

	case "snapshot":
		fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
		kindsFlag := fs.String("kinds", "",
			"comma-separated resource kinds (default: all supported)")
		outFlag := fs.String("out", "",
			"output file (default: snap-<context>-<timestamp>.json in the context directory)")
		excludeFlag := fs.String("exclude", "",
			"comma-separated namespaces to skip (e.g. kube-system,kube-public)")
		fs.Parse(os.Args[2:])
		if err := runSnapshot(fs.Args(), *kindsFlag, *outFlag, *excludeFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	case "diff":
		fs := flag.NewFlagSet("diff", flag.ExitOnError)
		mdFlag := fs.Bool("md", false, "render as markdown instead of terminal")
		htmlFlag := fs.Bool("html", false, "write a standalone HTML report into the context directory")
		openFlag := fs.Bool("open", false, "open the HTML output in the browser")
		kindFlag := fs.String("kind", "",
			"comma-separated kinds to include (default: all)")
		nsFlag := fs.String("namespace", "",
			"comma-separated namespaces to include (default: all)")
		ctxFlag := fs.String("context", "",
			"stored context to read snapshots from (default: the newest)")
		fs.Parse(os.Args[2:])
		if err := runDiff(fs.Args(), *mdFlag, *htmlFlag, *openFlag, *kindFlag, *nsFlag, *ctxFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	case "timeline":
		fs := flag.NewFlagSet("timeline", flag.ExitOnError)
		lastFlag := fs.Int("last", 10, "number of snapshots to include")
		ctxFlag := fs.String("context", "",
			"stored context to read snapshots from (default: the newest)")
		htmlFlag := fs.Bool("html", false, "write a standalone HTML timeline into the context directory")
		openFlag := fs.Bool("open", false, "open the HTML output in the browser")
		fs.Parse(os.Args[2:])
		if err := runTimeline(fs.Args(), *lastFlag, *ctxFlag, *htmlFlag, *openFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	default:
		fmt.Fprintf(os.Stderr, "%sunknown command %q%s\n\n",
			colRed, os.Args[1], colReset)
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
}

func runSnapshot(args []string, kindsFlag, outFlag, excludeFlag string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q (flags only) — see `kubediff help`", args[0])
	}

	var kindNames []string
	if kindsFlag != "" {
		kindNames = strings.Split(kindsFlag, ",")
	}
	kinds, err := kube.KindsByName(kindNames)
	if err != nil {
		return err
	}

	var excluded []string
	if excludeFlag != "" {
		excluded = strings.Split(excludeFlag, ",")
	}

	collector, err := kube.NewCollector()
	if err != nil {
		return err
	}

	fmt.Printf("%s%s| kubediff %s%s\n", colBold, colBlue, version, colReset)
	fmt.Printf("%scollecting from context %q...%s\n", colDim, collector.Context(), colReset)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resources, err := collector.Collect(ctx, kinds, excluded)
	if err != nil {
		return err
	}

	snap := snapshot.New(collector.Context(), excluded, resources)

	if len(excluded) > 0 {
		fmt.Printf("%sexcluding namespaces: %s%s\n",
			colDim, strings.Join(excluded, ", "), colReset)
	}

	base := snapshot.BaseName(snap.Context, snap.TakenAt)
	jsonPath := snapshot.JSONPath(base)
	mdPath := snapshot.MarkdownPath(base)
	if outFlag != "" {
		// Explicit output path wins; the Markdown file sits next to it.
		jsonPath = outFlag
		mdPath = strings.TrimSuffix(outFlag, filepath.Ext(outFlag)) + ".md"
	} else {
		dir, err := snapshot.ContextDir(snap.Context)
		if err != nil {
			return err
		}
		jsonPath = filepath.Join(dir, jsonPath)
		mdPath = filepath.Join(dir, mdPath)
	}

	if err := snap.Write(jsonPath); err != nil {
		return err
	}
	if err := snap.WriteMarkdown(mdPath); err != nil {
		return err
	}

	summaryKinds := make([]string, 0, len(resources))
	total := 0
	for kind, objs := range resources {
		summaryKinds = append(summaryKinds, kind)
		total += len(objs)
	}
	sort.Strings(summaryKinds)

	// Summary with tabwriter-aligned columns.
	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 1, ' ', 0)
	for _, kind := range summaryKinds {
		fmt.Fprintf(tw, "  %s\t%d objects\n", kind+":", len(resources[kind]))
	}
	tw.Flush()
	fmt.Printf("%s%d objects captured%s\n", colGreen, total, colReset)
	fmt.Printf("%swritten:%s %s + %s\n", colDim, colReset, jsonPath, mdPath)
	return nil
}

func runDiff(args []string, asMarkdown, asHTML, openFlag bool, kindFlag, nsFlag, contextFlag string) error {
	var oldPath, newPath string

	switch len(args) {
	case 2:
		oldPath, newPath = args[0], args[1]
	case 0:
		dir, err := resolveContextDir(contextFlag)
		if err != nil {
			return fmt.Errorf("nothing to diff: %w — run `kubediff snapshot` first", err)
		}
		files, err := latestSnapshots(dir, 2)
		if err != nil {
			return fmt.Errorf("nothing to diff: %w", err)
		}
		if len(files) < 2 {
			return fmt.Errorf("nothing to diff: found %d snapshot(s) in %s, need 2 — run `kubediff snapshot` again",
				len(files), dir)
		}
		oldPath, newPath = files[1], files[0]
	default:
		return fmt.Errorf("diff takes exactly two snapshot files (or none for the latest two) — see `kubediff help`")
	}

	oldSnap, err := snapshot.Load(oldPath)
	if err != nil {
		return err
	}
	newSnap, err := snapshot.Load(newPath)
	if err != nil {
		return err
	}

	filter, err := buildFilter(kindFlag, nsFlag)
	if err != nil {
		return err
	}

	report := diff.Diff(oldSnap, newSnap, filter)

	switch {
	case asMarkdown:
		fmt.Print(report.RenderMarkdown())
	case asHTML:
		path, err := snapshot.ReportPath(newSnap.Context, time.Now())
		if err != nil {
			return err
		}
		if err := writeFileAndOpen(path, report.RenderHTML(), openFlag); err != nil {
			return err
		}
		fmt.Printf("%swritten:%s %s\n", colDim, colReset, path)
	default:
		fmt.Print(report.RenderTerminal())
	}

	if report.HasChanges() {
		os.Exit(1)
	}
	return nil
}

// resolveContextDir returns the directory for the given context, or —
// when no context is named — the directory whose snapshot is newest.
func resolveContextDir(contextName string) (string, error) {
	if contextName != "" {
		return snapshot.ContextDir(contextName)
	}
	home, err := snapshot.HomeDir()
	if err != nil {
		return "", err
	}
	matches, err := filepath.Glob(filepath.Join(home, "*", "snap-*.json"))
	if err != nil {
		return "", err
	}
	if len(matches) == 0 {
		return "", fmt.Errorf("no snapshots found in %s", home)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	newest, err := snapshot.Load(matches[0])
	if err != nil {
		return "", fmt.Errorf("newest snapshot unreadable: %w", err)
	}
	return snapshot.ContextDir(newest.Context)
}

// buildFilter turns the comma-separated flags into a diff.Filter.
// Unknown kinds fail early with the list of supported kinds.
func buildFilter(kindFlag, nsFlag string) (diff.Filter, error) {
	var f diff.Filter
	if kindFlag != "" {
		names := strings.Split(kindFlag, ",")
		if _, err := kube.KindsByName(names); err != nil {
			return f, err
		}
		f.Kinds = names
	}
	if nsFlag != "" {
		f.Namespaces = strings.Split(nsFlag, ",")
	}
	return f, nil
}

// runTimeline prints an overview table across the n newest snapshots
// of one cluster context: object counts per kind plus totals. With
// -html the same data is also written as a standalone HTML page into
// the context directory.
func runTimeline(args []string, last int, contextFlag string, asHTML, openFlag bool) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q (flags only) — see `kubediff help`", args[0])
	}
	if last < 1 {
		return fmt.Errorf("-last must be >= 1, got %d", last)
	}

	dir, err := resolveContextDir(contextFlag)
	if err != nil {
		return fmt.Errorf("nothing to show: %w — run `kubediff snapshot` first", err)
	}
	files, err := latestSnapshots(dir, last)
	if err != nil {
		return fmt.Errorf("nothing to show: %w", err)
	}
	// oldest first, so the table reads left to right through time
	sort.Strings(files)

	snaps := make([]*snapshot.Snapshot, 0, len(files))
	for _, f := range files {
		s, err := snapshot.Load(f)
		if err != nil {
			return err
		}
		snaps = append(snaps, s)
	}

	fmt.Printf("%s%s| kubediff timeline%s\n", colBold, colBlue, colReset)
	fmt.Printf("%scontext %q — last %d snapshots%s\n",
		colDim, snaps[0].Context, len(snaps), colReset)

	// Union of kinds across all snapshots, sorted for stable rows.
	kindSet := map[string]struct{}{}
	for _, s := range snaps {
		for kind := range s.Resources {
			kindSet[kind] = struct{}{}
		}
	}
	kinds := make([]string, 0, len(kindSet))
	for kind := range kindSet {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)

	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 3, ' ', 0)

	// Header row: empty corner cell + one column per snapshot.
	fmt.Fprintf(tw, "  \t")
	for _, s := range snaps {
		fmt.Fprintf(tw, "%s\t", s.TakenAt.Format("Jan _2 15:04"))
	}
	fmt.Fprintln(tw)

	for _, kind := range kinds {
		fmt.Fprintf(tw, "  %s\t", kind)
		for _, s := range snaps {
			count := 0
			if objs, ok := s.Resources[kind]; ok {
				count = len(objs)
			}
			fmt.Fprintf(tw, "%d\t", count)
		}
		fmt.Fprintln(tw)
	}

	fmt.Fprintf(tw, "  total\t")
	firstTotal, lastTotal := 0, 0
	for i, s := range snaps {
		total := 0
		for _, objs := range s.Resources {
			total += len(objs)
		}
		if i == 0 {
			firstTotal = total
		}
		lastTotal = total
		fmt.Fprintf(tw, "%d\t", total)
	}
	fmt.Fprintln(tw)
	tw.Flush()

	delta := lastTotal - firstTotal
	switch {
	case delta > 0:
		fmt.Printf("\n  %s%+d objects since %s%s\n",
			colGreen, delta, snaps[0].TakenAt.Format("Jan _2 | 15:04"), colReset)
	case delta < 0:
		fmt.Printf("\n  %s%+d objects since %s%s\n",
			colRed, delta, snaps[0].TakenAt.Format("Jan _2 | 15:04"), colReset)
	default:
		fmt.Printf("\n  %sno change in object counts since %s%s\n",
			colGreen, snaps[0].TakenAt.Format("Jan _2 | 15:04"), colReset)
	}

	if asHTML {
		path, err := snapshot.TimelinePath(snaps[0].Context, time.Now())
		if err != nil {
			return err
		}
		if err := writeFileAndOpen(path, diff.RenderTimelineHTML(snaps), openFlag); err != nil {
			return err
		}
		fmt.Printf("\n%swritten:%s %s\n", colDim, colReset, path)
	}

	return nil
}

// latestSnapshots returns up to n newest snapshots in dir that share the
// SAME cluster context as the newest one. Fewer than n is not an error —
// callers decide whether they need a minimum (diff needs 2, timeline 1).
func latestSnapshots(dir string, n int) ([]string, error) {
	matches, err := filepath.Glob(filepath.Join(dir, "snap-*.json"))
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, fmt.Errorf("no snapshots found in %s", dir)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))

	refSnap, err := snapshot.Load(matches[0])
	if err != nil {
		return nil, fmt.Errorf("newest snapshot unreadable: %w", err)
	}

	same := make([]string, 0, len(matches))
	for _, m := range matches {
		s, err := snapshot.Load(m)
		if err != nil {
			continue // unreadable snapshots are skipped, not fatal
		}
		if s.Context == refSnap.Context {
			same = append(same, m)
		}
	}
	if len(same) > n {
		same = same[:n]
	}
	return same, nil
}

// openRequested is true when -open or $KUBEDIFF_OPEN asks for a browser.
func openRequested(flagOpen bool) bool {
	if flagOpen {
		return true
	}
	switch os.Getenv("KUBEDIFF_OPEN") {
	case "1", "true", "yes":
		return true
	}
	return false
}

// writeFileAndOpen writes data to path (creating parent dirs) and,
// when asked, opens it with xdg-open. A missing xdg-open is a warning,
// not an error — the file is written either way.
func writeFileAndOpen(path, data string, open bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create report dir: %w", err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		return fmt.Errorf("write report: %w", err)
	}
	if !openRequested(open) {
		return nil
	}
	cmd := exec.Command("xdg-open", path)
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "%swarning:%s could not open %s: %v\n", colRed, colReset, path, err)
	}
	return nil
}
