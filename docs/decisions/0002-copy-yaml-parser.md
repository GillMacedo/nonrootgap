# 0002: Copy the YAML parser and keep line numbers

**Decision:** copy go.yaml.in/yaml/v2 v2.4.2 into `plugin/scripts` (Apache-2.0 and MIT, notices kept) and walk its node tree directly in `yamlnode.go`. This is the same copy keygap uses.

**Why:** the plugin is built from its `.go` files without a module, so it can't import the package. Walking nodes gives each value its line, so findings point at the container and the `securityContext` field. The v2 parser resolves booleans the way sigs.k8s.io/yaml does, which matters for `runAsNonRoot: yes`-style values.

**Alternatives:** decoding into maps (no line numbers), or a YAML subset parser (too easy to get wrong on real Helm output).
