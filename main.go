// kubediff captures point-in-time snapshots of Kubernetes resources
// and diffs them — answering "what changed in my cluster?".
//
// Usage:
//
//	kubediff snapshot [-kinds deployments,services] [-out file]
//	kubediff diff [old.json new.json] [-md]
//	kubediff timeline [-last 10]
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"go-kubediff/internal/diff"
	"go-kubediff/internal/kube"
	"go-kubediff/internal/snapshot"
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

usage:
  kubediff snapshot [flags]        capture all resources (JSON + Markdown)
  kubediff diff [old new] [flags]  compare two snapshots, field-precise
  kubediff timeline [flags]        object counts across your snapshots
  kubediff -version               print version

snapshot:
  -kinds deployments,services     comma list; default: all supported
  -exclude kube-system,kube-public comma list of namespaces to skip;
                                    recorded in the snapshot header
  -out file                       custom output path (default: cwd,
                                  snap-<context>-<timestamp>.json/.md)

diff:
  with no arguments: compares the two newest snapshots of the same
  cluster context in the current directory ("diff what changed last").
  with two files: compares old against new, field by field.
  -md                             render as markdown instead of terminal
  -kind deployments,services      restrict to these kinds
  -namespace monitoring,default   restrict to these namespaces

timeline:
  -last 10                        how many snapshots to include

daily driver:
  kubediff snapshot -exclude kube-system   # e.g. via cron or systemd timer
  kubediff diff            # in the morning: what happened overnight?

examples:
  kubediff snapshot -kinds deployments,services
  kubediff snapshot -exclude kube-system,kube-public,kube-node-lease
  kubediff diff snap-minikube-old.json snap-minikube-new.json
  kubediff diff -md > report.md
  kubediff timeline -last 5
  kubediff diff -namespace monitoring -kind deployments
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
			"output file (default: snap-<context>-<timestamp>.json in the current directory)")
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
		kindFlag := fs.String("kind", "", "comma-separated kinds to include (default: all)")
		nsFlag := fs.String("namespace", "", "comma-separated namespaces to include (default: all)")
		fs.Parse(os.Args[2:])
		if err := runDiff(fs.Args(), *mdFlag, *kindFlag, *nsFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	case "timeline":
		fs := flag.NewFlagSet("timeline", flag.ExitOnError)
		lastFlag := fs.Int("last", 10, "number of snapshots to include")
		fs.Parse(os.Args[2:])
		if err := runTimeline(fs.Args(), *lastFlag); err != nil {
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
	/*
		for _, kind := range summaryKinds {
			fmt.Printf("  %s%-28s%s %d objects\n",
				colBlue, kind+":", colReset, len(resources[kind]))
		}
		fmt.Printf("%s%d objects captured%s\n", colGreen, total, colReset)
		fmt.Printf("%swritten:%s %s + %s\n", colDim, colReset, jsonPath, mdPath)
		return nil*/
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

func runDiff(args []string, asMarkdown bool, kindFlag, nsFlag string) error {
	var oldPath, newPath string

	switch len(args) {
	case 2:
		oldPath, newPath = args[0], args[1]
	case 0:
		files, err := latestSnapshots(".", 2)
		if err != nil {
			return fmt.Errorf("nothing to diff: %w — run `kubediff snapshot` first", err)
		}
		oldPath, newPath = files[1], files[0] // newest is the new state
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

	if asMarkdown {
		fmt.Print(report.RenderMarkdown())
	} else {
		fmt.Print(report.RenderTerminal())
	}

	if report.HasChanges() {
		os.Exit(1)
	}
	return nil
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
// of the same cluster context: object counts per kind plus totals.
func runTimeline(args []string, last int) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q (flags only) — see `kubediff help`", args[0])
	}
	if last < 1 {
		return fmt.Errorf("-last must be >= 1, got %d", last)
	}

	files, err := latestSnapshots(".", last)
	if err != nil {
		return fmt.Errorf("nothing to show: %w — run `kubediff snapshot` first", err)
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
	/*
		// Column headers: time only, keeps the table narrow.
		fmt.Println()
		fmt.Printf("  %-28s", "")
		for _, s := range snaps {
			fmt.Printf("%s | ", s.TakenAt.Format("01-02 15:04"))
		}
		fmt.Println()

		for _, kind := range kinds {
			fmt.Printf("  %s%-28s%s", colBlue, kind, colReset)
			for _, s := range snaps {
				count := 0
				if objs, ok := s.Resources[kind]; ok {
					count = len(objs)
				}
				fmt.Printf("%-14s", fmt.Sprintf("%d", count))
			}
			fmt.Println()
		}

		// Totals row with delta between first and last column.
		fmt.Printf("  %s%-28s%s", colBold, "total", colReset)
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
			fmt.Printf("%-14s", fmt.Sprintf("%d", total))
		}
		fmt.Println()

	*/

	tw := tabwriter.NewWriter(os.Stdout, 2, 4, 3, ' ', 0)

	// Header row: empty corner cell + one column per snapshot.
	fmt.Fprintf(tw, "  \t")
	for _, s := range snaps {
		fmt.Fprintf(tw, "%s\t", s.TakenAt.Format("Jan _2 | 15:04"))
	}
	fmt.Fprintln(tw)

	for _, kind := range kinds {
		fmt.Fprintf(tw, "  %s\t", kind) // plain, no colBlue!
		for _, s := range snaps {
			count := 0
			if objs, ok := s.Resources[kind]; ok {
				count = len(objs)
			}
			fmt.Fprintf(tw, "%d\t", count)
		}
		fmt.Fprintln(tw)
	}

	fmt.Fprintf(tw, "  total\t") // plain, no colBold!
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

	return nil
}

// latestSnapshots returns the n newest snapshots in dir that share the
// SAME cluster context as the newest one. A bare `kubediff diff` must
// never silently compare minikube against winterfell — mixing contexts
// is allowed in the directory, but the auto-selection stays consistent.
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
	if len(same) < n {
		return nil, fmt.Errorf(
			"found %d snapshot(s) for context %q in %s, need %d",
			len(same), refSnap.Context, dir, n)
	}
	return same[:n], nil
}
