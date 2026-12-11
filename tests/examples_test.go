package tests

import (
	"reflect"
	"strings"
	"testing"
)

func TestBrokenExample(t *testing.T) {
	rep, r := runJSON(t, with(brokenArgs, brokenFile)...)
	if r.code != 1 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	want := []string{"run-as-user-zero 26", "non-numeric-user 29", "image-runs-as-root 53"}
	if got := codesOf(rep); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v\nwant %v", got, want)
	}
	if rep.Stats.Containers != 5 || rep.Stats.RunAsNonRoot != 5 || rep.Stats.CheckedByRunAsUser != 1 || rep.Stats.CheckedByImageUser != 3 || rep.Stats.NotChecked != 1 {
		t.Errorf("stats %+v", rep.Stats)
	}
	if len(rep.NotChecked) != 1 || rep.NotChecked[0].Image != "registry.example.com/tools/audit-shipper:2.1" {
		t.Errorf("not checked: %+v", rep.NotChecked)
	}
	api := rep.Findings[1]
	if api.ImageUser != "app:app" || !strings.Contains(api.Fix, "runAsUser: 10001") || !strings.Contains(api.Fix, "USER 10001:10001") {
		t.Errorf("api finding: %+v", api)
	}
}

func TestFixedExampleIsQuiet(t *testing.T) {
	for _, failOn := range []string{"error", "unchecked", "never"} {
		r := runTool(t, with(fixedArgs, "--fail-on", failOn, fixedFile)...)
		if r.code != 0 || !strings.HasSuffix(r.stdout, "No problems in 5 checked containers.\n") {
			t.Fatalf("--fail-on %s: exit %d:\n%s%s", failOn, r.code, r.stdout, r.stderr)
		}
	}
}

func TestExitCodes(t *testing.T) {
	for failOn, want := range map[string]int{"error": 1, "unchecked": 1, "never": 0} {
		for _, format := range []string{"text", "json"} {
			if r := runTool(t, with(brokenArgs, "--fail-on", failOn, "--format", format, brokenFile)...); r.code != want {
				t.Errorf("--fail-on %s --format %s: exit %d, want %d", failOn, format, r.code, want)
			}
		}
	}
	// Fixed manifest, but no flag for one image: clean except one unchecked
	// container, which only --fail-on unchecked fails on. The text must
	// not read as all clear.
	args := with(fixedArgs[:4], "--image-user", "ghcr.io/example/metrics-proxy=65534")
	partial := strings.Replace(readFile(t, fixedFile), "            runAsUser: 65532\n", "", 1)
	p := writeFile(t, "partial.yaml", partial)
	for failOn, want := range map[string]int{"error": 1, "unchecked": 1, "never": 0} {
		r := runTool(t, with(args, "--fail-on", failOn, p)...)
		if r.code != want {
			t.Errorf("partial --fail-on %s: exit %d, want %d\n%s", failOn, r.code, want, r.stdout)
		}
	}
	// Remove the worker container's finding too: only the unchecked one is left.
	onlyUnchecked := strings.Replace(partial, "            - name: settle\n              image: ghcr.io/example/payments-worker:1.4.0\n              args: [\"settle\"]\n", "", 1)
	p = writeFile(t, "unchecked.yaml", onlyUnchecked)
	args = with(fixedArgs[:2], "--image-user", "ghcr.io/example/metrics-proxy=65534")
	for failOn, want := range map[string]int{"error": 0, "unchecked": 1, "never": 0} {
		r := runTool(t, with(args, "--fail-on", failOn, p)...)
		if r.code != want || !strings.Contains(r.stdout, "1 container NOT checked") || strings.Contains(r.stdout, "No problems in 4 checked containers.\n") {
			t.Errorf("unchecked --fail-on %s: exit %d, want %d\n%s%s", failOn, r.code, want, r.stdout, r.stderr)
		}
	}
}

func TestStdinAndDirectory(t *testing.T) {
	r := runToolStdin(t, readFile(t, brokenFile), with(brokenArgs, "--fail-on", "never", "-")...)
	if r.code != 0 || !strings.Contains(r.stdout, "3 containers kubelet will refuse to start; 1 not checked") || !strings.Contains(r.stdout, "stdin:29") {
		t.Errorf("stdin: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	if r := runToolStdin(t, "", with(brokenArgs, "-")...); r.code != 2 || r.stdout != "" || !strings.Contains(r.stderr, "stdin is empty") {
		t.Errorf("empty stdin: exit %d\n%s%s", r.code, r.stdout, r.stderr)
	}
	rep, r := runJSON(t, with(brokenArgs, "--fail-on", "never", "examples/payments")...)
	if r.code != 0 || rep.Stats.Files != 2 || len(rep.Findings) != 5 {
		t.Errorf("directory: exit %d %+v %v\n%s", r.code, rep.Stats, codesOf(rep), r.stderr)
	}
}
