/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package version

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/require"

	"github.com/ardikabs/hibernator/pkg/httpclient"
)

func TestNewCheckerPanicsOnNilClient(t *testing.T) {
	require.Panics(t, func() {
		NewChecker(nil)
	})
}

func TestCheckerCheckForUpdateWithInjectedClient(t *testing.T) {
	t.Run("finds newer release", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"tag_name":"v1.2.0"},{"tag_name":"v1.3.0-rc.1"},{"tag_name":"v2.0.0","draft":true}]`))
		}))
		defer srv.Close()

		factory := httpclient.NewFactory(logr.Discard(), httpclient.Config{})
		client := factory.New(httpclient.Config{
			Name:    "version-check",
			Timeout: httpTimeout,
			NoRetry: true,
		})

		checker := NewChecker(client)
		checker.apiURL = srv.URL
		checker.current = "v1.1.0"

		newer, ok := checker.CheckForUpdate(context.Background())
		require.True(t, ok)
		require.Equal(t, "v1.3.0-rc.1", newer)
	})

	t.Run("server error ignored without retry", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		}))
		defer srv.Close()

		factory := httpclient.NewFactory(logr.Discard(), httpclient.Config{})
		client := factory.New(httpclient.Config{
			Name:    "version-check",
			Timeout: httpTimeout,
			NoRetry: true,
		})

		checker := NewChecker(client)
		checker.apiURL = srv.URL
		checker.current = "v1.1.0"

		newer, ok := checker.CheckForUpdate(context.Background())
		require.False(t, ok)
		require.Empty(t, newer)
		require.Equal(t, int32(1), hits.Load(), "NoRetry client must not retry failed update checks")
	})
}

func TestParseVersionOrdersReleases(t *testing.T) {
	// Malformed tags collapse to 0 and never outrank a real release.
	for _, v := range []string{"garbage", "", "v1", "v1.2", "v1.2.x", "v-1.2.3"} {
		require.Equal(t, 0, parseVersion(v), "parseVersion(%q)", v)
	}

	ordered := []string{
		"v1.2.2",
		"v1.2.3-rc.1",
		"v1.2.3-rc.2",
		"v1.2.3",
		"v1.10.0",
		"v2.0.0",
	}
	for i := 1; i < len(ordered); i++ {
		require.Greater(t, parseVersion(ordered[i]), parseVersion(ordered[i-1]),
			"%s must outrank %s", ordered[i], ordered[i-1])
	}
}

func TestParseVersionNeverPanics(t *testing.T) {
	for _, v := range []string{"", "v", "latest", "v1.2.x", "v-1.2.3", "1.2", "v1.2.3.4.5"} {
		require.NotPanics(t, func() { parseVersion(v) }, "parseVersion(%q)", v)
	}
}

func TestIsRCVersion(t *testing.T) {
	require.True(t, isRCVersion("v1.6.0-rc.1"))
	require.False(t, isRCVersion("v1.6.0"))
	require.False(t, isRCVersion("v1.6.0-beta.1"))
}
