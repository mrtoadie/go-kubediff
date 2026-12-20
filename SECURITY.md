# Security Policy

## Supported versions

Only the latest release of go-kubediff receives fixes.

## How kubediff handles your cluster

kubediff is read-only by design: it talks to the Kubernetes API with
`get`/`list` requests only and never creates, patches or deletes a
resource. Snapshots are plain JSON/Markdown written to your local
working directory — nothing is sent anywhere, and `secrets` is not
among the captured kinds.

That said, snapshots still contain cluster topology (namespaces,
service names, deployment specs, ConfigMaps). Treat them as you would
treat `kubectl get -o yaml` output.

## Reporting a vulnerability

Please do **not** open a public issue for security problems.

Use GitHub's private vulnerability reporting:
**Security → Report a vulnerability**
(https://github.com/mrtoadie/go-kubediff/security/advisories/new)

Include what you found, how to reproduce it, and the kubediff version
(`kubediff -version`) plus your Kubernetes distribution and version if
relevant. You can expect an initial response within a few days.
