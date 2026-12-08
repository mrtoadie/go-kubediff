// Package diff compares two snapshots and reports added, removed and
// changed objects with field-precise paths. Pure functions, no I/O —
// rendering happens in the caller.
package diff

import (
	"fmt"
	"sort"
	"strings"

	"go-kubediff/internal/snapshot"
)

// FieldChange is one leaf-level difference inside an object.
type FieldChange struct {
	Path string      // e.g. "spec.replicas"
	Old  interface{} // nil for "was absent"
	New  interface{} // nil for "now absent"
}

// String renders one field change for terminal and markdown alike.
func (f FieldChange) String() string {
	return fmt.Sprintf("%s: %s -> %s", f.Path,
		renderValue(f.Old), renderValue(f.New))
}

// renderValue keeps values short: strings quoted, everything else
// via %v, absent rendered explicitly.
func renderValue(v interface{}) string {
	switch val := v.(type) {
	case nil:
		return "(absent)"
	case string:
		if len(val) > 60 {
			val = val[:57] + "..."
		}
		return fmt.Sprintf("%q", val)
	default:
		s := fmt.Sprintf("%v", val)
		if len(s) > 60 {
			s = s[:57] + "..."
		}
		return s
	}
}

// ChangedObject bundles the identity of an object with its field changes.
type ChangedObject struct {
	Namespace string
	Name      string
	Fields    []FieldChange
}

// ID returns "namespace/name" (or just name for cluster-scoped objects).
func (c ChangedObject) ID() string {
	if c.Namespace == "" {
		return c.Name
	}
	return c.Namespace + "/" + c.Name
}

// KindResult is the diff outcome for one resource kind.
type KindResult struct {
	Kind    string
	Added   []string // object IDs
	Removed []string // object IDs
	Changed []ChangedObject
}

// HasChanges reports whether anything differs in this kind.
func (k KindResult) HasChanges() bool {
	return len(k.Added) > 0 || len(k.Removed) > 0 || len(k.Changed) > 0
}

// Report is the full diff between two snapshots.
type Report struct {
	OldContext string
	NewContext string
	OldAt      string // RFC3339 timestamps, rendering only
	NewAt      string
	Kinds      []KindResult // sorted by kind name
}

// HasChanges reports whether the two snapshots differ at all.
func (r Report) HasChanges() bool {
	for _, k := range r.Kinds {
		if k.HasChanges() {
			return true
		}
	}
	return false
}

// ContextMismatch reports whether the snapshots come from different
// clusters — the caller should warn before trusting the diff.
func (r Report) ContextMismatch() bool {
	return r.OldContext != r.NewContext
}

// Diff computes old against new. Matching happens per kind, keyed by
// namespace/name; objects present in only one side are added/removed,
// present-in-both pairs get a recursive field walk.
func Diff(old, new *snapshot.Snapshot) *Report {
	rep := &Report{
		OldContext: old.Context,
		NewContext: new.Context,
		OldAt:      old.TakenAt.Format("2006-01-02 15:04:05"),
		NewAt:      new.TakenAt.Format("2006-01-02 15:04:05"),
	}

	// Union of kinds, sorted for stable output.
	kindSet := map[string]struct{}{}
	for kind := range old.Resources {
		kindSet[kind] = struct{}{}
	}
	for kind := range new.Resources {
		kindSet[kind] = struct{}{}
	}
	kinds := make([]string, 0, len(kindSet))
	for kind := range kindSet {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)

	for _, kind := range kinds {
		result := KindResult{Kind: kind}

		oldObjs := indexBy(old.Resources[kind])
		newObjs := indexBy(new.Resources[kind])

		// Removed: in old, gone in new.
		for id, obj := range oldObjs {
			if _, ok := newObjs[id]; !ok {
				result.Removed = append(result.Removed, id)
			} else {
				fields := Walk("", obj.Object, newObjs[id].Object)
				if len(fields) > 0 {
					result.Changed = append(result.Changed, ChangedObject{
						Namespace: obj.Namespace,
						Name:      obj.Name,
						Fields:    fields,
					})
				}
			}
		}
		// Added: in new, not in old.
		for id := range newObjs {
			if _, ok := oldObjs[id]; !ok {
				result.Added = append(result.Added, id)
			}
		}

		sort.Strings(result.Added)
		sort.Strings(result.Removed)
		sort.Slice(result.Changed, func(i, j int) bool {
			return result.Changed[i].ID() < result.Changed[j].ID()
		})

		rep.Kinds = append(rep.Kinds, result)
	}

	return rep
}

// indexBy builds a namespace/name (or bare name) lookup for one kind.
func indexBy(digests []snapshot.ObjectDigest) map[string]snapshot.ObjectDigest {
	out := make(map[string]snapshot.ObjectDigest, len(digests))
	for _, d := range digests {
		id := d.Name
		if d.Namespace != "" {
			id = d.Namespace + "/" + d.Name
		}
		out[id] = d
	}
	return out
}

// Walk recursively compares two normalized object bodies and collects
// leaf-level field changes with dot-joined paths. Map keys are sorted
// so the output order is deterministic. Slices are compared wholesale:
// element-wise diffs of, say, container lists are noise more often
// than signal — one "spec.containers" entry beats 12 fragmented lines.
func Walk(path string, old, new map[string]interface{}) []FieldChange {
	var changes []FieldChange

	keys := map[string]struct{}{}
	for k := range old {
		keys[k] = struct{}{}
	}
	for k := range new {
		keys[k] = struct{}{}
	}

	sorted := make([]string, 0, len(keys))
	for k := range keys {
		sorted = append(sorted, k)
	}
	sort.Strings(sorted)

	for _, k := range sorted {
		child := k
		if path != "" {
			child = path + "." + k
		}
		oldVal, inOld := old[k]
		newVal, inNew := new[k]

		switch {
		case !inOld:
			changes = append(changes, FieldChange{Path: child, New: newVal})
		case !inNew:
			changes = append(changes, FieldChange{Path: child, Old: oldVal})
		default:
			changes = append(changes, compareValues(child, oldVal, newVal)...)
		}
	}
	return changes
}

// compareValues dispatches on type for one key's pair of values.
func compareValues(path string, oldVal, newVal interface{}) []FieldChange {
	// Maps: recurse.
	oldMap, oldIsMap := oldVal.(map[string]interface{})
	newMap, newIsMap := newVal.(map[string]interface{})
	if oldIsMap && newIsMap {
		return Walk(path, oldMap, newMap)
	}

	// Slices: single change entry, values rendered wholesale.
	_, oldIsSlice := oldVal.([]interface{})
	_, newIsSlice := newVal.([]interface{})
	if oldIsSlice || newIsSlice {
		if equalInterface(oldVal, newVal) {
			return nil
		}
		return []FieldChange{{Path: path, Old: oldVal, New: newVal}}
	}

	// Leaves: compare directly.
	if equalInterface(oldVal, newVal) {
		return nil
	}
	return []FieldChange{{Path: path, Old: oldVal, New: newVal}}
}

// equalInterface compares two decoded JSON values. Type dispatch
// happens BEFORE any ==: interface comparison with == panics when
// both sides hold an uncomparable dynamic type ([]interface{}).
func equalInterface(a, b interface{}) bool {
	switch av := a.(type) {
	case map[string]interface{}:
		bv, ok := b.(map[string]interface{})
		return ok && equalMaps(av, bv)
	case []interface{}:
		bv, ok := b.([]interface{})
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equalInterface(av[i], bv[i]) {
				return false
			}
		}
		return true
	default:
		// Decoded JSON leaves are string, float64, bool or nil —
		// all safely comparable with ==.
		return a == b
	}
}

// equalMaps is the recursive core for map equality.
func equalMaps(a, b map[string]interface{}) bool {
	if len(a) != len(b) {
		return false
	}
	for k, av := range a {
		bv, ok := b[k]
		if !ok || !equalInterface(av, bv) {
			return false
		}
	}
	return true
}

// SummaryLine renders a one-line aggregate, e.g.
// "5 changes: 2 added, 1 removed, 2 modified".
func (r Report) SummaryLine() string {
	added, removed, changed := 0, 0, 0
	for _, k := range r.Kinds {
		added += len(k.Added)
		removed += len(k.Removed)
		changed += len(k.Changed)
	}
	return fmt.Sprintf("%d added, %d removed, %d modified",
		added, removed, changed)
}

// TrimPrefixDot is a tiny helper kept for markdown renderers that
// build paths themselves (unused placeholder guard, see docstring).
var _ = strings.TrimSpace
