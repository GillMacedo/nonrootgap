# Examples

`payments/` holds a made-up payments service, rendered the way `helm template` would print it. Names, registries and images are invented.

- `broken.yaml` with `api.Dockerfile` and `worker.Dockerfile` has three containers kubelet would refuse: an image with `USER app:app`, a `FROM scratch` image with no `USER`, and an init container with `runAsUser: 0`. One sidecar image has no user information and is reported as not checked.
- `fixed.yaml` with `api.fixed.Dockerfile` fixes one in the Dockerfile (`USER 10001:10001`), one in the manifest (`runAsUser: 65532`), and removes `runAsUser: 0`. It must stay quiet.

    make demo

Real projects are in `tests/testdata/real/`.
