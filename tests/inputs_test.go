package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// garbage is text that real failed commands and fetches leave in a file.
var garbage = map[string]string{
	"empty":            "",
	"blank lines":      "\n\n  \n",
	"binary":           "\x00\x01\x02\xff\xfe garbage\n",
	"random text":      "hello world, this is not a manifest at all\n",
	"html 404":         "<!doctype html>\n<html lang=en>\n<title>404 Not Found</title>\n<h1>Not Found</h1>\n",
	"helm error":       "Error: execution error at (chart/templates/deployment.yaml:31:20): image.repository is required\n\nUse --debug flag to render out invalid YAML\n",
	"docker error":     "Error response from daemon: No such image: ghcr.io/example/payments-api:1.4.0\n",
	"buildkit error":   "ERROR: failed to solve: process \"/bin/sh -c go build -o /out/api ./cmd/api\" did not complete successfully: exit code: 1\n",
	"crane error":      "Error: fetching config: GET https://ghcr.io/v2/example/payments-api/manifests/1.4.0: UNAUTHORIZED: authentication required\n",
	"kubectl error":    "error: the server doesn't have a resource type \"deploymnets\"\n",
	"panic":            "panic: runtime error: invalid memory address or nil pointer dereference\n[signal SIGSEGV: segmentation violation code=0x1 addr=0x0 pc=0x4a2b3c]\n\ngoroutine 1 [running]:\nmain.main()\n\t/src/main.go:12 +0x1c\nexit status 2\n",
	"json error":       "{\"errors\":[{\"code\":\"UNAUTHORIZED\",\"message\":\"authentication required\"}]}\n",
	"unrendered":       "apiVersion: v1\nkind: Pod\nmetadata:\n  name: {{ .Values.name }}\n",
	"comments only":    "# Source: chart/templates/deployment.yaml\n---\n# nothing\n",
	"no final newline": "apiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec:\n  securityContext: {runAsNonRoot: true}\n  containers: [{name: c, image: ghcr.io/example/payments-api:1.4.0}]",
}

// side is one input nonrootgap reads; bad builds the arguments that put
// the given file in that place, with real files everywhere else.
type side struct {
	name string
	bad  func(p string) []string
}

var sides = []side{
	{"manifest", func(p string) []string { return with(brokenArgs, p) }},
	{"manifest next to a real one", func(p string) []string { return with(fixedArgs, fixedFile, p) }},
	{"api Dockerfile", func(p string) []string {
		return []string{"--dockerfile", "ghcr.io/example/payments-api=" + p, "--dockerfile", "ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile",
			"--image-user", "ghcr.io/example/metrics-proxy=65534", fixedFile}
	}},
	{"worker Dockerfile", func(p string) []string {
		return []string{"--dockerfile", "ghcr.io/example/payments-api=examples/payments/api.fixed.Dockerfile", "--dockerfile", "ghcr.io/example/payments-worker=" + p,
			"--image-user", "ghcr.io/example/metrics-proxy=65534", fixedFile}
	}},
	{"image config", func(p string) []string {
		return []string{"--image-config", "ghcr.io/su541/cert-manager-desec-webhook=" + p, real + "desec/rendered-runasuser.yaml", real + "desec/rendered.yaml"}
	}},
	{"image users file", func(p string) []string {
		return []string{"--dockerfile", "ghcr.io/example/payments-api=examples/payments/api.Dockerfile",
			"--dockerfile", "ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile",
			"--image-users", p, brokenFile}
	}},
}

func refused(t *testing.T, args []string) {
	t.Helper()
	for _, failOn := range []string{"error", "unchecked", "never"} {
		for _, format := range []string{"text", "json"} {
			a := with([]string{"--fail-on", failOn, "--format", format}, args...)
			r := runTool(t, a...)
			if r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "can't trust the input") {
				t.Fatalf("%v: exit %d\nstdout: %s\nstderr: %s", a, r.code, r.stdout, r.stderr)
			}
		}
	}
}

func TestRefusesGarbageOnEachSide(t *testing.T) {
	for _, sd := range sides {
		for name, data := range garbage {
			t.Run(sd.name+"/"+name, func(t *testing.T) {
				refused(t, sd.bad(writeFile(t, "input", data)))
			})
		}
	}
}

// TestRefusesWrongKindOfFile passes each real input where another kind is
// expected: a manifest as a Dockerfile, a Dockerfile as an image config,
// and so on.
func TestRefusesWrongKindOfFile(t *testing.T) {
	files := map[string]string{
		"manifest":     fixedFile,
		"Dockerfile":   "examples/payments/api.Dockerfile",
		"image config": real + "desec/image-config.json",
	}
	for _, sd := range sides {
		for kind, f := range files {
			if strings.HasPrefix(sd.name, "manifest") && kind == "manifest" || strings.HasSuffix(sd.name, "Dockerfile") && kind == "Dockerfile" || sd.name == "image config" && kind == "image config" {
				continue
			}
			t.Run(sd.name+"/"+kind, func(t *testing.T) {
				refused(t, sd.bad(filepath.Join("..", f)))
			})
		}
	}
}

// TestRefusesRealFailedOutput feeds each side what real failed go build,
// go vet and go test runs print.
func TestRefusesRealFailedOutput(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module bad\n\ngo 1.22\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() { undefinedCall() }\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "x_test.go"), []byte("package main\n\nimport \"testing\"\n\nfunc TestX(t *testing.T) { t.Fatal(\"boom\") }\n"), 0o644)
	outputs := map[string]string{}
	for _, args := range [][]string{{"build", "."}, {"vet", "."}} {
		cmd := exec.Command("go", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if err == nil {
			t.Fatalf("go %v succeeded", args)
		}
		outputs["go "+args[0]] = string(out)
	}
	os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"), 0o644)
	cmd := exec.Command("go", "test", ".")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("go test succeeded")
	}
	outputs["go test"] = string(out)
	for _, sd := range sides {
		for name, data := range outputs {
			t.Run(sd.name+"/"+name, func(t *testing.T) {
				refused(t, sd.bad(writeFile(t, "out", data)))
			})
		}
	}
}

func TestRefusesBadArgs(t *testing.T) {
	for _, args := range [][]string{
		{},
		with(brokenArgs, "--fail-on", "sometimes", brokenFile),
		with(brokenArgs, "--format", "xml", brokenFile),
		with(brokenArgs, "examples/no-such-file.yaml"),
		with(brokenArgs, "-", "-"),
		with(brokenArgs, "--dockerfile", "ghcr.io/example/x=examples/no-such.Dockerfile", brokenFile),
		with(brokenArgs, "--image-config", "ghcr.io/example/x=examples/no-such.json", brokenFile),
		// A flag that matches no image: likely a typo.
		with(brokenArgs, "--image-user", "ghcr.io/example/payments-ap=10", brokenFile),
		{"--dockerfile", "ghcr.io/example/payments-api=examples/payments/api.Dockerfile#nostage", "--dockerfile", "ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile", brokenFile},
	} {
		r := runTool(t, args...)
		if r.code != 2 || r.stdout != "" {
			t.Errorf("%v: exit %d\n%s", args, r.code, r.stdout)
		}
	}
}

// TestRefusesNothingToCheck covers inputs that are valid but leave nothing
// checked.
func TestRefusesNothingToCheck(t *testing.T) {
	noNonRoot := strings.ReplaceAll(readFile(t, fixedFile), "runAsNonRoot: true", "runAsNonRoot: false")
	for name, tc := range map[string]struct {
		data string
		args []string
	}{
		"no pod templates": {"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: c}\ndata: {a: b}\n", nil},
		"no runAsNonRoot":  {noNonRoot, nil},
		"no image users":   {strings.Replace(readFile(t, brokenFile), "runAsUser: 0", "allowPrivilegeEscalation: false", 1), nil},
	} {
		t.Run(name, func(t *testing.T) {
			p := writeFile(t, "input.yaml", tc.data)
			for _, failOn := range []string{"error", "unchecked", "never"} {
				r := runTool(t, with(tc.args, "--fail-on", failOn, p)...)
				if r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "nothing was checked") {
					t.Errorf("exit %d\n%s%s", r.code, r.stdout, r.stderr)
				}
			}
		})
	}
}

func TestRefusesHelmChartDir(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "chart", "templates"), 0o755)
	os.WriteFile(filepath.Join(dir, "chart", "Chart.yaml"), []byte("apiVersion: v2\nname: x\nversion: 0.1.0\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "chart", "templates", "d.yaml"), []byte(readFile(t, fixedFile)), 0o644)
	if r := runTool(t, with(fixedArgs, dir)...); r.code != 2 || !strings.Contains(r.stderr, "Helm chart") {
		t.Errorf("chart dir: exit %d %s", r.code, r.stderr)
	}
}
