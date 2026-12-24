// Package snapshot normalizes collected objects and stores/loads
// point-in-time snapshots as JSON (for diffing) and Markdown
// (for wikis, Obsidian, incident logs).
//
// The whole point of normalization: volatile fields change on every
// sync or reconcile cycle without any semantic change. Strip them
// once here, and the diff in block 2 only reports real differences.
package snapshot

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Snapshot is one point-in-time capture of a cluster's resources.
// Resources is keyed by kind name ("deployments", "services", ...).
type Snapshot struct {
	TakenAt   time.Time                 `json:"taken_at"`
	Context   string                    `json:"context"`
	Resources map[string][]ObjectDigest `json:"resources"`
	Excluded  []string                  `json:"excluded_namesoaces,omitempty"`
}

// ObjectDigest is one normalized resource: identity fields lifted to
// the top level for fast lookup, plus the trimmed full object.
type ObjectDigest struct {
	Namespace string                 `json:"namespace"`
	Name      string                 `json:"name"`
	Object    map[string]interface{} `json:"object"`
}

// volatileMetadata changes on every sync/reconcile without semantic
// meaning for a diff: resource versions rotate constantly, managedFields
// track the last writer, generation is bookkeeping.
var volatileMetadata = []string{
	"resourceVersion",
	"uid",
	"creationTimestamp",
	"managedFields",
	"generation",
	"selfLink",
}

// lastAppliedAnnotation is noise from kubectl apply, not cluster state.
const lastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// Normalize trims volatile fields from a raw unstructured object and
// lifts namespace/name for indexing. Mutates the input map — collectors
// hand out decoded copies, so that is safe.
func Normalize(raw map[string]interface{}) ObjectDigest {
	meta, _ := raw["metadata"].(map[string]interface{})

	var namespace, name string
	if meta != nil {
		namespace, _ = meta["namespace"].(string)
		name, _ = meta["name"].(string)
		for _, key := range volatileMetadata {
			delete(meta, key)
		}
		if annotations, ok := meta["annotations"].(map[string]interface{}); ok {
			delete(annotations, lastAppliedAnnotation)
			if len(annotations) == 0 {
				delete(meta, "annotations")
			}
		}
	}

	// Status is runtime truth, not desired state — the diff is about
	// what the cluster is told to be, not what it currently reports.
	delete(raw, "status")

	return ObjectDigest{Namespace: namespace, Name: name, Object: raw}
}

// sanitizeContext replaces characters that are legal in context
// names but hostile in filenames (colons, slashes, spaces, ...).
func sanitizeContext(context string) string {
	replacer := strings.NewReplacer(
		":", "-", "/", "-", " ", "_", "@", "-at-", ".", "-",
	)
	clean := replacer.Replace(context)
	if clean == "" {
		return "unknown"
	}
	return clean
}

// BaseName builds the shared timestamped file stem including the
// cluster context, e.g. "snap-minikube-20261130-221500". Both JSON
// and Markdown files derive their names from it.
func BaseName(context string, takenAt time.Time) string {
	return fmt.Sprintf("snap-%s-%s",
		sanitizeContext(context), takenAt.Format("20060102-150405"))
}

// New builds a snapshot from freshly collected, not-yet-normalized
// objects and applies Normalize to every one of them.
func New(context string, excluded []string, resources map[string][]map[string]interface{}) *Snapshot {
	out := &Snapshot{
		TakenAt:   time.Now(),
		Context:   context,
		Excluded:  excluded,
		Resources: make(map[string][]ObjectDigest, len(resources)),
	}
	for kind, objs := range resources {
		digests := make([]ObjectDigest, 0, len(objs))
		for _, obj := range objs {
			digests = append(digests, Normalize(obj))
		}
		out.Resources[kind] = digests
	}
	return out
}

// JSONPath returns the JSON file path in the current directory.
func JSONPath(base string) string {
	return base + ".json"
}

// MarkdownPath returns the Markdown file path in the current directory.
func MarkdownPath(base string) string {
	return base + ".md"
}

// Write marshals the snapshot (indented, stable struct field order)
// and stores it at path, creating parent directories as needed.
func (s *Snapshot) Write(path string) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create snapshot dir: %w", err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write snapshot: %w", err)
	}
	return nil
}

// Load reads a snapshot from disk.
func Load(path string) (*Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read snapshot: %w", err)
	}
	var snap Snapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return nil, fmt.Errorf("parse snapshot %s: %w", path, err)
	}
	return &snap, nil
}

// RenderMarkdown renders a human-readable report: one section per
// kind (alphabetical), each with a namespace/name table sorted by
// namespace. Suitable for GitHub wikis and Obsidian.
func (s *Snapshot) RenderMarkdown() []byte {
	var b strings.Builder

	fmt.Fprintf(&b, "# kubediff snapshot\n\n")
	fmt.Fprintf(&b, "**Context:** `%s`  \n", s.Context)
	fmt.Fprintf(&b, "**Taken at:** `%s`  \n", s.TakenAt.Format(time.RFC3339))
	fmt.Fprintf(&b, "**Generated:** %s\n\n", time.Now().Format(time.RFC3339))

	kinds := make([]string, 0, len(s.Resources))
	for kind := range s.Resources {
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)

	for _, kind := range kinds {
		digests := s.Resources[kind]
		fmt.Fprintf(&b, "## %s (%d)\n\n", kind, len(digests))

		sorted := make([]ObjectDigest, len(digests))
		copy(sorted, digests)
		sort.Slice(sorted, func(i, j int) bool {
			if sorted[i].Namespace != sorted[j].Namespace {
				return sorted[i].Namespace < sorted[j].Namespace
			}
			return sorted[i].Name < sorted[j].Name
		})

		b.WriteString("| Namespace | Name |\n|---|---|\n")
		for _, d := range sorted {
			fmt.Fprintf(&b, "| `%s` | `%s` |\n", d.Namespace, d.Name)
		}
		b.WriteString("\n")
	}

	return []byte(b.String())
}

// WriteMarkdown stores the Markdown rendering at path.
func (s *Snapshot) WriteMarkdown(path string) error {
	if err := os.WriteFile(path, s.RenderMarkdown(), 0o644); err != nil {
		return fmt.Errorf("write markdown: %w", err)
	}
	return nil
}

// HomeDir returns the kubediff storage root: $KUBEDIFF_HOME if set,
// otherwise ~/kubetools/kubediff.
func HomeDir() (string, error) {
	if env := os.Getenv("KUBEDIFF_HOME"); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("home directory: %w", err)
	}
	return filepath.Join(home, "kubetools", "kubediff"), nil
}

// ContextDir returns the per-context directory under the storage root.
// Context names are sanitized the same way as the file names, so
// "arn:aws:eks:eu-central-1:123:cluster/prod" becomes a safe folder.
func ContextDir(context string) (string, error) {
	root, err := HomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, sanitizeContext(context)), nil
}

// ReportPath returns the path for an HTML diff report in the context
// directory, e.g. ~/kubetools/kubediff/minikube/report-minikube-20261221-220355.html
func ReportPath(context string, at time.Time) (string, error) {
	dir, err := ContextDir(context)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("report-%s-%s.html",
		sanitizeContext(context), at.Format("20060102-150405"))
	return filepath.Join(dir, name), nil
}

// TimelinePath returns the path for an HTML timeline in the context
// directory, e.g. ~/kubetools/kubediff/minikube/timeline-minikube-20261221-220355.html
func TimelinePath(context string, at time.Time) (string, error) {
	dir, err := ContextDir(context)
	if err != nil {
		return "", err
	}
	name := fmt.Sprintf("timeline-%s-%s.html",
		sanitizeContext(context), at.Format("20060102-150405"))
	return filepath.Join(dir, name), nil
}
