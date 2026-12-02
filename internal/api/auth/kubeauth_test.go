/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	authv1 "k8s.io/api/authentication/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
	clocktesting "k8s.io/utils/clock/testing"
)

const (
	testAudience   = "hibernator-api"
	trustedNS      = "hibernator-system"
	trustedSAName  = "hibernator-ui"
	validSAToken   = "token-trusted-ui"
	otherSAToken   = "token-ci-runner"
	badToken       = "token-bad"
	wrongAudToken  = "token-wrong-audience"
	userTokenValue = "token-human-user"
	noExpToken     = "token-without-exp"
)

// reviewScript decides the TokenReview answer for one bearer token.
type reviewScript map[string]authv1.TokenReviewStatus

// fakeReviewer wires a fake clientset whose TokenReview create answers from script and counts calls.
type fakeReviewer struct {
	reviewer  TokenReviewer
	calls     atomic.Int32
	audiences atomic.Value // last Spec.Audiences
	failWith  error
}

func newFakeReviewer(script reviewScript) *fakeReviewer {
	cs := fake.NewClientset()
	fr := &fakeReviewer{reviewer: cs.AuthenticationV1().TokenReviews()}
	cs.PrependReactor("create", "tokenreviews", func(action clienttesting.Action) (bool, runtime.Object, error) {
		fr.calls.Add(1)
		if fr.failWith != nil {
			return true, nil, fr.failWith
		}
		review := action.(clienttesting.CreateAction).GetObject().(*authv1.TokenReview)
		fr.audiences.Store(append([]string(nil), review.Spec.Audiences...))
		out := review.DeepCopy()
		out.Status = script[review.Spec.Token]
		return true, out, nil
	})
	return fr
}

// unsignedJWT builds a token whose payload carries exp. The authenticator only reads exp
// from it, after TokenReview has already authenticated the token.
func unsignedJWT(exp time.Time) string {
	enc := base64.RawURLEncoding.EncodeToString
	payload := fmt.Sprintf(`{"exp":%d}`, exp.Unix())
	return enc([]byte(`{"alg":"RS256"}`)) + "." + enc([]byte(payload)) + ".sig"
}

func saStatus(ns, name string, audiences ...string) authv1.TokenReviewStatus {
	return authv1.TokenReviewStatus{
		Authenticated: true,
		User:          authv1.UserInfo{Username: fmt.Sprintf("system:serviceaccount:%s:%s", ns, name)},
		Audiences:     audiences,
	}
}

type kubeFixture struct {
	reviewer *fakeReviewer
	auth     *KubernetesAuthenticator
	clock    *clocktesting.FakeClock
	exp      time.Time
	// trusted is a token of the trusted UI ServiceAccount; other is a token of an unrelated one.
	trusted, other string
}

func newKubeFixture(t *testing.T, mutate func(*KubernetesAuthConfig)) kubeFixture {
	t.Helper()
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	clk := clocktesting.NewFakeClock(now)
	exp := now.Add(10 * time.Minute)

	// Tokens are JWT-shaped so their exp can bound the cache; the script is keyed by the final string.
	trusted := unsignedJWT(exp)
	other := unsignedJWT(exp) + "-other"
	script := reviewScript{
		trusted:        saStatus(trustedNS, trustedSAName, testAudience),
		other:          saStatus("ci", "deployer", testAudience),
		wrongAudToken:  saStatus("ci", "deployer", "https://kubernetes.default.svc"),
		userTokenValue: {Authenticated: true, User: authv1.UserInfo{Username: "alice"}, Audiences: []string{testAudience}},
		badToken:       {Authenticated: false, Error: "invalid bearer token"},
		noExpToken:     saStatus("ci", "deployer", testAudience),
	}
	fr := newFakeReviewer(script)

	cfg := KubernetesAuthConfig{
		Reviewer:              fr.reviewer,
		Audience:              testAudience,
		TrustedNamespace:      trustedNS,
		TrustedServiceAccount: trustedSAName,
		CacheTTL:              30 * time.Second,
		NegativeCacheTTL:      5 * time.Second,
		Clock:                 clk,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	a, err := NewKubernetesAuthenticator(cfg)
	require.NoError(t, err)

	return kubeFixture{reviewer: fr, auth: a, clock: clk, exp: exp, trusted: trusted, other: other}
}

func bffHeaders(user, email string, groups ...string) http.Header {
	h := http.Header{}
	if user != "" {
		h.Set(HeaderUser, user)
	}
	if email != "" {
		h.Set(HeaderEmail, email)
	}
	if len(groups) > 0 {
		h.Set(HeaderGroups, strings.Join(groups, ","))
	}
	return h
}

func TestKubernetesAuthenticatorTrustedUIUsesIdentityHeaders(t *testing.T) {
	f := newKubeFixture(t, nil)

	p, err := f.auth.Authenticate(context.Background(), f.trusted,
		bffHeaders("github:alice", "alice@example.com", "team:acme/dev", "org:acme"))
	require.NoError(t, err)

	assert.Equal(t, "github:alice", p.Subject)
	assert.Equal(t, "alice@example.com", p.Email)
	assert.Equal(t, []string{"team:acme/dev", "org:acme"}, p.Groups)
	assert.Equal(t, f.exp.Unix(), p.ExpiresAt.Unix())
	assert.Equal(t, []string{testAudience}, f.reviewer.audiences.Load())
}

func TestKubernetesAuthenticatorTrustedUIWithoutUserIsRejected(t *testing.T) {
	f := newKubeFixture(t, nil)

	for name, h := range map[string]http.Header{
		"no headers":       {},
		"only groups":      bffHeaders("", "", "org:acme"),
		"blank user":       {HeaderUser: []string{"   "}},
		"too long user":    bffHeaders(strings.Repeat("a", maxIdentityLen+1), ""),
		"control in user":  bffHeaders("github:ali\nce", ""),
		"control in group": bffHeaders("github:alice", "", "org:ac\x00me"),
		"too many groups":  bffHeaders("github:alice", "", strings.Split(strings.Repeat("g,", maxGroups+1), ",")[:maxGroups+1]...),
		"too long email":   bffHeaders("github:alice", strings.Repeat("e", maxEmailLen+1)),
	} {
		_, err := f.auth.Authenticate(context.Background(), f.trusted, h)
		assert.ErrorIs(t, err, ErrInvalidToken, name)
	}
}

func TestKubernetesAuthenticatorOtherServiceAccountAuthenticatesAsItselfAndIgnoresHeaders(t *testing.T) {
	f := newKubeFixture(t, nil)

	// A caller that is not the trusted UI tries to name itself an admin.
	spoof := bffHeaders("github:admin", "admin@example.com", "org:acme", "role:admin")
	p, err := f.auth.Authenticate(context.Background(), f.other, spoof)
	require.NoError(t, err)

	assert.Equal(t, "sa:ci/deployer", p.Subject)
	assert.Equal(t, []string{"sa-ns:ci"}, p.Groups)
	assert.Empty(t, p.Email)
}

func TestKubernetesAuthenticatorSameNameInAnotherNamespaceIsNotTrusted(t *testing.T) {
	f := newKubeFixture(t, nil)
	f.reviewer = newFakeReviewer(reviewScript{
		"lookalike": saStatus("other-ns", trustedSAName, testAudience),
	})
	a, err := NewKubernetesAuthenticator(KubernetesAuthConfig{
		Reviewer: f.reviewer.reviewer, Audience: testAudience,
		TrustedNamespace: trustedNS, TrustedServiceAccount: trustedSAName, Clock: f.clock,
	})
	require.NoError(t, err)

	p, err := a.Authenticate(context.Background(), "lookalike", bffHeaders("github:admin", ""))
	require.NoError(t, err)
	assert.Equal(t, "sa:other-ns/hibernator-ui", p.Subject)
}

func TestKubernetesAuthenticatorRejectsUntrustedReviews(t *testing.T) {
	f := newKubeFixture(t, nil)

	for name, token := range map[string]string{
		"unauthenticated":       badToken,
		"wrong audience":        wrongAudToken,
		"not a serviceaccount":  userTokenValue,
		"empty token":           "",
		"whitespace only token": "   ",
	} {
		_, err := f.auth.Authenticate(context.Background(), token, bffHeaders("github:alice", ""))
		assert.ErrorIs(t, err, ErrInvalidToken, name)
		assert.NotErrorIs(t, err, ErrAuthUnavailable, name)
	}
}

func TestKubernetesAuthenticatorReviewAPIFailureIsUnavailableNotUnauthorized(t *testing.T) {
	f := newKubeFixture(t, nil)
	f.reviewer.failWith = errors.New("apiserver down")

	_, err := f.auth.Authenticate(context.Background(), f.trusted, bffHeaders("github:alice", ""))
	require.ErrorIs(t, err, ErrAuthUnavailable)
	assert.NotErrorIs(t, err, ErrInvalidToken)

	// A failed call is never cached: the next request reviews again and recovers.
	f.reviewer.failWith = nil
	_, err = f.auth.Authenticate(context.Background(), f.trusted, bffHeaders("github:alice", ""))
	require.NoError(t, err)
	assert.EqualValues(t, 2, f.reviewer.calls.Load())
}

func TestKubernetesAuthenticatorCachesPositiveResultsButNeverPastTokenExpiry(t *testing.T) {
	f := newKubeFixture(t, nil)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		_, err := f.auth.Authenticate(ctx, f.trusted, bffHeaders("github:alice", ""))
		require.NoError(t, err)
	}
	assert.EqualValues(t, 1, f.reviewer.calls.Load(), "repeat requests within the TTL reuse the review")

	f.clock.Step(31 * time.Second)
	_, err := f.auth.Authenticate(ctx, f.trusted, bffHeaders("github:alice", ""))
	require.NoError(t, err)
	assert.EqualValues(t, 2, f.reviewer.calls.Load(), "the entry expires after the cache TTL")
}

func TestKubernetesAuthenticatorCacheIsBoundedByTokenExpiry(t *testing.T) {
	var shortExp time.Time
	f := newKubeFixture(t, func(c *KubernetesAuthConfig) {
		c.CacheTTL = 5 * time.Minute
	})
	// Re-create with a token that expires in 10 seconds, far inside the cache TTL.
	shortExp = f.clock.Now().Add(10 * time.Second)
	short := unsignedJWT(shortExp)
	fr := newFakeReviewer(reviewScript{short: saStatus("ci", "deployer", testAudience)})
	a, err := NewKubernetesAuthenticator(KubernetesAuthConfig{
		Reviewer: fr.reviewer, Audience: testAudience, TrustedNamespace: trustedNS,
		TrustedServiceAccount: trustedSAName, CacheTTL: 5 * time.Minute, Clock: f.clock,
	})
	require.NoError(t, err)

	_, err = a.Authenticate(context.Background(), short, nil)
	require.NoError(t, err)
	_, err = a.Authenticate(context.Background(), short, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 1, fr.calls.Load())

	// Past the token's own expiry the cached verdict must not be served, so the
	// token is reviewed again (the real API server would now refuse it).
	f.clock.Step(11 * time.Second)
	_, err = a.Authenticate(context.Background(), short, nil)
	require.NoError(t, err)
	assert.EqualValues(t, 2, fr.calls.Load())
}

func TestKubernetesAuthenticatorDoesNotCacheTokensWithoutReadableExpiry(t *testing.T) {
	f := newKubeFixture(t, nil)

	for i := 0; i < 2; i++ {
		_, err := f.auth.Authenticate(context.Background(), noExpToken, nil)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 2, f.reviewer.calls.Load())
}

func TestKubernetesAuthenticatorCachesFailuresBriefly(t *testing.T) {
	f := newKubeFixture(t, nil)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		_, err := f.auth.Authenticate(ctx, badToken, nil)
		assert.ErrorIs(t, err, ErrInvalidToken)
	}
	assert.EqualValues(t, 1, f.reviewer.calls.Load())

	f.clock.Step(6 * time.Second)
	_, err := f.auth.Authenticate(ctx, badToken, nil)
	assert.ErrorIs(t, err, ErrInvalidToken)
	assert.EqualValues(t, 2, f.reviewer.calls.Load())
}

func TestKubernetesAuthenticatorReadsIdentityHeadersOnEveryRequest(t *testing.T) {
	f := newKubeFixture(t, nil)
	ctx := context.Background()

	alice, err := f.auth.Authenticate(ctx, f.trusted, bffHeaders("github:alice", "", "org:a"))
	require.NoError(t, err)
	bob, err := f.auth.Authenticate(ctx, f.trusted, bffHeaders("github:bob", "", "org:b"))
	require.NoError(t, err)

	assert.Equal(t, "github:alice", alice.Subject)
	assert.Equal(t, "github:bob", bob.Subject)
	assert.EqualValues(t, 1, f.reviewer.calls.Load(), "the cache holds the caller, never the end user")
}

func TestKubernetesAuthenticatorCacheNeverKeepsRawTokensAndIsBounded(t *testing.T) {
	f := newKubeFixture(t, func(c *KubernetesAuthConfig) { c.MaxCacheEntries = 4 })

	for i := 0; i < 10; i++ {
		tok := unsignedJWT(f.exp) + fmt.Sprintf("-%d", i)
		f.reviewer = newFakeReviewer(reviewScript{tok: saStatus("ci", "deployer", testAudience)})
		f.auth.reviewer = f.reviewer.reviewer
		_, err := f.auth.Authenticate(context.Background(), tok, nil)
		require.NoError(t, err)
	}

	f.auth.mu.Lock()
	defer f.auth.mu.Unlock()
	assert.LessOrEqual(t, len(f.auth.cache), 4)
	for key := range f.auth.cache {
		assert.NotContains(t, key, "eyJ", "cache keys are hashes, not tokens")
		assert.Len(t, key, 64)
	}
}

func TestNewKubernetesAuthenticatorFailsClosedOnMisconfiguration(t *testing.T) {
	good := KubernetesAuthConfig{
		Reviewer: newFakeReviewer(nil).reviewer, Audience: testAudience,
		TrustedNamespace: trustedNS, TrustedServiceAccount: trustedSAName,
	}

	for name, mutate := range map[string]func(*KubernetesAuthConfig){
		"no reviewer":          func(c *KubernetesAuthConfig) { c.Reviewer = nil },
		"no trusted namespace": func(c *KubernetesAuthConfig) { c.TrustedNamespace = "" },
		"no trusted account":   func(c *KubernetesAuthConfig) { c.TrustedServiceAccount = "" },
		"invalid namespace":    func(c *KubernetesAuthConfig) { c.TrustedNamespace = "Bad_NS" },
		"invalid account":      func(c *KubernetesAuthConfig) { c.TrustedServiceAccount = "has space" },
		"namespace with colon": func(c *KubernetesAuthConfig) { c.TrustedNamespace = "a:b" },
		"negative cache ttl":   func(c *KubernetesAuthConfig) { c.CacheTTL = -time.Second },
	} {
		cfg := good
		mutate(&cfg)
		_, err := NewKubernetesAuthenticator(cfg)
		assert.Error(t, err, name)
	}

	_, err := NewKubernetesAuthenticator(good)
	require.NoError(t, err, "the unmodified config is valid")

	cfg := good
	cfg.Audience = ""
	a, err := NewKubernetesAuthenticator(cfg)
	require.NoError(t, err)
	assert.Equal(t, DefaultKubernetesAudience, a.audience, "audience defaults to hibernator-api")
}

// A ServiceAccount principal must be usable in the access policy exactly as documented:
// bound by its own subject, or by its namespace group, and nothing broader.
func TestServiceAccountPrincipalsMatchAccessPolicy(t *testing.T) {
	enforcer, err := NewEnforcer(`
p, role:ops, plans, get, team-a/*, allow
p, role:ci-read, plans, get, */*, allow
g, sa:ci/deployer, role:ops
g, sa-ns:build, role:ci-read
`, "")
	require.NoError(t, err)

	deployer := &Principal{Subject: "sa:ci/deployer", Groups: []string{"sa-ns:ci"}}
	otherInCI := &Principal{Subject: "sa:ci/other", Groups: []string{"sa-ns:ci"}}
	builder := &Principal{Subject: "sa:build/runner", Groups: []string{"sa-ns:build"}}

	assert.True(t, enforcer.Enforce(deployer, "plans", "get", "team-a/nightly"), "bound by subject")
	assert.False(t, enforcer.Enforce(deployer, "plans", "get", "team-b/nightly"))
	assert.False(t, enforcer.Enforce(otherInCI, "plans", "get", "team-a/nightly"), "another ServiceAccount in the same namespace is not bound")
	assert.True(t, enforcer.Enforce(builder, "plans", "get", "team-b/anything"), "bound by namespace group")
	assert.False(t, enforcer.Enforce(builder, "plans", "delete", "team-b/anything"))
}
