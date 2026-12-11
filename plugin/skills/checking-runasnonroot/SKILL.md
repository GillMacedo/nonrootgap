---
name: checking-runasnonroot
description: Predicts which Kubernetes containers kubelet will refuse to start because of runAsNonRoot, from rendered manifests (helm template, kubectl kustomize, plain YAML or kubectl get -o json) plus each image's Dockerfile or image config (docker inspect, crane config, skopeo inspect --config). Finds an image USER that is a name such as nonroot, app or nonroot:nonroot ("image has non-numeric user, cannot verify user is non-root"), an image with no USER or UID 0 ("image will run as root"), and runAsUser 0 under runAsNonRoot ("runAsUser breaks non-root policy"). Use when a pod is stuck in CreateContainerConfigError with one of those messages, before turning on runAsNonRoot or the restricted Pod Security Standard, and when reviewing a Dockerfile USER change or a Helm values change to securityContext.
---

# Checking runAsNonRoot

nonrootgap applies kubelet's runAsNonRoot check (`verifyRunAsNonRoot`) offline. For each container whose effective `runAsNonRoot` is true: a `runAsUser` of 0 fails, any other `runAsUser` passes, and with no `runAsUser` the image's configured user must be a numeric, non-zero UID. A user name fails even when it isn't root, because kubelet reads only the image config, never `/etc/passwd`. It reads files only: no cluster, no registry, no Docker. It needs Go 1.22 or newer.

## Get the inputs

1. **Rendered manifests, never templates.** For Helm: `helm template RELEASE CHART -f values.yaml -n NAMESPACE > rendered.yaml`. For kustomize: `kubectl kustomize overlays/prod > rendered.yaml`. Check that the command exited 0.
2. **Each image's user**, for every image whose containers have `runAsNonRoot` and no `runAsUser`. The run header and the NOT CHECKED entries say which images need one. Pick, in this order:
   - `--image-config IMAGE=FILE`: the built image's config, the most exact source. Get it with `docker inspect IMAGE > cfg.json`, `crane config IMAGE > cfg.json` or `skopeo inspect --config docker://IMAGE > cfg.json`. Ask the user before pulling images or calling a registry.
   - `--dockerfile IMAGE=PATH` or `IMAGE=PATH#STAGE`: the Dockerfile that builds the image (last stage, or `STAGE`). If its final stage has no `USER`, the user comes from the base image: add `--image-user BASE=USER` or `--image-config BASE=FILE` for that base. Add `--build-arg NAME=VALUE` when `USER` or `FROM` uses an ARG without a default.
   - `--image-user IMAGE=USER`: the value of `docker inspect -f '{{.Config.User}}' IMAGE`; `IMAGE=` means no user set.
   - `--image-users FILE`: a file with one `IMAGE=USER` line per image, used when many images need a user. Blank lines and `#` comment lines are ignored; each line works like `--image-user`.
   IMAGE is matched by repository (`nginx` is `docker.io/library/nginx`), or by tag or digest when the flag has one. Never guess a user: an image you can't get a user for stays NOT CHECKED.

## Run it

Build it once, then run it:

    go build -o "${TMPDIR:-/tmp}/nonrootgap" $(ls "${CLAUDE_PLUGIN_ROOT}"/scripts/*.go | grep -v _test.go)
    "${TMPDIR:-/tmp}/nonrootgap" --dockerfile ghcr.io/acme/api=Dockerfile rendered.yaml

Add `--format json` for machine-readable output and `-` to read the manifest from stdin.

## Read the exit code first

- **0:** no findings. Read the last line: "No problems in N checked containers." means every container with runAsNonRoot was checked; "... N containers NOT checked" means some weren't, and the NOT CHECKED entries say why. `--fail-on unchecked` turns those into exit 1.
- **1:** findings (or, with `--fail-on unchecked`, containers not checked).
- **2:** nothing was reported. The message says why: an empty or cut-off file, command output or an error page instead of a manifest, Dockerfile or image config, an unrendered template, a flag that matched no image (often a typo), or nothing to check (no pod templates, no container with runAsNonRoot, or no image user known). Fix the input and run again. Never describe exit 2 as a clean result.

## Check each finding

- **ERROR `non-numeric-user`:** the image's USER is a name (`nonroot`, `app:app`, even `root`). Fix with `securityContext.runAsUser: <UID>` in the manifest or values, or a numeric `USER <UID>:<GID>` in the Dockerfile. The fix names the UID when the Dockerfile creates the user with `useradd -u`, `adduser -u` or an `/etc/passwd` line; otherwise find the UID, for example in the base image's documentation, and don't invent one.
- **ERROR `image-runs-as-root`:** the image sets no USER (common with `FROM scratch` and many base images) or a UID of 0.
- **ERROR `invalid-user-id`:** the UID is negative or above 2147483647.
- **ERROR `run-as-user-zero`:** `runAsNonRoot: true` with `runAsUser: 0`. One of the two is wrong.

## Report

1. Findings first: file and line, workload and container, the image and its user with where it came from, kubelet's message, and the fix.
2. Then the containers that weren't checked and what input would check them.
3. Say what wasn't covered: images changed by an admission webhook or injected sidecars (they aren't in the rendered files), Windows pods, `ONBUILD USER` in base images, and runtimes other than containerd and CRI-O if the user's nodes use one.

## Don't

Don't say pods will start because nonrootgap found nothing: it checks only this rule. Don't run it on Helm templates; render them first. Don't pass `--image-user` with a value you haven't read from the image or its Dockerfile.
