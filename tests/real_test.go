package tests

import (
	"strings"
	"testing"
)

const real = "tests/testdata/real/"

// TestRealBroken runs nonrootgap on two public projects whose users hit
// kubelet's runAsNonRoot error (see testdata/real/README.md), from the
// Dockerfile and from the published image's config.
func TestRealBroken(t *testing.T) {
	for _, tc := range []struct {
		name     string
		args     []string
		user     string
		fix      string
		kubelet  string
		manifest string
	}{
		{"desec Dockerfile", []string{"--dockerfile", "ghcr.io/su541/cert-manager-desec-webhook=" + real + "desec/Dockerfile"}, "nonroot:nonroot", "nonroot's numeric UID", "non-numeric user (nonroot)", real + "desec/rendered.yaml"},
		{"desec image config", []string{"--image-config", "ghcr.io/su541/cert-manager-desec-webhook:2.0.1=" + real + "desec/image-config.json"}, "nonroot:nonroot", "nonroot's numeric UID", "non-numeric user (nonroot)", real + "desec/rendered.yaml"},
		{"ssl_exporter Dockerfile", []string{"--dockerfile", "ribbybibby/ssl-exporter=" + real + "ssl-exporter/Dockerfile"}, "ssl:ssl", "runAsUser: 100 ", "non-numeric user (ssl)", real + "ssl-exporter/deployment.yaml"},
		{"ssl_exporter image config", []string{"--image-config", "docker.io/ribbybibby/ssl-exporter=" + real + "ssl-exporter/image-config.json"}, "ssl:ssl", "ssl's numeric UID", "non-numeric user (ssl)", real + "ssl-exporter/deployment.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rep, r := runJSON(t, with(tc.args, tc.manifest)...)
			if r.code != 1 || len(rep.Findings) != 1 {
				t.Fatalf("exit %d, %v\n%s", r.code, codesOf(rep), r.stderr)
			}
			f := rep.Findings[0]
			if f.Code != "non-numeric-user" || f.ImageUser != tc.user || !strings.Contains(f.Fix, tc.fix) || !strings.Contains(f.Message, tc.kubelet) {
				t.Errorf("%+v", f)
			}
		})
	}
}

// TestRealHealthy runs on projects that work with runAsNonRoot. They must
// stay quiet.
func TestRealHealthy(t *testing.T) {
	cm := []string{}
	for _, c := range []string{"cainjector", "controller", "webhook", "startupapicheck"} {
		cm = append(cm, "--image-config", "quay.io/jetstack/cert-manager-"+c+"="+real+"cert-manager/"+c+".json")
	}
	for _, tc := range []struct {
		name    string
		args    []string
		checked int
	}{
		{"cert-manager v1.19.1", with(cm, real+"cert-manager/rendered.yaml"), 4},
		{"kubebuilder scaffold", []string{"--dockerfile", "controller=" + real + "kubebuilder/Dockerfile", real + "kubebuilder/manager.yaml"}, 1},
		{"desec with runAsUser set", []string{"--dockerfile", "ghcr.io/su541/cert-manager-desec-webhook=" + real + "desec/Dockerfile", real + "desec/rendered-runasuser.yaml"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, failOn := range []string{"error", "unchecked"} {
				rep, r := runJSON(t, with(tc.args, "--fail-on", failOn)...)
				n := rep.Stats.CheckedByImageUser + rep.Stats.CheckedByRunAsUser
				if r.code != 0 || len(rep.Findings) != 0 || n != tc.checked || rep.Stats.NotChecked != 0 {
					t.Fatalf("exit %d, %v, %+v\n%s", r.code, codesOf(rep), rep.Stats, r.stderr)
				}
			}
		})
	}
}
