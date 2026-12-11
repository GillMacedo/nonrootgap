# Real projects

`tests/real_test.go` runs nonrootgap on these files. Each comes from a public project, unchanged except where noted. Image configs were fetched from the public registries on 2026-12-11 (linux/amd64 config blobs, the same JSON `crane config` prints).

| Directory | What | Source | License |
|---|---|---|---|
| `desec/` | `rendered.yaml`: `helm template desec-webhook deploy/desec-webhook -n cert-manager` (Helm v3.19.0, default values) of chart 2.0.1. `rendered-runasuser.yaml`: the same with `--set podSecurityContext.runAsUser=65532`, the fix suggested in the project's issue 19. `Dockerfile` from the repository. `image-config.json`: config of `ghcr.io/su541/cert-manager-desec-webhook:2.0.1` | github.com/su541/cert-manager-desec-webhook, commit c252c62a7c9d62d68dbfa757513257a730c8291f | MPL-2.0, its authors. These files stay under MPL-2.0; the text is at https://www.mozilla.org/MPL/2.0/ |
| `ssl-exporter/` | `Dockerfile` at tag v2.4.1; `deployment.yaml`, the Deployment posted in the project's issue 102; `image-config.json`: config of `docker.io/ribbybibby/ssl-exporter:2.4.1` | github.com/ribbybibby/ssl_exporter | Apache-2.0, its authors |
| `cert-manager/` | `rendered.yaml`: `helm template cert-manager cert-manager --repo https://charts.jetstack.io --version v1.19.1 -n cert-manager` (default values). `*.json`: configs of `quay.io/jetstack/cert-manager-{cainjector,controller,webhook,startupapicheck}:v1.19.1` | cert-manager.io | Apache-2.0, The cert-manager Authors |
| `kubebuilder/` | `Dockerfile` and `config/manager/manager.yaml` of `testdata/project-v4`, the project kubebuilder scaffolds | github.com/kubernetes-sigs/kubebuilder, commit 7ec2fcb299f56809355377879f865349618b7c29 | Apache-2.0, The Kubernetes Authors |

The Apache License 2.0 text is at https://www.apache.org/licenses/LICENSE-2.0.

What each one shows:
- **desec** and **ssl-exporter** fail in real clusters with "container has runAsNonRoot and image has non-numeric user (nonroot)" and "(ssl)", as their issues report. nonrootgap finds both from the Dockerfile and from the published image config, which agree.
- **cert-manager** sets `runAsNonRoot: true` and no `runAsUser`, and its images run as `1000`. It must stay quiet.
- **kubebuilder** scaffolds `USER 65532:65532` with `runAsNonRoot: true`. It must stay quiet.
