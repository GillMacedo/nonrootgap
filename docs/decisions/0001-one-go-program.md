# 0001: One standard-library Go program, shipped as a skill

**Decision:** nonrootgap is a Go program in `plugin/scripts` with no module dependencies, run by a Claude Code skill.

**Why:** people who ship Kubernetes manifests usually have Go or can get it, and `go run` is the whole install. A skill with a script gives Claude everything it needs; an MCP server would add a binary package and a protocol without adding a capability.

**Alternatives:** an MCP server in Go (more to install, nothing gained), a Rego or Kyverno policy (can't read Dockerfiles or image configs next to the manifests), or a hadolint rule (sees the Dockerfile but not whether the pod sets `runAsNonRoot` or `runAsUser`).
