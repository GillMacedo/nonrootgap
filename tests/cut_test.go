package tests

import (
	"strings"
	"testing"
)

// cutCase cuts one input file at every step bytes and runs nonrootgap with
// the cut file in its place and real files everywhere else.
type cutCase struct {
	name   string
	file   string
	step   int
	args   func(p string) []string
	broken bool // the whole file gives findings
}

var onePod = func(image string) string {
	return "apiVersion: v1\nkind: Pod\nmetadata: {name: p}\nspec:\n  securityContext: {runAsNonRoot: true}\n  containers:\n    - name: c\n      image: " + image + "\n"
}

func cutCases(t *testing.T) []cutCase {
	apiPod := writeFile(t, "api.yaml", onePod("ghcr.io/example/payments-api:1.4.0"))
	return []cutCase{
		{"broken manifest", brokenFile, 1, func(p string) []string { return with(brokenArgs, p) }, true},
		{"fixed manifest", fixedFile, 1, func(p string) []string { return with(fixedArgs, p) }, false},
		{"real desec chart", real + "desec/rendered.yaml", 5, func(p string) []string {
			return []string{"--dockerfile", "ghcr.io/su541/cert-manager-desec-webhook=" + real + "desec/Dockerfile", p}
		}, true},
		{"api Dockerfile", "examples/payments/api.Dockerfile", 1, func(p string) []string {
			return []string{"--dockerfile", "ghcr.io/example/payments-api=" + p, apiPod}
		}, true},
		{"real desec Dockerfile", real + "desec/Dockerfile", 1, func(p string) []string {
			return []string{"--dockerfile", "ghcr.io/su541/cert-manager-desec-webhook=" + p, real + "desec/rendered.yaml"}
		}, true},
		{"real ssl_exporter Dockerfile", real + "ssl-exporter/Dockerfile", 1, func(p string) []string {
			return []string{"--dockerfile", "ribbybibby/ssl-exporter=" + p, real + "ssl-exporter/deployment.yaml"}
		}, true},
		{"real desec image config", real + "desec/image-config.json", 1, func(p string) []string {
			return []string{"--image-config", "ghcr.io/su541/cert-manager-desec-webhook=" + p, real + "desec/rendered.yaml"}
		}, true},
		{"real cert-manager image config", real + "cert-manager/webhook.json", 1, func(p string) []string {
			args := []string{"--image-config", "quay.io/jetstack/cert-manager-webhook=" + p}
			for _, c := range []string{"cainjector", "controller", "startupapicheck"} {
				args = append(args, "--image-config", "quay.io/jetstack/cert-manager-"+c+"="+real+"cert-manager/"+c+".json")
			}
			return append(args, real+"cert-manager/rendered.yaml")
		}, false},
		{"image users file", "tests/testdata/image-users.txt", 1, func(p string) []string {
			return []string{"--image-users", p, real + "desec/rendered.yaml"}
		}, true},
	}
}

// TestCutFiles cuts manifests, Dockerfiles, image configs and image user
// files. A cut in the middle of a line must always exit 2. A cut at a line
// break can leave a valid, shorter file; then, for a file that has findings
// when whole, the cut must never exit 0 under --fail-on unchecked: it either
// still finds the problem, can't check the container, or refuses. Image
// configs are JSON, so every cut must exit 2.
func TestCutFiles(t *testing.T) {
	for _, tc := range cutCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			data := readFile(t, tc.file)
			full := runTool(t, with([]string{"--fail-on", "unchecked"}, tc.args(tc.file)...)...)
			if tc.broken && full.code != 1 || !tc.broken && full.code != 0 {
				t.Fatalf("whole file: exit %d\n%s%s", full.code, full.stdout, full.stderr)
			}
			isJSON := strings.HasSuffix(tc.file, ".json")
			midLine, lineCuts, lineClean := 0, 0, 0
			for n := 1; n < len(data); n += tc.step {
				cut := data[:n]
				p := writeFile(t, "cut", cut)
				r := runTool(t, with([]string{"--fail-on", "unchecked"}, tc.args(p)...)...)
				if isJSON || !strings.HasSuffix(cut, "\n") {
					midLine++
					if r.code != 2 || r.stdout != "" {
						t.Fatalf("cut at byte %d: exit %d\n%s", n, r.code, r.stdout)
					}
					continue
				}
				lineCuts++
				if r.code == 0 {
					lineClean++
					if tc.broken {
						t.Fatalf("cut at byte %d of a file with findings exits 0:\n%s\n--- cut file ends:\n%s", n, r.stdout, cut[max(0, len(cut)-200):])
					}
				}
			}
			t.Logf("%d mid-line cuts (all exit 2), %d cuts at a line break, %d of them clean", midLine, lineCuts, lineClean)
		})
	}
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
