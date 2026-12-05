/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubAuthenticator records what the middleware handed it and answers with a fixed result.
type stubAuthenticator struct {
	principal *Principal
	err       error
	gotBearer string
	gotHeader http.Header
}

func (s *stubAuthenticator) Authenticate(_ context.Context, bearer string, header http.Header) (*Principal, error) {
	s.gotBearer = bearer
	s.gotHeader = header.Clone()
	return s.principal, s.err
}

func newAuthenticatorMiddleware(t *testing.T, a Authenticator) http.Handler {
	t.Helper()
	enforcer, err := NewEnforcer("p, role:admin, *, *, */*, allow\ng, github:alice, role:admin", "")
	require.NoError(t, err)
	mw, err := NewMiddleware(MiddlewareConfig{Authenticator: a, Enforcer: enforcer})
	require.NoError(t, err)
	return mw.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Identity headers must never reach a handler: the principal is the only source of truth.
		for _, h := range []string{HeaderUser, HeaderEmail, HeaderGroups} {
			assert.Empty(t, r.Header.Get(h), "%s leaked past the auth middleware", h)
		}
		w.WriteHeader(http.StatusOK)
	}))
}

func TestMiddlewarePassesBearerAndHeadersToAuthenticatorThenStripsIdentityHeaders(t *testing.T) {
	stub := &stubAuthenticator{principal: &Principal{Subject: "github:alice"}}
	h := newAuthenticatorMiddleware(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer sa-token")
	req.Header.Set(HeaderUser, "github:alice")
	req.Header.Set(HeaderEmail, "alice@example.com")
	req.Header.Set(HeaderGroups, "org:acme")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "sa-token", stub.gotBearer)
	assert.Equal(t, "github:alice", stub.gotHeader.Get(HeaderUser))
}

func TestMiddlewareMapsAuthenticatorErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"rejected token":      {fmt.Errorf("%w: nope", ErrInvalidToken), http.StatusUnauthorized},
		"unknown failure":     {errors.New("boom"), http.StatusUnauthorized},
		"backend unavailable": {fmt.Errorf("%w: apiserver down", ErrAuthUnavailable), http.StatusServiceUnavailable},
	} {
		h := newAuthenticatorMiddleware(t, &stubAuthenticator{err: tc.err})
		req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		req.Header.Set("Authorization", "Bearer x")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		assert.Equal(t, tc.want, rec.Code, name)
		assert.NotContains(t, rec.Body.String(), "apiserver down", "%s: backend details are not shown to callers", name)
	}
}

func TestMiddlewareStillRequiresABearerHeaderForAuthenticators(t *testing.T) {
	stub := &stubAuthenticator{principal: &Principal{Subject: "github:alice"}}
	h := newAuthenticatorMiddleware(t, stub)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set(HeaderUser, "github:alice") // identity headers alone are not credentials
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusUnauthorized, rec.Code)
	assert.Empty(t, stub.gotBearer)
}
