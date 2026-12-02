/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-logr/logr"
	authv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/utils/clock"
)

const (
	// DefaultKubernetesAudience is the audience a ServiceAccount token must be issued for.
	DefaultKubernetesAudience = "hibernator-api"

	// HeaderUser carries the end user's subject when the trusted UI ServiceAccount calls the API.
	HeaderUser = "X-Hibernator-User"
	// HeaderEmail carries the end user's email, if known.
	HeaderEmail = "X-Hibernator-Email"
	// HeaderGroups carries the end user's groups as a comma-separated list.
	HeaderGroups = "X-Hibernator-Groups"

	defaultKubernetesCacheTTL    = 30 * time.Second
	defaultKubernetesNegativeTTL = 5 * time.Second
	defaultKubernetesCacheSize   = 1024

	maxIdentityLen = 256
	maxEmailLen    = 320
	maxGroups      = 200
)

// ErrAuthUnavailable means the token could not be checked, as opposed to being bad. It maps to 503,
// so that a Kubernetes API outage is not reported to users as a failed sign-in.
var ErrAuthUnavailable = errors.New("authentication backend unavailable")

// Authenticator turns the bearer token and request headers of one API call into a Principal.
type Authenticator interface {
	Authenticate(ctx context.Context, bearer string, header http.Header) (*Principal, error)
}

// TokenReviewer is the part of the Kubernetes authentication API used to validate tokens.
type TokenReviewer interface {
	Create(ctx context.Context, tokenReview *authv1.TokenReview, opts metav1.CreateOptions) (*authv1.TokenReview, error)
}

// KubernetesAuthConfig configures KubernetesAuthenticator.
type KubernetesAuthConfig struct {
	// Reviewer validates bearer tokens (required). It is normally clientset.AuthenticationV1().TokenReviews().
	Reviewer TokenReviewer
	// Audience the token must have been issued for. Defaults to DefaultKubernetesAudience.
	Audience string
	// TrustedNamespace and TrustedServiceAccount name the UI's ServiceAccount (required). Only that
	// caller may state the end user's identity in request headers.
	TrustedNamespace      string
	TrustedServiceAccount string
	// CacheTTL bounds how long a successful review is reused. It never outlives the token itself.
	// Defaults to 30s.
	CacheTTL time.Duration
	// NegativeCacheTTL bounds how long a rejected token is remembered. Defaults to 5s.
	NegativeCacheTTL time.Duration
	// MaxCacheEntries bounds the cache size. Defaults to 1024.
	MaxCacheEntries int
	// Clock supplies the current time; defaults to the real clock.
	Clock clock.Clock
	// Logger receives denial reasons. Tokens are never logged.
	Logger logr.Logger
}

// serviceAccount is the caller a token review resolved to.
type serviceAccount struct {
	namespace string
	name      string
	expiresAt time.Time // zero when the token's own expiry could not be read
}

type reviewCacheEntry struct {
	caller    *serviceAccount // nil for a remembered rejection
	expiresAt time.Time       // when this cache entry stops being served
}

// KubernetesAuthenticator authenticates callers by their Kubernetes ServiceAccount token.
//
// The token is checked with a TokenReview against the configured audience, so the Kubernetes API
// server does the cryptography and no key is shared with the UI. The caller then decides who the
// principal is:
//   - the trusted UI ServiceAccount speaks for an end user, named in the X-Hibernator-* headers;
//   - any other ServiceAccount is itself the principal: "sa:<namespace>/<name>", group "sa-ns:<namespace>".
//
// The identity headers are read only for the trusted ServiceAccount and are ignored for everyone else.
type KubernetesAuthenticator struct {
	reviewer        TokenReviewer
	audience        string
	trustedNS       string
	trustedSA       string
	cacheTTL        time.Duration
	negativeTTL     time.Duration
	maxCacheEntries int
	clock           clock.Clock
	log             logr.Logger

	mu    sync.Mutex
	cache map[string]reviewCacheEntry
}

// NewKubernetesAuthenticator validates cfg and returns the authenticator. It fails closed: a
// missing reviewer or an unusable trusted ServiceAccount is an error, never a silent default.
func NewKubernetesAuthenticator(cfg KubernetesAuthConfig) (*KubernetesAuthenticator, error) {
	if cfg.Reviewer == nil {
		return nil, errors.New("kubernetes auth requires a TokenReview client")
	}
	if cfg.TrustedNamespace == "" || cfg.TrustedServiceAccount == "" {
		return nil, errors.New("kubernetes auth requires the trusted UI ServiceAccount (namespace and name)")
	}
	if errs := validation.IsDNS1123Label(cfg.TrustedNamespace); len(errs) > 0 {
		return nil, fmt.Errorf("trusted ServiceAccount namespace %q is not a valid namespace name: %s", cfg.TrustedNamespace, strings.Join(errs, "; "))
	}
	if errs := validation.IsDNS1123Subdomain(cfg.TrustedServiceAccount); len(errs) > 0 {
		return nil, fmt.Errorf("trusted ServiceAccount name %q is not a valid ServiceAccount name: %s", cfg.TrustedServiceAccount, strings.Join(errs, "; "))
	}
	if cfg.CacheTTL < 0 || cfg.NegativeCacheTTL < 0 || cfg.MaxCacheEntries < 0 {
		return nil, errors.New("kubernetes auth cache settings must not be negative")
	}

	a := &KubernetesAuthenticator{
		reviewer:        cfg.Reviewer,
		audience:        strings.TrimSpace(cfg.Audience),
		trustedNS:       cfg.TrustedNamespace,
		trustedSA:       cfg.TrustedServiceAccount,
		cacheTTL:        cfg.CacheTTL,
		negativeTTL:     cfg.NegativeCacheTTL,
		maxCacheEntries: cfg.MaxCacheEntries,
		clock:           cfg.Clock,
		log:             cfg.Logger,
		cache:           map[string]reviewCacheEntry{},
	}
	if a.audience == "" {
		a.audience = DefaultKubernetesAudience
	}
	if a.cacheTTL == 0 {
		a.cacheTTL = defaultKubernetesCacheTTL
	}
	if a.negativeTTL == 0 {
		a.negativeTTL = defaultKubernetesNegativeTTL
	}
	if a.maxCacheEntries == 0 {
		a.maxCacheEntries = defaultKubernetesCacheSize
	}
	if a.clock == nil {
		a.clock = clock.RealClock{}
	}
	if a.log.GetSink() == nil {
		a.log = logr.Discard()
	}
	return a, nil
}

// Authenticate implements Authenticator.
func (a *KubernetesAuthenticator) Authenticate(ctx context.Context, bearer string, header http.Header) (*Principal, error) {
	bearer = strings.TrimSpace(bearer)
	if bearer == "" {
		return nil, fmt.Errorf("%w: empty token", ErrInvalidToken)
	}

	caller, err := a.resolveCaller(ctx, bearer)
	if err != nil {
		return nil, err
	}

	if caller.namespace == a.trustedNS && caller.name == a.trustedSA {
		return a.endUserPrincipal(caller, header)
	}
	return &Principal{
		Subject:   fmt.Sprintf("sa:%s/%s", caller.namespace, caller.name),
		Groups:    []string{"sa-ns:" + caller.namespace},
		ExpiresAt: caller.expiresAt,
	}, nil
}

// endUserPrincipal builds the principal for the trusted UI from the identity headers it sets.
func (a *KubernetesAuthenticator) endUserPrincipal(caller *serviceAccount, header http.Header) (*Principal, error) {
	subject := strings.TrimSpace(header.Get(HeaderUser))
	if subject == "" {
		return nil, fmt.Errorf("%w: the UI did not say which user it is acting for", ErrInvalidToken)
	}
	if !validIdentityValue(subject, maxIdentityLen) {
		return nil, fmt.Errorf("%w: malformed end-user subject", ErrInvalidToken)
	}

	email := strings.TrimSpace(header.Get(HeaderEmail))
	if email != "" && !validIdentityValue(email, maxEmailLen) {
		return nil, fmt.Errorf("%w: malformed end-user email", ErrInvalidToken)
	}

	var groups []string
	if raw := header.Get(HeaderGroups); strings.TrimSpace(raw) != "" {
		for _, g := range strings.Split(raw, ",") {
			g = strings.TrimSpace(g)
			if g == "" {
				continue
			}
			if !validIdentityValue(g, maxIdentityLen) {
				return nil, fmt.Errorf("%w: malformed end-user group", ErrInvalidToken)
			}
			groups = append(groups, g)
		}
		if len(groups) > maxGroups {
			return nil, fmt.Errorf("%w: too many end-user groups", ErrInvalidToken)
		}
	}

	return &Principal{
		Subject:   subject,
		Email:     email,
		Groups:    groups,
		ExpiresAt: caller.expiresAt,
	}, nil
}

// validIdentityValue rejects empty, oversized and control-character values, so a header cannot
// smuggle separators or log-forging characters into subjects and groups.
func validIdentityValue(v string, limit int) bool {
	if v == "" || len(v) > limit {
		return false
	}
	return !strings.ContainsFunc(v, unicode.IsControl)
}

// resolveCaller reviews the token, consulting the cache first.
func (a *KubernetesAuthenticator) resolveCaller(ctx context.Context, token string) (*serviceAccount, error) {
	key := cacheKey(token)
	now := a.clock.Now()

	a.mu.Lock()
	if entry, ok := a.cache[key]; ok {
		if now.Before(entry.expiresAt) {
			a.mu.Unlock()
			if entry.caller == nil {
				return nil, fmt.Errorf("%w: token was rejected", ErrInvalidToken)
			}
			return entry.caller, nil
		}
		delete(a.cache, key)
	}
	a.mu.Unlock()

	review, err := a.reviewer.Create(ctx, &authv1.TokenReview{
		Spec: authv1.TokenReviewSpec{Token: token, Audiences: []string{a.audience}},
	}, metav1.CreateOptions{})
	if err != nil {
		// Not cached: an outage must not turn into a remembered rejection.
		return nil, fmt.Errorf("%w: %v", ErrAuthUnavailable, err)
	}

	caller, reason := a.callerFromReview(review)
	if caller == nil {
		a.log.V(1).Info("token rejected", "reason", reason)
		a.store(key, reviewCacheEntry{expiresAt: now.Add(a.negativeTTL)}, now)
		return nil, fmt.Errorf("%w: token was rejected", ErrInvalidToken)
	}

	caller.expiresAt = tokenExpiry(token)
	if !caller.expiresAt.IsZero() {
		ttl := a.cacheTTL
		if remaining := caller.expiresAt.Sub(now); remaining < ttl {
			ttl = remaining
		}
		if ttl > 0 {
			a.store(key, reviewCacheEntry{caller: caller, expiresAt: now.Add(ttl)}, now)
		}
	}
	return caller, nil
}

// callerFromReview turns a TokenReview answer into a caller, or explains why it is not acceptable.
func (a *KubernetesAuthenticator) callerFromReview(review *authv1.TokenReview) (*serviceAccount, string) {
	if review == nil || !review.Status.Authenticated {
		return nil, "not authenticated"
	}
	// The request asked for one audience, but check the answer too rather than trust the filter.
	audienceOK := false
	for _, aud := range review.Status.Audiences {
		if aud == a.audience {
			audienceOK = true
			break
		}
	}
	if !audienceOK {
		return nil, "audience mismatch"
	}

	// system:serviceaccount:<namespace>:<name>. Human users and other principals are not accepted.
	parts := strings.Split(review.Status.User.Username, ":")
	if len(parts) != 4 || parts[0] != "system" || parts[1] != "serviceaccount" || parts[2] == "" || parts[3] == "" {
		return nil, "not a ServiceAccount token"
	}
	return &serviceAccount{namespace: parts[2], name: parts[3]}, ""
}

// store records an entry, keeping the cache within its size limit.
func (a *KubernetesAuthenticator) store(key string, entry reviewCacheEntry, now time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()

	if _, exists := a.cache[key]; !exists && len(a.cache) >= a.maxCacheEntries {
		for k, e := range a.cache {
			if !now.Before(e.expiresAt) {
				delete(a.cache, k)
			}
		}
		for len(a.cache) >= a.maxCacheEntries {
			var oldestKey string
			var oldest time.Time
			for k, e := range a.cache {
				if oldestKey == "" || e.expiresAt.Before(oldest) {
					oldestKey, oldest = k, e.expiresAt
				}
			}
			delete(a.cache, oldestKey)
		}
	}
	a.cache[key] = entry
}

// cacheKey hashes the token so the cache never holds a usable credential.
func cacheKey(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// tokenExpiry reads the exp claim of a JWT-shaped token without verifying it. That is safe here
// only because the token has already been authenticated by TokenReview; the value is used to keep
// a cache entry from outliving the token, never to trust it. The zero time means "unknown".
func tokenExpiry(token string) time.Time {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return time.Time{}
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return time.Time{}
	}
	var claims struct {
		Exp float64 `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil || claims.Exp <= 0 {
		return time.Time{}
	}
	return time.Unix(int64(claims.Exp), 0)
}
