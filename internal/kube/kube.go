// Package kube collects Kubernetes resources via the dynamic client.
// One generic List call per kind — no generated client boilerplate,
// no informers, no caches.
package kube

import (
	"context"
	"fmt"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/tools/clientcmd"
)

// Kind couples a display name with the GroupVersionResource needed
// to list it through the dynamic client.
type Kind struct {
	Name string
	GVR  schema.GroupVersionResource
}

// defaultKinds are snapshotted when -kinds is not given.
// Secrets are deliberately excluded: snapshot files must be safe to
// keep in caches (or even git repos) without leaking credentials.
var defaultKinds = []Kind{
	{"namespaces", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}},
	{"deployments", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}},
	{"statefulsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}},
	{"daemonsets", schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "daemonsets"}},
	{"services", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}},
	{"ingresses", schema.GroupVersionResource{Group: "networking.k8s.io", Version: "v1", Resource: "ingresses"}},
	{"configmaps", schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}},
	{"horizontalpodautoscalers", schema.GroupVersionResource{Group: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers"}},
	{"poddisruptionbudgets", schema.GroupVersionResource{Group: "policy", Version: "v1", Resource: "poddisruptionbudgets"}},
}

// KindsByName resolves the -kinds flag to collectable kinds.
// An empty list returns all defaults; unknown names are an error,
// listing the valid options (nobody should guess here).
func KindsByName(names []string) ([]Kind, error) {
	if len(names) == 0 {
		return defaultKinds, nil
	}
	byName := make(map[string]Kind, len(defaultKinds))
	for _, k := range defaultKinds {
		byName[k.Name] = k
	}
	kinds := make([]Kind, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		k, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf(
				"unknown kind %q (supported: %s)",
				name, SupportedKindNames())
		}
		kinds = append(kinds, k)
	}
	return kinds, nil
}

// SupportedKindNames returns a comma-separated list for error messages.
func SupportedKindNames() string {
	names := make([]string, len(defaultKinds))
	for i, k := range defaultKinds {
		names[i] = k.Name
	}
	return strings.Join(names, ", ")
}

// Collector lists resources using the dynamic client, bound to the
// kubeconfig's current context (same loading rules as kubectl).
type Collector struct {
	client  dynamic.Interface
	context string
}

// NewCollector loads the kubeconfig exactly like kubectl does
// (honoring $KUBECONFIG) and returns a collector for the current context.
func NewCollector() (*Collector, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	overrides := &clientcmd.ConfigOverrides{}

	restCfg, err := clientcmd.
		NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).
		ClientConfig()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}

	dyn, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		return nil, fmt.Errorf("dynamic client: %w", err)
	}

	rawCfg, err := rules.Load()
	if err != nil {
		return nil, fmt.Errorf("kubeconfig: %w", err)
	}

	return &Collector{client: dyn, context: rawCfg.CurrentContext}, nil
}

// Context returns the kubeconfig context the collector is bound to.
func (c *Collector) Context() string {
	return c.context
}

// Collect lists every kind across all namespaces, dropping objects whose
// namespace matches the exclude list. Objects returned by the dynamic
// client are decoded deep copies — callers may mutate them.
func (c *Collector) Collect(ctx context.Context, kinds []Kind, excludeNamespaces []string) (map[string][]map[string]interface{}, error) {
	excludes := make(map[string]struct{}, len(excludeNamespaces))
	for _, ns := range excludeNamespaces {
		if ns = strings.TrimSpace(ns); ns != "" {
			excludes[ns] = struct{}{}
		}
	}

	resources := make(map[string][]map[string]interface{}, len(kinds))

	for _, kind := range kinds {
		list, err := c.client.Resource(kind.GVR).List(ctx, metav1.ListOptions{})
		if err != nil {
			return nil, fmt.Errorf("list %s: %w", kind.Name, err)
		}

		objs := make([]map[string]interface{}, 0, len(list.Items))
		for i := range list.Items {
			obj := list.Items[i].Object
			if isExcluded(obj, excludes) {
				continue
			}
			objs = append(objs, obj)
		}
		resources[kind.Name] = objs
	}

	return resources, nil
}

// isExcluded checks an object's metadata.namespace against the set.
func isExcluded(obj map[string]interface{}, excludes map[string]struct{}) bool {
	if len(excludes) == 0 {
		return false
	}
	meta, ok := obj["metadata"].(map[string]interface{})
	if !ok {
		return false
	}
	ns, _ := meta["namespace"].(string)
	_, excluded := excludes[ns]
	return excluded
}
