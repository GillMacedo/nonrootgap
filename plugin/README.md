# nonrootgap plugin

This plugin adds the `checking-runasnonroot` skill to Claude Code. The skill runs `scripts/nonrootgap.go`, which reads rendered Kubernetes manifests (`helm template`, `kubectl kustomize`, plain YAML or `kubectl get -o json` output) plus each image's Dockerfile or image config, and reports the containers kubelet will refuse to start because of `runAsNonRoot`. It needs Go 1.22 or newer. It reads files only.

See the repository README for examples, exit codes and limits: https://github.com/GillMacedo/nonrootgap

## Install

    claude plugin marketplace add GillMacedo/nonrootgap
    claude plugin install nonrootgap@nonrootgap-marketplace
