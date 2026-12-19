# go-kubediff

<div align="center">
    <img src="assets/img/header.svg" alt="kube-tools — kube-diff" >

[![Go Version](https://img.shields.io/badge/go-%3E%3D1.21-00ADD8?style=flat-square&logo=go&logoColor=white)](https://go.dev/)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue?style=flat-square)](LICENSE)
[![Release](https://img.shields.io/github/v/release/mrtoadie/go-kubediff?include_prereleases&style=flat-square&logo=github&logoColor=white)](https://github.com/mrtoadie/go-kubediff/releases)
![Platform](https://img.shields.io/badge/platform-linux%20amd64%20%7C%20arm64-blue?style=flat-square&logo=linux&logoColor=white)
[![Downloads](https://img.shields.io/github/downloads/mrtoadie/go-kubediff/total?style=flat-square&logo=github&logoColor=white)](https://github.com/mrtoadie/go-kubediff/releases)
[![AUR](https://img.shields.io/aur/version/kubediff?style=flat-square&logo=AUR&logoColor=white)](https://aur.archlinux.org/packages/kubediff)

**A growing collection of lightweight, terminal-first CLI tools for Kubernetes operators — built and battle-tested on a real homelab cluster.**

</div>

_kubediff_ — **what changed in my cluster?**

It captures point-in-time snapshots of your Kubernetes resources and
compares them, so you can answer questions like _"what did I change since
last week?"_, _"what drifted after the node reboot?"_ or _"what did that
Helm upgrade actually touch?"_ — with field-precise answers instead of
scrolling through `kubectl get all`.

Built in the same spirit as
[go-clustercheck](https://github.com/mrtoadie/go-clustercheck): audit says
_how healthy is my cluster_, kubediff says _what changed inside it_.

## What it does

```bash
kubediff snapshot    # capture all resources → JSON + Markdown, current dir
kubediff snapshot -kinds deployments,services
```

Each `snapshot` run produces two files with a shared stem:

```
snap-minikube-20261130-221500.json   # normalized data, diff material
snap-minikube-20261130-221500.md     # human-readable inventory report
```

- The **JSON** file is the machine-readable capture — normalized,
  stable field order, ready for `kubediff diff` (coming next).
- The **Markdown** file is a clean inventory report: one section per
  kind, each object listed by namespace and name. Drop it straight
  into a GitHub wiki, Obsidian vault or incident log.

### Normalization — the part that makes diffs useful

Raw cluster data churns constantly without anything meaningful
changing. Every snapshot therefore strips:

- `status` — runtime truth, not desired state. The diff compares what
  the cluster is _told to be_
- `metadata.resourceVersion`, `uid`, `creationTimestamp`, `managedFields`,
  `generation` — bookkeeping that rotates on every sync
- the `kubectl.kubernetes.io/last-applied-configuration` annotation —
  apply noise, not cluster state

The result: two snapshots of an untouched cluster diff to **zero
changes**, and everything the diff reports is a real difference.

### Supported kinds

`deployments`, `statefulsets`, `daemonsets`, `services`, `ingresses`,
`configmaps`, `horizontalpodautoscalers`, `poddisruptionbudgets`

**Secrets are deliberately not captured.** Snapshot files are meant to
be harmless — keep them in a cache directory, commit them to a repo,
paste them into an issue. Excluding secrets keeps every one of those
scenarios safe by default.

## Install

### From source

```bash
git clone https://github.com/mrtoadie/go-kubediff
cd go-kubediff
go build -trimpath -ldflags "-s -w" -o kubediff .
```

Prebuilt binaries, a release workflow and an AUR package follow once
the `diff` command lands.

### Arch Linux (AUR)

```bash
yay -S kubediff    # or: paru -S kubediff
```

## Usage

```text
kubediff snapshot                             capture all default kinds
kubediff snapshot -kinds deployments,services capture a subset
kubediff -version                             print version
```

Output example:

```
| kubediff dev
collecting from context "minikube"...
  configmaps:              12 objects
  deployments:              8 objects
  services:                14 objects
34 objects captured
written: snap-minikube-20261130-221500.json + snap-minikube-20261130-221500.md
```

The cluster context is part of the file name — snapshots from
different clusters can live side by side in one directory.

## Design notes

- **Dynamic client, no boilerplate.** One generic List call per kind
  through `k8s.io/client-go/dynamic` — no generated clients, no
  informers, no caches. Small code, one query per kind.
- **Same kubeconfig rules as kubectl.** Honors `$KUBECONFIG` and the
  current context, so kubecontext and kubediff compose naturally:
  switch context, snapshot, switch back.
- **Stable output.** Kinds sorted alphabetically, objects sorted by
  namespace/name — snapshots diff cleanly and reports read the same
  way every time.

## 🛡️ Data Handling & Cluster Safety

Everything stays on your machine:

- **Read-only by design** — go-kubediff talks to the Kubernetes API
  with `get`/`list` requests only. It never creates, patches or deletes
  any resource.
- **Local storage only** — snapshots are written to your working
  directory as `JSON` and `Markdown`. Nothing is sent anywhere: no
  telemetry, no analytics, no phone-home, no cloud. The only network
  traffic is the conversation with your kube-apiserver.

## Roadmap

- [x] `kubediff diff` — field-precise diff with added/removed/changed
- [x] Timeline command and `-md` rendering
- [x] `-exclude` namespace filter
- [x] Release workflow (linux/amd64 + arm64) and AUR package

## Part of the family

kubediff shares look, palette and structure with
[go-clustercheck](https://github.com/mrtoadie/go-clustercheck),
[go-check-cert](https://github.com/mrtoadie/go-check-cert),
[go-velero-manager](https://github.com/mrtoadie/go-velero-manager) and
[kubecontext](https://github.com/mrtoadie/go-kubecontext-switcher) —
more at [mrtoadie.github.io](https://mrtoadie.github.io).

## License

MIT — see [LICENSE](LICENSE).
