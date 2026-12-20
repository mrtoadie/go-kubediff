# Contributing

Thanks for wanting to help! Issues and pull requests are welcome.

## Getting started

```bash
git clone https://github.com/mrtoadie/go-kubediff
cd go-kubediff
go build ./...
```

## Before you open a PR

```bash
go vet ./...
go build ./...
```

and, if you can, run it against a real cluster (minikube or kind is
plenty) to confirm the output still reads the way it should.

## What makes a good PR

- **Small and focused** — one feature or one fix per PR.
- **Match the style** — the codebase favours small pure functions in
  `internal/` packages (`diff`, `kube`, `snapshot`), with rendering
  separated from computation.
- **Terminal output is UI** — if you change `RenderTerminal` or
  `RenderMarkdown`, paste a before/after in the PR description.
- **New kinds** — adding a kind is a one-liner in `defaultKinds` in
  `internal/kube/kube.go`. Check that the diff and timeline output stay
  readable with it.

## Reporting bugs

Use the issue template. A snapshot diff (`kubediff diff -md`) of what
changed is worth more than a long description — and since snapshots
don't capture secrets, they're safe to attach. Still: strip anything
cluster-specific you don't want public.

## Commit style

Short imperative subject lines, e.g. `feat: named-slice diff` or
`fix: skip empty namespaces in timeline`. Conventional prefixes are
appreciated, not enforced.
