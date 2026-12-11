# Changelog

All notable changes are documented here, in [Keep a Changelog](https://keepachangelog.com/en/1.1.0/) format. This project uses [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [0.1.0] - 2026-12-11

### Added
- `nonrootgap` CLI and the `checking-runasnonroot` skill: predict which containers kubelet will refuse to start because of `runAsNonRoot`, following kubelet's `verifyRunAsNonRoot` and the containerd and CRI-O `getUserFromImage` rules.
- Findings: `non-numeric-user`, `image-runs-as-root`, `invalid-user-id`, `run-as-user-zero`.
- Image users from `--dockerfile` (multi-stage, ARG, ENV, heredocs, `--build-arg`, `#STAGE`), `--image-config` (docker inspect, crane config, skopeo inspect --config) and `--image-user`.
- YAML, JSON and `kubectl get -o json` List input, directories and stdin; text and JSON output; `--fail-on error|unchecked|never`.
- Exit 2 with nothing on stdout for input it can't trust, a flag that matched no image, or a run that checked nothing.
