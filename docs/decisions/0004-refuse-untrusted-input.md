# 0004: Refuse input it can't trust, and never guess a user

**Decision:** nonrootgap exits 2 with nothing on stdout when any manifest, Dockerfile or image config is empty, isn't what it should be, looks cut off, or is command output; when a flag matches no image; and when the run checked nothing. A container whose image user isn't known is listed as NOT CHECKED, the summary counts it, and `--fail-on unchecked` fails on it.

**Why:** a failed `helm template > rendered.yaml`, a failed `docker inspect > cfg.json`, or a Dockerfile path pointing at the wrong file must not pass CI. Two earlier tools from this account passed their own tests and still reported a failed build as all clear.

**Limit:** YAML and Dockerfiles have no end marker, so a file cut exactly at a line break can still be valid and shorter. A cut Dockerfile almost always loses its final `USER` and the container becomes NOT CHECKED or a finding; a cut manifest shows fewer containers in the header. Image configs are JSON, so any cut is refused.
