/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// noClusterAccess fails the test on any Kubernetes call: the executor endpoints serve static
// product data and run pure validators.
func noClusterAccess(t *testing.T) interceptor.Funcs {
	t.Helper()
	return interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			t.Errorf("executor handler read %T %s", obj, key)
			return c.Get(ctx, key, obj, opts...)
		},
		List: func(ctx context.Context, c client.WithWatch, list client.ObjectList, opts ...client.ListOption) error {
			t.Errorf("executor handler listed %T", list)
			return c.List(ctx, list, opts...)
		},
	}
}

func TestListExecutors(t *testing.T) {
	env := newTestEnvWithInterceptor(t, noClusterAccess(t))
	// Someone the access policy grants nothing still gets the catalog.
	nobody := mintToken("github:nobody")

	rec := doReq(t, env.handler, http.MethodGet, "/api/v1/executors", nobody, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var resp v1.ExecutorListResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &resp))
	byType := map[string]v1.ExecutorInfo{}
	for _, e := range resp.Items {
		byType[e.Type] = e
	}
	for _, typ := range []string{"ec2", "eks", "rds", "karpenter", "workloadscaler", "gke", "cloudsql", "noop"} {
		assert.Contains(t, byType, typ)
	}

	karpenter := byType["karpenter"]
	assert.Equal(t, []v1.ConnectorKind{v1.ConnectorKindK8SCluster}, karpenter.ConnectorKinds)
	assert.False(t, karpenter.Preview)
	var schema struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	require.NoError(t, json.Unmarshal(karpenter.Schema, &schema))
	assert.Contains(t, schema.Properties, "nodeSelector")

	assert.Equal(t, []v1.ConnectorKind{v1.ConnectorKindCloudProvider}, byType["rds"].ConnectorKinds)
	assert.True(t, byType["gke"].Preview)

	rec = doReq(t, env.handler, http.MethodGet, "/api/v1/executors", "", nil)
	assert.Equal(t, http.StatusUnauthorized, rec.Code)
}

func postValidate(t *testing.T, env *testEnv, typ, token, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/executors/"+typ+"/validate", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	env.handler.ServeHTTP(rec, req)
	return rec
}

func decodeValidation(t *testing.T, rec *httptest.ResponseRecorder) v1.ExecutorValidationResult {
	t.Helper()
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var res v1.ExecutorValidationResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &res))
	require.NotNil(t, res.Errors, "errors is always an array")
	require.NotNil(t, res.Warnings, "warnings is always an array")
	return res
}

func TestValidateExecutorParameters(t *testing.T) {
	env := newTestEnvWithInterceptor(t, noClusterAccess(t))
	nobody := mintToken("github:nobody")

	t.Run("valid parameters have no findings", func(t *testing.T) {
		res := decodeValidation(t, postValidate(t, env, "karpenter", nobody, `{"nodeSelector":{"matchLabels":{"pool":"batch"}}}`))
		assert.Empty(t, res.Errors)
		assert.Empty(t, res.Warnings)
	})

	t.Run("cross-field rule is an error", func(t *testing.T) {
		res := decodeValidation(t, postValidate(t, env, "rds", nobody, `{"selector":{"instanceIds":["a"],"includeAll":true}}`))
		assert.NotEmpty(t, res.Errors)
	})

	t.Run("unknown field is a warning", func(t *testing.T) {
		res := decodeValidation(t, postValidate(t, env, "eks", nobody, `{"clusterName":"prod","bogus":1}`))
		assert.Empty(t, res.Errors)
		require.Len(t, res.Warnings, 1)
		assert.Contains(t, res.Warnings[0], "bogus")
	})

	t.Run("empty body means no parameters", func(t *testing.T) {
		res := decodeValidation(t, postValidate(t, env, "eks", nobody, ``))
		assert.NotEmpty(t, res.Errors, "eks needs clusterName")
		res = decodeValidation(t, postValidate(t, env, "karpenter", nobody, `{}`))
		assert.Empty(t, res.Errors, "karpenter with nothing targets all NodePools")
	})

	t.Run("executor without a validator has no findings", func(t *testing.T) {
		res := decodeValidation(t, postValidate(t, env, "noop", nobody, `{"randomDelaySeconds":3}`))
		assert.Empty(t, res.Errors)
		assert.Empty(t, res.Warnings)
	})

	t.Run("unknown executor is 404", func(t *testing.T) {
		rec := postValidate(t, env, "mainframe", nobody, `{}`)
		assert.Equal(t, http.StatusNotFound, rec.Code)
		assert.Equal(t, "not_found", decodeError(t, rec.Body.Bytes()).Code)
	})

	t.Run("non-object body is 400", func(t *testing.T) {
		rec := postValidate(t, env, "eks", nobody, `[1,2]`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
		rec = postValidate(t, env, "eks", nobody, `{not json`)
		assert.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
