/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
	"github.com/ardikabs/hibernator/pkg/executorparams"
	"github.com/ardikabs/hibernator/pkg/executorparams/schemas"
)

// ListExecutors serves the executor catalog with each executor's generated parameter schema.
// It is the same for every caller and reads nothing from the cluster.
func (s *Server) ListExecutors(w http.ResponseWriter, _ *http.Request) {
	catalog := executorparams.Catalog()
	items := make([]v1.ExecutorInfo, 0, len(catalog))
	for _, info := range catalog {
		schema, ok := schemas.Get(info.Type)
		if !ok {
			writeError(w, http.StatusInternalServerError, "internal_error",
				fmt.Sprintf("no parameter schema for executor %q", info.Type), nil)
			return
		}
		kinds := make([]v1.ConnectorKind, 0, len(info.ConnectorKinds))
		for _, k := range info.ConnectorKinds {
			kinds = append(kinds, v1.ConnectorKind(k))
		}
		items = append(items, v1.ExecutorInfo{
			Type:           info.Type,
			DisplayName:    info.DisplayName,
			Description:    info.Description,
			ConnectorKinds: kinds,
			Preview:        info.Preview,
			Schema:         schema,
		})
	}
	writeJSON(w, http.StatusOK, v1.ExecutorListResponse{Items: items})
}

// ValidateExecutorParameters runs the same parameter validators the admission webhook runs.
// An empty body or null is a target without parameters.
func (s *Server) ValidateExecutorParameters(w http.ResponseWriter, r *http.Request, executorType string) {
	if _, ok := executorparams.Lookup(executorType); !ok {
		writeError(w, http.StatusNotFound, "not_found", fmt.Sprintf("executor type %q not found", executorType), nil)
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	defer func() { _ = body.Close() }()
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "payload_too_large",
				fmt.Sprintf("request body exceeds %d bytes", tooLarge.Limit), nil)
			return
		}
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("reading body: %v", err), nil)
		return
	}

	var params []byte
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "parameters must be a JSON object", nil)
			return
		}
		params = trimmed
	}

	resp := v1.ExecutorValidationResult{Errors: []string{}, Warnings: []string{}}
	if result := executorparams.ValidateParams(executorType, params); result != nil {
		resp.Errors = append(resp.Errors, result.Errors...)
		resp.Warnings = append(resp.Warnings, result.Warnings...)
	}
	writeJSON(w, http.StatusOK, resp)
}
