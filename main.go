// kubediff captures point-in-time snapshots of Kubernetes resources
// and diffs them — answering "what changed in my cluster?".
//
// Usage:
//
//	kubediff snapshot [-kinds deployments,services] [-out file]
//	kubediff diff <old.json> <new.json>   (arrives in block 2)
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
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

usage:
  kubediff snapshot [-kinds deployments,services] [-out file]
  kubediff diff <old.json> <new.json>     (block 2)
  kubediff -version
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

	case "snapshot":
		fs := flag.NewFlagSet("snapshot", flag.ExitOnError)
		kindsFlag := fs.String("kinds", "",
			"comma-separated resource kinds (default: all supported)")
		outFlag := fs.String("out", "",
			"output file (default: ~/.cache/kubediff/<context>/snap-<timestamp>.json)")
		fs.Parse(os.Args[2:])
		if err := runSnapshot(fs.Args(), *kindsFlag, *outFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	case "diff":
		fs := flag.NewFlagSet("diff", flag.ExitOnError)
		mdFlag := fs.Bool("md", false, "render as markdown instead of terminal colors")
		fs.Parse(os.Args[2:])
		if err := runDiff(fs.Args(), *mdFlag); err != nil {
			fmt.Fprintf(os.Stderr, "%serror:%s %v\n", colRed, colReset, err)
			os.Exit(1)
		}

	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(1)
	}
}

func runSnapshot(args []string, kindsFlag, outFlag string) error {
	if len(args) > 0 {
		return fmt.Errorf("unexpected argument %q (flags only)", args[0])
	}

	// Resolve requested kinds (empty = all defaults).
	var kindNames []string
	if kindsFlag != "" {
		kindNames = strings.Split(kindsFlag, ",")
	}
	kinds, err := kube.KindsByName(kindNames)
	if err != nil {
		return err
	}

	collector, err := kube.NewCollector()
	if err != nil {
		return err
	}

	fmt.Printf("%s%s| kubediff %s%s\n", colBold, colBlue, version, colReset)
	fmt.Printf("%scollecting from context %q...%s\n", colDim, collector.Context(), colReset)

	// One overall deadline: worst case the API is slow, not hanging.
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	resources, err := collector.Collect(ctx, kinds)
	if err != nil {
		return err
	}

	snap := snapshot.New(collector.Context(), resources)

	// Both files land in the current working directory,
	// sharing one timestamped stem: snap-<ts>.json + snap-<ts>.md
	base := snapshot.BaseName(snap.Context, snap.TakenAt)
	jsonPath := snapshot.JSONPath(base)
	mdPath := snapshot.MarkdownPath(base)

	if err := snap.Write(jsonPath); err != nil {
		return err
	}
	if err := snap.WriteMarkdown(mdPath); err != nil {
		return err
	}

	// Stable summary: kinds in alphabetical order.
	summaryKinds := make([]string, 0, len(resources))
	total := 0
	for kind, objs := range resources {
		summaryKinds = append(summaryKinds, kind)
		total += len(objs)
	}
	sort.Strings(summaryKinds)

	for _, kind := range summaryKinds {
		fmt.Printf("  %s%-24s%s %d objects\n",
			colBlue, kind+":", colReset, len(resources[kind]))
	}
	fmt.Printf("%s%d objects captured%s\n", colGreen, total, colReset)
	fmt.Printf("%swritten:%s %s + %s\n", colDim, colReset, jsonPath, mdPath)
	return nil
}

// runDiff compares two snapshots. With no arguments it picks the two
// newest snapshots in the current directory ("diff what changed last").
func runDiff(args []string, asMarkdown bool) error {
	var oldPath, newPath string

	switch len(args) {
	case 2:
		oldPath, newPath = args[0], args[1]
	case 0:
		files, err := latestSnapshots(".", 2)
		if err != nil {
			return fmt.Errorf("no explicit paths given: %w", err)
		}
		oldPath, newPath = files[1], files[0] // [0] = newest, [1] = previous
	default:
		return fmt.Errorf("diff takes exactly two snapshot files (or none for latest two)")
	}

	oldSnap, err := snapshot.Load(oldPath)
	if err != nil {
		return err
	}
	newSnap, err := snapshot.Load(newPath)
	if err != nil {
		return err
	}

	report := diff.Diff(oldSnap, newSnap)

	if asMarkdown {
		fmt.Print(report.RenderMarkdown())
	} else {
		fmt.Print(report.RenderTerminal())
	}

	// Exit code 1 on changes: cron- and CI-friendly, clustercheck pattern.
	if report.HasChanges() {
		os.Exit(1)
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

	// Reference context: whatever the newest snapshot carries.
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
