/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ardikabs/hibernator/pkg/executorparams"
)

type sample struct {
	// Name is required because its JSON tag has no omitempty.
	Name string `json:"name"`
	// Wait may be left out even without omitempty.
	Wait struct {
		Timeout string `json:"timeout,omitempty" schema:"format=duration"`
	} `json:"wait" schema:"optional"`
	Mode  string            `json:"mode,omitempty" schema:"enum=a|b"`
	Count int               `json:"count,omitempty" schema:"min=0,max=30"`
	Tags  map[string]string `json:"tags,omitempty"`
	IDs   []string          `json:"ids,omitempty"`
}

func renderSample(t *testing.T, choices []executorparams.Choice) map[string]any {
	t.Helper()
	out, err := render(executorparams.ExecutorInfo{Type: "sample", DisplayName: "Sample", Params: sample{}, Choices: choices}, docIndex{})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func TestRenderRequiredAndTagFacts(t *testing.T) {
	doc := renderSample(t, nil)
	if got := doc["required"]; !reflect.DeepEqual(got, []any{"name"}) {
		t.Errorf("required = %v, want [name]", got)
	}
	props := doc["properties"].(map[string]any)
	timeout := props["wait"].(map[string]any)["properties"].(map[string]any)["timeout"].(map[string]any)
	if timeout["x-hibernator-format"] != "go-duration" || timeout["pattern"] == nil {
		t.Errorf("timeout = %v, want a go-duration pattern", timeout)
	}
	if got := props["mode"].(map[string]any)["enum"]; !reflect.DeepEqual(got, []any{"a", "b"}) {
		t.Errorf("enum = %v", got)
	}
	count := props["count"].(map[string]any)
	if count["minimum"] != float64(0) || count["maximum"] != float64(30) {
		t.Errorf("count = %v", count)
	}
	if props["tags"].(map[string]any)["x-hibernator-widget"] != "keyValue" {
		t.Errorf("tags should use the keyValue widget: %v", props["tags"])
	}
}

func TestRenderKeepsFieldOrder(t *testing.T) {
	out, err := render(executorparams.ExecutorInfo{Type: "sample", Params: sample{}}, docIndex{})
	if err != nil {
		t.Fatal(err)
	}
	order := []string{`"name"`, `"wait"`, `"mode"`, `"count"`, `"tags"`, `"ids"`}
	last := -1
	for _, k := range order {
		i := bytes.Index(out, []byte(k))
		if i <= last {
			t.Fatalf("%s is out of struct order in\n%s", k, out)
		}
		last = i
	}
}

func TestChoiceNamingUnknownFieldFails(t *testing.T) {
	_, err := render(executorparams.ExecutorInfo{
		Type:   "sample",
		Params: sample{},
		Choices: []executorparams.Choice{{
			Label:   "Pick",
			Options: []executorparams.ChoiceOption{{Label: "Missing", Fields: []string{"nope"}}},
		}},
	}, docIndex{})
	if err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("err = %v, want an unknown field error", err)
	}
}

func TestChoiceIsAttached(t *testing.T) {
	doc := renderSample(t, []executorparams.Choice{{
		Label: "Select by",
		Options: []executorparams.ChoiceOption{
			{Label: "Tags", Fields: []string{"tags"}},
			{Label: "IDs", Fields: []string{"ids"}, Deprecated: true},
		},
	}})
	choices, ok := doc["x-hibernator-choices"].([]any)
	if !ok || len(choices) != 1 {
		t.Fatalf("choices = %v", doc["x-hibernator-choices"])
	}
}

func TestUnknownSchemaTagFails(t *testing.T) {
	if _, err := parseSchemaTag("bogus"); err == nil {
		t.Fatal("expected an error for an unknown option")
	}
	if _, err := parseSchemaTag("format=date"); err == nil {
		t.Fatal("expected an error for an unknown format")
	}
}

// The committed schemas must be what the generator produces now.
func TestCommittedSchemasAreCurrent(t *testing.T) {
	root, err := findModuleRoot()
	if err != nil {
		t.Fatal(err)
	}
	docs, err := readDocs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range executorparams.Catalog() {
		want, err := render(info, docs)
		if err != nil {
			t.Fatal(err)
		}
		got, err := os.ReadFile(filepath.Join(root, outputDir, info.Type+".json"))
		if err != nil {
			t.Fatalf("%s: %v (run make generate-executor-schemas)", info.Type, err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s.json is stale; run make generate-executor-schemas", info.Type)
		}
	}
}

// TestDurationPatternMatchesParseDuration keeps the schema's duration pattern in step with
// time.ParseDuration, which the server's validators use: the form must neither refuse a value
// the server accepts nor accept one it refuses. Overflowing values are left out; a pattern
// cannot bound magnitude.
func TestDurationPatternMatchesParseDuration(t *testing.T) {
	re := regexp.MustCompile(durationPattern)
	inputs := []string{
		// accepted by ParseDuration
		"0", "+0", "-0", "5m", "+5m", "-1h", "1.5h", ".5s", "1.s", "1h30m", "1h30m15s",
		"300ms", "10us", "10µs", "10μs", "7ns", "0s", "00h", "2h45m0.5s", "-1.5h30m",
		// refused by ParseDuration
		"", "1", "10", "00", "+", "-", ".", ".s", "s", "1x", "1d", "1hh", "1mh", "1 h",
		" 1h", "1h ", "1h-1m", "--1h", "+-1h", "1.2.3s", "1e3s", "1H", "1Ms", "0.", "h1",
	}
	for _, in := range inputs {
		_, err := time.ParseDuration(in)
		parses := err == nil
		if matches := re.MatchString(in); matches != parses {
			t.Errorf("%q: pattern match=%v, time.ParseDuration ok=%v (%v)", in, matches, parses, err)
		}
	}
}
