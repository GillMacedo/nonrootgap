package main

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

// errUntrusted means the input can't be read or trusted. nonrootgap then
// prints nothing on stdout and exits 2.
type errUntrusted struct{ msg string }

func (e errUntrusted) Error() string { return e.msg }

func untrusted(format string, args ...any) error {
	return errUntrusted{fmt.Sprintf(format, args...)}
}

// object is one Kubernetes object read from the input.
type object struct {
	file       string
	line       int
	apiVersion string
	kind       string
	name       string
	namespace  string // as written; "" means the default namespace
	v          *val
}

func (o *object) ns(def string) string {
	if o.namespace != "" {
		return o.namespace
	}
	return def
}

// listFiles expands directories into the .yaml, .yml and .json files
// below them, sorted, and keeps files named on the command line as they are.
func listFiles(args []string) ([]string, error) {
	var files []string
	for _, a := range args {
		if a == "-" {
			files = append(files, a)
			continue
		}
		st, err := os.Stat(a)
		if err != nil {
			return nil, untrusted("%v", err)
		}
		if !st.IsDir() {
			files = append(files, a)
			continue
		}
		var found []string
		err = filepath.WalkDir(a, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if p != a && strings.HasPrefix(d.Name(), ".") {
					return filepath.SkipDir
				}
				if _, err := os.Stat(filepath.Join(p, "Chart.yaml")); err == nil {
					return untrusted("%s is a Helm chart; render it first with helm template and pass the output", p)
				}
				return nil
			}
			switch strings.ToLower(filepath.Ext(p)) {
			case ".yaml", ".yml", ".json":
				found = append(found, p)
			}
			return nil
		})
		if err != nil {
			if _, ok := err.(errUntrusted); ok {
				return nil, err
			}
			return nil, untrusted("%v", err)
		}
		if len(found) == 0 {
			return nil, untrusted("%s has no .yaml, .yml or .json files", a)
		}
		sort.Strings(found)
		files = append(files, found...)
	}
	return files, nil
}

// readFile reads one input file and returns its Kubernetes objects. Any
// sign that the file isn't complete, rendered manifests is an error.
func readFile(path string, stdin io.Reader) ([]*object, error) {
	var data []byte
	var err error
	name := path
	if path == "-" {
		name = "stdin"
		data, err = io.ReadAll(stdin)
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, untrusted("%v", err)
	}
	base := strings.ToLower(filepath.Base(path))
	if base == "kustomization.yaml" || base == "kustomization.yml" || base == "kustomization" {
		return nil, untrusted("%s is a kustomization; render it first with kubectl kustomize (or kustomize build) and pass the output", name)
	}
	if base == "chart.yaml" || base == "values.yaml" {
		return nil, untrusted("%s belongs to a Helm chart; render it first with helm template and pass the output", name)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, untrusted("%s is empty", name)
	}
	if !utf8.Valid(data) {
		return nil, untrusted("%s isn't UTF-8 text", name)
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil, untrusted("%s contains NUL bytes, so it isn't a manifest", name)
	}
	if data[len(data)-1] != '\n' {
		return nil, untrusted("%s doesn't end with a newline, so it may be cut off", name)
	}
	var docs []doc
	trimmed := bytes.TrimLeft(data, " \t\r\n")
	isJSON := strings.HasSuffix(base, ".json") || trimmed[0] == '{' || trimmed[0] == '['
	if isJSON {
		docs, err = parseJSON(data)
	} else {
		docs, err = parseYAML(data)
	}
	if err == nil && !isJSON {
		err = checkDocEnds(data)
	}
	if err != nil {
		msg := err.Error()
		if first := firstLine(data); looksLikeOutput(first) {
			msg += fmt.Sprintf("; the file starts with %q, which looks like command output or an error message, not manifests", snippet(first))
		} else if bytes.Contains(data, []byte("{{")) {
			msg += "; the file has {{ }}, so it may be an unrendered Helm template: render it with helm template first"
		}
		return nil, untrusted("%s: %s", name, msg)
	}
	var objs []*object
	for i, d := range docs {
		if d.v.kind == vNull {
			continue // an empty document, such as one holding only comments
		}
		where := fmt.Sprintf("%s:%d", name, d.line)
		if len(docs) > 1 {
			where = fmt.Sprintf("%s:%d (document %d)", name, d.line, i+1)
		}
		got, err := toObjects(d.v, name, where)
		if err != nil {
			return nil, err
		}
		objs = append(objs, got...)
	}
	if len(objs) == 0 {
		return nil, untrusted("%s has no Kubernetes objects", name)
	}
	return objs, nil
}

func snippet(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i] + " ..."
	}
	if len(s) > 70 {
		s = s[:70] + " ..."
	}
	return s
}

// toObjects checks that a document is a Kubernetes object (or a List of
// them) and returns it.
func toObjects(v *val, file, where string) ([]*object, error) {
	if v.kind != vMap {
		if v.kind == vString {
			return nil, untrusted("%s: expected a Kubernetes object, got the text %q; this looks like command output or an error message, not manifests", where, snippet(v.s))
		}
		return nil, untrusted("%s: expected a Kubernetes object, got %s", where, kindName(v))
	}
	apiVersion, ok1 := v.get("apiVersion").str()
	kind, ok2 := v.get("kind").str()
	if !ok1 || !ok2 || apiVersion == "" || kind == "" {
		first := ""
		if len(v.keys) > 0 {
			first = v.keys[0]
		}
		return nil, untrusted("%s: a mapping without apiVersion and kind (first key %q), so it isn't a Kubernetes object", where, snippet(first))
	}
	if kind == "Kustomization" {
		return nil, untrusted("%s: a Kustomization; render it first with kubectl kustomize and pass the output", where)
	}
	if strings.HasSuffix(kind, "List") && v.get("items") != nil {
		items := v.get("items")
		if items.kind != vSeq && items.kind != vNull {
			return nil, untrusted("%s: %s items is %s, expected a list", where, kind, kindName(items))
		}
		var out []*object
		for i, it := range items.items {
			got, err := toObjects(it, file, fmt.Sprintf("%s:%d (%s item %d)", file, it.line, kind, i+1))
			if err != nil {
				return nil, err
			}
			out = append(out, got...)
		}
		return out, nil
	}
	md := v.get("metadata")
	if md == nil || md.kind != vMap {
		return nil, untrusted("%s: %s has no metadata", where, kind)
	}
	name, ok := md.get("name").str()
	if !ok || name == "" {
		if gn, _ := md.get("generateName").str(); gn != "" {
			name = gn + "<generated>"
		} else {
			return nil, untrusted("%s: %s has no metadata.name", where, kind)
		}
	}
	o := &object{file: file, line: v.line, apiVersion: apiVersion, kind: kind, name: name, v: v}
	if nsv := md.get("namespace"); nsv != nil && nsv.kind != vNull {
		ns, ok := nsv.str()
		if !ok {
			return nil, untrusted("%s: %s %s has metadata.namespace that is %s", where, kind, name, kindName(nsv))
		}
		o.namespace = ns
	}
	if strings.Contains(name, "{{") || strings.Contains(o.namespace, "{{") {
		return nil, untrusted("%s: %s name %q has {{ }}, so it's an unrendered template; render it first", where, kind, name)
	}
	return []*object{o}, nil
}

// cutKeys are fields that hold a mapping or list. Nothing renders them
// with an empty value in a pod template, but a file cut off at a line break
// can end with one.
var cutKeys = map[string]bool{"securityContext": true, "containers": true, "initContainers": true, "spec": true, "template": true,
	"jobTemplate": true, "metadata": true}

// checkDocEnds refuses a file whose last line is one of cutKeys with no
// value, such as "securityContext:".
func checkDocEnds(data []byte) error {
	lines := strings.Split(string(data), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		t = strings.TrimSpace(strings.TrimPrefix(t, "- "))
		if strings.HasSuffix(t, ":") && cutKeys[strings.TrimSuffix(t, ":")] {
			return fmt.Errorf("line %d: the file ends with %q and no value, so it may be cut off", i+1, t)
		}
		return nil
	}
	return nil
}

func firstLine(data []byte) string {
	for _, l := range strings.Split(string(data), "\n") {
		if t := strings.TrimSpace(l); t != "" {
			return t
		}
	}
	return ""
}

// looksLikeOutput reports whether a first line looks like an error message
// or log rather than YAML.
func looksLikeOutput(l string) bool {
	low := strings.ToLower(l)
	for _, p := range []string{"error", "panic:", "fatal", "warning:", "<!doctype", "<html", "curl:", "exit status", "unable to", "the server"} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}
