# Roadmap

## Done in 0.1.0
- kubelet's runAsNonRoot check for containers and init containers, with pod and container securityContext merged the way kubelet does.
- Image users from Dockerfiles (multi-stage, ARG, ENV, `--build-arg`, heredocs, `# escape`), from `docker inspect`, `crane config` and `skopeo inspect --config` output, and from `--image-user`.
- UID hints in the fix from `useradd`, `adduser`, `groupadd`, `addgroup` and `/etc/passwd` lines.

## Next
- Read a `docker buildx bake` or `skaffold.yaml` file to map images to Dockerfiles without one flag per image.
- A GitHub Actions example that renders a chart, builds images and runs nonrootgap on pull requests.
- Report `readOnlyRootFilesystem` and `fsGroup` interactions only if they can be checked from files with the same certainty.
- Windows pods (`runAsUserName`), which kubelet checks with different rules.

## Not planned
- Pulling images or calling registries. Save the config with `crane config` or `docker inspect` and pass the file.
- Rendering Helm charts or kustomizations itself; use `helm template` and `kubectl kustomize`.
- Guessing the user of well-known base images from a built-in list.
