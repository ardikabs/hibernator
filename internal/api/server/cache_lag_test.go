/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package server

import (
	"context"
	"net/http"
	"reflect"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	hibernatorv1alpha1 "github.com/ardikabs/hibernator/api/v1alpha1"
	v1 "github.com/ardikabs/hibernator/internal/api/v1"
)

// staleCache stands in for an informer cache that has not yet seen recent writes: Get returns
// the snapshot frozen by freeze instead of the stored object.
type staleCache struct {
	mu     sync.Mutex
	frozen map[client.ObjectKey]client.Object
}

func (c *staleCache) freeze(t *testing.T, fc client.Reader, obj client.Object) {
	t.Helper()
	key := client.ObjectKeyFromObject(obj)
	snap := obj.DeepCopyObject().(client.Object)
	require.NoError(t, fc.Get(context.Background(), key, snap))
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.frozen == nil {
		c.frozen = make(map[client.ObjectKey]client.Object)
	}
	c.frozen[key] = snap
}

func (c *staleCache) wrap(fc client.WithWatch) client.Client {
	return interceptor.NewClient(fc, interceptor.Funcs{
		Get: func(ctx context.Context, cl client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			c.mu.Lock()
			snap, ok := c.frozen[key]
			c.mu.Unlock()
			if ok && reflect.TypeOf(snap) == reflect.TypeOf(obj) {
				reflect.ValueOf(obj).Elem().Set(reflect.ValueOf(snap.DeepCopyObject()).Elem())
				return nil
			}
			return cl.Get(ctx, key, obj, opts...)
		},
	})
}

// TestWritesReadThroughAPIReader covers save-then-save and save-then-delete while the cache
// still holds the version before the first save: the guards must compare against the live
// object, not report a spurious 409.
func TestWritesReadThroughAPIReader(t *testing.T) {
	bob := mintToken("github:bob", "group:team-a")

	type resource struct {
		name string
		obj  client.Object
		path string
		body func(rv string) any
	}
	cases := []resource{
		{
			name: "connector",
			obj:  testCloudProvider("team-a", "naked-aws", nil),
			path: "/api/v1/connectors/CloudProvider/team-a/naked-aws",
			body: func(rv string) any {
				return v1.UpdateConnectorRequest{Spec: awsCreateRequest("team-a", "x").Spec, Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To(rv)}}
			},
		},
		{
			name: "plan",
			obj:  baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil),
			path: "/api/v1/plans/team-a/naked-plan",
			body: func(rv string) any {
				spec := toV1PlanSpec(baseTestPlan("team-a", "naked-plan", hibernatorv1alpha1.PhaseActive, nil).Spec)
				return v1.UpdatePlanRequest{Spec: spec, Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To(rv)}}
			},
		},
		{
			name: "exception",
			obj:  testException("naked-exc", "nightly", nil),
			path: "/api/v1/exceptions/team-a/naked-exc",
			body: func(rv string) any {
				exc := testException("naked-exc", "nightly", nil)
				spec := toV1Exception(exc, exc.Spec.ValidFrom.Time).Spec
				return v1.UpdateExceptionRequest{Spec: spec, Metadata: &v1.UpdateObjectMetadata{ResourceVersion: ptr.To(rv)}}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cache := &staleCache{}
			env := newTestEnvWithCache(t, noSecretAccess(t), cache.wrap, tc.obj)
			fc := env.server.apiReader
			cache.freeze(t, fc, tc.obj)

			// First save goes through; the cache keeps serving the version before it.
			live := tc.obj.DeepCopyObject().(client.Object)
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(tc.obj), live))
			rec := doReq(t, env.handler, http.MethodPut, tc.path, bob, tc.body(live.GetResourceVersion()))
			require.Equal(t, http.StatusOK, rec.Code, "first save: %s", rec.Body.String())

			// Second quick save names the version the first save returned.
			require.NoError(t, fc.Get(context.Background(), client.ObjectKeyFromObject(tc.obj), live))
			rec = doReq(t, env.handler, http.MethodPut, tc.path, bob, tc.body(live.GetResourceVersion()))
			require.Equal(t, http.StatusOK, rec.Code, "second save while the cache lags: %s", rec.Body.String())

			rec = doReq(t, env.handler, http.MethodDelete, tc.path, bob, nil)
			require.Equal(t, http.StatusNoContent, rec.Code, "delete while the cache lags: %s", rec.Body.String())
		})
	}
}
