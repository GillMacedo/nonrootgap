# Architecture

nonrootgap is one Go program in `plugin/scripts`, built from the `.go` files alone so the installed plugin needs no module.

## Flow
1. **Image users** (`nonrootgap.go`, `dockerfile.go`, `images.go`). Each `--dockerfile`, `--image-config`, `--image-user` and `--image-users` flag becomes a source keyed by a normalized image reference (`parseRef`: `nginx` is `docker.io/library/nginx`). `parseDockerfile` reads parser directives, joins continued lines, skips heredoc bodies and refuses unknown instructions, files cut inside a continuation or heredoc, files without a final newline, and a last stage with nothing after `FROM`. `readUserFile` reads the IMAGE=USER lines of `--image-users` files, skipping blank and `#` lines, and refuses a line without IMAGE=USER, a file with no entries, or a missing final newline. `readImageConfig` accepts `docker inspect` (a one-item list with `Config`), and OCI configs from `crane config` or `skopeo inspect --config` (`config`), and refuses anything else.
2. **Manifests** (`load.go`, `yamlnode.go`). `listFiles` expands directories and refuses Helm chart directories. `readFile` refuses empty, non-UTF-8 and NUL-holding files, files without a final newline, files ending in a `securityContext:`-style key with no value, and documents that aren't Kubernetes objects. YAML is parsed with the copied go-yaml v2 parser, keeping line numbers.
3. **Check** (`check.go`). `podTemplates` finds pod specs in built-in workloads and in custom resources at `spec.template.spec` or `spec.jobTemplate.spec.template.spec`. `checkContainer` merges pod and container `securityContext` field by field, skips containers without an effective `runAsNonRoot: true`, then applies the rule. When the image's user is needed, `lookup` picks the flag for that image (a tag or digest beats a repository) and, for a Dockerfile, `resolveUser` walks the target stage: base image (`scratch`, an earlier stage, or a flag), then `ARG`, `ENV` and `USER` in order, with `${VAR}`, `${VAR:-x}` and `${VAR:+x}` expansion. Anything it can't resolve leaves the container NOT CHECKED with a reason.
4. **Report** (`nonrootgap.go`). Findings sort by file and line. Text or JSON goes to stdout; exit 1 on findings, or on unchecked containers with `--fail-on unchecked`. Any `errUntrusted`, a flag that matched no image, or a run that checked nothing exits 2 with only a message on stderr.

## Kubernetes behavior it follows
From the source on the main branches in December 2026:
- `pkg/kubelet/kuberuntime/security_context_others.go`, `verifyRunAsNonRoot` (Kubernetes): nothing happens unless the effective `runAsNonRoot` is true; a `runAsUser` of 0 fails with "container's runAsUser breaks non-root policy" and any other `runAsUser` passes; otherwise a user name fails with "image has non-numeric user (%s), cannot verify user is non-root", UID 0 fails with "image will run as root", and a UID outside 0 to 2147483647 fails as invalid.
- `pkg/kubelet/kuberuntime/helpers.go`, `getImageUser` (Kubernetes): when the runtime reports neither a UID nor a user name, kubelet treats the image as UID 0.
- `pkg/securitycontext/util.go`, `DetermineEffectiveSecurityContext` (Kubernetes): container fields override pod fields one by one.
- `internal/cri/server/images/image_status.go`, `getUserFromImage` (containerd) and `server/image_status.go`, `getUserFromImage` (CRI-O): an empty User gives neither; otherwise the part before `:` is a UID if it parses as an integer and a user name if not. So `1000:app` passes and `app:1000` fails.

Dockerfile semantics follow the Dockerfile reference: `USER` and `FROM` expand variables, an `ARG` before the first `FROM` is in scope in a stage only when the stage declares it again, `ENV` and `USER` carry into stages built `FROM` an earlier stage, and a stage without `USER` keeps its base image's user.

## Decisions
See `docs/decisions/`.
