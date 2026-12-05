/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

// Package schemas embeds the JSON Schema of each executor's parameters. The files are generated
// from pkg/executorparams by `make generate-executor-schemas`; don't edit them by hand.
package schemas

import (
	"embed"
	"encoding/json"
)

//go:embed *.json
var files embed.FS

// Get returns the JSON Schema for an executor type.
func Get(executorType string) (json.RawMessage, bool) {
	b, err := files.ReadFile(executorType + ".json")
	if err != nil {
		return nil, false
	}
	return json.RawMessage(b), true
}
