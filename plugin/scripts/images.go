package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// imageRef is a normalized image reference.
type imageRef struct {
	repo   string // registry/path, with docker.io/library/ added the way Docker does
	tag    string
	digest string
}

// parseRef normalizes an image reference: nginx, docker.io/nginx and
// docker.io/library/nginx are the same repository.
func parseRef(s string) imageRef {
	var r imageRef
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s, r.digest = s[:i], s[i+1:]
	}
	if i := strings.LastIndexByte(s, ':'); i > strings.LastIndexByte(s, '/') {
		s, r.tag = s[:i], s[i+1:]
	}
	first, rest, hasSlash := strings.Cut(s, "/")
	if !hasSlash || !strings.ContainsAny(first, ".:") && first != "localhost" {
		if hasSlash {
			s = "docker.io/" + s
		} else {
			s = "docker.io/library/" + s
		}
	} else if first == "index.docker.io" || first == "registry-1.docker.io" {
		s = "docker.io/" + rest
		if !strings.Contains(rest, "/") {
			s = "docker.io/library/" + rest
		}
	}
	if strings.HasPrefix(s, "docker.io/") && !strings.Contains(strings.TrimPrefix(s, "docker.io/"), "/") {
		s = "docker.io/library/" + strings.TrimPrefix(s, "docker.io/")
	}
	r.repo = s
	return r
}

// matches reports whether a flag's image key k selects image ref s. A key
// without tag or digest matches every tag of the repository.
func (k imageRef) matches(s imageRef) bool {
	if k.repo != s.repo {
		return false
	}
	if k.digest != "" && k.digest != s.digest {
		return false
	}
	if k.tag != "" && k.tag != s.tag {
		return false
	}
	return true
}

// repoKey returns the repository part of a reference as written, for use
// in a suggested flag.
func repoKey(s string) string {
	if i := strings.IndexByte(s, '@'); i >= 0 {
		s = s[:i]
	}
	if i := strings.LastIndexByte(s, ':'); i > strings.LastIndexByte(s, '/') {
		s = s[:i]
	}
	return s
}

// source is one image user source from the command line.
type source struct {
	flag string // the flag as given, for messages
	key  imageRef
	keyS string
	df   *dockerfile
	tgt  string
	user imageUser // for --image-user and --image-config
	used bool
	isDf bool
}

// userFileLine is one IMAGE=USER line from an --image-users file.
type userFileLine struct {
	image, user string
	text        string // the line as given, trimmed, for messages and reports
}

// readUserFile reads the IMAGE=USER lines of an --image-users file. Blank
// lines and lines starting with # are skipped; a file without entries, a
// line without IMAGE=USER, or a missing final newline is refused.
func readUserFile(path string) ([]userFileLine, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, untrusted("--image-users: %v", err)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, untrusted("image user file %s isn't text", path)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, untrusted("image user file %s has no IMAGE=USER lines", path)
	}
	if data[len(data)-1] != '\n' {
		return nil, untrusted("image user file %s doesn't end with a newline, so it may be cut off (add a final line break if the file is complete)", path)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	var lines []userFileLine
	for n, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) == "" {
			return nil, untrusted("image user file %s line %d: wants IMAGE=USER, got %q", path, n+1, line)
		}
		if strings.ContainsAny(k, " \t{}") {
			return nil, untrusted("image user file %s line %d: %q isn't an image reference", path, n+1, k)
		}
		if strings.ContainsAny(v, " \t\n") {
			return nil, untrusted("image user file %s line %d: a user can't contain spaces", path, n+1)
		}
		lines = append(lines, userFileLine{image: k, user: v, text: line})
	}
	if len(lines) == 0 {
		return nil, untrusted("image user file %s has no IMAGE=USER lines", path)
	}
	return lines, nil
}

// parseImageFlag splits IMAGE=VALUE.
func parseImageFlag(name, s string) (string, string, error) {
	k, v, ok := strings.Cut(s, "=")
	if !ok || strings.TrimSpace(k) == "" {
		return "", "", untrusted("--%s wants IMAGE=VALUE, got %q", name, s)
	}
	if strings.ContainsAny(k, " \t{}") {
		return "", "", untrusted("--%s: %q isn't an image reference", name, k)
	}
	return k, v, nil
}

// readImageConfig reads the image's User from docker inspect, podman
// inspect, crane config or skopeo inspect --config output.
func readImageConfig(path string) (imageUser, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return imageUser{}, untrusted("--image-config: %v", err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return imageUser{}, untrusted("image config %s is empty", path)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return imageUser{}, untrusted("image config %s isn't text", path)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var v any
	if err := dec.Decode(&v); err != nil {
		msg := fmt.Sprintf("image config %s isn't JSON (%v)", path, err)
		if first := firstLine(data); looksLikeOutput(first) || !strings.HasPrefix(strings.TrimSpace(first), "{") && !strings.HasPrefix(strings.TrimSpace(first), "[") {
			msg += fmt.Sprintf("; it starts with %q, which looks like command output or an error message", snippet(first))
		} else {
			msg += "; it may be cut off"
		}
		return imageUser{}, untrusted("%s", msg)
	}
	if _, err := dec.Token(); err == nil {
		return imageUser{}, untrusted("image config %s has more than one JSON value; pass the output for one image", path)
	}
	if arr, ok := v.([]any); ok {
		if len(arr) != 1 {
			return imageUser{}, untrusted("image config %s is a list of %d items; docker inspect output for exactly one image is expected", path, len(arr))
		}
		v = arr[0]
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return imageUser{}, untrusted("image config %s isn't a JSON object", path)
	}
	var cfg map[string]any
	where := ""
	for _, k := range []string{"config", "Config"} {
		if c, ok := obj[k].(map[string]any); ok {
			cfg, where = c, k
			break
		}
		if obj[k] == nil {
			if _, present := obj[k]; present {
				// An image built with no config settings at all.
				cfg, where = map[string]any{}, k
				break
			}
		}
	}
	if _, ok := cfg["digest"]; ok {
		if _, ok := cfg["mediaType"]; ok {
			return imageUser{}, untrusted("image config %s is an image manifest, not its config; pass crane config IMAGE or skopeo inspect --config output instead", path)
		}
	}
	if cfg == nil {
		return imageUser{}, untrusted("image config %s has no config or Config object; pass the output of docker inspect IMAGE, crane config IMAGE or skopeo inspect --config docker://IMAGE", path)
	}
	if osName, _ := obj["os"].(string); osName == "windows" {
		return imageUser{}, untrusted("image config %s is a Windows image; nonrootgap checks Linux containers only", path)
	}
	if osName, _ := obj["Os"].(string); osName == "windows" {
		return imageUser{}, untrusted("image config %s is a Windows image; nonrootgap checks Linux containers only", path)
	}
	user := ""
	if u, present := cfg["User"]; present && u != nil {
		s, ok := u.(string)
		if !ok {
			return imageUser{}, untrusted("image config %s: %s.User isn't a string", path, where)
		}
		user = s
	}
	return imageUser{known: true, user: user, source: fmt.Sprintf("%s %s.User", path, where), file: path}, nil
}
