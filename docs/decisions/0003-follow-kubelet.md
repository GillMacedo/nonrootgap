# 0003: Follow kubelet and the CRI runtimes, nothing more

**Decision:** every finding is a case where kubelet's `verifyRunAsNonRoot` returns an error, given the image user the containerd and CRI-O `getUserFromImage` functions would report. Nothing else is reported.

**Why:** "don't run as root" is already covered by many linters (hadolint DL3002, kube-linter `run-as-non-root`, Trivy, Checkov). They don't predict this failure: an image whose USER is `nonroot` passes all of them and still won't start under `runAsNonRoot: true`. A clean result here has to mean kubelet's check passes, and an error has to mean the pod won't start.

**Alternatives:** warning on any image without a numeric USER even when the pod sets no `runAsNonRoot`. That's style, and it would fire on most charts.
