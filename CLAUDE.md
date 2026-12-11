# nonrootgap

Claude Code skill and Go CLI that predicts which containers kubelet will refuse to start because of `runAsNonRoot`. It reads rendered Kubernetes manifests plus each image's user (from its Dockerfile, its image config JSON, or a flag) and applies kubelet's `verifyRunAsNonRoot` and the CRI runtimes' `getUserFromImage` rules.

## Architecture
`plugin/scripts/nonrootgap.go` holds the CLI, flags, exit codes and the text report. `plugin/scripts/load.go` lists and reads manifest files and refuses anything that isn't complete, rendered manifests (`readFile`, `toObjects`, `checkDocEnds`). `plugin/scripts/yamlnode.go` turns the copied YAML parser's nodes, and JSON, into `val` trees with line numbers. `plugin/scripts/dockerfile.go` parses Dockerfiles (`parseDockerfile`) and works out the final user of a stage (`resolveUser`, with ARG, ENV, stage inheritance and base images), plus UID hints for the fix text (`uidHints`). `plugin/scripts/images.go` normalizes image references (`parseRef`), reads image config JSON (`readImageConfig`) and `--image-users` files (`readUserFile`). `plugin/scripts/check.go` finds pod templates and applies the rule per container (`checkPod`, `checkContainer`, `userFromImage`). `plugin/scripts/yaml_*.go` is go.yaml.in/yaml/v2 copied in, so the plugin builds with no go.mod. `plugin/skills/checking-runasnonroot/SKILL.md` tells Claude how to use it. See `docs/architecture.md`.

## Commands
- `make test`: gofmt, vet and tests, including `tests/`, which run the built binary on the examples, on real projects and on bad input for every kind of file it reads
- `make lint`: plugin manifest validation (needs Claude Code)
- `make demo`: run on the examples and one real chart

## Conventions
- Standard library only, plus the copied YAML parser. Read files only: never connect to a cluster or registry, never run Docker, never write files.
- Any input it can't fully read or trust exits 2 with nothing on stdout, whatever `--fail-on` says. So does a run that checked nothing, and a flag that matched no image. Add a case to `garbage` or `sides` in `tests/inputs_test.go` for each new kind of input, and a cut case to `tests/cut_test.go`.
- Every rule follows kubelet or CRI runtime code. Link the source in the pull request and in `docs/architecture.md`.
- Never guess an image's user. Unknown means NOT CHECKED, and the summary must say so.
- Tests must not assume the machine they run on: build for the host, and read `runtime` for anything platform-specific.

## Do and don't
- Do run `make test` on Go 1.22 and on the current Go release before calling a change done.
- Don't add `go.mod` requirements: the installed plugin has no module.
- Don't print "No problems" without the count of containers not checked.
- Don't add test data with private names, credentials or Secret values.

## Definition of done
`make test` and `make lint` pass, README output matches a real run, and `ROADMAP.md` and docs are updated when relevant.
