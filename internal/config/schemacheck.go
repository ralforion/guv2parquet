package config

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

// Problem is one place where a config does not match the schema.
type Problem struct {
	Line int    // 1-based line in the YAML file
	Path string // data.label.mode, columns.expect[0].col, hierarchy.signs[4]
	Msg  string
}

func (p Problem) String() string {
	path := p.Path
	if path == "" {
		path = "(top level)"
	}
	return fmt.Sprintf("line %d: %s: %s", p.Line, path, p.Msg)
}

// SchemaError lists every problem a config has against the schema.
type SchemaError struct {
	Problems []Problem
}

func (e *SchemaError) Error() string {
	if len(e.Problems) == 1 {
		return e.Problems[0].String()
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d problems:", len(e.Problems))
	for _, p := range e.Problems {
		b.WriteString("\n  " + p.String())
	}
	return b.String()
}

// CheckSchema checks a YAML config against the schema before it is decoded:
// unknown keys (with a suggestion for typos), wrong types, values outside the
// allowed set, malformed column letters, dates, colours and numbers — every
// problem with its line. It returns a *SchemaError, or the YAML syntax error.
func CheckSchema(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if doc.Kind == 0 || len(doc.Content) == 0 {
		return nil // empty file or only comments = empty config
	}
	s, err := loadSchema()
	if err != nil {
		return err
	}
	var problems []Problem
	s.check(doc.Content[0], "", &problems)
	if len(problems) == 0 {
		return nil
	}
	sort.SliceStable(problems, func(i, j int) bool { return problems[i].Line < problems[j].Line })
	return &SchemaError{Problems: problems}
}

func (s *Schema) check(n *yaml.Node, path string, out *[]Problem) {
	for n.Kind == yaml.AliasNode && n.Alias != nil {
		n = n.Alias
	}
	add := func(line int, format string, args ...any) {
		*out = append(*out, Problem{Line: line, Path: path, Msg: fmt.Sprintf(format, args...)})
	}
	if len(s.AnyOf) > 0 {
		for _, alt := range s.AnyOf {
			var p []Problem
			alt.check(n, path, &p)
			if len(p) == 0 {
				return
			}
		}
		add(n.Line, "%s, got %s", s.hint, describe(n))
		return
	}
	jt := jsonType(n)
	if len(s.Type) > 0 && !s.allows(jt) {
		msg := fmt.Sprintf("must be %s, got %s", s.typeWords(), describe(n))
		if slices.Contains(s.Type, "string") && (jt == "integer" || jt == "number" || jt == "boolean") {
			msg += fmt.Sprintf(` (write it in quotes: "%s")`, n.Value)
		}
		add(n.Line, "%s", msg)
		return
	}
	switch jt {
	case "object":
		s.checkObject(n, path, out)
	case "array":
		if len(n.Content) < s.MinItems {
			add(n.Line, "needs at least %d entr%s", s.MinItems, plural(s.MinItems, "y", "ies"))
		}
		if s.Items != nil {
			for i, item := range n.Content {
				s.Items.check(item, fmt.Sprintf("%s[%d]", path, i), out)
			}
		}
	case "null":
	default:
		if len(s.Enum) > 0 && !s.inEnum(n) {
			if len(s.Enum) == 1 || (len(s.Enum) == 2 && s.Enum[1] == nil) {
				add(n.Line, "must be %s, got %s", s.enumWords(), quoteValue(n))
			} else {
				add(n.Line, "%s is not one of %s", quoteValue(n), s.enumWords())
			}
			return
		}
		if s.pattern != nil && jt == "string" && !s.pattern.MatchString(n.Value) {
			if s.hint != "" {
				add(n.Line, s.hint, n.Value)
			} else {
				add(n.Line, "%q does not match %s", n.Value, s.Pattern)
			}
			return
		}
		if jt == "integer" || jt == "number" {
			var v float64
			if err := n.Decode(&v); err == nil {
				if s.Minimum != nil && v < float64(*s.Minimum) {
					add(n.Line, "must be >= %d, got %s", *s.Minimum, n.Value)
				}
				if s.Maximum != nil && v > float64(*s.Maximum) {
					add(n.Line, "must be <= %d, got %s", *s.Maximum, n.Value)
				}
			}
		}
	}
}

func (s *Schema) checkObject(n *yaml.Node, path string, out *[]Problem) {
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		key := k.Value
		kpath := key
		if path != "" {
			kpath = path + "." + key
		}
		switch {
		case k.Kind != yaml.ScalarNode:
			*out = append(*out, Problem{Line: k.Line, Path: path, Msg: "keys must be plain text"})
			continue
		case k.ShortTag() == "!!merge":
			*out = append(*out, Problem{Line: k.Line, Path: path, Msg: "merge keys (<<) are not supported"})
			continue
		case seen[key]:
			*out = append(*out, Problem{Line: k.Line, Path: kpath, Msg: "duplicate key"})
			continue
		}
		seen[key] = true
		if p, ok := s.Properties[key]; ok {
			p.check(v, kpath, out)
			continue
		}
		if ap, ok := s.AdditionalProperties.(*Schema); ok {
			ap.check(v, fmt.Sprintf("%s[%s]", path, key), out)
			continue
		}
		*out = append(*out, Problem{Line: k.Line, Path: kpath, Msg: "unknown key " + s.suggest(key)})
	}
	for _, r := range s.Required {
		if !seen[r] {
			*out = append(*out, Problem{Line: n.Line, Path: path, Msg: "missing key " + r})
		}
	}
}

// suggest names the closest known key for a typo, or lists the keys.
func (s *Schema) suggest(key string) string {
	keys := make([]string, 0, len(s.Properties))
	for k := range s.Properties {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	best, bestDist := "", 1<<30
	for _, k := range keys {
		if d := editDistance(strings.ToLower(key), k); d < bestDist {
			best, bestDist = k, d
		}
	}
	if best != "" && (bestDist <= 2 || bestDist*3 <= len(key)) {
		return "(did you mean " + best + "?)"
	}
	return "(allowed: " + strings.Join(keys, ", ") + ")"
}

// editDistance is the optimal-string-alignment distance: insertions,
// deletions, substitutions and swaps of neighbours cost 1.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	d := make([][]int, len(x)+1)
	for i := range d {
		d[i] = make([]int, len(y)+1)
		d[i][0] = i
	}
	for j := range y {
		d[0][j+1] = j + 1
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d[i][j] = min(d[i-1][j]+1, d[i][j-1]+1, d[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d[i][j] = min(d[i][j], d[i-2][j-2]+1)
			}
		}
	}
	return d[len(x)][len(y)]
}

// jsonType is the JSON type a YAML node stands for (YAML 1.2 core schema,
// as editors read it; timestamps are strings).
func jsonType(n *yaml.Node) string {
	switch n.Kind {
	case yaml.MappingNode:
		return "object"
	case yaml.SequenceNode:
		return "array"
	}
	switch n.ShortTag() {
	case "!!int":
		return "integer"
	case "!!float":
		return "number"
	case "!!bool":
		return "boolean"
	case "!!null":
		return "null"
	}
	return "string"
}

func (s *Schema) allows(jt string) bool {
	return slices.Contains(s.Type, jt) || (jt == "integer" && slices.Contains(s.Type, "number"))
}

func (s *Schema) typeWords() string {
	var words []string
	for _, t := range s.Type {
		switch t {
		case "null": // "key:" without value is always fine, no need to say
		case "object":
			words = append(words, "a mapping (key: value)")
		case "array":
			words = append(words, "a list")
		case "boolean":
			words = append(words, "true or false")
		case "integer":
			words = append(words, "a whole number")
		default:
			words = append(words, "a "+t)
		}
	}
	return strings.Join(words, " or ")
}

func describe(n *yaml.Node) string {
	switch jt := jsonType(n); jt {
	case "object":
		return "a mapping"
	case "array":
		return "a list"
	case "null":
		return "an empty value"
	case "integer":
		return "the number " + n.Value
	case "number":
		return "the number " + n.Value
	case "boolean":
		return n.Value
	default:
		return fmt.Sprintf("%q", n.Value)
	}
}

func (s *Schema) inEnum(n *yaml.Node) bool {
	for _, e := range s.Enum {
		switch v := e.(type) {
		case string:
			if jsonType(n) == "string" && n.Value == v {
				return true
			}
		case int64:
			var got int64
			if jsonType(n) == "integer" && n.Decode(&got) == nil && got == v {
				return true
			}
		}
	}
	return false
}

func (s *Schema) enumWords() string {
	var words []string
	for _, e := range s.Enum {
		if e != nil {
			words = append(words, fmt.Sprint(e))
		}
	}
	return strings.Join(words, ", ")
}

func quoteValue(n *yaml.Node) string {
	if jsonType(n) == "string" {
		return fmt.Sprintf("%q", n.Value)
	}
	return n.Value
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
