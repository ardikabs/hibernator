# hibernator-ui

The Web UI for Hibernator: a Next.js app that serves the pages and acts as the backend-for-frontend (BFF) in front of `hibernator-api`.

The BFF signs users in with GitHub or GitLab and keeps their identity in a short-lived `hibernator_token` cookie, signed with a key only the BFF knows. It forwards `/api/v1/*` calls and live event streams to the API with its own Kubernetes ServiceAccount token as the bearer token, and names the signed-in user in `X-Hibernator-User`, `X-Hibernator-Email` and `X-Hibernator-Groups` headers, which `hibernator-api` honors only for that ServiceAccount. It makes no permission decisions and does not call the Kubernetes API: `hibernator-api` is the only place access is checked.

For operating the UI (installation, sign-in, access control), see the [Web UI guide](../website/docs/user-guides/web-ui.md).

## Layout

| Path | Contents |
|------|----------|
| `src/app/(dashboard)/` | Pages: status board, connectors, plans, exceptions, upcoming, timeline |
| `src/app/api/auth/` | Sign-in, OAuth callback, logout and provider-list routes |
| `src/app/api/v1/[...path]/` | Proxy to `hibernator-api`, including the SSE streams |
| `src/components/` | Shared components and the fleet-events provider |
| `src/lib/auth/` | Session cookie, OAuth providers, cookies and public-origin handling |
| `src/lib/proxy/` | The proxy to `hibernator-api`, including how the BFF authenticates to it |
| `src/lib/api/` | Generated OpenAPI types and the typed client |
| `src/lib/views/`, `src/lib/forms/`, `src/lib/hooks/` | View models, form helpers and hooks, with unit tests next to them |
| `src/lib/executors/`, `src/lib/params/`, `src/components/params-editor.tsx` | The executor catalog, parameter validation, and the parameters form built from each executor's schema |
| `src/components/combobox.tsx` | The combobox used for executor types, time zones and connector names |
| `src/lib/theme.ts`, `src/components/theme-*.tsx`, `app-footer.tsx` | Light, dark and system appearance: the saved choice, the pre-paint script and the Appearance switch in the footer |
| `src/app/icon.svg` | Source of the browser icon. After editing it, run `node scripts/generate-icons.mjs` to rebuild `favicon.ico` and `apple-icon.png` |
| `src/lib/brand.ts` | The product name shown in the tab title, top bar and sign-in card (Hibernator Console) |

## Try It: One-Command Demo

```bash
make demo-ui
```

This starts a throwaway local Kubernetes API server (envtest, no container runtime), seeds demo plans, an exception and an access policy, creates the UI's ServiceAccount with a token for `hibernator-api`, then runs the controller with `hibernator-api` and the UI dev server. The UI and the API therefore trust each other the way they do in a cluster. It needs Go, Node.js 26 and `npm`, and uses ports 3000, 8090, 8080, 8081, 8082 and 9444. Move them with `API_PORT`, `UI_PORT`, `METRICS_PORT`, `PROBE_PORT`, `WEBSOCKET_PORT` and `GRPC_PORT`.

Sign-in normally goes through GitHub or GitLab, so the demo turns on [development sign-in](#development-sign-in). Open <http://localhost:3000> and choose a user:

| User | Access |
|------|--------|
| `github:demo-admin` | Everything |
| `github:alice` | Plans, exceptions and logs in the `team-a` namespace only, and read-only connectors |
| `github:bob` | On-call: read everything, suspend and resume team-a plans |
| `github:carol` | View everything, change nothing |

Press Ctrl-C to stop everything. The cluster runs no Jobs, so a plan that is inside its off-hours window stays `Hibernating` and has no logs. The seed data is in `hack/dev-ui/demo/`.

## Running Against a Real Cluster

You need Node.js 26, and a cluster with the Hibernator CRDs for the API to read. A UI running on your machine has no projected ServiceAccount token, so you mint one yourself; the controller trusts that ServiceAccount to name users.

1. Start Valkey:

    ```bash
    docker compose -f ../hack/dev-ui/compose.yaml up -d valkey
    ```

    The compose file also starts PostgreSQL. Nothing uses it yet, so it can stay off.

2. Create the UI's ServiceAccount and a token for `hibernator-api`:

    ```bash
    kubectl -n hibernator-system create serviceaccount hibernator-ui
    kubectl -n hibernator-system create token hibernator-ui --audience hibernator-api --duration 8h > /path/to/api-token
    ```

3. Run the controller with the API enabled, from the repository root:

    ```bash
    go run ./cmd/controller \
      --enable-api-server \
      --leader-elect=false \
      --enable-webhook=false \
      --valkey-addr=localhost:6379 \
      --api-bind-address=:8090 \
      --api-trusted-sa-namespace=hibernator-system \
      --api-trusted-sa-name=hibernator-ui \
      --rbac-configmap-namespace=hibernator-system \
      --rbac-configmap-name=hibernator-rbac-cm
    ```

4. Configure and start the UI:

    ```bash
    cp .env.example .env.local   # then set BFF_API_TOKEN_FILE, BFF_SESSION_SECRET and the OAuth client IDs
    npm ci
    npm run dev
    ```

    The UI is at <http://localhost:3000>. Register the OAuth application with the callback `http://localhost:3000/api/auth/callback/github` (or `/gitlab`). The token is read again as it nears expiry, so replace the file's contents with a fresh token when it runs out. [`hack/dev-ui/demo.sh`](../hack/dev-ui/demo.sh) does exactly this on a throwaway cluster.

## Configuration

The BFF reads these environment variables. In the Helm chart they come from `ui.*` values.

| Variable | Purpose | Default |
|----------|---------|---------|
| `HIBERNATOR_API_URL` | Upstream `hibernator-api` URL, server-side only | `http://localhost:8090` |
| `BFF_PUBLIC_URL` | Browser-facing origin, used for the OAuth callback URL. Must have no path; see [Hosting Constraint](#hosting-constraint). | derived from request headers |
| `BFF_API_TOKEN_FILE` | File holding the ServiceAccount token (audience `hibernator-api`). Re-read as it nears expiry. | `/var/run/secrets/hibernator/api/token` |
| `BFF_SESSION_SECRET` | Key that signs the session cookie, at least 32 characters. Used by the BFF alone. | none, required |
| `BFF_SESSION_TTL_SECONDS` | Lifetime of the session cookie | `900` |
| `BFF_COOKIE_SECURE` | `true` or `false` to override the `Secure` cookie flag | `true` in production |
| `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET` | GitHub OAuth application | none |
| `GITHUB_BASE_URL`, `GITHUB_API_URL` | GitHub Enterprise Server endpoints | github.com |
| `GITLAB_CLIENT_ID`, `GITLAB_CLIENT_SECRET` | GitLab OAuth application | none |
| `GITLAB_BASE_URL` | Self-managed GitLab | gitlab.com |
| `BFF_DEV_LOGIN` | `true` turns on [development sign-in](#development-sign-in). Refused in production. | off |
| `BFF_DEV_LOGIN_USERS` | Users offered by development sign-in | none |

A provider is offered on the sign-in page only when its client ID and secret are set.

`GET /api/auth/providers` doubles as the liveness and readiness probe. It returns 503 with the reason when `BFF_SESSION_SECRET` is missing or shorter than 32 characters, or `BFF_SESSION_TTL_SECONDS` is invalid, so a misconfigured pod never becomes Ready.

### Hosting Constraint

The UI must be served from the root of its own host, such as `https://hibernator.example.com/`. Serving it under a path prefix such as `https://example.com/hibernator/` is not supported, with or without a reverse proxy that rewrites the prefix.

The build has no `basePath`, so the HTML refers to `/_next/...` assets from the site root, and the browser code calls `/api/...` and redirects to root paths. A proxy that strips the prefix leaves those requests going to the wrong place. Next.js fixes `basePath` when the app is built, so the published image can't take a prefix at deploy time.

Give the UI a subdomain and set `BFF_PUBLIC_URL` (`ui.publicUrl` in the chart) to its origin. The OAuth callback is `<origin>/api/auth/callback/<provider>`.

## Development Sign-In

To work on the UI without registering an OAuth application, list the users to offer:

```bash
BFF_DEV_LOGIN=true
BFF_DEV_LOGIN_USERS="github:demo-admin,github:alice=team:acme/dev|org:acme"
```

The sign-in page then shows a "Continue as ..." button per user. Each entry is `subject`, or `subject=group|group` to put the user in groups, using the same subjects the OAuth providers produce, so the access policy matches as it would for a real login. Choosing a user makes the BFF create a normal session for them. `hibernator-api` still authenticates the BFF and applies the access policy, so you see exactly what that user would see.

It is a development tool:

- It is off unless `BFF_DEV_LOGIN` is exactly `true`, and it only signs in users named in `BFF_DEV_LOGIN_USERS`.
- The BFF refuses it when `NODE_ENV=production`, which the container image uses. The sign-in page shows an error and no buttons. The Helm chart has no value for it.
- Anyone who can open the page can sign in as any listed user, so keep it to `localhost`.

## Scripts

| Command | What it does |
|---------|--------------|
| `npm run dev` | Development server |
| `npm run build` | Production build (standalone output, used by the Dockerfile) |
| `npm run typecheck` | TypeScript check |
| `npm run lint` | ESLint |
| `npm test` | Unit tests (Vitest) |
| `npm run generate:api` | Regenerate `src/lib/api/schema.d.ts` from the OpenAPI contract |

## The API Contract

`../api/openapi/v1/openapi.yaml` is the source of truth for both sides. After changing it, regenerate the Go and TypeScript code and commit both:

```bash
make generate-openapi        # from the repository root
npm run generate:api         # from ui/
```

CI fails when either generated file is out of date.

The target parameters form reads each executor's JSON Schema from `GET /api/v1/executors`. The schemas are generated from `pkg/executorparams` and embedded in the API. After changing a parameter struct or `pkg/executorparams/catalog.go`, run `make generate-executor-schemas` and commit `pkg/executorparams/schemas/`. The UI tests read those files too, so they fail if the form and the schemas disagree.

## Container Image

```bash
docker build -f Dockerfile -t hibernator-ui .
```

The image runs the Next.js standalone server on port 3000 as a non-root user. Releases publish it as `ghcr.io/ardikabs/hibernator-ui`.
