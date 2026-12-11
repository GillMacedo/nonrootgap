package main

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// instr is one Dockerfile instruction after joining continued lines.
type instr struct {
	line int    // line the instruction starts on
	cmd  string // upper case
	args string // everything after the instruction word
}

// dockerfile is a parsed Dockerfile.
type dockerfile struct {
	path       string
	globalArgs []instr // ARG lines before the first FROM
	stages     []*dfStage
}

type dfStage struct {
	index int
	name  string // lower case, "" when the stage has no AS
	from  instr
	body  []instr
}

// knownInstr lists every Dockerfile instruction. Anything else means the
// file isn't a Dockerfile, or was cut or mangled.
var knownInstr = map[string]bool{"ADD": true, "ARG": true, "CMD": true, "COPY": true, "ENTRYPOINT": true, "ENV": true,
	"EXPOSE": true, "FROM": true, "HEALTHCHECK": true, "LABEL": true, "MAINTAINER": true, "ONBUILD": true, "RUN": true,
	"SHELL": true, "STOPSIGNAL": true, "USER": true, "VOLUME": true, "WORKDIR": true}

// heredocRe finds BuildKit heredoc starts such as <<EOF, <<-EOF and <<"EOF",
// but not <<< or a shift like 1<<2.
var heredocRe = regexp.MustCompile(`(?:^|[^<])<<(-?)(["']?)([A-Za-z_][A-Za-z0-9_]*)(["']?)`)

var directiveRe = regexp.MustCompile(`^#\s*([a-zA-Z][a-zA-Z0-9_-]*)\s*=\s*(.*?)\s*$`)

// readDockerfile reads and parses a Dockerfile, refusing anything that
// isn't a complete one.
func readDockerfile(path string) (*dockerfile, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, untrusted("--dockerfile: %v", err)
	}
	return parseDockerfile(path, data)
}

func parseDockerfile(path string, data []byte) (*dockerfile, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, untrusted("Dockerfile %s is empty", path)
	}
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil, untrusted("Dockerfile %s isn't text", path)
	}
	if data[len(data)-1] != '\n' {
		return nil, untrusted("Dockerfile %s doesn't end with a newline, so it may be cut off (add a final line break if the file is complete)", path)
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimPrefix(text, "\ufeff")
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")

	escape := byte('\\')
	i := 0
	// Parser directives come first, as comments of the form # name=value.
	for ; i < len(lines); i++ {
		m := directiveRe.FindStringSubmatch(strings.TrimSpace(lines[i]))
		if m == nil {
			break
		}
		if strings.ToLower(m[1]) == "escape" {
			if m[2] != "`" && m[2] != "\\" {
				return nil, untrusted("Dockerfile %s:%d: escape directive must be \\ or `, got %q", path, i+1, m[2])
			}
			escape = m[2][0]
		}
	}

	df := &dockerfile{path: path}
	var cur *dfStage
	for i < len(lines) {
		start := i
		t := strings.TrimSpace(lines[i])
		if t == "" || strings.HasPrefix(t, "#") {
			i++
			continue
		}
		// Join continued lines. Comment and empty lines inside a
		// continuation are dropped, as Docker does.
		var b strings.Builder
		for {
			l := strings.TrimRight(lines[i], " \t")
			i++
			if len(l) > 0 && l[len(l)-1] == escape {
				b.WriteString(l[:len(l)-1])
				for i < len(lines) {
					tt := strings.TrimSpace(lines[i])
					if tt == "" || strings.HasPrefix(tt, "#") {
						i++
						continue
					}
					break
				}
				if i >= len(lines) {
					return nil, untrusted("Dockerfile %s:%d: the file ends inside a continued line, so it may be cut off", path, start+1)
				}
				continue
			}
			b.WriteString(l)
			break
		}
		logical := strings.TrimSpace(b.String())
		word, rest := splitWord(logical)
		cmd := strings.ToUpper(word)
		if !knownInstr[cmd] {
			msg := fmt.Sprintf("Dockerfile %s:%d: %q isn't a Dockerfile instruction", path, start+1, snippet(word))
			if looksLikeOutput(lines[start]) || start == firstContentLine(lines) {
				msg += fmt.Sprintf("; the line is %q, which looks like command output or another kind of file, not a Dockerfile", snippet(lines[start]))
			}
			return nil, untrusted("%s", msg)
		}
		in := instr{line: start + 1, cmd: cmd, args: strings.TrimSpace(rest)}
		// Heredocs: skip their bodies so their lines aren't read as instructions.
		if cmd == "RUN" || cmd == "COPY" || cmd == "ADD" {
			for _, m := range heredocRe.FindAllStringSubmatch(logical, -1) {
				if m[2] != m[4] {
					continue
				}
				strip, word := m[1] == "-", m[3]
				found := false
				var body []string
				for i < len(lines) {
					l := lines[i]
					i++
					if strip {
						l = strings.TrimLeft(l, "\t")
					}
					if l == word {
						found = true
						break
					}
					body = append(body, l)
				}
				if !found {
					return nil, untrusted("Dockerfile %s:%d: heredoc <<%s has no closing %s line, so the file may be cut off", path, start+1, word, word)
				}
				in.args += "\n" + strings.Join(body, "\n")
			}
		}
		switch {
		case cmd == "FROM":
			cur = &dfStage{index: len(df.stages), from: in}
			fields := strings.Fields(in.args)
			var pos []string
			for _, f := range fields {
				if strings.HasPrefix(f, "--") {
					continue
				}
				pos = append(pos, f)
			}
			switch {
			case len(pos) == 1:
			case len(pos) == 3 && strings.EqualFold(pos[1], "AS"):
				cur.name = strings.ToLower(pos[2])
			default:
				return nil, untrusted("Dockerfile %s:%d: FROM needs an image and an optional AS name, got %q", path, in.line, in.args)
			}
			if len(pos) == 0 {
				return nil, untrusted("Dockerfile %s:%d: FROM without an image", path, in.line)
			}
			df.stages = append(df.stages, cur)
		case cur == nil:
			if cmd != "ARG" {
				return nil, untrusted("Dockerfile %s:%d: %s before the first FROM; only ARG may come first", path, in.line, cmd)
			}
			df.globalArgs = append(df.globalArgs, in)
		default:
			cur.body = append(cur.body, in)
		}
	}
	if len(df.stages) == 0 {
		return nil, untrusted("Dockerfile %s has no FROM instruction", path)
	}
	if last := df.stages[len(df.stages)-1]; len(last.body) == 0 {
		// A final stage with nothing after FROM is legal but rare, and is
		// what a file cut right after FROM looks like.
		return nil, untrusted("Dockerfile %s:%d: the last stage has no instructions after FROM, so the file may be cut off", path, last.from.line)
	}
	return df, nil
}

func (df *dockerfile) hasStage(name string) bool {
	for _, s := range df.stages {
		if s.name == strings.ToLower(name) {
			return true
		}
	}
	return false
}

func firstContentLine(lines []string) int {
	for i, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(t, "#") {
			return i
		}
	}
	return -1
}

func splitWord(s string) (string, string) {
	s = strings.TrimSpace(s)
	i := strings.IndexAny(s, " \t")
	if i < 0 {
		return s, ""
	}
	return s[:i], s[i+1:]
}

// imageUser is what is known about the user an image runs as.
type imageUser struct {
	known  bool
	user   string // the image config's User, "" when none is set
	source string // where it came from, for the report
	file   string // Dockerfile or config file, when there is one
	line   int    // Dockerfile line of the USER, or 0
	reason string // why it isn't known
	uidFor map[string]uidHint
	gidFor map[string]string
}

// uidHint is a numeric UID that a Dockerfile gives a user name.
type uidHint struct {
	uid  string
	gid  string // "" when not known
	line int
}

// vars is the set of ARG and ENV values in scope. A nil value pointer marks
// an ARG declared without a value.
type vars map[string]*string

func (v vars) clone() vars {
	c := vars{}
	for k, x := range v {
		c[k] = x
	}
	return c
}

// errUnknownVar reports a variable whose value isn't known.
type errUnknownVar struct{ name string }

func (e errUnknownVar) Error() string { return "unknown variable " + e.name }

// expand substitutes $VAR, ${VAR}, ${VAR:-word} and ${VAR:+word} the way the
// Dockerfile frontend does for USER, ENV, ARG and FROM.
func expand(s string, v vars, escape byte) (string, error) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == escape && i+1 < len(s) && s[i+1] == '$' {
			b.WriteByte('$')
			i++
			continue
		}
		if c != '$' || i+1 >= len(s) {
			b.WriteByte(c)
			continue
		}
		if s[i+1] == '{' {
			end := strings.IndexByte(s[i:], '}')
			if end < 0 {
				return "", fmt.Errorf("unclosed ${ in %q", s)
			}
			expr := s[i+2 : i+end]
			i += end
			name, op, word := expr, "", ""
			if k := strings.Index(expr, ":"); k >= 0 && k+1 < len(expr) && (expr[k+1] == '-' || expr[k+1] == '+') {
				name, op, word = expr[:k], expr[k:k+2], expr[k+2:]
			} else if strings.ContainsAny(expr, ":#%/") {
				return "", errUnknownVar{"${" + expr + "}"}
			}
			val, ok := v[name]
			set := ok && val != nil && *val != ""
			switch op {
			case ":-":
				if set {
					b.WriteString(*val)
				} else {
					w, err := expand(word, v, escape)
					if err != nil {
						return "", err
					}
					if !ok || val == nil {
						// Unknown or declared without value: the build
						// may pass it, so the result isn't certain.
						if _, declared := v[name]; declared {
							return "", errUnknownVar{name}
						}
					}
					b.WriteString(w)
				}
			case ":+":
				if !ok || val == nil {
					return "", errUnknownVar{name}
				}
				if set {
					w, err := expand(word, v, escape)
					if err != nil {
						return "", err
					}
					b.WriteString(w)
				}
			default:
				if !ok || val == nil {
					return "", errUnknownVar{name}
				}
				b.WriteString(*val)
			}
			continue
		}
		j := i + 1
		for j < len(s) && (s[j] == '_' || s[j] >= 'a' && s[j] <= 'z' || s[j] >= 'A' && s[j] <= 'Z' || s[j] >= '0' && s[j] <= '9' && j > i+1) {
			j++
		}
		if j == i+1 {
			b.WriteByte('$')
			continue
		}
		name := s[i+1 : j]
		val, ok := v[name]
		if !ok || val == nil {
			return "", errUnknownVar{name}
		}
		b.WriteString(*val)
		i = j - 1
	}
	return b.String(), nil
}

// splitAssignments splits ENV and ARG arguments into words, keeping quoted
// text together and removing the quotes.
func splitAssignments(s string, escape byte) []string {
	var out []string
	var b strings.Builder
	inWord := false
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			} else if c == escape && quote == '"' && i+1 < len(s) {
				i++
				b.WriteByte(s[i])
			} else {
				b.WriteByte(c)
			}
		case c == '"' || c == '\'':
			quote = c
			inWord = true
		case c == escape && i+1 < len(s):
			i++
			if s[i] == '$' {
				b.WriteByte(escape)
			}
			b.WriteByte(s[i])
			inWord = true
		case c == ' ' || c == '\t' || c == '\n':
			if inWord {
				out = append(out, b.String())
				b.Reset()
				inWord = false
			}
		default:
			b.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		out = append(out, b.String())
	}
	return out
}

// resolveUser works out the User the image built from a stage will have:
// the last USER in the stage or in the stages it builds on, or the base
// image's user.
func (df *dockerfile) resolveUser(target string, buildArgs map[string]string, bases func(ref string) (imageUser, bool)) imageUser {
	escape := byte('\\')
	globals := vars{}
	for _, a := range df.globalArgs {
		for _, w := range splitAssignments(a.args, escape) {
			name, def, hasDef := strings.Cut(w, "=")
			if v, ok := buildArgs[name]; ok {
				vv := v
				globals[name] = &vv
			} else if hasDef {
				x, err := expand(def, globals, escape)
				if err != nil {
					globals[name] = nil
				} else {
					globals[name] = &x
				}
			} else {
				globals[name] = nil
			}
		}
	}
	idx := len(df.stages) - 1
	if target != "" {
		idx = -1
		for _, s := range df.stages {
			if s.name == strings.ToLower(target) {
				idx = s.index
			}
		}
		if idx < 0 {
			return imageUser{reason: fmt.Sprintf("Dockerfile %s has no stage named %q", df.path, target)}
		}
	}
	hints, ghints := df.uidHints()
	type result struct {
		u   imageUser
		env vars
	}
	done := map[int]result{}
	var eval func(i int, depth int) result
	eval = func(i int, depth int) result {
		if r, ok := done[i]; ok {
			return r
		}
		st := df.stages[i]
		fields := strings.Fields(st.from.args)
		var pos []string
		for _, f := range fields {
			if !strings.HasPrefix(f, "--") {
				pos = append(pos, f)
			}
		}
		ref, err := expand(pos[0], globals, escape)
		var r result
		switch {
		case err != nil:
			r.u = imageUser{reason: fmt.Sprintf("%s:%d: FROM %s uses %v; pass its value with --build-arg", df.path, st.from.line, pos[0], err)}
		case strings.EqualFold(ref, "scratch"):
			r.u = imageUser{known: true, user: "", source: fmt.Sprintf("%s:%d FROM scratch, no USER", df.path, st.from.line), file: df.path, line: st.from.line}
			r.env = vars{}
		default:
			parent := -1
			for _, p := range df.stages[:i] {
				if p.name != "" && p.name == strings.ToLower(ref) {
					parent = p.index
				}
			}
			if parent >= 0 && depth < 100 {
				pr := eval(parent, depth+1)
				r.u = pr.u
				if pr.env != nil {
					r.env = pr.env.clone()
				}
			} else if bu, ok := bases(ref); ok {
				r.u = bu
				r.u.source = fmt.Sprintf("base image %s: %s", ref, bu.source)
				r.env = vars{}
			} else {
				r.u = imageUser{reason: fmt.Sprintf("the user of base image %s (%s:%d) isn't known; pass it with --image-user %s=USER or --image-config", ref, df.path, st.from.line, repoKey(ref))}
			}
		}
		env := r.env
		// ENV and ARG from an unknown base image aren't known either; mark
		// names set only in the stage.
		if env == nil {
			env = vars{}
		}
		for _, in := range st.body {
			switch in.cmd {
			case "ARG":
				for _, w := range splitAssignments(in.args, escape) {
					name, def, hasDef := strings.Cut(w, "=")
					if v, ok := buildArgs[name]; ok {
						vv := v
						env[name] = &vv
					} else if hasDef {
						x, err := expand(def, env, escape)
						if err != nil {
							env[name] = nil
						} else {
							env[name] = &x
						}
					} else if g, ok := globals[name]; ok {
						env[name] = g
					} else {
						env[name] = nil
					}
				}
			case "ENV":
				words := splitAssignments(in.args, escape)
				if len(words) > 0 && !strings.Contains(words[0], "=") {
					// Legacy form: ENV NAME value with spaces.
					name, val := splitWord(in.args)
					x, err := expand(strings.TrimSpace(val), env, escape)
					if err != nil {
						env[name] = nil
					} else {
						env[name] = &x
					}
					break
				}
				for _, w := range words {
					name, val, _ := strings.Cut(w, "=")
					x, err := expand(val, env, escape)
					if err != nil {
						env[name] = nil
					} else {
						env[name] = &x
					}
				}
			case "USER":
				raw := strings.TrimSpace(in.args)
				if raw == "" {
					r.u = imageUser{reason: fmt.Sprintf("%s:%d: USER without a value", df.path, in.line)}
					continue
				}
				u, err := expand(raw, env, escape)
				if err != nil {
					r.u = imageUser{reason: fmt.Sprintf("%s:%d: USER %s uses %v; pass its value with --build-arg", df.path, in.line, raw, err)}
					continue
				}
				src := fmt.Sprintf("%s:%d USER %s", df.path, in.line, raw)
				r.u = imageUser{known: true, user: u, source: src, file: df.path, line: in.line}
			}
		}
		r.env = env
		r.u.uidFor, r.u.gidFor = hints, ghints
		done[i] = r
		return r
	}
	return eval(idx, 0).u
}

var shellSepRe = regexp.MustCompile(`&&|\|\||;|\||\n`)

var passwdRe = regexp.MustCompile(`(?:^|[\s"'>])([a-z_][a-z0-9_.-]*):[^:\s]*:([0-9]+):([0-9]+):`)

// groupRe matches /etc/group lines such as app:x:10001: written by echo.
var groupRe = regexp.MustCompile(`(?:^|[\s"'>])([a-z_][a-z0-9_.-]*):[^:\s]*:([0-9]+):(?:[a-z_][a-z0-9_.,-]*)?(?:["'\s]|$)`)

// uidHints finds the numeric UIDs that RUN lines give user names, from
// useradd, adduser, usermod and lines written to /etc/passwd. They only feed
// the suggested fix.
func (df *dockerfile) uidHints() (map[string]uidHint, map[string]string) {
	hints := map[string]uidHint{}
	groups := map[string]string{}
	for _, st := range df.stages {
		for _, in := range st.body {
			if in.cmd != "RUN" {
				continue
			}
			for _, m := range groupRe.FindAllStringSubmatch(in.args, -1) {
				groups[m[1]] = m[2]
			}
			for _, m := range passwdRe.FindAllStringSubmatch(in.args, -1) {
				hints[m[1]] = uidHint{m[2], m[3], in.line}
			}
			for _, seg := range shellSepRe.Split(in.args, -1) {
				words := strings.Fields(seg)
				for k, w := range words {
					base := w[strings.LastIndexByte(w, '/')+1:]
					if base == "groupadd" || base == "addgroup" {
						if name, gid := groupAddArgs(words[k+1:]); name != "" && gid != "" {
							groups[name] = gid
						}
						continue
					}
					if base == "usermod" {
						// A later usermod -u changes the final UID.
						if name, uid := userModArgs(words[k+1:]); name != "" && uid != "" {
							hints[name] = uidHint{uid, "", in.line}
						}
						continue
					}
					if base != "useradd" && base != "adduser" {
						continue
					}
					if name, uid, gid := userAddArgs(base, words[k+1:]); name != "" && uid != "" {
						hints[name] = uidHint{uid, gid, in.line}
					}
				}
			}
		}
	}
	return hints, groups
}

// userAddArgs reads the user name and --uid from useradd or adduser
// arguments (shadow-utils, Debian adduser and BusyBox adduser).
func userAddArgs(cmd string, args []string) (name, uid, gid string) {
	withValue := map[string]bool{"-u": true, "--uid": true, "-g": true, "--gid": true, "-G": true, "--groups": true, "-d": true, "--home-dir": true,
		"--home": true, "-h": true, "-s": true, "--shell": true, "-c": true, "--comment": true, "--gecos": true, "--ingroup": true,
		"-k": true, "--skel": true, "-K": true, "--key": true, "-p": true, "--password": true, "-e": true, "--expiredate": true,
		"-f": true, "--inactive": true, "-Z": true, "--selinux-user": true, "-b": true, "--base-dir": true, "--firstuid": true,
		"--lastuid": true, "--add_extra_groups": true, "--conf": true}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := strings.Trim(args[i], `"'`)
		switch {
		case strings.HasPrefix(a, "--uid="):
			uid = strings.TrimPrefix(a, "--uid=")
		case a == "-u" || a == "--uid":
			if i+1 < len(args) {
				uid = strings.Trim(args[i+1], `"'`)
				i++
			}
		case strings.HasPrefix(a, "-u") && len(a) > 2 && a[2] >= '0' && a[2] <= '9':
			uid = a[2:]
		case a == "-g" && cmd == "useradd" || a == "--gid":
			if i+1 < len(args) {
				if g := strings.Trim(args[i+1], `"'`); isUint(g) {
					gid = g
				}
				i++
			}
		case withValue[a]:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 {
		return "", "", ""
	}
	// useradd takes the name last; adduser takes USER [GROUP].
	name = pos[0]
	if cmd == "useradd" {
		name = pos[len(pos)-1]
	}
	if !isUint(uid) {
		return "", "", ""
	}
	return name, uid, gid
}

// userModArgs reads the user name and --uid from usermod arguments
// (shadow-utils).
func userModArgs(args []string) (name, uid string) {
	withValue := map[string]bool{"-c": true, "--comment": true, "-d": true, "--home": true, "-e": true, "--expiredate": true,
		"-f": true, "--inactive": true, "-g": true, "--gid": true, "-G": true, "--groups": true, "-l": true, "--login": true,
		"-p": true, "--password": true, "-s": true, "--shell": true, "-Z": true, "--selinux-user": true, "-P": true, "--prefix": true,
		"-R": true, "--root": true, "--add-subuids": true, "--del-subuids": true, "--add-subgids": true, "--del-subgids": true}
	var pos []string
	for i := 0; i < len(args); i++ {
		a := strings.Trim(args[i], `"'`)
		switch {
		case strings.HasPrefix(a, "--uid="):
			uid = strings.TrimPrefix(a, "--uid=")
		case a == "-u" || a == "--uid":
			if i+1 < len(args) {
				uid = strings.Trim(args[i+1], `"'`)
				i++
			}
		case strings.HasPrefix(a, "-u") && len(a) > 2 && a[2] >= '0' && a[2] <= '9':
			uid = a[2:]
		case withValue[a]:
			i++
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 || !isUint(uid) {
		return "", ""
	}
	return pos[len(pos)-1], uid
}

// groupAddArgs reads the group name and GID from groupadd or addgroup
// arguments.
func groupAddArgs(args []string) (name, gid string) {
	var pos []string
	for i := 0; i < len(args); i++ {
		a := strings.Trim(args[i], `"'`)
		switch {
		case strings.HasPrefix(a, "--gid="):
			gid = strings.TrimPrefix(a, "--gid=")
		case a == "-g" || a == "--gid":
			if i+1 < len(args) {
				gid = strings.Trim(args[i+1], `"'`)
				i++
			}
		case a == "-K" || a == "--key" || a == "-p" || a == "--password" || a == "--conf":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			pos = append(pos, a)
		}
	}
	if len(pos) == 0 || !isUint(gid) {
		return "", ""
	}
	return pos[0], gid
}

func isUint(s string) bool {
	_, err := strconv.ParseUint(s, 10, 32)
	return err == nil
}
