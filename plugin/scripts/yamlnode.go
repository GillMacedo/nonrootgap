package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
)

// Kinds of value in a parsed document.
const (
	vNull = iota
	vString
	vBool
	vNumber
	vMap
	vSeq
)

// val is one YAML or JSON value with the line it starts on. Map keys keep
// their order, and a repeated key keeps its last value, as in
// sigs.k8s.io/yaml.
type val struct {
	kind  int
	line  int
	s     string // scalar text; for vBool "true" or "false"
	b     bool
	keys  []string
	m     map[string]*val
	items []*val
}

func (v *val) get(key string) *val {
	if v == nil || v.kind != vMap {
		return nil
	}
	return v.m[key]
}

// path follows map keys, returning nil when one is missing.
func (v *val) path(keys ...string) *val {
	for _, k := range keys {
		v = v.get(k)
	}
	return v
}

func (v *val) str() (string, bool) {
	if v == nil || v.kind != vString {
		return "", false
	}
	return v.s, true
}

func kindName(v *val) string {
	if v == nil {
		return "nothing"
	}
	switch v.kind {
	case vNull:
		return "null"
	case vString:
		return "a string"
	case vBool:
		return "a boolean"
	case vNumber:
		return "a number"
	case vMap:
		return "a mapping"
	}
	return "a list"
}

func (v *val) set(key string, c *val) {
	if _, ok := v.m[key]; !ok {
		v.keys = append(v.keys, key)
	}
	v.m[key] = c
}

func newMap(line int) *val { return &val{kind: vMap, line: line, m: map[string]*val{}} }

// doc is one document of a file and the line it starts on.
type doc struct {
	line int
	v    *val
}

// maxNodes limits alias expansion, so a file of nested aliases can't use
// unbounded memory.
const maxNodes = 5_000_000

// parseYAML reads every document in a YAML stream with the copied go-yaml
// parser and converts it to val trees with line numbers.
func parseYAML(data []byte) (docs []doc, err error) {
	defer handleErr(&err)
	p := newParser(data)
	defer p.destroy()
	c := converter{}
	for {
		n := p.parse()
		if n == nil {
			break
		}
		if n.kind != documentNode || len(n.children) != 1 {
			return nil, errors.New("yaml: unexpected document structure")
		}
		v, err := c.conv(n.children[0], 0)
		if err != nil {
			return nil, err
		}
		docs = append(docs, doc{line: n.children[0].line + 1, v: v})
	}
	return docs, nil
}

type converter struct{ count int }

func (c *converter) conv(n *node, depth int) (*val, error) {
	c.count++
	if c.count > maxNodes {
		return nil, errors.New("yaml: document too large after expanding aliases")
	}
	if depth > 1000 {
		return nil, errors.New("yaml: document nested too deeply")
	}
	line := n.line + 1
	switch n.kind {
	case aliasNode:
		v, err := c.conv(n.alias, depth+1)
		if err != nil {
			return nil, err
		}
		cp := *v
		cp.line = line
		return &cp, nil
	case scalarNode:
		var tag string
		var out interface{}
		if n.tag == "" && !n.implicit {
			tag, out = yaml_STR_TAG, n.value
		} else {
			tag, out = resolve(n.tag, n.value)
		}
		switch tag {
		case yaml_NULL_TAG:
			return &val{kind: vNull, line: line}, nil
		case yaml_BOOL_TAG:
			b, _ := out.(bool)
			return &val{kind: vBool, line: line, b: b, s: strconv.FormatBool(b)}, nil
		case yaml_INT_TAG, yaml_FLOAT_TAG:
			return &val{kind: vNumber, line: line, s: n.value}, nil
		case yaml_STR_TAG, yaml_BINARY_TAG, yaml_TIMESTAMP_TAG:
			return &val{kind: vString, line: line, s: n.value}, nil
		}
		return &val{kind: vString, line: line, s: n.value}, nil
	case sequenceNode:
		v := &val{kind: vSeq, line: line}
		for _, ch := range n.children {
			cv, err := c.conv(ch, depth+1)
			if err != nil {
				return nil, err
			}
			v.items = append(v.items, cv)
		}
		return v, nil
	case mappingNode:
		v := newMap(line)
		var merges []*val
		for i := 0; i+1 < len(n.children); i += 2 {
			kn, vn := n.children[i], n.children[i+1]
			if kn.kind == scalarNode && kn.value == "<<" && kn.implicit {
				mv, err := c.conv(vn, depth+1)
				if err != nil {
					return nil, err
				}
				merges = append(merges, mv)
				continue
			}
			kv, err := c.conv(kn, depth+1)
			if err != nil {
				return nil, err
			}
			if kv.kind == vMap || kv.kind == vSeq {
				return nil, fmt.Errorf("yaml: line %d: a mapping key is %s", line, kindName(kv))
			}
			cv, err := c.conv(vn, depth+1)
			if err != nil {
				return nil, err
			}
			key := kv.s
			if kv.kind == vNull {
				key = "null"
			}
			v.set(key, cv)
		}
		// Merge keys add keys the mapping doesn't set itself.
		for _, mv := range merges {
			srcs := []*val{mv}
			if mv.kind == vSeq {
				srcs = mv.items
			}
			for _, s := range srcs {
				if s.kind != vMap {
					return nil, fmt.Errorf("yaml: line %d: a merge key needs a mapping, got %s", line, kindName(s))
				}
				for _, k := range s.keys {
					if _, ok := v.m[k]; !ok {
						v.set(k, s.m[k])
					}
				}
			}
		}
		return v, nil
	}
	return nil, fmt.Errorf("yaml: line %d: unexpected node", line)
}

// parseJSON reads one or more JSON values (kubectl get -o json output, or
// several concatenated) with line numbers.
func parseJSON(data []byte) ([]doc, error) {
	lines := lineStarts(data)
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var docs []doc
	for {
		// Skip whitespace to find where the next value starts.
		start := int(dec.InputOffset())
		for start < len(data) && (data[start] == ' ' || data[start] == '\n' || data[start] == '\r' || data[start] == '\t') {
			start++
		}
		v, err := jsonValue(dec, data, lines, 0)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("json: %v", err)
		}
		docs = append(docs, doc{line: lineAt(lines, start), v: v})
	}
	return docs, nil
}

func lineStarts(data []byte) []int {
	starts := []int{0}
	for i, b := range data {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func lineAt(starts []int, off int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
}

func jsonValue(dec *json.Decoder, data []byte, lines []int, depth int) (*val, error) {
	if depth > 1000 {
		return nil, errors.New("nested too deeply")
	}
	off := int(dec.InputOffset())
	for off < len(data) && (data[off] == ' ' || data[off] == '\n' || data[off] == '\r' || data[off] == '\t' || data[off] == ',' || data[off] == ':') {
		off++
	}
	line := lineAt(lines, off)
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		switch t {
		case '{':
			v := newMap(line)
			for dec.More() {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, ok := kt.(string)
				if !ok {
					return nil, fmt.Errorf("line %d: expected an object key", line)
				}
				cv, err := jsonValue(dec, data, lines, depth+1)
				if err != nil {
					return nil, err
				}
				v.set(k, cv)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return v, nil
		case '[':
			v := &val{kind: vSeq, line: line}
			for dec.More() {
				cv, err := jsonValue(dec, data, lines, depth+1)
				if err != nil {
					return nil, err
				}
				v.items = append(v.items, cv)
			}
			if _, err := dec.Token(); err != nil {
				return nil, err
			}
			return v, nil
		}
		return nil, fmt.Errorf("line %d: unexpected %q", line, t)
	case string:
		return &val{kind: vString, line: line, s: t}, nil
	case bool:
		return &val{kind: vBool, line: line, b: t, s: strconv.FormatBool(t)}, nil
	case json.Number:
		return &val{kind: vNumber, line: line, s: t.String()}, nil
	case nil:
		return &val{kind: vNull, line: line}, nil
	}
	return nil, fmt.Errorf("line %d: unexpected token", line)
}
