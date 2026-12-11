// Command nonrootgap predicts which containers kubelet will refuse to start
// because of runAsNonRoot. It reads rendered Kubernetes manifests plus each
// image's user, from its Dockerfile or from its image config, and applies
// kubelet's check: with runAsNonRoot true and no runAsUser, the image's user
// must be a numeric, non-zero UID.
//
// It reads files only. Exit codes: 0 nothing at or above --fail-on, 1
// findings at or above it, 2 input that can't be trusted or nothing checked.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
)

const version = "0.1.0"

type report struct {
	Version   string      `json:"version"`
	Stats     stats       `json:"stats"`
	Images    []imageInfo `json:"images"`
	Unchecked []unchecked `json:"notChecked"`
	Findings  []finding   `json:"findings"`
}

// imageInfo is one image user source and what it resolved to.
type imageInfo struct {
	Flag   string `json:"flag"`
	Known  bool   `json:"known"`
	User   string `json:"user"`
	Source string `json:"source"`
	Reason string `json:"reason,omitempty"`
}

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(s string) error { *l = append(*l, s); return nil }

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("nonrootgap", flag.ContinueOnError)
	fs.SetOutput(stderr)
	ns := fs.String("namespace", "default", "namespace of objects that don't set one, for the report")
	fs.StringVar(ns, "n", "default", "short for --namespace")
	var dfs, cfgs, users, userFiles, bargs listFlag
	fs.Var(&dfs, "dockerfile", "IMAGE=PATH or IMAGE=PATH#STAGE: the Dockerfile that builds IMAGE (repeatable)")
	fs.Var(&cfgs, "image-config", "IMAGE=PATH: docker inspect, crane config or skopeo inspect --config output for IMAGE (repeatable)")
	fs.Var(&users, "image-user", "IMAGE=USER: IMAGE's configured user, as docker inspect -f '{{.Config.User}}' prints it; empty means none (repeatable)")
	fs.Var(&userFiles, "image-users", "FILE: IMAGE=USER lines, one per line, each used like --image-user; blank lines and # comments are ignored (repeatable)")
	fs.Var(&bargs, "build-arg", "NAME=VALUE: a build argument the image is built with (repeatable)")
	failOn := fs.String("fail-on", "error", "exit 1 on: error (findings), unchecked (findings or containers it couldn't check), or never")
	format := fs.String("format", "text", "output format: text or json")
	showVersion := fs.Bool("version", false, "print the version and exit")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: nonrootgap [flags] MANIFEST_FILE_OR_DIR... (use - for stdin)\n\nPredicts which containers kubelet will refuse to start because of runAsNonRoot.\n\n")
		fs.PrintDefaults()
	}
	// Accept flags after file arguments too, as in
	// nonrootgap rendered.yaml --dockerfile app=Dockerfile.
	var files []string
	rest := args
	for {
		if err := fs.Parse(rest); err != nil {
			if err == flag.ErrHelp {
				return 0
			}
			return 2
		}
		rest = fs.Args()
		i := 0
		for i < len(rest) && (rest[i] == "-" || !strings.HasPrefix(rest[i], "-")) {
			i++
		}
		files = append(files, rest[:i]...)
		if i == len(rest) {
			break
		}
		rest = rest[i:]
	}
	if *showVersion {
		fmt.Fprintln(stdout, "nonrootgap", version)
		return 0
	}
	if *failOn != "error" && *failOn != "unchecked" && *failOn != "never" {
		fmt.Fprintf(stderr, "nonrootgap: --fail-on must be error, unchecked or never, got %q\n", *failOn)
		return 2
	}
	if *format != "text" && *format != "json" {
		fmt.Fprintf(stderr, "nonrootgap: --format must be text or json, got %q\n", *format)
		return 2
	}
	if len(files) == 0 {
		fs.Usage()
		return 2
	}
	rep, err := analyze(files, *ns, dfs, cfgs, users, userFiles, bargs, stdin)
	if err != nil {
		fmt.Fprintf(stderr, "nonrootgap: can't trust the input, nothing was reported: %v\n", err)
		return 2
	}
	if *format == "json" {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		enc.Encode(rep)
	} else {
		writeText(stdout, rep)
	}
	switch {
	case *failOn == "never":
		return 0
	case len(rep.Findings) > 0:
		return 1
	case *failOn == "unchecked" && len(rep.Unchecked) > 0:
		return 1
	}
	return 0
}

func analyze(args []string, ns string, dfs, cfgs, users, userFiles, bargs []string, stdin io.Reader) (*report, error) {
	c := &checker{bArgs: map[string]string{}, resolved: map[*source]imageUser{}}
	for _, b := range bargs {
		k, v, ok := strings.Cut(b, "=")
		if !ok || k == "" {
			return nil, untrusted("--build-arg wants NAME=VALUE, got %q", b)
		}
		c.bArgs[k] = v
	}
	for _, d := range dfs {
		k, v, err := parseImageFlag("dockerfile", d)
		if err != nil {
			return nil, err
		}
		path, target, _ := strings.Cut(v, "#")
		if path == "" {
			return nil, untrusted("--dockerfile %q has no path", d)
		}
		df, err := readDockerfile(path)
		if err != nil {
			return nil, err
		}
		if target != "" && !df.hasStage(target) {
			return nil, untrusted("--dockerfile %q: %s has no stage named %q", d, path, target)
		}
		c.sources = append(c.sources, &source{flag: "--dockerfile " + d, key: parseRef(k), df: df, tgt: target, isDf: true})
	}
	for _, d := range cfgs {
		k, v, err := parseImageFlag("image-config", d)
		if err != nil {
			return nil, err
		}
		u, err := readImageConfig(v)
		if err != nil {
			return nil, err
		}
		c.sources = append(c.sources, &source{flag: "--image-config " + d, key: parseRef(k), user: u})
	}
	for _, d := range users {
		k, v, err := parseImageFlag("image-user", d)
		if err != nil {
			return nil, err
		}
		if strings.ContainsAny(v, " \t\n") {
			return nil, untrusted("--image-user %q: a user can't contain spaces", d)
		}
		c.sources = append(c.sources, &source{flag: "--image-user " + d, key: parseRef(k),
			user: imageUser{known: true, user: v, source: "--image-user"}})
	}
	for _, path := range userFiles {
		lines, err := readUserFile(path)
		if err != nil {
			return nil, err
		}
		for _, l := range lines {
			c.sources = append(c.sources, &source{flag: "--image-users " + path + ": " + l.text, key: parseRef(l.image),
				user: imageUser{known: true, user: l.user, source: "--image-users " + path}})
		}
	}

	files, err := listFiles(args)
	if err != nil {
		return nil, err
	}
	stdinSeen := false
	var objs []*object
	for _, f := range files {
		if f == "-" {
			if stdinSeen {
				return nil, untrusted("- (stdin) given twice")
			}
			stdinSeen = true
		}
		got, err := readFile(f, stdin)
		if err != nil {
			return nil, err
		}
		objs = append(objs, got...)
	}
	c.stats.Files = len(files)
	c.stats.Objects = len(objs)
	for _, o := range objs {
		pts, err := podTemplates(o, ns)
		if err != nil {
			return nil, err
		}
		for _, pt := range pts {
			c.stats.PodTemplates++
			if err := c.checkPod(pt); err != nil {
				return nil, err
			}
		}
	}
	if c.stats.PodTemplates == 0 {
		return nil, untrusted("found no pod templates (Pod, Deployment, StatefulSet, DaemonSet, Job, CronJob or a custom resource with spec.template.spec) in %d objects, so nothing was checked", len(objs))
	}
	if c.stats.RunAsNonRoot == 0 {
		msg := fmt.Sprintf("none of the %d containers in %d pod templates has runAsNonRoot: true, so kubelet doesn't run this check and nothing was checked", c.stats.Containers, c.stats.PodTemplates)
		if c.stats.WindowsSkipped > 0 {
			msg += fmt.Sprintf(" (%d containers in Windows pods were skipped)", c.stats.WindowsSkipped)
		}
		return nil, untrusted("%s", msg)
	}
	if c.stats.ByRunAsUser+c.stats.ByImageUser == 0 {
		return nil, untrusted("%d containers have runAsNonRoot: true and no runAsUser, and none of their image users is known (%s), so nothing was checked; pass --dockerfile, --image-config or --image-user for their images",
			c.stats.RunAsNonRoot, c.notes[0].Reason)
	}
	var unused []string
	var infos []imageInfo
	for _, s := range c.sources {
		if !s.used {
			unused = append(unused, s.flag)
			continue
		}
		u := s.user
		if s.isDf {
			r, ok := c.resolved[s]
			if !ok {
				continue // shadowed by a flag with a tag or digest
			}
			u = r
		}
		infos = append(infos, imageInfo{Flag: s.flag, Known: u.known, User: u.user, Source: u.source, Reason: u.reason})
	}
	if len(unused) > 0 {
		return nil, untrusted("%s matched no container image and no FROM line, so it may be misspelled (images are matched by repository, and by tag or digest when the flag has one)", strings.Join(unused, ", "))
	}
	sort.SliceStable(c.findings, func(i, j int) bool {
		a, b := c.findings[i], c.findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		return a.Line < b.Line
	})
	if c.findings == nil {
		c.findings = []finding{}
	}
	if c.notes == nil {
		c.notes = []unchecked{}
	}
	if infos == nil {
		infos = []imageInfo{}
	}
	return &report{Version: version, Stats: c.stats, Images: infos, Unchecked: c.notes, Findings: c.findings}, nil
}

func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

func writeText(w io.Writer, r *report) {
	s := r.Stats
	fmt.Fprintf(w, "nonrootgap %s: %s, %s, %s, %s with runAsNonRoot: true\n", r.Version,
		plural(s.Files, "file", "files"), plural(s.PodTemplates, "pod template", "pod templates"), plural(s.Containers, "container", "containers"), fmt.Sprint(s.RunAsNonRoot))
	for _, im := range r.Images {
		if im.Known {
			fmt.Fprintf(w, "image user: %s -> %q from %s\n", im.Flag, im.User, im.Source)
		} else {
			fmt.Fprintf(w, "image user: %s -> unknown: %s\n", im.Flag, im.Reason)
		}
	}
	fmt.Fprintf(w, "checked %s: %d by runAsUser, %d by image user; %d not checked\n", plural(s.ByRunAsUser+s.ByImageUser, "container", "containers"), s.ByRunAsUser, s.ByImageUser, s.NotChecked)
	if s.WindowsSkipped > 0 {
		fmt.Fprintf(w, "note: skipped %s in Windows pods\n", plural(s.WindowsSkipped, "container", "containers"))
	}
	for _, f := range r.Findings {
		fmt.Fprintf(w, "\n%s %s  %s:%d  %s\n  image %s\n  %s\n  fix: %s\n", f.Severity, f.Code, f.File, f.Line, f.Where, f.Image, f.Message, f.Fix)
	}
	for _, u := range r.Unchecked {
		fmt.Fprintf(w, "\nNOT CHECKED  %s:%d  %s\n  image %s\n  %s\n", u.File, u.Line, u.Where, u.Image, u.Reason)
	}
	fmt.Fprintln(w)
	n := s.ByRunAsUser + s.ByImageUser
	switch {
	case len(r.Findings) > 0:
		fmt.Fprintf(w, "%s kubelet will refuse to start", plural(len(r.Findings), "container", "containers"))
		if s.NotChecked > 0 {
			fmt.Fprintf(w, "; %d not checked", s.NotChecked)
		}
		fmt.Fprintln(w)
	case s.NotChecked > 0:
		fmt.Fprintf(w, "No problems in %s; %s NOT checked, see above.\n", plural(n, "checked container", "checked containers"), plural(s.NotChecked, "container", "containers"))
	default:
		fmt.Fprintf(w, "No problems in %s.\n", plural(n, "checked container", "checked containers"))
	}
}
