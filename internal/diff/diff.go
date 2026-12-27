// Package diff compares two snapshots and reports added, removed and
// changed objects with field-precise paths. Pure functions, no I/O —
// rendering happens in the caller.
package diff

import (
	"fmt"
	"sort"
	"strings"

	"github.com/mrtoadie/go-kubediff/internal/snapshot"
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

// Filter narrows a diff to selected kinds and namespaces. An empty
// field means "no restriction in that dimension".
type Filter struct {
	Kinds      []string // e.g. ["deployments", "services"]
	Namespaces []string // e.g. ["monitoring"]
}

// allows reports whether an object passes a namespace restriction.
// Cluster-scoped objects (empty namespace) never match a namespace
// filter — they only show up when no filter is set.
func (f Filter) allows(ns string) bool {
	if len(f.Namespaces) == 0 {
		return true
	}
	for _, n := range f.Namespaces {
		if n == ns {
			return true
		}
	}
	return false
}

func (f Filter) allowsKind(kind string) bool {
	if len(f.Kinds) == 0 {
		return true
	}
	for _, k := range f.Kinds {
		if k == kind {
			return true
		}
	}
	return false
}

// filterDigests keeps only objects in the allowed namespaces. A
// cluster-scoped namespace object passes when its own name is in the
// filter, so `diff -namespace test3` also reports the namespace itself
// being added or removed.
func filterDigests(kind string, digests []snapshot.ObjectDigest, f Filter) []snapshot.ObjectDigest {
	if len(f.Namespaces) == 0 {
		return digests
	}
	out := make([]snapshot.ObjectDigest, 0, len(digests))
	for _, d := range digests {
		if f.allows(d.Namespace) {
			out = append(out, d)
			continue
		}
		if kind == "namespaces" && d.Namespace == "" && f.allows(d.Name) {
			out = append(out, d)
		}
	}
	return out
}

// Diff computes old against new. Matching happens per kind, keyed by
// namespace/name; objects present in only one side are added/removed,
// present-in-both pairs get a recursive field walk.
func Diff(old, new *snapshot.Snapshot, filter Filter) *Report {
	rep := &Report{
		OldContext: old.Context,
		NewContext: new.Context,
		OldAt:      old.TakenAt.Format("2006-01-02 15:04:05"),
		NewAt:      new.TakenAt.Format("2006-01-02 15:04:05"),
	}

	// Union of kinds, sorted for stable output.
	kindSet := map[string]struct{}{}
	for kind := range old.Resources {
		if filter.allowsKind(kind) {
			kindSet[kind] = struct{}{}
		}
	}
	for kind := range new.Resources {
		if filter.allowsKind(kind) {
			kindSet[kind] = struct{}{}
		}
	}
	kinds := make([]string, 0, len(kindSet))
	for kind := range kindSet {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)

	for _, kind := range kinds {
		result := KindResult{Kind: kind}

		oldObjs := indexBy(filterDigests(kind, old.Resources[kind], filter))
		newObjs := indexBy(filterDigests(kind, new.Resources[kind], filter))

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
// leaf-level field changes with dot-joined paths.
// Map keys are sorted so the output order is deterministic.
// Slices whose elements are named maps are matched by name and walked
// per element; all other slices are compared wholesale — one
// "spec.containers" entry beats 12 fragmented lines.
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

	// Slices: slices of named maps (containers, env, ports, volumeMounts,
	// ...) are matched by their "name" field and compared per element.
	// Everything else falls back to a wholesale comparison.
	oldSlice, oldIsSlice := oldVal.([]interface{})
	newSlice, newIsSlice := newVal.([]interface{})
	if oldIsSlice || newIsSlice {
		if equalInterface(oldVal, newVal) {
			return nil
		}
		if oldIsSlice && newIsSlice {
			if changes, ok := compareNamedSlices(path, oldSlice, newSlice); ok {
				return changes
			}
		}
		return []FieldChange{{Path: path, Old: oldVal, New: newVal}}
	}

	// Leaves: compare directly.
	if equalInterface(oldVal, newVal) {
		return nil
	}
	return []FieldChange{{Path: path, Old: oldVal, New: newVal}}
}

// nameIndexed keys a slice by its elements' "name" field. It only
// succeeds if every element is a map with a unique, non-empty name —
// otherwise the slice has no reliable identity and must be compared
// wholesale.
func nameIndexed(items []interface{}) (map[string]map[string]interface{}, bool) {
	out := make(map[string]map[string]interface{}, len(items))
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok {
			return nil, false
		}
		name, _ := m["name"].(string)
		if name == "" {
			return nil, false
		}
		if _, dup := out[name]; dup {
			return nil, false
		}
		out[name] = m
	}
	return out, true
}

// compareNamedSlices diffs two name-indexed slices element by element.
// Elements present on one side only are reported as one added/removed
// entry each (mirroring how whole objects are reported); elements
// present in both are walked recursively. The bool is false when the
// slices are not reliably name-indexed, so the caller can fall back.
func compareNamedSlices(path string, oldSlice, newSlice []interface{}) ([]FieldChange, bool) {
	oldBy, ok := nameIndexed(oldSlice)
	if !ok {
		return nil, false
	}
	newBy, ok := nameIndexed(newSlice)
	if !ok {
		return nil, false
	}

	nameSet := make(map[string]struct{}, len(oldBy)+len(newBy))
	for name := range oldBy {
		nameSet[name] = struct{}{}
	}
	for name := range newBy {
		nameSet[name] = struct{}{}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	sort.Strings(names)

	var changes []FieldChange
	for _, name := range names {
		child := path + "[" + name + "]"
		oldObj, inOld := oldBy[name]
		newObj, inNew := newBy[name]
		switch {
		case !inOld:
			changes = append(changes, FieldChange{Path: child, New: newObj})
		case !inNew:
			changes = append(changes, FieldChange{Path: child, Old: oldObj})
		default:
			changes = append(changes, Walk(child, oldObj, newObj)...)
		}
	}
	return changes, true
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
