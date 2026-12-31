# Contributing to Hibernator

Thank you for your interest in contributing to Hibernator! We welcome contributions from the community to help improve and expand this project.

## Development

### Prerequisites

- Go 1.26+
- `make`
- Node.js 26 (only for the Web UI in `ui/`)
- A Kubernetes cluster (for testing)

### Build & Test

```bash
# Build controller
make build

# Build runner
make build-runner

# Run unit tests
make test

# Run E2E tests (full hibernation cycle)
make test-e2e

# Run linter
make lint
```

### Local Development

```bash
# Install CRDs
make install

# Run controller locally
make run

# Run tests with coverage
make test-coverage
```

### Web UI

The Web UI lives in `ui/` and has its own toolchain. To try it with demo data and no cluster, run `make demo-ui` (or `make demo-ui-auth-proxy` to run the same demo behind a mock SSO gateway, in auth proxy mode); see [`ui/README.md`](ui/README.md) for details and for running it against a real cluster.

```bash
cd ui
npm ci
npm run typecheck && npm run lint && npm test
```

The API contract, `api/openapi/v1/openapi.yaml`, generates code on both sides. After changing it, run `make generate-openapi` and `npm run generate:api` (in `ui/`) and commit the results. Executor parameter schemas are generated too: after changing a struct in `pkg/executorparams`, run `make generate-executor-schemas` and commit `pkg/executorparams/schemas/`. CI fails when any of them is stale.

## How to Contribute

1. **Read the RFCs**: Start with [`docs/proposals/0001-hibernate-operator.md`](docs/proposals/0001-hibernate-operator.md) for project architecture.
2. **Discuss first**: Open an issue for major changes before implementation to ensure alignment with the project's goals.
3. **Write tests**: Add unit tests for all new code and integration tests for new features.
4. **Update docs**: Keep the `README.md` and relevant RFCs synchronized with your changes. Documentation site source is in `website/docs/`.
5. **Submit a Pull Request**: Ensure your code passes all linting and test checks before submitting.

## Release Management

Hibernator follows Trunk-Based Development on `main` and uses [release-please](https://github.com/googleapis/release-please) (`.github/release-please/config.json` and `.github/release-please/manifest.json`) to manage releases independently for two packages:

- **App (`.`)** — Tags `vX.Y.Z`, prepends release notes to `CHANGELOG.md`, builds and uploads `kubectl-hibernator` CLI binaries to the GitHub Release, and publishes multi-arch Controller, Runner, and UI images to GHCR. Once stable images are published (skipped for `-rc` pre-releases), the workflow automatically bumps `charts/hibernator/Chart.yaml` (`appVersion`), syncs `charts/hibernator/README.md`, and refreshes any open Chart Release PR in-place using `GITHUB_TOKEN`.
- **Helm Chart (`charts/hibernator`)** — Tags `chart-vX.Y.Z`, bumps `charts/hibernator/Chart.yaml` (`version`) and `charts/hibernator/README.md`, packages and pushes the OCI chart to `oci://ghcr.io/ardikabs/charts`, and publishes a GitHub Release (`make_latest: false` so `/releases/latest` always resolves to the App release).

### Standard Release

1. Merge Conventional Commits PRs into `main`.
2. `release-please` opens and updates standing Release PRs (`chore(release): X.Y.Z` for App, `chore(charts): release X.Y.Z` for Chart).
3. Review the generated `CHANGELOG.md` entry and version bump, then merge the App Release PR first (wait for `Publish Image` + `Sync Chart appVersion` to complete so the Chart Release PR rebases onto the updated `appVersion`), then merge the Chart Release PR if one is open.

> **Note on Breaking Changes:** Because Hibernator is `>= 1.0.0`, `BREAKING CHANGE` / `!` commits propose a major bump (`2.0.0`) in the Release PR. To keep a breaking change within `1.x`, override the target version with a `Release-As:` commit footer before merging the Release PR.

### Experimental Release Candidates (RC)

To test experimental changes before cutting a stable release:

1. Include a `Release-As` footer in the squash commit body of an App PR (touching files outside `charts/hibernator/` so it scopes only to the App package):
   ```text
   feat(ui): experimental dashboard layout

   Release-As: 1.14.0-rc.1
   ```
2. Merge the resulting `chore(release): 1.14.0-rc.1` PR. `release-please` automatically flags `v1.14.0-rc.1` as a GitHub **Pre-release**, publishes `1.14.0-rc.1` container images (without moving the `1.14` minor tag), and uploads CLI tarballs.
3. For subsequent RCs, use `Release-As: 1.14.0-rc.2`.
4. To graduate from an RC to stable, include `Release-As: 1.14.0` in the graduating commit body and merge the `chore(release): 1.14.0` PR.

## License

By contributing, you agree that your contributions will be licensed under the [Apache License 2.0](LICENSE).
