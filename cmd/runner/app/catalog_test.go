/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package app

import (
	"slices"
	"sort"
	"testing"

	"github.com/ardikabs/hibernator/internal/executor"
	"github.com/ardikabs/hibernator/pkg/executorparams"
)

// The executor catalog the Web UI reads lives in pkg/executorparams, apart from the executors
// themselves. These checks keep it in step with the runner: the same executor types, the same
// descriptions and preview status, and connector kinds that agree with each executor's declared
// access requirement.
func TestExecutorCatalogMatchesRunnerRegistry(t *testing.T) {
	registry := newExecutorFactoryRegistry()

	var runnerTypes []string
	for typ := range registry.registrations {
		runnerTypes = append(runnerTypes, typ)
	}
	sort.Strings(runnerTypes)

	var catalogTypes []string
	for _, info := range executorparams.Catalog() {
		catalogTypes = append(catalogTypes, info.Type)
	}
	sort.Strings(catalogTypes)

	if !slices.Equal(runnerTypes, catalogTypes) {
		t.Fatalf("catalog executors %v, runner executors %v", catalogTypes, runnerTypes)
	}

	for _, info := range executorparams.Catalog() {
		reg := registry.registrations[info.Type]
		if info.Description != reg.description {
			t.Errorf("%s description %q, runner says %q", info.Type, info.Description, reg.description)
		}
		if info.Preview == reg.defaultEnabled {
			t.Errorf("%s preview=%v but the runner enables it by default=%v", info.Type, info.Preview, reg.defaultEnabled)
		}
		if len(info.ConnectorKinds) == 0 {
			t.Errorf("%s lists no connector kinds", info.Type)
		}

		ex := reg.factory()
		if ex.Type() != info.Type {
			t.Errorf("factory for %s builds an executor of type %s", info.Type, ex.Type())
		}
		if r, ok := ex.(executor.ConnectorRequirer); ok {
			kind := r.Requires().ConnectorKind
			if !slices.Equal(info.ConnectorKinds, []string{kind}) {
				t.Errorf("%s catalog connector kinds %v, executor requires %s", info.Type, info.ConnectorKinds, kind)
			}
		}
	}
}
