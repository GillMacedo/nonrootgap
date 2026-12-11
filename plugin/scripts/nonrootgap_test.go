package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func parseDF(t *testing.T, s string) *dockerfile {
	t.Helper()
	df, err := parseDockerfile("Dockerfile", []byte(s))
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, s)
	}
	return df
}

func noBases(string) (imageUser, bool) { return imageUser{}, false }

func TestResolveUser(t *testing.T) {
	for _, tc := range []struct {
		name, df, target string
		args             map[string]string
		bases            map[string]string
		known            bool
		user, reason     string
	}{
		{name: "last USER wins", df: "FROM alpine\nUSER 1\nUSER app\n", known: true, user: "app"},
		{name: "scratch without USER is root", df: "FROM golang AS b\nUSER 1000\nFROM scratch\nCOPY --from=b /x /x\n", known: true, user: ""},
		{name: "unknown base", df: "FROM alpine:3.22\nRUN true\n", reason: "base image alpine:3.22"},
		{name: "base from flag", df: "FROM alpine:3.22\nRUN true\n", bases: map[string]string{"alpine": "405"}, known: true, user: "405"},
		{name: "USER overrides unknown base", df: "FROM gcr.io/distroless/static:nonroot\nUSER 65532:65532\n", known: true, user: "65532:65532"},
		{name: "stage inherits USER", df: "FROM alpine AS base\nUSER 10001\nFROM base\nCOPY a b\n", known: true, user: "10001"},
		{name: "stage name is case-insensitive", df: "FROM alpine as Base\nUSER 7\nFROM BASE\nCOPY a b\n", known: true, user: "7"},
		{name: "target stage", df: "FROM alpine AS dev\nUSER root\nFROM alpine AS prod\nUSER 1\n", target: "dev", known: true, user: "root"},
		{name: "missing target", df: "FROM alpine\nUSER 1\n", target: "nope", reason: "no stage named"},
		{name: "ARG default", df: "FROM alpine\nARG UID=10001\nUSER ${UID}\n", known: true, user: "10001"},
		{name: "global ARG redeclared", df: "ARG UID=42\nFROM alpine\nARG UID\nUSER $UID\n", known: true, user: "42"},
		{name: "global ARG not redeclared is not in scope", df: "ARG UID=42\nFROM alpine\nUSER $UID\n", reason: "UID"},
		{name: "build-arg overrides", df: "FROM alpine\nARG UID=10001\nUSER $UID:$UID\n", args: map[string]string{"UID": "500"}, known: true, user: "500:500"},
		{name: "ARG without value", df: "FROM alpine\nARG UID\nUSER $UID\n", reason: "--build-arg"},
		{name: "ENV", df: "FROM alpine\nENV APP_UID=1654 OTHER=\"a b\"\nUSER $APP_UID\n", known: true, user: "1654"},
		{name: "legacy ENV", df: "FROM alpine\nENV APP_USER app\nUSER ${APP_USER}\n", known: true, user: "app"},
		{name: "ENV inherited by stage", df: "FROM alpine AS base\nENV U=9\nFROM base\nUSER $U\n", known: true, user: "9"},
		{name: "default word", df: "FROM alpine\nUSER ${NOPE:-1001}\n", known: true, user: "1001"},
		{name: "FROM from global ARG", df: "ARG BASE=scratch\nFROM ${BASE}\nCOPY a b\n", known: true, user: ""},
		{name: "FROM ARG unknown", df: "ARG BASE\nFROM $BASE\nCOPY a b\n", reason: "--build-arg"},
		{name: "continuation and comments", df: "FROM alpine\nRUN echo a \\\n# a comment\n  && echo b\nUSER \\\n  321\n", known: true, user: "321"},
		{name: "backtick escape", df: "# escape=`\nFROM alpine\nRUN echo a `\n  b\nUSER 5\n", known: true, user: "5"},
		{name: "heredoc body isn't read", df: "FROM alpine\nRUN <<EOF\nUSER root\nset -e\nEOF\nUSER 77\n", known: true, user: "77"},
		{name: "heredoc with dash", df: "FROM alpine\nCOPY <<-\"EOT\" /etc/x\n\tUSER nope\n\tEOT\nUSER 78\n", known: true, user: "78"},
		{name: "platform flag", df: "FROM --platform=$BUILDPLATFORM golang AS b\nRUN x\nFROM --platform=linux/amd64 scratch\nCOPY --from=b a b\n", known: true, user: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			df := parseDF(t, tc.df)
			bases := func(ref string) (imageUser, bool) {
				r := parseRef(ref)
				for k, v := range tc.bases {
					if parseRef(k).matches(r) {
						return imageUser{known: true, user: v, source: "flag"}, true
					}
				}
				return imageUser{}, false
			}
			args := tc.args
			if args == nil {
				args = map[string]string{}
			}
			u := df.resolveUser(tc.target, args, bases)
			if u.known != tc.known || u.known && u.user != tc.user {
				t.Fatalf("got known=%v user=%q reason=%q, want known=%v user=%q", u.known, u.user, u.reason, tc.known, tc.user)
			}
			if !tc.known && !strings.Contains(u.reason, tc.reason) {
				t.Fatalf("reason %q doesn't mention %q", u.reason, tc.reason)
			}
		})
	}
}

func TestBadDockerfiles(t *testing.T) {
	for name, s := range map[string]string{
		"empty":                    "",
		"blank":                    "\n\n  \n",
		"no newline":               "FROM alpine\nUSER 1",
		"no FROM":                  "RUN echo hi\n",
		"only ARG":                 "ARG X=1\n",
		"only comments":            "# nothing\n",
		"build error":              "ERROR: failed to solve: process \"/bin/sh -c go build\" did not complete successfully: exit code: 1\n",
		"go build output":          "# example.com/app\n./main.go:3:2: undefined: foo\n",
		"html":                     "<!doctype html>\n<html><body>404</body></html>\n",
		"json":                     "{\"config\": {\"User\": \"1\"}}\n",
		"yaml":                     "apiVersion: v1\nkind: Pod\n",
		"cut in continuation":      "FROM alpine\nRUN apk add \\\n",
		"unterminated heredoc":     "FROM alpine\nRUN <<EOF\necho hi\n",
		"last stage empty":         "FROM golang AS b\nRUN go build\nFROM scratch\n",
		"bad FROM":                 "FROM alpine AS\nRUN x\n",
		"bad escape":               "# escape=x\nFROM alpine\nRUN x\n",
		"binary":                   "FROM alpine\x00\nRUN x\n",
		"cut in instruction word":  "FROM alpine\nUS\n",
		"misspelled instruction":   "FROM alpine\nUSR 1\n",
		"instruction before FROM":  "RUN x\nFROM alpine\nRUN y\n",
		"cut inside FROM":          "FRO\n",
		"make output":              "make: *** [Makefile:12: image] Error 1\n",
		"docker daemon error":      "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n",
		"panic":                    "panic: runtime error: index out of range [1] with length 1\n",
		"cut after FROM, no stage": "FROM alpine\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseDockerfile("Dockerfile", []byte(s)); err == nil {
				t.Fatalf("accepted %q", s)
			} else if _, ok := err.(errUntrusted); !ok {
				t.Fatalf("error isn't errUntrusted: %v", err)
			}
		})
	}
}

// TestUserFromImage follows containerd's getUserFromImage and kubelet's
// getImageUser.
func TestUserFromImage(t *testing.T) {
	for _, tc := range []struct {
		in   string
		uid  int64
		name string
		nil_ bool
	}{
		{"", 0, "", true},
		{"1000", 1000, "", false},
		{"1000:1000", 1000, "", false},
		{"1000:app", 1000, "", false},
		{"0", 0, "", false},
		{"0:0", 0, "", false},
		{"root", 0, "root", true},
		{"nonroot:nonroot", 0, "nonroot", true},
		{"app:1000", 0, "app", true},
		{"-1", -1, "", false},
		{"+7", 7, "", false},
	} {
		uid, name := userFromImage(tc.in)
		if tc.nil_ != (uid == nil) || name != tc.name || uid != nil && *uid != tc.uid {
			t.Errorf("%q: got %v %q", tc.in, uid, name)
		}
	}
}

func TestParseRef(t *testing.T) {
	same := [][2]string{
		{"nginx", "docker.io/library/nginx:1.27"},
		{"docker.io/nginx", "nginx"},
		{"index.docker.io/library/nginx", "nginx:latest"},
		{"bitnami/redis", "docker.io/bitnami/redis:7"},
		{"ghcr.io/a/b", "ghcr.io/a/b@sha256:abc"},
		{"localhost:5000/app", "localhost:5000/app:dev"},
		{"ghcr.io/a/b:1.0", "ghcr.io/a/b:1.0"},
	}
	for _, p := range same {
		if !parseRef(p[0]).matches(parseRef(p[1])) {
			t.Errorf("%s should match %s", p[0], p[1])
		}
	}
	differ := [][2]string{
		{"ghcr.io/a/b:1.0", "ghcr.io/a/b:1.1"},
		{"ghcr.io/a/b", "ghcr.io/a/bc"},
		{"nginx", "ghcr.io/library/nginx"},
		{"ghcr.io/a/b@sha256:1", "ghcr.io/a/b@sha256:2"},
		{"localhost:5000/app", "localhost:5001/app"},
	}
	for _, p := range differ {
		if parseRef(p[0]).matches(parseRef(p[1])) {
			t.Errorf("%s shouldn't match %s", p[0], p[1])
		}
	}
}

func TestUIDHints(t *testing.T) {
	for _, tc := range []struct{ run, user, uid, gid string }{
		{"useradd -r -u 10001 -g app app", "app", "10001", ""},
		{"useradd --uid=1001 -m -s /bin/sh svc", "svc", "1001", ""},
		{"groupadd -g 2000 web && useradd -u 2000 -g web web", "web", "2000", "2000"},
		{"adduser -D -u 1000 -G app app", "app", "1000", ""},
		{"addgroup --gid 900 bot && adduser --disabled-password --gecos '' --uid 900 --gid 900 bot", "bot", "900", "900"},
		{"echo 'ssl:*:100:100::/:/x' > /tmp/passwd", "ssl", "100", ""},
		{"/usr/sbin/useradd -u 5 x", "x", "5", ""},
	} {
		df := parseDF(t, "FROM alpine\nRUN "+tc.run+"\nUSER "+tc.user+"\n")
		h, g := df.uidHints()
		if h[tc.user].uid != tc.uid {
			t.Errorf("%q: uid hint %+v, want %s", tc.run, h[tc.user], tc.uid)
		}
		if tc.gid != "" && g[tc.user] != tc.gid {
			t.Errorf("%q: gid hint %q, want %s", tc.run, g[tc.user], tc.gid)
		}
	}
	df := parseDF(t, "FROM alpine\nRUN useradd -m app\nUSER app\n")
	if h, _ := df.uidHints(); len(h) != 0 {
		t.Errorf("a user without -u got a hint: %+v", h)
	}
}

type out struct {
	Stats     stats
	Findings  []finding
	Unchecked []unchecked `json:"notChecked"`
}

func runIn(t *testing.T, manifest string, args ...string) (int, out, string) {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "m.yaml")
	if err := os.WriteFile(p, []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	var so, se bytes.Buffer
	code := run(append(append([]string{"--format", "json"}, args...), p), nil, &so, &se)
	var o out
	if code != 2 {
		if err := json.Unmarshal(so.Bytes(), &o); err != nil {
			t.Fatalf("bad json: %v\n%s", err, so.String())
		}
	} else if so.Len() != 0 {
		t.Fatalf("exit 2 with stdout: %s", so.String())
	}
	return code, o, se.String()
}

const podTmpl = `apiVersion: v1
kind: Pod
metadata:
  name: p
spec:
  POD
  containers:
    - name: c
      image: example.com/app:1
      CTR
`

func pod(podSC, ctrSC string) string {
	s := strings.Replace(podTmpl, "POD", podSC, 1)
	return strings.Replace(s, "CTR", ctrSC, 1)
}

func TestRules(t *testing.T) {
	for _, tc := range []struct {
		name, podSC, ctrSC, user string
		code                     int
		finding                  string
	}{
		{"name user", "securityContext: {runAsNonRoot: true}", "", "app", 1, "non-numeric-user"},
		{"root by name is non-numeric", "securityContext: {runAsNonRoot: true}", "", "root", 1, "non-numeric-user"},
		{"no user", "securityContext: {runAsNonRoot: true}", "", "", 1, "image-runs-as-root"},
		{"uid 0", "securityContext: {runAsNonRoot: true}", "", "0:0", 1, "image-runs-as-root"},
		{"negative uid", "securityContext: {runAsNonRoot: true}", "", "-5", 1, "invalid-user-id"},
		{"huge uid", "securityContext: {runAsNonRoot: true}", "", "4294967294", 1, "invalid-user-id"},
		{"numeric ok", "securityContext: {runAsNonRoot: true}", "", "65532:65532", 0, ""},
		{"numeric with group name ok", "securityContext: {runAsNonRoot: true}", "", "1000:app", 0, ""},
		{"pod runAsUser fixes name", "securityContext: {runAsNonRoot: true, runAsUser: 1000}", "", "app", 0, ""},
		{"container runAsUser fixes name", "securityContext: {runAsNonRoot: true}", "securityContext: {runAsUser: 1000}", "app", 0, ""},
		{"runAsUser 0", "securityContext: {runAsNonRoot: true}", "securityContext: {runAsUser: 0}", "1000", 1, "run-as-user-zero"},
		{"container overrides pod runAsUser 0", "securityContext: {runAsNonRoot: true, runAsUser: 0}", "securityContext: {runAsUser: 5}", "", 0, ""},
		{"container runAsNonRoot on", "", "securityContext: {runAsNonRoot: true}", "app", 1, "non-numeric-user"},
		{"container runAsNonRoot off overrides pod", "securityContext: {runAsNonRoot: true}", "securityContext: {runAsNonRoot: false}", "app", 2, ""},
		{"runAsNonRoot off everywhere", "securityContext: {runAsUser: 0}", "", "app", 2, ""},
		{"runAsNonRoot null", "securityContext: {runAsNonRoot: null}", "", "app", 2, ""},
		{"runAsNonRoot string", "securityContext: {runAsNonRoot: \"true\"}", "", "app", 2, ""},
		{"runAsUser string", "securityContext: {runAsNonRoot: true, runAsUser: abc}", "", "app", 2, ""},
		{"runAsUser float", "securityContext: {runAsNonRoot: true, runAsUser: 1.5}", "", "app", 2, ""},
		{"windows pod skipped", "os: {name: windows}\n  securityContext: {runAsNonRoot: true}", "", "app", 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, o, stderr := runIn(t, pod(tc.podSC, tc.ctrSC), "--image-user", "example.com/app="+tc.user)
			if code != tc.code {
				t.Fatalf("exit %d, want %d; stderr %s; %+v", code, tc.code, stderr, o)
			}
			got := ""
			if len(o.Findings) > 0 {
				got = o.Findings[0].Code
			}
			if got != tc.finding || len(o.Findings) > 1 {
				t.Fatalf("findings %+v, want %q", o.Findings, tc.finding)
			}
		})
	}
}

func TestInitContainersAndUnchecked(t *testing.T) {
	m := `apiVersion: apps/v1
kind: Deployment
metadata: {name: d}
spec:
  template:
    spec:
      securityContext: {runAsNonRoot: true}
      initContainers:
        - {name: i, image: "example.com/init:1"}
      containers:
        - {name: a, image: "example.com/app:1"}
        - {name: b, image: "other.example.com/x:2"}
`
	code, o, _ := runIn(t, m, "--image-user", "example.com/init=nobody", "--image-user", "example.com/app=10")
	if code != 1 || len(o.Findings) != 1 || o.Findings[0].Code != "non-numeric-user" || !strings.Contains(o.Findings[0].Where, "init container i") {
		t.Fatalf("exit %d %+v", code, o)
	}
	if o.Stats.NotChecked != 1 || len(o.Unchecked) != 1 || o.Unchecked[0].Image != "other.example.com/x:2" {
		t.Fatalf("unchecked: %+v", o)
	}
	// --fail-on unchecked fails when only unchecked containers remain.
	code, _, _ = runIn(t, m, "--fail-on", "unchecked", "--image-user", "example.com/init=7", "--image-user", "example.com/app=10")
	if code != 1 {
		t.Fatalf("--fail-on unchecked: exit %d", code)
	}
	code, _, _ = runIn(t, m, "--image-user", "example.com/init=7", "--image-user", "example.com/app=10")
	if code != 0 {
		t.Fatalf("default --fail-on with unchecked only: exit %d", code)
	}
	code, _, _ = runIn(t, m, "--fail-on", "never", "--image-user", "example.com/init=nobody", "--image-user", "example.com/app=10")
	if code != 0 {
		t.Fatalf("--fail-on never: exit %d", code)
	}
}

func TestFlagPrecedenceAndUnused(t *testing.T) {
	m := pod("securityContext: {runAsNonRoot: true}", "")
	// A tag-specific flag beats a repository flag, in any order.
	for _, args := range [][]string{
		{"--image-user", "example.com/app:1=app", "--image-user", "example.com/app=10"},
		{"--image-user", "example.com/app=10", "--image-user", "example.com/app:1=app"},
	} {
		code, o, _ := runIn(t, m, args...)
		if code != 1 || len(o.Findings) != 1 {
			t.Fatalf("%v: exit %d %+v", args, code, o)
		}
	}
	// A flag that matches nothing is refused, so a typo can't hide a container.
	code, _, stderr := runIn(t, m, "--image-user", "example.com/app=10", "--image-user", "example.com/ap=app")
	if code != 2 || !strings.Contains(stderr, "matched no container") {
		t.Fatalf("unused flag: exit %d %s", code, stderr)
	}
	// A flag for an image whose containers all set runAsUser still counts as used.
	m2 := pod("securityContext: {runAsNonRoot: true, runAsUser: 5}", "")
	if code, _, stderr := runIn(t, m2, "--image-user", "example.com/app=app"); code != 0 {
		t.Fatalf("runAsUser container: exit %d %s", code, stderr)
	}
	for _, bad := range [][]string{{"--image-user", "noequals"}, {"--image-user", "=x"}, {"--build-arg", "x"}, {"--dockerfile", "a="}, {"--image-user", "a=b c"}} {
		if code, _, _ := runIn(t, m, bad...); code != 2 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}

func TestImageUsersFile(t *testing.T) {
	m := pod("securityContext: {runAsNonRoot: true}", "")
	write := func(data string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "users")
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Lines are used like --image-user: blank lines, # comments and CRLF are fine.
	p := write("# image users\r\n\r\n  example.com/app=app  \r\n")
	if code, o, stderr := runIn(t, m, "--image-users", p); code != 1 || len(o.Findings) != 1 || o.Findings[0].Code != "non-numeric-user" {
		t.Fatalf("file user: exit %d %+v %s", code, o.Findings, stderr)
	}
	if code, _, stderr := runIn(t, m, "--image-users", write("example.com/app=65532\n")); code != 0 || stderr != "" {
		t.Fatalf("numeric user: exit %d %s", code, stderr)
	}
	if code, o, stderr := runIn(t, m, "--image-users", write("example.com/app=\n")); code != 1 || len(o.Findings) != 1 || o.Findings[0].Code != "image-runs-as-root" {
		t.Fatalf("empty user: exit %d %+v %s", code, o.Findings, stderr)
	}
	for name, tc := range map[string]struct {
		data string
		args []string
	}{
		"no equals":        {data: "example.com/app\n"},
		"no image":         {data: "=app\n"},
		"no entries":       {data: "# example.com/app=app\n"},
		"empty":            {data: ""},
		"blank":            {data: "\n\n  \n"},
		"no final newline": {data: "example.com/app=app"},
		"image with space": {data: "exa mple.com/app=app\n"},
		"user with space":  {data: "example.com/app=app users\n"},
		"binary":           {data: "example.com/app=app\x00\n"},
		"missing file":     {args: []string{"--image-users", filepath.Join(t.TempDir(), "no-such")}},
	} {
		t.Run(name, func(t *testing.T) {
			args := tc.args
			if args == nil {
				args = []string{"--image-users", write(tc.data)}
			}
			if code, _, stderr := runIn(t, m, args...); code != 2 || stderr == "" {
				t.Fatalf("exit %d %s", code, stderr)
			}
		})
	}
}

func TestImageConfigForms(t *testing.T) {
	m := pod("securityContext: {runAsNonRoot: true}", "")
	for name, tc := range map[string]struct {
		json string
		code int
	}{
		"docker inspect":         {`[{"Id":"sha256:1","Config":{"User":"app","Env":["A=1"]},"Os":"linux"}]`, 1},
		"docker inspect no user": {`[{"Id":"sha256:1","Config":{"Env":["A=1"]},"Os":"linux"}]`, 1},
		"crane config":           {`{"architecture":"amd64","os":"linux","config":{"User":"65532"}}`, 0},
		"config null":            {`{"architecture":"amd64","os":"linux","config":null}`, 1},
		"empty user":             {`{"os":"linux","config":{"User":""}}`, 1},
		"two images":             {`[{"Config":{"User":"1"}},{"Config":{"User":"2"}}]`, 2},
		"empty list":             {`[]`, 2},
		"no config":              {`{"os":"linux"}`, 2},
		"user not string":        {`{"config":{"User":5}}`, 2},
		"windows":                {`{"os":"windows","config":{"User":"ContainerUser"}}`, 2},
		"two values":             {`{"config":{"User":"1"}} {"config":{"User":"2"}}`, 2},
		"cut":                    {`{"config":{"User":"65`, 2},
		"error text":             {"Error: No such image: example.com/app:1", 2},
		"empty":                  {"", 2},
		"image manifest":         {`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.manifest.v1+json","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:ab","size":1},"layers":[]}`, 2},
		"manifest list":          {`{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[]}`, 2},
	} {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "c.json")
			os.WriteFile(p, []byte(tc.json), 0o644)
			code, _, stderr := runIn(t, m, "--image-config", "example.com/app="+p)
			if code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, stderr)
			}
		})
	}
}

func TestDockerfileStageFlag(t *testing.T) {
	df := filepath.Join(t.TempDir(), "Dockerfile")
	os.WriteFile(df, []byte("FROM alpine AS dev\nUSER root\nFROM scratch AS prod\nCOPY a /a\nUSER 10001\n"), 0o644)
	m := pod("securityContext: {runAsNonRoot: true}", "")
	for target, want := range map[string]int{"": 0, "#prod": 0, "#dev": 1, "#PROD": 0} {
		code, o, stderr := runIn(t, m, "--dockerfile", "example.com/app="+df+target)
		if code != want {
			t.Errorf("%q: exit %d, want %d %+v %s", target, code, want, o.Findings, stderr)
		}
	}
	if code, _, _ := runIn(t, m, "--dockerfile", "example.com/app="+df+"#qa"); code != 2 {
		t.Errorf("missing stage: exit %d", code)
	}
}

func TestFlagsAfterFiles(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "m.yaml")
	os.WriteFile(p, []byte(pod("securityContext: {runAsNonRoot: true}", "")), 0o644)
	var so, se bytes.Buffer
	if code := run([]string{p, "--image-user", "example.com/app=app", "--fail-on", "never"}, nil, &so, &se); code != 0 || !strings.Contains(so.String(), "non-numeric-user") {
		t.Fatalf("exit %d\n%s%s", code, so.String(), se.String())
	}
}
