# Central HTTP client (retryablehttp-only) — Design

Status: **Approved by requester direction (2026-12-15)**; details below are the builder's calls unless marked "requested".
Date: 2026-12-15

## 1. Intent (requested)

Today seven places build their own `net/http` client: `http.DefaultClient` defaults in the Slack, Telegram and
webhook notification sinks; `http.Client{}` in the cost catalog fetcher (`internal/cost/catalog/fetch.go`) and its
byte-counting wrapper (`runner.go`); the runner-to-controller webhook client (`internal/streaming/client`); the
kubectl plugin's version checker (`cmd/kubectl-hibernator/cli/version`); and `http.DefaultTransport` fallbacks in
`pkg/ratelimit` and `pkg/k8sutil`. Only the notification package derives its client from `go-retryablehttp`.

The requester wants **`go-retryablehttp` to be the only way an `http.Client` is created**: one dedicated package
(promoted from the notification package's `newHTTPClient`), initialised once at each binary's `main` wiring and
injected into consumers. Code must not be able to use `http.DefaultClient`, `http.Get`, ad-hoc `http.Client{}` etc.

## 2. Scope

In scope: every non-test `http.Client` / `http.Transport` creation and every use of `http.DefaultClient`,
`http.DefaultTransport`, `http.Get|Head|Post|PostForm` in this module (controller, runner, kubectl plugin).
Out of scope: clients created inside third-party SDKs (AWS SDK, client-go, gRPC); `httptest` usage in tests;
`http.Server`.

## 3. Design

New package **`pkg/httpclient`** (public `pkg/` like `pkg/ratelimit`, importable by all three binaries):

- `Config` — `Name`, per-attempt `Timeout`, `RetryMax` (0 disables retries), `RetryWaitMin/Max`, optional
  `CheckRetry` and `Backoff`, optional `ResponseHook`, optional `WrapTransport func(http.RoundTripper)
  http.RoundTripper` (applied around the base transport, *inside* the retry loop so every attempt is wrapped; used
  for rate limiting and byte counting), `Log logr.Logger`.
- `Factory` — `NewFactory(log, defaults Config)` is called once in each `main`; `(*Factory).New(Config) *http.Client`
  merges per-use overrides into the defaults, builds a `retryablehttp.Client`, and returns `StandardClient()`.
  The notification package's existing settings (RetryMax 10, 1 s–30 s waits, 30 s per-attempt timeout, 429
  logging hook, rate-limit transport wrapper) become the notification call site's `Config`, not package defaults.
- `BaseTransport() *http.Transport` — a clone of `http.DefaultTransport` (keeps `HTTP(S)_PROXY`, dial timeout,
  keep-alive and idle limits). It is the only place in the module that touches `http.DefaultTransport`.
- A retryablehttp-to-logr logger adapter (verbosity 1) used when `Config.Log` is set.

Consumers receive an `*http.Client` by constructor injection; none has a default:

| Consumer | Change |
|---|---|
| Slack / Telegram / webhook sinks | constructor requires the client (no `http.DefaultClient` default); `notification.New` builds it from the factory |
| `internal/notification` | `newHTTPClient` removed; uses `Factory` + rate-limit `WrapTransport` |
| `internal/cost/catalog` Fetcher + Runner | client injected from the factory; byte counting via `WrapTransport` instead of cloning `http.Client` |
| `internal/streaming/client` WebhookClient | takes the client in its options |
| kubectl plugin version checker | takes the client; built in the plugin's `main` wiring |
| `pkg/ratelimit`, `pkg/k8sutil` | nil-base fallback uses `httpclient.BaseTransport()` instead of `http.DefaultTransport` |

### Retry semantics that need care
- `retryablehttp` retries only until response headers arrive (connection errors, 5xx, 429; not 404 with the default
  policy). It cannot retry a body that fails mid-stream.
- The cost fetcher currently has its own loop (3 retries, plus a mid-body retry via `trackedReader`). Decision:
  the factory client owns **request-level** retries (default policy, `RetryMax` 3, short waits configurable for
  tests); the fetcher keeps only its **mid-body re-fetch** loop. Worst case is therefore bounded but multiplicative
  (documented in code). Tests inject tiny waits through `Config`.
- Streaming downloads use `Timeout` 0 on the HTTP client (per-attempt deadlines would kill long bodies) and rely
  on the caller's context, exactly as the fetcher does today with its 30-minute per-request timeout (kept via a
  context deadline).

### Enforcement
A Go test (`pkg/httpclient/policy_test.go`, runs under `go test ./...` in CI) parses every non-test `.go` file of the module
and fails on: a composite literal of `http.Client` or `http.Transport`; selectors `http.DefaultClient`,
`http.DefaultTransport`; calls to `http.Get`, `http.Head`, `http.Post`, `http.PostForm`. Allowlist: `pkg/httpclient`
only. (A `forbidigo` rule cannot tell an `http.Client` literal from a legitimate `*http.Client` parameter, which
this design needs everywhere, so the AST test is the precise tool.)

## 4. Goals / non-goals / anti-goals

Goals: one construction path; wiring at `main`; no default client reachable; behaviour preserved for notifications,
cost downloads, runner callbacks and the plugin's update check.
Non-goals: changing SDK-internal clients; changing retry budgets of existing call sites beyond what the factory
needs; adding new HTTP features.
Anti-goals: double-retry storms (request-level retries multiplied by outer loops without bounds); tests that now
sleep for real backoff; any call site silently falling back to a default client.

## 5. Work breakdown (this document also serves as the plan)

1. `pkg/httpclient` (Config, Factory, BaseTransport, logr adapter) with tests.
2. Notification + sinks + ratelimit fallback; controller wiring.
3. Cost catalog fetcher/runner; controller wiring; tests adapted to factory clients with tiny waits.
4. Streaming client (runner binary wiring), kubectl plugin version checker (plugin wiring), `pkg/k8sutil` fallback.
5. `pkg/httpclient/policy_test.go` policy test, docs note, final verification (build, vet, full unit suite with `-race`).

## 6. Left to the builder

Exact option names and functional-option style; whether the logr adapter lives in `pkg/httpclient` or its own file;
how the runner and plugin `main` functions obtain a logger for the factory.
