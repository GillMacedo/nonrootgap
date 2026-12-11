# nonrootgap: find Kubernetes containers that runAsNonRoot will stop from starting

[![CI](https://github.com/GillMacedo/nonrootgap/actions/workflows/ci.yml/badge.svg)](https://github.com/GillMacedo/nonrootgap/actions/workflows/ci.yml) [![MIT license](https://img.shields.io/badge/license-MIT-blue)](LICENSE)

**A Claude Code skill and Go CLI for platform and backend teams who set `runAsNonRoot: true` in Kubernetes, often through the restricted Pod Security Standard or a Helm chart's defaults. It reads the rendered manifests plus each image's Dockerfile or image config, and reports the containers kubelet will refuse to start with "image has non-numeric user", "image will run as root" or "runAsUser breaks non-root policy", before they reach a cluster.**

With `runAsNonRoot: true` and no `runAsUser`, kubelet checks the user in the image config, and only that. `USER nonroot`, `USER app:app` and even a distroless `:nonroot` image with `USER nonroot:nonroot` fail, because kubelet can't map a name to a UID without starting the container. An image with no `USER` at all runs as root and fails too. `kubectl apply`, `helm install` and admission all accept these pods; the failure only shows up on the node as `CreateContainerConfigError`. GitHub has hundreds of issues with these exact messages. Linters that check the Dockerfile (hadolint) or the manifest (kube-linter, Trivy, Checkov) look at one side each, so an image with `USER nonroot` passes both and still won't start.

nonrootgap looks at both sides together, the way kubelet does. It merges pod and container `securityContext`, resolves the image's user from a multi-stage Dockerfile (ARG, ENV, `FROM` an earlier stage, `FROM scratch`) or from `docker inspect`, `crane config` or `skopeo inspect --config` output, and applies kubelet's rule. It reads files only: no cluster, no registry, no Docker.

## What you can ask Claude

- "This pod is stuck in CreateContainerConfigError: image has non-numeric user (nonroot). What do I change?"
- "We're turning on the restricted Pod Security Standard. Which of our charts' containers will stop starting?"
- "Check this Dockerfile USER change against the Helm chart before I merge."
- "Which UID should I put in runAsUser for this image?"

## Install

As a Claude Code plugin:

    claude plugin marketplace add GillMacedo/nonrootgap
    claude plugin install nonrootgap@nonrootgap-marketplace

Or run it with Go 1.22 or newer. It has no dependencies outside this repository:

    helm template api ./chart -n payments -f values-prod.yaml > rendered.yaml
    go run github.com/GillMacedo/nonrootgap/plugin/scripts@v0.1.0 --dockerfile ghcr.io/acme/api=Dockerfile rendered.yaml

## Example

`examples/payments/broken.yaml` is a made-up payments service with two Dockerfiles. The API image ends with `USER app:app`, the worker image is `FROM scratch` with no `USER`, and the migration init container sets `runAsUser: 0`. The metrics sidecar's user is passed with `--image-user`, and the audit sidecar has no user information at all. `--fail-on never` keeps the exit code at 0 for this demo; without it, the run exits 1:

    $ go run ./plugin/scripts --fail-on never --dockerfile ghcr.io/example/payments-api=examples/payments/api.Dockerfile --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile --image-user ghcr.io/example/metrics-proxy=65534 examples/payments/broken.yaml
    nonrootgap 0.1.0: 1 file, 2 pod templates, 5 containers, 5 with runAsNonRoot: true
    image user: --dockerfile ghcr.io/example/payments-api=examples/payments/api.Dockerfile -> "app:app" from examples/payments/api.Dockerfile:14 USER app:app
    image user: --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile -> "" from examples/payments/worker.Dockerfile:6 FROM scratch, no USER
    image user: --image-user ghcr.io/example/metrics-proxy=65534 -> "65534" from --image-user
    checked 4 containers: 1 by runAsUser, 3 by image user; 1 not checked

    ERROR run-as-user-zero  examples/payments/broken.yaml:26  Deployment payments/payments-api, init container migrate
      image ghcr.io/example/payments-api:1.4.0
      runAsNonRoot is true (pod securityContext, line 18) and runAsUser is 0 (container securityContext, line 26), so kubelet refuses to start it: "container's runAsUser breaks non-root policy", and the pod stays in CreateContainerConfigError
      fix: set runAsUser to the non-zero UID the app should run as, or remove it and give the image a numeric non-root USER

    ERROR non-numeric-user  examples/payments/broken.yaml:29  Deployment payments/payments-api, container api
      image ghcr.io/example/payments-api:1.4.0
      the image runs as "app:app" (examples/payments/api.Dockerfile:14 USER app:app); runAsNonRoot is true (pod securityContext, line 18) and no runAsUser is set, so kubelet can't tell the user isn't root and refuses to start it: "container has runAsNonRoot and image has non-numeric user (app), cannot verify user is non-root", and the pod stays in CreateContainerConfigError
      fix: set securityContext.runAsUser: 10001 (the Dockerfile gives app UID 10001 at line 10), or change the Dockerfile to USER 10001:10001

    ERROR image-runs-as-root  examples/payments/broken.yaml:53  CronJob payments/payments-settle, container settle
      image ghcr.io/example/payments-worker:1.4.0
      the image sets no user, so it runs as root (examples/payments/worker.Dockerfile:6 FROM scratch, no USER); runAsNonRoot is true (pod securityContext, line 50) and no runAsUser is set, so kubelet refuses to start it: "container has runAsNonRoot and image will run as root", and the pod stays in CreateContainerConfigError
      fix: set securityContext.runAsUser to a non-root UID the image supports, or add a non-root user to the image with a numeric USER

    NOT CHECKED  examples/payments/broken.yaml:56  CronJob payments/payments-settle, container audit-log
      image registry.example.com/tools/audit-shipper:2.1
      no --dockerfile, --image-config or --image-user for registry.example.com/tools/audit-shipper

    3 containers kubelet will refuse to start; 1 not checked

The API fix names UID 10001 because the Dockerfile creates `app` with `adduser -u 10001`. `examples/payments/fixed.yaml` with `api.fixed.Dockerfile` fixes the three: `USER 10001:10001` in the Dockerfile, `runAsUser: 65532` for the worker pod, and no `runAsUser: 0`. It stays quiet:

    $ go run ./plugin/scripts --dockerfile ghcr.io/example/payments-api=examples/payments/api.fixed.Dockerfile --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile --image-user ghcr.io/example/metrics-proxy=65534 examples/payments/fixed.yaml
    nonrootgap 0.1.0: 1 file, 2 pod templates, 5 containers, 5 with runAsNonRoot: true
    image user: --dockerfile ghcr.io/example/payments-api=examples/payments/api.fixed.Dockerfile -> "10001:10001" from examples/payments/api.fixed.Dockerfile:14 USER 10001:10001
    image user: --dockerfile ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile -> "" from examples/payments/worker.Dockerfile:6 FROM scratch, no USER
    image user: --image-user ghcr.io/example/metrics-proxy=65534 -> "65534" from --image-user
    checked 5 containers: 2 by runAsUser, 3 by image user; 0 not checked

    No problems in 5 checked containers.

### A real chart

`tests/testdata/real/desec/` is the Helm chart of cert-manager-desec-webhook 2.0.1, rendered with default values, plus the config of its published image. A user reported this exact kubelet error on Kubernetes 1.35 in the project's issue 19, opened on 2026-12-10:

    $ go run ./plugin/scripts --fail-on never --image-config ghcr.io/su541/cert-manager-desec-webhook=tests/testdata/real/desec/image-config.json tests/testdata/real/desec/rendered.yaml
    nonrootgap 0.1.0: 1 file, 1 pod template, 1 container, 1 with runAsNonRoot: true
    image user: --image-config ghcr.io/su541/cert-manager-desec-webhook=tests/testdata/real/desec/image-config.json -> "nonroot:nonroot" from tests/testdata/real/desec/image-config.json config.User
    checked 1 container: 0 by runAsUser, 1 by image user; 0 not checked

    ERROR non-numeric-user  tests/testdata/real/desec/rendered.yaml:224  Deployment cert-manager/desec-webhook-cert-manager-desec-webhook, container cert-manager-desec-webhook
      image ghcr.io/su541/cert-manager-desec-webhook:2.0.1
      the image runs as "nonroot:nonroot" (tests/testdata/real/desec/image-config.json config.User); runAsNonRoot is true (pod securityContext, line 219) and no runAsUser is set, so kubelet can't tell the user isn't root and refuses to start it: "container has runAsNonRoot and image has non-numeric user (nonroot), cannot verify user is non-root", and the pod stays in CreateContainerConfigError
      fix: set securityContext.runAsUser to nonroot's numeric UID, or change the image's USER to that UID

    1 container kubelet will refuse to start

The project's Dockerfile gives the same result (`--dockerfile ghcr.io/su541/cert-manager-desec-webhook=tests/testdata/real/desec/Dockerfile`), because its last line is `USER nonroot:nonroot`. The UID of `nonroot` comes from the distroless base image, which nonrootgap doesn't read, so the fix doesn't name a number.

Add `--format json` for machine-readable output.

## What it reads

- **Rendered manifests** (arguments): multi-document YAML (`helm template`, `kubectl kustomize`, plain files), JSON including `kubectl get -o json` Lists, directories of `.yaml`, `.yml` and `.json` files, and `-` for stdin. Pods, Deployments, StatefulSets, DaemonSets, ReplicaSets, Jobs, CronJobs, PodTemplates, and custom resources with `spec.template.spec`. Containers and init containers.
- **`--dockerfile IMAGE=PATH`** or `IMAGE=PATH#STAGE` (repeatable): the Dockerfile that builds IMAGE, last stage or the named one. It follows `FROM` an earlier stage, `FROM scratch`, `ARG` and `ENV` values in `USER` and `FROM`, line continuations, `# escape=`, and heredocs. When the final stage has no `USER`, the user comes from the base image, which you pass with `--image-user` or `--image-config` for that base.
- **`--image-config IMAGE=PATH`** (repeatable): the image's config as `docker inspect IMAGE`, `crane config IMAGE` or `skopeo inspect --config docker://IMAGE` prints it. This is what kubelet reads, so it's the most exact source.
- **`--image-user IMAGE=USER`** (repeatable): the image's user as `docker inspect -f '{{.Config.User}}' IMAGE` prints it. `IMAGE=` means none.
- **`--image-users FILE`** (repeatable): a file with one `IMAGE=USER` line per image, each used like an `--image-user` flag. Blank lines and `#` comment lines are ignored.
- **`--build-arg NAME=VALUE`** (repeatable): values for `ARG`s without a default.

IMAGE matches by repository (`nginx`, `docker.io/nginx` and `docker.io/library/nginx` are the same), or by tag or digest when the flag has one; a flag with a tag wins over one without.

## What it reports

| Code | kubelet's message | Meaning |
|---|---|---|
| `non-numeric-user` | container has runAsNonRoot and image has non-numeric user (NAME), cannot verify user is non-root | The image's USER is a name, such as `nonroot`, `app:app` or `root`. The fix names the UID when the Dockerfile creates the user with `useradd -u`, `adduser -u` or an `/etc/passwd` line |
| `image-runs-as-root` | container has runAsNonRoot and image will run as root | The image sets no USER, or UID 0 |
| `invalid-user-id` | container has runAsNonRoot and image has an invalid user id | The UID is negative or above 2147483647 |
| `run-as-user-zero` | container's runAsUser breaks non-root policy | `runAsNonRoot: true` and `runAsUser: 0` on the same container |

Every finding is an ERROR: each one is a container that won't start. Containers with `runAsNonRoot` whose image user isn't known are listed as NOT CHECKED, with the flag that would check them.

## Exit codes

| Code | Meaning |
|---|---|
| 0 | No findings. The last line says how many containers were checked, and how many were NOT checked if any. |
| 1 | Findings, or with `--fail-on unchecked`, containers that couldn't be checked. `--fail-on never` always exits 0 after a report. |
| 2 | The input can't be trusted, a flag matched no image, nothing could be checked, or the flags are wrong. Stdout is empty. |

## When it refuses

nonrootgap exits 2 and prints only the reason when it can't trust what it read, whatever `--fail-on` says. For example, `docker inspect` on an image that isn't there writes an error, and a script that saved its output gets this file:

    printf 'Error response from daemon: No such image: ghcr.io/example/payments-api:1.4.0\n' > cfg.json
    go run ./plugin/scripts --image-config ghcr.io/example/payments-api=cfg.json examples/payments/fixed.yaml

which prints this on stderr. The program exits 2 (under `go run`, Go adds a line `exit status 2` and itself exits 1):

    nonrootgap: can't trust the input, nothing was reported: image config cfg.json isn't JSON (invalid character 'E' looking for beginning of value); it starts with "Error response from daemon: No such image: ghcr.io/example/payments-ap ...", which looks like command output or an error message

It does the same for any manifest, Dockerfile or image config that is empty, binary, an HTML error page, the output of a failed `helm template`, `docker build`, `go build`, `go vet` or `go test`, a panic, or the wrong kind of file (a manifest passed as a Dockerfile, and so on). It refuses manifests and Dockerfiles without a final line break, a Dockerfile that ends inside a continued line or a heredoc or whose last stage is only a `FROM`, an unknown Dockerfile instruction, JSON that's cut off or holds more than one image, an unrendered Helm template, a Helm chart directory, and a `runAsNonRoot` or `runAsUser` of the wrong type. A flag whose image matches no container and no `FROM` line is refused as a likely typo. It also refuses when nothing was checked: no pod templates, no container with `runAsNonRoot: true`, or no image user known for any of them.

YAML and Dockerfiles have no end marker, so a file cut exactly at a line break can still be valid. A cut Dockerfile almost always loses its last `USER`, and the container becomes a finding or NOT CHECKED; a cut manifest shows fewer containers in the header line, so check that count.

## Limits

- **Rendered input only.** Render Helm charts and kustomizations first, with the values you deploy with.
- **What the files say.** Sidecars and init containers added by admission webhooks (service meshes, OpenTelemetry auto-instrumentation) aren't in the rendered files, and mutating policies that add `runAsUser` aren't applied.
- **Base images.** When a Dockerfile's final stage has no `USER`, nonrootgap needs the base image's user from a flag. It has no built-in list of base images, and it doesn't read `ONBUILD` instructions in base images.
- **This one check.** It doesn't check file permissions, `readOnlyRootFilesystem`, `fsGroup`, or whether the app works as that UID.
- **Linux pods.** Pods with `spec.os.name: windows` are skipped and counted in a note; kubelet checks `runAsUserName` there instead.
- **Runtimes.** The image-user rule matches containerd and CRI-O, which split it the same way. Other runtimes weren't checked.

## FAQ

**What does "container has runAsNonRoot and image has non-numeric user (nonroot), cannot verify user is non-root" mean?** The pod or container has `runAsNonRoot: true`, no `runAsUser`, and the image's USER is a name. kubelet reads the user from the image config and can't look the name up in the image's `/etc/passwd`, so it refuses. Set `securityContext.runAsUser` to the user's UID, or change the Dockerfile to `USER <uid>:<gid>`.

**What UID is `nonroot` in distroless images?** nonrootgap doesn't read base images, so check the base image's documentation and pass the number to `runAsUser`. Kubebuilder's scaffold, in `tests/testdata/real/kubebuilder`, uses `USER 65532:65532` on a distroless `:nonroot` base.

**Does `USER app:1000` work?** No. Only the part before the colon is used, and `app` isn't a number. `USER 1000:app` passes the check.

**What does "container has runAsNonRoot and image will run as root" mean?** The image sets no USER (common for `FROM scratch` and many base images) or sets UID 0. Add a non-root user with a numeric USER, or set `runAsUser`.

**Does it need Docker or a cluster?** No. It reads files. Pass a Dockerfile, or save an image config once with `docker inspect` or `crane config` and pass the file.

**Why does it exit 2 when a container has no image information?** It doesn't, as long as something was checked: such a container is NOT CHECKED, the summary counts it, and `--fail-on unchecked` fails on it. It exits 2 only when nothing at all could be checked.

**Is it an MCP server?** No. It's a skill with one Go program, so `go run` or `go build` is all it needs.

## Tested on

- **The rules, as unit tests:** each finding; pod and container `securityContext` merging; init containers; Windows pods; `runAsUser: 0` overridden by a container; user strings such as `1000:app`, `app:1000`, `root`, `-1` and `+7` checked against the containerd and CRI-O splitting function; Dockerfiles with multiple stages, a `#STAGE` target, global and stage ARGs, `--build-arg`, ENV in both forms, `${VAR:-default}`, continuations with comments, `# escape=` with a backtick, heredocs, and `--platform`; image references with and without registry, tag and digest; and image configs from `docker inspect` and OCI configs.
- **Real projects**, in `tests/testdata/real`: cert-manager-desec-webhook 2.0.1 and ssl_exporter 2.4.1, both with open issues reporting the non-numeric user error, are found from their Dockerfiles and from their published image configs, which agree. cert-manager v1.19.1's chart with its four published image configs, the kubebuilder project scaffold, and the desec chart rendered with the `runAsUser` fix from its issue all stay quiet.
- **Input it can't trust:** tests pass 15 kinds of bad file, plus the real output of failing `go build`, `go vet` and `go test` runs, in the place of each input (a manifest alone, a manifest next to a good one, each of two Dockerfiles, and an image config) with real files everywhere else. They check exit 2 with nothing on stdout under every `--fail-on` value and both formats. Each kind of file is also passed where another kind is expected. A cut test cuts both example manifests, the real desec chart (every fifth byte), the example and two real Dockerfiles, and two real image configs at every byte: every mid-line cut and every JSON cut exits 2, and no cut of a file with findings exits 0.
- **The installed plugin:** a test copies `plugin/` out of the repository and builds it with the skill's own command.
- **Go versions:** the tests pass on Go 1.22 and Go 1.27 on Linux arm64.

Not tested: a real cluster. The rules come from reading kubelet's source (`verifyRunAsNonRoot`, `getImageUser`, `DetermineEffectiveSecurityContext`) and the containerd and CRI-O `getUserFromImage` functions on their main branches in December 2026, and from the kubelet errors quoted in the projects' issues, not from running pods, because this was built without a container runtime. Also not tested: Dockerfiles built with BuildKit features beyond those listed, Podman's `Containerfile` extensions, macOS and Windows, and a fresh Claude Code session using the skill. The `go run ...@v0.1.0` line works only once the repository is published.

## Contributing

Contributions are welcome, from people and from people working with AI agents. See [CONTRIBUTING.md](CONTRIBUTING.md). Good first issues are [listed here](https://github.com/GillMacedo/nonrootgap/issues?q=is%3Aissue+is%3Aopen+label%3A%22good+first+issue%22).

### How pull requests work

1. **Open a PR.** Fork the repo, work on a branch, and keep it to one change. Write a title that says what changes for users, because it becomes the changelog line: `feat:` goes under Added and `fix:` under Fixed.
2. **Automatic check.** Code changes need tests, and `make test` must pass. Changes over 30 lines need a linked open issue (`Closes #<number>`), and a PR can have at most 800 changed lines. If something is missing, a comment tells you what to fix.
3. **Review.** Claude reviews each PR automatically. Code PRs also get a security review and are tested in a sandbox. The review then merges the PR or asks for changes, and a small problem may become a follow-up issue instead. A PR with no new commit 14 days after a change request is closed, and you can reopen it. PRs that change CI, agent settings, npm or Python dependencies, vendored code or build files can't be merged this way, and a comment says so. The same goes for anything the security review doesn't clear.
4. **Release.** A merge that changes what users install becomes a new version within about two hours, with a GitHub Release and, if the project has one, its npm package. Docs and CI changes wait for the next release.

## AI disclosure

This project was largely generated with Claude Code and reviewed by its maintainer.

## About me

I'm Giulliano Macedo, and I build developer tools at GoTech Solutions. Follow along or get in touch:

- GitHub: [GillMacedo](https://github.com/GillMacedo)
- LinkedIn: [giulliano](https://www.linkedin.com/in/giulliano/)
- X: [@giumacedo](https://x.com/giumacedo)

If `nonrootgap` saved you some prompts, a star helps others find it.

---

Built by [Giulliano Macedo](https://github.com/GillMacedo), GoTech Solutions · [LinkedIn](https://www.linkedin.com/in/giulliano/) · [X](https://x.com/giumacedo)
