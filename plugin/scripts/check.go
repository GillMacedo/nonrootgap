package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type finding struct {
	Severity  string `json:"severity"`
	Code      string `json:"code"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Where     string `json:"where"`
	Image     string `json:"image"`
	ImageUser string `json:"imageUser"`
	Source    string `json:"source"`
	Message   string `json:"message"`
	Fix       string `json:"fix"`
}

type stats struct {
	Files          int `json:"files"`
	Objects        int `json:"objects"`
	PodTemplates   int `json:"podTemplates"`
	Containers     int `json:"containers"`
	RunAsNonRoot   int `json:"runAsNonRoot"`
	ByRunAsUser    int `json:"checkedByRunAsUser"`
	ByImageUser    int `json:"checkedByImageUser"`
	NotChecked     int `json:"notChecked"`
	WindowsSkipped int `json:"windowsSkipped"`
}

// unchecked is a container with runAsNonRoot whose image user isn't known.
type unchecked struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Where  string `json:"where"`
	Image  string `json:"image"`
	Reason string `json:"reason"`
}

// podTemplate is a pod spec inside an object.
type podTemplate struct {
	obj  *object
	spec *val
	ns   string
}

// workloads maps kinds whose pod template nonrootgap knows to its path.
var workloads = map[string][]string{
	"Pod":                   {"spec"},
	"PodTemplate":           {"template", "spec"},
	"Deployment":            {"spec", "template", "spec"},
	"StatefulSet":           {"spec", "template", "spec"},
	"DaemonSet":             {"spec", "template", "spec"},
	"ReplicaSet":            {"spec", "template", "spec"},
	"ReplicationController": {"spec", "template", "spec"},
	"Job":                   {"spec", "template", "spec"},
	"CronJob":               {"spec", "jobTemplate", "spec", "template", "spec"},
}

var builtinGroups = map[string]bool{"v1": true, "apps": true, "batch": true, "extensions": true}

func apiGroup(apiVersion string) string {
	if i := strings.IndexByte(apiVersion, '/'); i >= 0 {
		return apiVersion[:i]
	}
	return apiVersion
}

// podTemplates finds the pod specs in an object. Built-in workloads must
// have one; any other kind is searched at spec.template.spec and
// spec.jobTemplate.spec.template.spec (Argo Rollouts, Knative, KEDA).
func podTemplates(o *object, defNS string) ([]podTemplate, error) {
	ns := o.ns(defNS)
	if p, ok := workloads[o.kind]; ok && builtinGroups[apiGroup(o.apiVersion)] {
		spec := o.v.path(p...)
		if spec == nil || spec.kind != vMap {
			return nil, untrusted("%s:%d: %s %s has no %s, so the file may be cut off or invalid", o.file, o.line, o.kind, o.name, strings.Join(p, "."))
		}
		return []podTemplate{{o, spec, ns}}, nil
	}
	var out []podTemplate
	for _, p := range [][]string{{"spec", "template", "spec"}, {"spec", "jobTemplate", "spec", "template", "spec"}} {
		spec := o.v.path(p...)
		if spec != nil && spec.kind == vMap && spec.get("containers") != nil {
			out = append(out, podTemplate{o, spec, ns})
		}
	}
	return out, nil
}

func invalid(o *object, v *val, format string, args ...any) error {
	line := o.line
	if v != nil {
		line = v.line
	}
	return untrusted("%s:%d: %s %s: %s, so it isn't a valid manifest", o.file, line, o.kind, o.name, fmt.Sprintf(format, args...))
}

// secCtx holds the two fields kubelet's check reads, with where they were set.
type secCtx struct {
	nonRoot     *bool
	nonRootAt   string
	nonRootLine int
	user        *int64
	userAt      string
	userLine    int
}

func readSecCtx(o *object, sc *val, level string, out *secCtx) error {
	if sc == nil || sc.kind == vNull {
		return nil
	}
	if sc.kind != vMap {
		return invalid(o, sc, "%s securityContext is %s", level, kindName(sc))
	}
	if v := sc.get("runAsNonRoot"); v != nil && v.kind != vNull {
		if v.kind != vBool {
			return invalid(o, v, "%s securityContext.runAsNonRoot is %s, not a boolean", level, kindName(v))
		}
		b := v.b
		out.nonRoot, out.nonRootAt, out.nonRootLine = &b, level, v.line
	}
	if v := sc.get("runAsUser"); v != nil && v.kind != vNull {
		n, err := strconv.ParseInt(v.s, 10, 64)
		if v.kind != vNumber || err != nil {
			return invalid(o, v, "%s securityContext.runAsUser is %q, not an integer", level, v.s)
		}
		out.user, out.userAt, out.userLine = &n, level, v.line
	}
	return nil
}

type checker struct {
	sources  []*source
	bArgs    map[string]string
	findings []finding
	notes    []unchecked
	stats    stats
	resolved map[*source]imageUser
}

// lookup finds the image user for an image reference from the flags (see
// pick), resolving a Dockerfile once.
func (c *checker) lookup(image string) (imageUser, bool) {
	best := c.pick(image, true)
	if best == nil {
		return imageUser{}, false
	}
	best.used = true
	if !best.isDf {
		return best.user, true
	}
	if u, ok := c.resolved[best]; ok {
		return u, true
	}
	c.resolved[best] = imageUser{reason: "a Dockerfile's FROM refers to the image it builds"}
	u := best.df.resolveUser(best.tgt, c.bArgs, c.baseLookup)
	c.resolved[best] = u
	return u, true
}

// baseLookup is lookup for a Dockerfile's FROM image. Dockerfile sources
// aren't used for base images.
func (c *checker) baseLookup(image string) (imageUser, bool) {
	best := c.pick(image, false)
	if best == nil {
		return imageUser{}, false
	}
	best.used = true
	return best.user, true
}

// pick returns the flag that selects image: one with a tag or digest beats
// one without, and among equals the last one given wins.
func (c *checker) pick(image string, withDockerfiles bool) *source {
	ref := parseRef(image)
	var best *source
	for _, s := range c.sources {
		if s.isDf && !withDockerfiles || !s.key.matches(ref) {
			continue
		}
		s.used = true
		if best == nil || specific(s.key) >= specific(best.key) {
			best = s
		}
	}
	return best
}

func specific(k imageRef) int {
	if k.tag != "" || k.digest != "" {
		return 1
	}
	return 0
}

func (c *checker) checkPod(pt podTemplate) error {
	o, spec := pt.obj, pt.spec
	if osName, _ := spec.path("os", "name").str(); osName == "windows" {
		n := 0
		for _, f := range []string{"initContainers", "containers"} {
			if s := spec.get(f); s != nil && s.kind == vSeq {
				n += len(s.items)
			}
		}
		c.stats.WindowsSkipped += n
		return nil
	}
	var pod secCtx
	if err := readSecCtx(o, spec.get("securityContext"), "pod", &pod); err != nil {
		return err
	}
	where := fmt.Sprintf("%s %s/%s", o.kind, pt.ns, o.name)
	ctrs := spec.get("containers")
	if ctrs == nil || ctrs.kind != vSeq || len(ctrs.items) == 0 {
		return invalid(o, ctrs, "the pod template has no containers")
	}
	for _, field := range []string{"initContainers", "containers"} {
		list := spec.get(field)
		if list == nil || list.kind == vNull {
			continue
		}
		if list.kind != vSeq {
			return invalid(o, list, "%s is %s, not a list", field, kindName(list))
		}
		for _, ctr := range list.items {
			if err := c.checkContainer(o, ctr, field, where, pod); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *checker) checkContainer(o *object, ctr *val, field, where string, pod secCtx) error {
	if ctr.kind != vMap {
		return invalid(o, ctr, "an item of %s is %s", field, kindName(ctr))
	}
	name, ok := ctr.get("name").str()
	if !ok || name == "" {
		return invalid(o, ctr, "a container in %s has no name", field)
	}
	image, ok := ctr.get("image").str()
	if !ok || strings.TrimSpace(image) == "" {
		return invalid(o, ctr, "container %s has no image", name)
	}
	if strings.Contains(image, "{{") {
		return untrusted("%s:%d: container %s image %q has {{ }}, so it's an unrendered template; render it first", o.file, ctr.line, name, image)
	}
	c.stats.Containers++
	// Resolve every container's image, so a flag for an image that only
	// runAsUser containers use still counts as used.
	u, found := c.lookup(image)
	label := "container"
	if field == "initContainers" {
		label = "init container"
	}
	where = fmt.Sprintf("%s, %s %s", where, label, name)
	eff := pod
	var csc secCtx
	if err := readSecCtx(o, ctr.get("securityContext"), "container", &csc); err != nil {
		return err
	}
	// Container settings override the pod's, field by field
	// (DetermineEffectiveSecurityContext).
	if csc.nonRoot != nil {
		eff.nonRoot, eff.nonRootAt, eff.nonRootLine = csc.nonRoot, csc.nonRootAt, csc.nonRootLine
	}
	if csc.user != nil {
		eff.user, eff.userAt, eff.userLine = csc.user, csc.userAt, csc.userLine
	}
	if eff.nonRoot == nil || !*eff.nonRoot {
		return nil
	}
	c.stats.RunAsNonRoot++
	line := ctr.line
	if l := ctr.get("image"); l != nil {
		line = l.line
	}
	nonRootAt := fmt.Sprintf("runAsNonRoot is true (%s securityContext, line %d)", eff.nonRootAt, eff.nonRootLine)
	if eff.user != nil {
		c.stats.ByRunAsUser++
		if *eff.user == 0 {
			c.findings = append(c.findings, finding{Severity: "ERROR", Code: "run-as-user-zero", File: o.file, Line: eff.userLine, Where: where, Image: image,
				Source:  fmt.Sprintf("runAsUser: 0 (%s securityContext)", eff.userAt),
				Message: fmt.Sprintf("%s and runAsUser is 0 (%s securityContext, line %d), so kubelet refuses to start it: \"container's runAsUser breaks non-root policy\", and the pod stays in CreateContainerConfigError", nonRootAt, eff.userAt, eff.userLine),
				Fix:     "set runAsUser to the non-zero UID the app should run as, or remove it and give the image a numeric non-root USER"})
		}
		return nil
	}
	if !found || !u.known {
		reason := u.reason
		if !found {
			reason = fmt.Sprintf("no --dockerfile, --image-config or --image-user for %s", repoKey(image))
		}
		c.stats.NotChecked++
		c.notes = append(c.notes, unchecked{File: o.file, Line: line, Where: where, Image: image, Reason: reason})
		return nil
	}
	c.stats.ByImageUser++
	uid, username := userFromImage(u.user)
	f := finding{Severity: "ERROR", File: o.file, Line: line, Where: where, Image: image, ImageUser: u.user, Source: u.source}
	runs := fmt.Sprintf("image runs as %q (%s)", u.user, u.source)
	if u.user == "" {
		runs = fmt.Sprintf("image sets no user, so it runs as root (%s)", u.source)
	}
	switch {
	case uid == nil && username != "":
		f.Code = "non-numeric-user"
		f.Message = fmt.Sprintf("the %s; %s and no runAsUser is set, so kubelet can't tell the user isn't root and refuses to start it: \"container has runAsNonRoot and image has non-numeric user (%s), cannot verify user is non-root\", and the pod stays in CreateContainerConfigError", runs, nonRootAt, username)
		if username == "root" {
			f.Fix = "the image runs as root; add a non-root user to the image and set USER to its numeric UID, or set securityContext.runAsUser to a non-root UID the image supports"
		} else if h, ok := u.uidFor[username]; ok && h.uid != "0" {
			f.Fix = fmt.Sprintf("set securityContext.runAsUser: %s (the Dockerfile gives %s UID %s at line %d), or change the Dockerfile to USER %s", h.uid, username, h.uid, h.line, numericUser(u.user, username, h, u.gidFor))
		} else {
			f.Fix = fmt.Sprintf("set securityContext.runAsUser to %s's numeric UID, or change the image's USER to that UID", username)
		}
	case uid == nil || *uid == 0:
		f.Code = "image-runs-as-root"
		f.Message = fmt.Sprintf("the %s; %s and no runAsUser is set, so kubelet refuses to start it: \"container has runAsNonRoot and image will run as root\", and the pod stays in CreateContainerConfigError", runs, nonRootAt)
		f.Fix = "set securityContext.runAsUser to a non-root UID the image supports, or add a non-root user to the image with a numeric USER"
	case *uid < 1 || *uid > math.MaxInt32:
		f.Code = "invalid-user-id"
		f.Message = fmt.Sprintf("the %s; %s, and UID %d is outside 1-%d, so kubelet refuses to start it: \"container has runAsNonRoot and image has an invalid user id (%d)\", and the pod stays in CreateContainerConfigError", runs, nonRootAt, *uid, math.MaxInt32, *uid)
		f.Fix = "set USER to a UID between 1 and 2147483647, or set securityContext.runAsUser"
	default:
		return nil
	}
	c.findings = append(c.findings, f)
	return nil
}

// userFromImage splits an image's User the way containerd's CRI plugin does
// (getUserFromImage): "" gives neither, the part before ":" is a UID when it
// parses as an integer and a user name otherwise.
func userFromImage(user string) (*int64, string) {
	if user == "" {
		return nil, ""
	}
	user = strings.Split(user, ":")[0]
	uid, err := strconv.ParseInt(user, 10, 64)
	if err != nil {
		return nil, user
	}
	return &uid, ""
}

// numericUser rewrites USER name or name:group with numeric IDs for the
// fix text.
func numericUser(user, name string, h uidHint, gids map[string]string) string {
	_, group, hasGroup := strings.Cut(user, ":")
	if !hasGroup {
		return h.uid
	}
	if _, err := strconv.Atoi(group); err == nil {
		return h.uid + ":" + group
	}
	if g, ok := gids[group]; ok {
		return h.uid + ":" + g
	}
	if group == name && h.gid != "" {
		return h.uid + ":" + h.gid
	}
	return h.uid + ":<GID of " + group + ">"
}
