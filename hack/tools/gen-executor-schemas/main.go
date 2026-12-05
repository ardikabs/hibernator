/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// gen-executor-schemas writes one JSON Schema (draft 2020-12) per executor to
// pkg/executorparams/schemas/<type>.json, from the parameter structs in pkg/executorparams.
//
// Types come from reflection over executorparams.Catalog(); descriptions come from the doc
// comments, read with go/parser. Facts the Go types can't express come from the `schema` struct
// tag (see the executorparams package doc), and mutually exclusive field groups from the
// catalog's Choices, emitted as `x-hibernator-choices`.
//
// Output is deterministic: properties follow struct field order and running it twice produces
// identical files. `make generate-executor-schemas` runs it; CI fails if the result is stale.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/ardikabs/hibernator/pkg/awsutil"
	"github.com/ardikabs/hibernator/pkg/executorparams"
)

const (
	outputDir     = "pkg/executorparams/schemas"
	schemaDialect = "https://json-schema.org/draft/2020-12/schema"
	// durationPattern accepts what time.ParseDuration accepts, which is what the validators use
	// for awaitCompletion.timeout: an optional sign, then "0" alone or one or more
	// number-unit pairs, where a number is "5", "1.5", "1." or ".5" and a unit is ns, us, µs
	// (U+00B5), μs (U+03BC), ms, s, m or h. Only magnitude overflow is left to the server.
	durationPattern = `^[-+]?(0|(([0-9]+(\.[0-9]*)?|\.[0-9]+)(ns|us|µs|μs|ms|s|m|h))+)$`
)

// sourceFiles hold the structs whose doc comments become descriptions.
var sourceFiles = []string{
	"pkg/executorparams/params.go",
	"pkg/awsutil/tagselector.go",
}

var (
	labelSelectorType = reflect.TypeOf(metav1.LabelSelector{})
	tagSelectorType   = reflect.TypeOf(awsutil.TagSelector{})
)

func main() {
	root, err := findModuleRoot()
	if err != nil {
		fail(err)
	}
	docs, err := readDocs(root)
	if err != nil {
		fail(err)
	}

	dir := filepath.Join(root, outputDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fail(err)
	}

	written := map[string]bool{}
	for _, info := range executorparams.Catalog() {
		out, err := render(info, docs)
		if err != nil {
			fail(fmt.Errorf("%s: %w", info.Type, err))
		}
		name := info.Type + ".json"
		if err := os.WriteFile(filepath.Join(dir, name), out, 0o644); err != nil {
			fail(err)
		}
		written[name] = true
	}

	// Remove schemas for executors that left the catalog, so the embedded set matches it.
	entries, err := os.ReadDir(dir)
	if err != nil {
		fail(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") && !written[e.Name()] {
			if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
				fail(err)
			}
		}
	}
	fmt.Printf("wrote %d executor schemas to %s\n", len(written), outputDir)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gen-executor-schemas:", err)
	os.Exit(1)
}

// render builds the schema document for one executor.
func render(info executorparams.ExecutorInfo, docs docIndex) ([]byte, error) {
	g := &generator{docs: docs, defs: newObject()}
	body, err := g.structSchema(reflect.TypeOf(info.Params))
	if err != nil {
		return nil, err
	}
	for _, c := range info.Choices {
		if err := attachChoice(body, c); err != nil {
			return nil, err
		}
	}

	doc := newObject()
	doc.set("$schema", schemaDialect)
	doc.set("title", info.DisplayName+" parameters")
	doc.set("description", info.Description)
	for _, k := range body.keys {
		doc.set(k, body.vals[k])
	}
	if len(g.defs.keys) > 0 {
		doc.set("$defs", g.defs)
	}

	compact, err := marshalValue(doc)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := json.Indent(&buf, compact, "", "  "); err != nil {
		return nil, err
	}
	buf.WriteByte('\n')
	return buf.Bytes(), nil
}

type generator struct {
	docs docIndex
	defs *object
}

// schemaFor returns the schema of a Go type used as a field.
func (g *generator) schemaFor(t reflect.Type) (*object, error) {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t {
	case labelSelectorType:
		g.defineLabelSelector()
		return ref("labelSelector"), nil
	case tagSelectorType:
		if _, ok := g.defs.vals["tagSelector"]; !ok {
			s, err := g.structSchema(t)
			if err != nil {
				return nil, err
			}
			s.set("x-hibernator-widget", "tagSelector")
			g.defs.set("tagSelector", s)
		}
		return ref("tagSelector"), nil
	}

	switch t.Kind() {
	case reflect.String:
		return typed("string"), nil
	case reflect.Bool:
		return typed("boolean"), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return typed("integer"), nil
	case reflect.Float32, reflect.Float64:
		return typed("number"), nil
	case reflect.Slice:
		items, err := g.schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		s := typed("array")
		s.set("items", items)
		return s, nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return nil, fmt.Errorf("unsupported map key type %s", t.Key())
		}
		values, err := g.schemaFor(t.Elem())
		if err != nil {
			return nil, err
		}
		s := typed("object")
		s.set("additionalProperties", values)
		if t.Elem().Kind() == reflect.String {
			s.set("x-hibernator-widget", "keyValue")
		}
		return s, nil
	case reflect.Struct:
		return g.structSchema(t)
	}
	return nil, fmt.Errorf("unsupported type %s", t)
}

// structSchema returns an object schema with one property per JSON field, in field order.
func (g *generator) structSchema(t reflect.Type) (*object, error) {
	s := typed("object")
	props := newObject()
	var required []string
	fieldDocs := g.docs[t.Name()]

	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if name == "" {
			name = f.Name
		}
		tag, err := parseSchemaTag(f.Tag.Get("schema"))
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t.Name(), f.Name, err)
		}

		fs, err := g.schemaFor(f.Type)
		if err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t.Name(), f.Name, err)
		}
		doc := fieldDocs[f.Name]
		// Keep a $ref alone in its object and put the field's own description beside it in allOf,
		// which every JSON Schema consumer reads the same way.
		if _, isRef := fs.vals["$ref"]; isRef && doc != "" {
			wrapped := newObject()
			wrapped.set("allOf", []any{fs})
			fs = wrapped
		}
		if doc != "" {
			fs.set("description", doc)
		}
		if strings.Contains(doc, "DEPRECATED") {
			fs.set("deprecated", true)
		}
		if err := tag.apply(fs); err != nil {
			return nil, fmt.Errorf("%s.%s: %w", t.Name(), f.Name, err)
		}
		props.set(name, fs)

		if !strings.Contains(opts, "omitempty") && !tag.optional {
			required = append(required, name)
		}
	}

	s.set("properties", props)
	if len(required) > 0 {
		s.set("required", required)
	}
	return s, nil
}

// defineLabelSelector adds Kubernetes metav1.LabelSelector to $defs. It lives in another module,
// so its shape and wording are written here rather than read from source.
func (g *generator) defineLabelSelector() {
	if _, ok := g.defs.vals["labelSelector"]; ok {
		return
	}
	matchLabels := typed("object")
	matchLabels.set("additionalProperties", typed("string"))
	matchLabels.set("x-hibernator-widget", "keyValue")
	matchLabels.set("description", "Labels that must all match, as key/value pairs.")

	key := typed("string")
	key.set("description", "The label key the requirement applies to.")
	operator := typed("string")
	operator.set("enum", []string{"In", "NotIn", "Exists", "DoesNotExist"})
	operator.set("description", "How the key relates to the values.")
	values := typed("array")
	values.set("items", typed("string"))
	values.set("description", "Values for In and NotIn. Must be empty for Exists and DoesNotExist.")
	reqProps := newObject()
	reqProps.set("key", key)
	reqProps.set("operator", operator)
	reqProps.set("values", values)
	req := typed("object")
	req.set("properties", reqProps)
	req.set("required", []string{"key", "operator"})

	matchExpressions := typed("array")
	matchExpressions.set("items", req)
	matchExpressions.set("description", "Label requirements, all of which must match.")

	props := newObject()
	props.set("matchLabels", matchLabels)
	props.set("matchExpressions", matchExpressions)
	s := typed("object")
	s.set("description", "A Kubernetes label selector. An empty selector matches everything.")
	s.set("properties", props)
	s.set("x-hibernator-widget", "labelSelector")
	g.defs.set("labelSelector", s)
}

// attachChoice records a choice group on the object at the choice's path. Every field an option
// names must exist there, so a renamed field can't silently drop out of the choice.
func attachChoice(root *object, c executorparams.Choice) error {
	target := root
	if c.Path != "" {
		for _, seg := range strings.Split(c.Path, ".") {
			props, ok := target.vals["properties"].(*object)
			if !ok {
				return fmt.Errorf("choice path %q: %q is not an object", c.Path, seg)
			}
			next, ok := props.vals[seg].(*object)
			if !ok {
				return fmt.Errorf("choice path %q: no field %q", c.Path, seg)
			}
			target = next
		}
	}
	props, ok := target.vals["properties"].(*object)
	if !ok {
		return fmt.Errorf("choice path %q is not an object with properties", c.Path)
	}

	options := make([]any, 0, len(c.Options))
	for _, o := range c.Options {
		for _, f := range o.Fields {
			if _, ok := props.vals[f]; !ok {
				return fmt.Errorf("choice %q option %q names unknown field %q", c.Label, o.Label, f)
			}
		}
		opt := newObject()
		opt.set("label", o.Label)
		if o.Description != "" {
			opt.set("description", o.Description)
		}
		fields := o.Fields
		if fields == nil {
			fields = []string{}
		}
		opt.set("fields", fields)
		if o.Deprecated {
			opt.set("deprecated", true)
		}
		options = append(options, opt)
	}
	choice := newObject()
	choice.set("label", c.Label)
	choice.set("options", options)

	existing, _ := target.vals["x-hibernator-choices"].([]any)
	target.set("x-hibernator-choices", append(existing, choice))
	return nil
}

// schemaTag holds the parsed `schema` struct tag.
type schemaTag struct {
	optional  bool
	duration  bool
	enum      []string
	min, max  *int
	maxLength *int
}

func parseSchemaTag(raw string) (schemaTag, error) {
	var t schemaTag
	if raw == "" {
		return t, nil
	}
	for _, part := range strings.Split(raw, ",") {
		key, value, hasValue := strings.Cut(strings.TrimSpace(part), "=")
		switch key {
		case "optional":
			t.optional = true
		case "format":
			if value != "duration" {
				return t, fmt.Errorf("unknown schema format %q", value)
			}
			t.duration = true
		case "enum":
			if !hasValue || value == "" {
				return t, fmt.Errorf("enum needs values")
			}
			t.enum = strings.Split(value, "|")
		case "min", "max", "maxLength":
			n, err := strconv.Atoi(value)
			if err != nil {
				return t, fmt.Errorf("%s: %w", key, err)
			}
			switch key {
			case "min":
				t.min = &n
			case "max":
				t.max = &n
			default:
				t.maxLength = &n
			}
		default:
			return t, fmt.Errorf("unknown schema tag option %q", key)
		}
	}
	return t, nil
}

func (t schemaTag) apply(s *object) error {
	if t.duration {
		s.set("pattern", durationPattern)
		s.set("x-hibernator-format", "go-duration")
	}
	if t.enum != nil {
		s.set("enum", t.enum)
	}
	if t.min != nil {
		s.set("minimum", *t.min)
	}
	if t.max != nil {
		s.set("maximum", *t.max)
	}
	if t.maxLength != nil {
		s.set("maxLength", *t.maxLength)
	}
	return nil
}

// docIndex maps struct name to field name to doc comment.
type docIndex map[string]map[string]string

func readDocs(root string) (docIndex, error) {
	idx := docIndex{}
	fset := token.NewFileSet()
	for _, rel := range sourceFiles {
		f, err := parser.ParseFile(fset, filepath.Join(root, rel), nil, parser.ParseComments)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts := spec.(*ast.TypeSpec)
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				fields := map[string]string{}
				for _, field := range st.Fields.List {
					doc := cleanDoc(field.Doc)
					for _, n := range field.Names {
						fields[n.Name] = doc
					}
				}
				idx[ts.Name.Name] = fields
			}
		}
	}
	return idx, nil
}

// cleanDoc joins a comment into paragraphs: wrapped lines become one line, blank comment lines
// separate paragraphs, and list items keep their own line.
func cleanDoc(cg *ast.CommentGroup) string {
	if cg == nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(cg.Text()), "\n")
	var paras []string
	var cur []string
	flush := func() {
		if len(cur) > 0 {
			paras = append(paras, strings.Join(cur, " "))
			cur = nil
		}
	}
	for _, l := range lines {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
			flush()
		case strings.HasPrefix(l, "- "):
			flush()
			cur = append(cur, l)
		default:
			cur = append(cur, l)
		}
	}
	flush()
	return strings.Join(paras, "\n")
}

func findModuleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found")
		}
		dir = parent
	}
}

// object is a JSON object that keeps insertion order, so output is stable and readable.
type object struct {
	keys []string
	vals map[string]any
}

func newObject() *object { return &object{vals: map[string]any{}} }

func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, k := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		kb, err := json.Marshal(k)
		if err != nil {
			return nil, err
		}
		buf.Write(kb)
		buf.WriteByte(':')
		vb, err := marshalValue(o.vals[k])
		if err != nil {
			return nil, err
		}
		buf.Write(vb)
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

// marshalValue keeps characters such as < and & readable instead of escaping them.
func marshalValue(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func typed(t string) *object {
	o := newObject()
	o.set("type", t)
	return o
}

func ref(name string) *object {
	o := newObject()
	o.set("$ref", "#/$defs/"+name)
	return o
}
