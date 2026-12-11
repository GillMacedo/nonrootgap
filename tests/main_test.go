// Package tests runs nonrootgap as a binary, the way the skill does, on the
// examples, on real chart output and on input it must refuse.
package tests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

var (
	bin     string
	tmpRoot string
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "nonrootgap-tests")
	if err != nil {
		panic(err)
	}
	tmpRoot = dir
	bin = filepath.Join(dir, "nonrootgap")
	cmd := exec.Command("go", "build", "-o", bin, "./plugin/scripts")
	cmd.Dir = ".."
	if out, err := cmd.CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "building nonrootgap: %v\n%s", err, out)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type result struct {
	code           int
	stdout, stderr string
}

// runTool runs nonrootgap from the repository root.
func runTool(t *testing.T, args ...string) result {
	t.Helper()
	return runToolStdin(t, "", args...)
}

func runToolStdin(t *testing.T, stdin string, args ...string) result {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = ".."
	cmd.Stdin = bytes.NewReader([]byte(stdin))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code := 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return result{code, out.String(), errb.String()}
}

type jsonFinding struct {
	Severity, Code, File, Where, Image, ImageUser, Source, Message, Fix string
	Line                                                                int
}

type jsonReport struct {
	Version string
	Stats   struct {
		Files, Objects, PodTemplates, Containers, RunAsNonRoot int
		CheckedByRunAsUser, CheckedByImageUser, NotChecked     int
		WindowsSkipped                                         int
	}
	Images []struct {
		Flag, User, Source, Reason string
		Known                      bool
	}
	NotChecked []struct {
		File, Where, Image, Reason string
		Line                       int
	}
	Findings []jsonFinding
}

func runJSON(t *testing.T, args ...string) (jsonReport, result) {
	t.Helper()
	r := runTool(t, append([]string{"--format", "json"}, args...)...)
	var rep jsonReport
	if r.code == 0 || r.code == 1 {
		if err := json.Unmarshal([]byte(r.stdout), &rep); err != nil {
			t.Fatalf("bad JSON (%v):\n%s", err, r.stdout)
		}
	}
	return rep, r
}

// writeFile writes data to a new file in a test's temporary directory and
// returns its absolute path.
func writeFile(t *testing.T, name, data string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", p))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func codesOf(rep jsonReport) []string {
	var c []string
	for _, f := range rep.Findings {
		c = append(c, fmt.Sprintf("%s %d", f.Code, f.Line))
	}
	return c
}

const (
	brokenFile = "examples/payments/broken.yaml"
	fixedFile  = "examples/payments/fixed.yaml"
)

// brokenArgs and fixedArgs are the image flags the examples need.
var (
	brokenArgs = []string{"--dockerfile", "ghcr.io/example/payments-api=examples/payments/api.Dockerfile",
		"--dockerfile", "ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile",
		"--image-user", "ghcr.io/example/metrics-proxy=65534"}
	fixedArgs = []string{"--dockerfile", "ghcr.io/example/payments-api=examples/payments/api.fixed.Dockerfile",
		"--dockerfile", "ghcr.io/example/payments-worker=examples/payments/worker.Dockerfile",
		"--image-user", "ghcr.io/example/metrics-proxy=65534"}
)

func with(base []string, more ...string) []string {
	return append(append([]string{}, base...), more...)
}
