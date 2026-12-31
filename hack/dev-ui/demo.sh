#!/usr/bin/env bash
# Runs the Hibernator Web UI against a throwaway local cluster, with demo data.
#
# Started by `make demo-ui`. It needs no container runtime and no OAuth app:
#   1. an envtest kube-apiserver + etcd with the Hibernator CRDs
#   2. demo plans, a connector, an exception and an access policy
#   3. the controller with hibernator-api enabled (port 8090)
#   4. the UI dev server (port 3000)
# Sign-in normally goes through GitHub or GitLab, so the UI runs with development
# sign-in (BFF_DEV_LOGIN) and offers the two demo users instead. Everything stops
# on Ctrl-C.
#
# The UI and hibernator-api trust each other the way they do in a cluster: the demo
# creates the UI's ServiceAccount, mints it a token for the audience hibernator-api,
# and starts the controller trusting that ServiceAccount, so hibernator-api checks the
# token with a TokenReview against the throwaway API server.
#
# Ports can be moved with API_PORT, UI_PORT, METRICS_PORT, PROBE_PORT, GRPC_PORT and
# WEBSOCKET_PORT.
#
# Requires KUBEBUILDER_ASSETS (the Makefile sets it), plus go, node and npm.

set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
DEMO_DIR="${ROOT}/hack/dev-ui/demo"
API_PORT="${API_PORT:-8090}"
# DEMO_AUTH=proxy runs the UI behind a mock SSO gateway (auth proxy mode) instead
# of development sign-in. The gateway takes the user-facing port.
DEMO_AUTH="${DEMO_AUTH:-devlogin}"
DEMO_PREFIX="${DEMO_PREFIX:-}"
GATEWAY_PORT="${GATEWAY_PORT:-3000}"
case "${DEMO_AUTH}" in
devlogin) UI_PORT="${UI_PORT:-3000}" ;;
proxy) UI_PORT="${UI_PORT:-3001}" ;;
*)
  echo "error: DEMO_AUTH must be 'devlogin' or 'proxy', got '${DEMO_AUTH}'" >&2
  exit 1
  ;;
esac
if [[ -n "${DEMO_PREFIX}" && "${DEMO_AUTH}" != proxy ]]; then
  echo "error: DEMO_PREFIX only applies with DEMO_AUTH=proxy" >&2
  exit 1
fi
if [[ -n "${DEMO_PREFIX}" && ! "${DEMO_PREFIX}" =~ ^(/[A-Za-z0-9._-]+)+$ ]]; then
  echo "error: DEMO_PREFIX must look like /hibernator" >&2
  exit 1
fi
METRICS_PORT="${METRICS_PORT:-8080}"
PROBE_PORT="${PROBE_PORT:-8081}"
GRPC_PORT="${GRPC_PORT:-9444}"
WEBSOCKET_PORT="${WEBSOCKET_PORT:-8082}"
# Signs the UI's session cookie. Only the UI knows it; the API never sees it.
SECRET="local-demo-secret-not-for-real-use-32chars"
UI_SERVICE_ACCOUNT=hibernator-ui
UI_NAMESPACE=hibernator-system

: "${KUBEBUILDER_ASSETS:?KUBEBUILDER_ASSETS is not set; run this through 'make demo-ui'}"

WORK="$(mktemp -d)"
PIDS=()
KEEP_LOGS=false

kill_tree() {
  local pid=$1 child
  for child in $(pgrep -P "${pid}" 2>/dev/null || true); do
    kill_tree "${child}"
  done
  kill "${pid}" 2>/dev/null || true
}

cleanup() {
  trap - EXIT INT TERM
  local i
  for ((i = ${#PIDS[@]} - 1; i >= 0; i--)); do
    kill_tree "${PIDS[i]}"
  done
  wait 2>/dev/null || true
  if [[ "${KEEP_LOGS}" == true ]]; then
    echo "Logs kept in ${WORK}"
  else
    rm -rf "${WORK}"
  fi
  echo "Demo stopped."
}
trap cleanup EXIT
trap 'exit 130' INT TERM

die() {
  echo "error: $*" >&2
  KEEP_LOGS=true
  exit 1
}

# wait_for <description> <log file> <command...>: retries for up to two minutes.
wait_for() {
  local what=$1 log=$2
  shift 2
  local i
  for ((i = 0; i < 120; i++)); do
    if "$@" >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  tail -n 20 "${log}" >&2 || true
  die "timed out waiting for ${what}"
}

for tool in go node npm; do
  command -v "${tool}" >/dev/null || die "${tool} is required"
done
ports=("${API_PORT}" "${UI_PORT}" "${METRICS_PORT}" "${PROBE_PORT}" "${GRPC_PORT}" "${WEBSOCKET_PORT}")
if [[ "${DEMO_AUTH}" == proxy ]]; then
  ports+=("${GATEWAY_PORT}")
fi
for port in "${ports[@]}"; do
  if nc -z localhost "${port}" 2>/dev/null; then
    die "port ${port} is already in use"
  fi
done

KUBECTL="${KUBEBUILDER_ASSETS}/kubectl"
[[ -x "${KUBECTL}" ]] || KUBECTL="$(command -v kubectl || true)"
[[ -n "${KUBECTL}" ]] || die "kubectl not found in KUBEBUILDER_ASSETS or PATH"

cd "${ROOT}"
mkdir -p bin

echo "==> Building"
go build -o bin/demo-envtest-cluster hack/dev-ui/envtest-cluster/main.go
go build -o bin/demo-controller ./cmd/controller
if [[ ! -d ui/node_modules ]]; then
  (cd ui && npm ci)
fi

export KUBECONFIG="${WORK}/kubeconfig"

echo "==> Starting local Kubernetes API server"
bin/demo-envtest-cluster "${KUBECONFIG}" >"${WORK}/envtest.log" 2>&1 &
PIDS+=($!)
wait_for "the API server" "${WORK}/envtest.log" "${KUBECTL}" get crd hibernateplans.hibernator.ardikabs.com

echo "==> Seeding demo data"
if valid_from="$(date -u -d '1 day ago' +%Y-%m-%dT%H:%M:%SZ 2>/dev/null)"; then
  valid_until="$(date -u -d '30 days' +%Y-%m-%dT%H:%M:%SZ)"
else
  valid_from="$(date -u -v-1d +%Y-%m-%dT%H:%M:%SZ)"
  valid_until="$(date -u -v+30d +%Y-%m-%dT%H:%M:%SZ)"
fi
sed -e "s|__VALID_FROM__|${valid_from}|g" -e "s|__VALID_UNTIL__|${valid_until}|g" \
  "${DEMO_DIR}/seed.yaml" | "${KUBECTL}" apply -f - >/dev/null
if [[ "${DEMO_AUTH}" == proxy ]]; then
  "${KUBECTL}" apply -f "${DEMO_DIR}/rbac-auth-proxy.yaml" >/dev/null
else
  "${KUBECTL}" apply -f "${DEMO_DIR}/rbac.yaml" >/dev/null
fi

echo "==> Creating the UI ServiceAccount and its token for hibernator-api"
"${KUBECTL}" -n "${UI_NAMESPACE}" create serviceaccount "${UI_SERVICE_ACCOUNT}" >/dev/null
# In a cluster the kubelet projects and rotates this token; here one long-lived
# token stands in for it.
(umask 077 && "${KUBECTL}" -n "${UI_NAMESPACE}" create token "${UI_SERVICE_ACCOUNT}" \
  --audience=hibernator-api --duration=12h >"${WORK}/api-token") ||
  die "could not mint a ServiceAccount token from the demo API server"

echo "==> Starting controller with hibernator-api on :${API_PORT}"
bin/demo-controller \
  --enable-api-server \
  --leader-elect=false \
  --enable-webhook=false \
  --metrics-bind-address=":${METRICS_PORT}" \
  --health-probe-bind-address=":${PROBE_PORT}" \
  --grpc-server-address=":${GRPC_PORT}" \
  --websocket-server-address=":${WEBSOCKET_PORT}" \
  --api-bind-address=":${API_PORT}" \
  "--api-trusted-sa-namespace=${UI_NAMESPACE}" \
  "--api-trusted-sa-name=${UI_SERVICE_ACCOUNT}" \
  --rbac-configmap-namespace=hibernator-system \
  --rbac-configmap-name=hibernator-rbac-cm \
  "--cost-rates-dir=${WORK}/cost-rates" \
  >"${WORK}/controller.log" 2>&1 &
PIDS+=($!)
wait_for "hibernator-api" "${WORK}/controller.log" curl -fs "localhost:${API_PORT}/api/v1/healthz"

if [[ "${DEMO_AUTH}" == proxy ]]; then
  GATEWAY_BASE="http://localhost:${GATEWAY_PORT}"
  echo "==> Starting Web UI on :${UI_PORT} (auth proxy mode, internal: only the gateway talks to it)"
  (
    cd ui
    exec env \
      HIBERNATOR_API_URL="http://localhost:${API_PORT}" \
      "BFF_API_TOKEN_FILE=${WORK}/api-token" \
      AUTH_PROXY_ENABLED=true \
      "AUTH_PROXY_JWKS_URL=${GATEWAY_BASE}/_demo/keys" \
      "AUTH_PROXY_JWT_ISSUER=${GATEWAY_BASE}/_demo" \
      AUTH_PROXY_JWT_AUDIENCE=hibernator-demo \
      "AUTH_PROXY_LOGOUT_URL=${GATEWAY_BASE}${DEMO_PREFIX}/_demo/sign_out" \
      PORT="${UI_PORT}" \
      ./node_modules/.bin/next dev
  ) >"${WORK}/ui.log" 2>&1 &
  PIDS+=($!)
  # Without a token the UI answers 401 on its routes, so only wait for the port.
  wait_for "the Web UI" "${WORK}/ui.log" nc -z localhost "${UI_PORT}"

  echo "==> Starting mock SSO gateway on :${GATEWAY_PORT} (open this one in the browser)"
  GATEWAY_PORT="${GATEWAY_PORT}" UI_URL="http://localhost:${UI_PORT}" PREFIX="${DEMO_PREFIX}" \
    node hack/dev-ui/auth-proxy-gateway/gateway.mjs >"${WORK}/gateway.log" 2>&1 &
  PIDS+=($!)
  wait_for "the gateway" "${WORK}/gateway.log" curl -fs "localhost:${GATEWAY_PORT}/_demo/keys"

  cat <<EOF

Web UI ready behind the mock SSO gateway: ${GATEWAY_BASE}${DEMO_PREFIX}/

The UI runs in auth proxy mode: it keeps no session and trusts the JWT the
gateway sends. Open the page and pick a user on the demo sign-in page:

  demo-admin  full access (group hibernator-admins)
  alice       team-a only, to see access control at work (group team-a)
  bob         on-call: read everything, suspend and resume team-a plans (group on-call)
  carol       read-only: view everything, change nothing (group viewers)
  auditor     read-only + Audit Trail access (group auditors)

The access policy binds these raw user and group names, with no github: prefix.
Open these in the browser to try the failure paths:

  ${GATEWAY_BASE}${DEMO_PREFIX}/_demo/rotate-key             new signing key (unknown-kid refresh)
  ${GATEWAY_BASE}${DEMO_PREFIX}/_demo/expire                 end your SSO session (next API call gets 401, page reloads)
  ${GATEWAY_BASE}${DEMO_PREFIX}/_demo/jwks-down?seconds=30   JWKS answers 503 (UI shows its unavailable panel)

Also try Sign out, and ${GATEWAY_BASE}${DEMO_PREFIX}/api/auth/me for your identity.
The gateway is a mock for this demo, not a real SSO. The demo cluster runs no
Jobs, so a plan inside its off-hours window stays Hibernating and has no logs.
Press Ctrl-C to stop everything.
EOF

  wait
  exit 0
fi

echo "==> Starting Web UI on :${UI_PORT}"
(
  cd ui
  exec env \
    HIBERNATOR_API_URL="http://localhost:${API_PORT}" \
    BFF_PUBLIC_URL="http://localhost:${UI_PORT}" \
    "BFF_API_TOKEN_FILE=${WORK}/api-token" \
    "BFF_SESSION_SECRET=${SECRET}" \
    BFF_SESSION_TTL_SECONDS=28800 \
    BFF_DEV_LOGIN=true \
    BFF_DEV_LOGIN_USERS="github:demo-admin,github:alice,github:bob,github:carol,github:auditor" \
    PORT="${UI_PORT}" \
    ./node_modules/.bin/next dev
) >"${WORK}/ui.log" 2>&1 &
PIDS+=($!)
wait_for "the Web UI" "${WORK}/ui.log" curl -fs "localhost:${UI_PORT}/api/auth/providers"

cat <<EOF

Web UI ready: http://localhost:${UI_PORT}

Sign-in normally goes through GitHub or GitLab, so the demo uses development
sign-in instead. Open the page and choose a user:

  github:demo-admin  full access
  github:alice       team-a only, to see access control at work
  github:bob         on-call: read everything, suspend and resume team-a plans
  github:carol       read-only: view everything, change nothing
  github:auditor     read-only + Audit Trail access

The demo cluster runs no Jobs, so a plan inside its off-hours window stays
Hibernating and has no logs. Press Ctrl-C to stop everything.
EOF

wait
