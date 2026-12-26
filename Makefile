# Makefile for Hibernator Operator
# ============================================================================

# ============================================================================
# Configuration
# ============================================================================

# Image configuration
IMG               ?= ghcr.io/ardikabs/hibernator:latest
RUNNER_IMG        ?= ghcr.io/ardikabs/hibernator-runner:latest
UI_IMG            ?= ghcr.io/ardikabs/hibernator-ui:latest
PLATFORMS         ?= linux/amd64,linux/arm64
GOLANGCI_VERSION  ?= 2.13.2

# CLI multi-platform configuration
CLI_PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64
CLI_DIST_DIR  := dist/kubectl-hibernator/$(VERSION)

# Version configuration
VERSION     ?= dev
COMMIT_HASH := $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
LDFLAGS     := -ldflags "-X github.com/ardikabs/hibernator/internal/version.Version=$(VERSION) -X github.com/ardikabs/hibernator/internal/version.CommitHash=$(COMMIT_HASH)"

# Go configuration
GOBIN ?= $(shell go env GOPATH)/bin
GOCMD ?= go

# Documentation configuration
DOCS_IMAGE ?= squidfunk/mkdocs-material:9.6.14
DOCS_DIR   := website

# Tool binaries
CONTROLLER_GEN_VERSION  ?= v0.21.0
CONTROLLER_GEN          ?= $(CURDIR)/bin/controller-gen-$(CONTROLLER_GEN_VERSION)
# Keep in sync with .github/workflows/helm.yaml
HELM_DOCS_VERSION   ?= v1.14.2
HELM_DOCS           ?= $(CURDIR)/bin/helm-docs-$(HELM_DOCS_VERSION)
ENVTEST             ?= $(GOBIN)/setup-envtest
GINKGO              ?= $(GOBIN)/ginkgo
MOCKERY             ?= $(GOBIN)/mockery
PROTOC_GEN_GO       ?= $(GOBIN)/protoc-gen-go
PROTOC_GEN_GO_GRPC  ?= $(GOBIN)/protoc-gen-go-grpc
CRD_REF_DOCS        ?= $(GOBIN)/crd-ref-docs
OAPI_CODEGEN        ?= $(GOBIN)/oapi-codegen

# Test configuration
COVERAGE_DIR        ?= .coverage
COVERAGE_PROFILE    ?= $(COVERAGE_DIR)/coverage.out
COVERAGE_HTML       ?= $(COVERAGE_DIR)/coverage.html
COVERAGE_THRESHOLD  ?= 50

# Unit test packages (exclude e2e, cmd, and generated files)
UNIT_TEST_PKGS ?= $(shell go list ./... | grep -vE '(/cmd/controller|/mocks|/test/e2e|/test/awsenv|/test/kind|/test/k8senv|/hibernator/ui(/|$$))')

# Colors for output
CYAN    := \033[36m
GREEN   := \033[32m
YELLOW  := \033[33m
RED     := \033[31m
RESET   := \033[0m

# ============================================================================
# Default target
# ============================================================================

.PHONY: all
all: generate fmt vet build

# ============================================================================
##@ General
# ============================================================================

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\n$(CYAN)Usage:$(RESET)\n  make $(GREEN)<target>$(RESET)\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  $(GREEN)%-20s$(RESET) %s\n", $$1, $$2 } /^##@/ { printf "\n$(CYAN)%s$(RESET)\n", substr($$0, 5) }' $(MAKEFILE_LIST)

# ============================================================================
##@ Development
# ============================================================================

.PHONY: generate
generate: controller-gen helm-docs docs-api-gen docs-executor-params-gen docs-sink-gen docs-cli-gen generate-executor-schemas ## Generate code (DeepCopy, CRDs), sync to Helm chart, and generate API reference and Helm chart docs.
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/..."
	$(CONTROLLER_GEN) crd paths="./api/..." output:crd:artifacts:config=config/crd/bases
	$(MAKE) --no-print-directory manifests
	@echo "$(CYAN)Syncing CRDs to Helm chart...$(RESET)"
	@cp -f config/crd/bases/*.yaml charts/hibernator/crds/
	@echo "$(GREEN)CRDs synced to charts/hibernator/crds/$(RESET)"
	$(HELM_DOCS) -t hack/CHART_README.md.gotmpl -c charts

.PHONY: manifests
manifests: controller-gen ## Generate the controller ClusterRole (config/rbac/role.yaml) from +kubebuilder:rbac markers.
	$(CONTROLLER_GEN) rbac:roleName=hibernator-controller paths="./internal/..." paths="./cmd/..." output:rbac:artifacts:config=config/rbac

.PHONY: generate-proto
generate-proto: protoc-gen-go protoc-gen-go-grpc ## Generate protobuf code from .proto files.
	@echo "$(CYAN)Generating protobuf code...$(RESET)"
	@command -v protoc >/dev/null 2>&1 || { echo "$(RED)Error: protoc not installed. Install from https://grpc.io/docs/protoc-installation/$(RESET)"; exit 1; }
	protoc --go_out=. --go_opt=paths=source_relative \
		--go-grpc_out=. --go-grpc_opt=paths=source_relative \
		api/streaming/v1alpha1/execution.proto
	@echo "$(GREEN)Protobuf code generated$(RESET)"

.PHONY: clean-proto
clean-proto: ## Clean generated protobuf files.
	@echo "$(CYAN)Cleaning generated protobuf files...$(RESET)"
	@rm -f api/streaming/v1alpha1/*.pb.go
	@echo "$(GREEN)Protobuf files cleaned$(RESET)"

.PHONY: generate-openapi
generate-openapi: oapi-codegen ## Generate Go server and model code from OpenAPI v1 contract.
	@echo "$(CYAN)Generating OpenAPI Go code...$(RESET)"
	@mkdir -p internal/api/v1
	$(OAPI_CODEGEN) -config api/openapi/v1/oapi-codegen.yaml api/openapi/v1/openapi.yaml
	@echo "$(GREEN)OpenAPI code generated in internal/api/v1/gen.go$(RESET)"

.PHONY: generate-executor-schemas
generate-executor-schemas: ## Generate executor parameter JSON Schemas (pkg/executorparams/schemas) from Go types.
	@echo "$(CYAN)Generating executor parameter schemas...$(RESET)"
	@$(GOCMD) run ./hack/tools/gen-executor-schemas/
	@echo "$(GREEN)Executor parameter schemas generated in pkg/executorparams/schemas$(RESET)"

.PHONY: fmt
fmt: ## Run go fmt.
	$(GOCMD) fmt ./...

.PHONY: vet
vet: ## Run go vet.
	$(GOCMD) vet ./...

bin/golangci-lint: bin/golangci-lint-${GOLANGCI_VERSION}
	@ln -sf golangci-lint-${GOLANGCI_VERSION} bin/golangci-lint

bin/golangci-lint-${GOLANGCI_VERSION}:
	@mkdir -p bin
	curl -sSfL https://raw.githubusercontent.com/golangci/golangci-lint/main/install.sh | sh -s -- -b bin v$(GOLANGCI_VERSION)
	@mv bin/golangci-lint "$@"

.PHONY: lint
lint: bin/golangci-lint ## Run golangci-lint (requires golangci-lint installed).
	@echo 'Linting code...'
	@bin/golangci-lint run

.PHONY: tidy
tidy: ## Run go mod tidy.
	$(GOCMD) mod tidy

.PHONY: verify
verify: generate fmt vet ## Verify code is properly formatted and generated.
	@if [ -n "$$(git status --porcelain)" ]; then \
		echo "$(RED)Error: Working directory is dirty after generate/fmt$(RESET)"; \
		git status --porcelain; \
		exit 1; \
	fi

# ============================================================================
##@ Testing
# ============================================================================

.PHONY: test
test: test-unit ## Run unit tests with coverage
	@echo ""
	@echo "$(CYAN)Coverage Summary:$(RESET)"
	@$(GOCMD) tool cover -func=$(COVERAGE_PROFILE) | tail -1
	@echo ""
	@echo "$(GREEN)Coverage report saved to: $(COVERAGE_PROFILE)$(RESET)"
	@echo "$(CYAN)Checking coverage threshold ($(COVERAGE_THRESHOLD)%)...$(RESET)"
	@echo ""
	@COVERAGE=$$($(GOCMD) tool cover -func=$(COVERAGE_PROFILE) | tail -1 | awk '{print $$3}' | sed 's/%//'); \
	if [ $$(echo "$$COVERAGE < $(COVERAGE_THRESHOLD)" | bc -l) -eq 1 ]; then \
		echo "$(RED)Coverage $$COVERAGE% is below threshold $(COVERAGE_THRESHOLD)%$(RESET)"; \
		exit 1; \
	else \
		echo "$(GREEN)Coverage $$COVERAGE% meets threshold $(COVERAGE_THRESHOLD)%$(RESET)"; \
	fi

.PHONY: test-unit
test-unit: $(COVERAGE_DIR) ## Run unit tests.
	@echo "$(CYAN)Running unit tests...$(RESET)"
	@$(GOCMD) test $(UNIT_TEST_PKGS) \
		-race \
		-cover \
		-coverprofile=$(COVERAGE_PROFILE) \
		-covermode=atomic \
		-count=1

.PHONY: test-all
test-all: test test-e2e ## Run all tests (unit + e2e).

.PHONY: test-e2e-local
test-e2e-local: envtest ## Run E2E tests in local process via `go test`. Note: this does not support parallel execution via Ginkgo multi-process.
	@echo "$(CYAN)Running E2E tests...$(RESET)"
	$(GOCMD) test ./test/e2e/... -v -tags=e2e -ginkgo.v

E2E_PROCS ?= 4
E2E_TIMEOUT ?= 1h

.PHONY: test-e2e
test-e2e: envtest ginkgo ## Run E2E tests in parallel via Ginkgo multi-process. Logs are captured and only shown on failure.
	@echo "$(CYAN)Running E2E tests (procs=$(E2E_PROCS), timeout=$(E2E_TIMEOUT))...$(RESET)"
	@KUBEBUILDER_ASSETS=$$($(ENVTEST) use -p path 2>/dev/null) $(GINKGO) --procs=$(E2E_PROCS) --timeout=$(E2E_TIMEOUT) --tags=e2e ./test/e2e/...

.PHONY: test-e2e-focus
test-e2e-focus: envtest ## Run E2E tests matching a specific prefix. Usage: make test-e2e-focus FOCUS="Notification"
	@if [ -z "$(FOCUS)" ]; then \
		echo "$(RED)Error: FOCUS is required. Usage: make test-e2e-focus FOCUS=\"Notification\"$(RESET)"; \
		exit 1; \
	fi
	@echo "$(CYAN)Running E2E tests with focus: $(FOCUS)...$(RESET)"
	@$(GOCMD) test ./test/e2e/ -v -tags=e2e -ginkgo.v -ginkgo.focus="$(FOCUS)"

.PHONY: test-awsenv
test-awsenv: ## Run AWS-environment executor integration tests (requires Floci on :4566, see test/awsenv/environments/floci/compose.yml).
	@echo "$(CYAN)Running AWS environment E2E tests...$(RESET)"
	@AWSENV_ENABLED=1 $(GOCMD) test ./test/awsenv/... -v -tags=awsenv -count=1

.PHONY: test-k8senv
test-k8senv: envtest ## Run Kubernetes API executor integration tests (envtest: Karpenter + WorkloadScaler, no cloud backend).
	@echo "$(CYAN)Running Kubernetes API integration tests...$(RESET)"
	@KUBEBUILDER_ASSETS=$$($(ENVTEST) use -p path 2>/dev/null) K8SENV_ENABLED=1 $(GOCMD) test ./test/k8senv/... -v -tags=k8senv -count=1

.PHONY: demo-ui
demo-ui: envtest ## Run the Web UI against a throwaway local cluster with demo data (no container runtime or OAuth app needed). Ctrl-C stops it.
	@KUBEBUILDER_ASSETS=$$($(ENVTEST) use -p path 2>/dev/null) hack/dev-ui/demo.sh

.PHONY: demo-ui-auth-proxy
demo-ui-auth-proxy: envtest ## Like demo-ui, but sign-in goes through a mock SSO gateway (auth proxy mode). Set DEMO_PREFIX=/hibernator to serve under a sub-path.
	@KUBEBUILDER_ASSETS=$$($(ENVTEST) use -p path 2>/dev/null) DEMO_AUTH=proxy hack/dev-ui/demo.sh

KIND ?= $(CURDIR)/bin/kind
.PHONY: kind-tool
kind-tool: ## Install kind to bin/.
	@test -s $(KIND) || { GOBIN=$(CURDIR)/bin go install sigs.k8s.io/kind@v0.29.0; }

.PHONY: test-kind
test-kind: kind-tool ## Full-chain kind E2E (builds images, provisions cluster, runs Go suite).
	@echo "$(CYAN)Running kind full-chain E2E tests...$(RESET)"
	@$(GOCMD) test ./test/kind/ -v -tags=kind -count=1 -timeout 60m

.PHONY: test-kind-schedule
test-kind-schedule: kind-tool ## Full-chain kind E2E including the real wall-clock schedule cycle (nightly). The schedule window is always relative to the test start (hibernate ~3m out, wakeup a fixed 5m later); no env pinning needed.
	@echo "$(CYAN)Running kind full-chain E2E including scheduler...$(RESET)"
	@RUN_KIND_SCHEDULE=1 $(GOCMD) test ./test/kind/ -v -tags=kind -count=1 -timeout 60m

.PHONY: test-pkg
test-pkg: ## Run tests for a specific package. Usage: make test-pkg PKG=./internal/scheduler/...
	@if [ -z "$(PKG)" ]; then \
		echo "$(RED)Error: PKG is required. Usage: make test-pkg PKG=./internal/scheduler/...$(RESET)"; \
		exit 1; \
	fi
	@echo "$(CYAN)Running tests for $(PKG)...$(RESET)"
	@$(GOCMD) test $(PKG) -v -race -count=1 -coverprofile=$(COVERAGE_DIR)/pkg-coverage.out
	@$(GOCMD) tool cover -func=$(COVERAGE_DIR)/pkg-coverage.out | tail -1

$(COVERAGE_DIR):
	@mkdir -p $(COVERAGE_DIR)

.PHONY: clean-coverage
clean-coverage: ## Clean coverage files.
	@rm -rf $(COVERAGE_DIR)
	@echo "$(GREEN)Coverage files cleaned$(RESET)"

# ============================================================================
##@ Build
# ============================================================================

.PHONY: build
build: generate fmt vet ## Build controller and runner binaries.
	@echo "$(CYAN)Building binaries (version=$(VERSION))...$(RESET)"
	$(GOCMD) build $(LDFLAGS) -o bin/controller ./cmd/controller
	$(GOCMD) build $(LDFLAGS) -o bin/runner ./cmd/runner
	$(GOCMD) build $(LDFLAGS) -o bin/kubectl-hibernator ./cmd/kubectl-hibernator
	@echo "$(GREEN)Binaries built: bin/controller, bin/runner, bin/kubectl-hibernator$(RESET)"

.PHONY: build-controller
build-controller: ## Build controller binary only.
	$(GOCMD) build $(LDFLAGS) -o bin/controller ./cmd/controller

.PHONY: build-runner
build-runner: ## Build runner binary only.
	$(GOCMD) build $(LDFLAGS) -o bin/runner ./cmd/runner

.PHONY: build-cli
build-cli: ## Build kubectl-hibernator CLI plugin binary only.
	$(GOCMD) build $(LDFLAGS) -o bin/kubectl-hibernator ./cmd/kubectl-hibernator

.PHONY: build-dist
build-dist: ## Build kubectl-hibernator CLI distribution for all platforms (darwin/linux amd64/arm64) with version.
	@./hack/build-dist.sh --version $(VERSION) --commit $(COMMIT_HASH) --output $(CLI_DIST_DIR) --platforms "$(CLI_PLATFORMS)"

.PHONY: run
run: generate fmt vet ## Run controller from source.
	$(GOCMD) run ./cmd/controller

.PHONY: docker-build
docker-build: docker-build-controller docker-build-runner docker-build-ui ## Build all docker images and push to registry.

.PHONY: docker-build-controller
docker-build-controller: ## Build controller docker image and push to registry.
	@echo "$(CYAN)Building Controller Docker image (version=$(VERSION))...$(RESET)"
	docker buildx build --push -t $(IMG) --platform $(PLATFORMS) --build-arg VERSION=$(VERSION) --build-arg COMMIT_HASH=$(COMMIT_HASH) -f Dockerfile --target controller .
	@echo "$(GREEN)Controller image built: $(IMG)$(RESET)"

.PHONY: docker-build-runner
docker-build-runner: ## Build runner docker image and push to registry.
	@echo "$(CYAN)Building Runner Docker image (version=$(VERSION))...$(RESET)"
	docker buildx build --push -t $(RUNNER_IMG) --platform $(PLATFORMS) --build-arg VERSION=$(VERSION) --build-arg COMMIT_HASH=$(COMMIT_HASH) -f Dockerfile --target runner .
	@echo "$(GREEN)Runner image built: $(RUNNER_IMG)$(RESET)"

.PHONY: docker-build-ui
docker-build-ui: ## Build Web UI (hibernator-ui) docker image and push to registry.
	@echo "$(CYAN)Building Web UI Docker image...$(RESET)"
	docker buildx build --push -t $(UI_IMG) --platform $(PLATFORMS) -f ui/Dockerfile ui
	@echo "$(GREEN)Web UI image built: $(UI_IMG)$(RESET)"

.PHONY: clean
clean: clean-coverage ## Clean build artifacts and coverage files.
	@rm -rf bin/
	@echo "$(GREEN)Build artifacts cleaned$(RESET)"

# ============================================================================
##@ Deployment
# ============================================================================

.PHONY: install
install: generate ## Install CRDs into the cluster.
	kubectl apply -f config/crd/bases

.PHONY: uninstall
uninstall: ## Uninstall CRDs from the cluster.
	kubectl delete -f config/crd/bases

.PHONY: deploy
deploy: install ## Deploy controller to the cluster.
	kubectl apply -k config/default

.PHONY: undeploy
undeploy: ## Undeploy controller from the cluster.
	kubectl delete -k config/default

# ============================================================================
##@ Tools
# ============================================================================

.PHONY: controller-gen
controller-gen: ## Download controller-gen (pinned to CONTROLLER_GEN_VERSION) into bin/ if necessary.
	@test -s $(CONTROLLER_GEN) || { \
		echo "$(CYAN)Installing controller-gen $(CONTROLLER_GEN_VERSION)...$(RESET)"; \
		GOBIN=$(CURDIR)/bin go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_GEN_VERSION) && \
		mv $(CURDIR)/bin/controller-gen $(CONTROLLER_GEN); \
	}

.PHONY: helm-docs
helm-docs: ## Download helm-docs (pinned to HELM_DOCS_VERSION) into bin/ if necessary.
	@test -s $(HELM_DOCS) || { \
		echo "$(CYAN)Installing helm-docs $(HELM_DOCS_VERSION)...$(RESET)"; \
		GOBIN=$(CURDIR)/bin go install github.com/norwoodj/helm-docs/cmd/helm-docs@$(HELM_DOCS_VERSION) && \
		mv $(CURDIR)/bin/helm-docs $(HELM_DOCS); \
	}

.PHONY: envtest
envtest: ## Download envtest locally if necessary.
	@test -s $(ENVTEST) || { \
		echo "$(CYAN)Installing setup-envtest...$(RESET)"; \
		go install sigs.k8s.io/controller-runtime/tools/setup-envtest@latest; \
	}

.PHONY: mockery
mockery: ## Download mockery locally if necessary.
	@test -s $(MOCKERY) || { \
		echo "$(CYAN)Installing mockery...$(RESET)"; \
		go install github.com/vektra/mockery/v2@latest; \
	}

.PHONY: protoc-gen-go
protoc-gen-go: ## Download protoc-gen-go locally if necessary.
	@test -s $(PROTOC_GEN_GO) || { \
		echo "$(CYAN)Installing protoc-gen-go...$(RESET)"; \
		go install google.golang.org/protobuf/cmd/protoc-gen-go@latest; \
	}

.PHONY: protoc-gen-go-grpc
protoc-gen-go-grpc: ## Download protoc-gen-go-grpc locally if necessary.
	@test -s $(PROTOC_GEN_GO_GRPC) || { \
		echo "$(CYAN)Installing protoc-gen-go-grpc...$(RESET)"; \
		go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest; \
	}

.PHONY: mocks-eks
mocks-eks: mockery ## Generate mocks for EKS executor clients.
	@echo "$(CYAN)Generating mocks for EKS executor...$(RESET)"
	$(MOCKERY) --name=EKSClient --dir=./internal/executor/eks --output=./internal/executor/eks/mocks --outpkg=mocks
	$(MOCKERY) --name=STSClient --dir=./internal/executor/eks --output=./internal/executor/eks/mocks --outpkg=mocks
	$(MOCKERY) --name=K8SClient --dir=./internal/executor/eks --output=./internal/executor/eks/mocks --outpkg=mocks
	@echo "$(GREEN)EKS mocks generated$(RESET)"

.PHONY: mocks-ec2
mocks-ec2: mockery ## Generate mocks for EC2 executor client.
	@echo "$(CYAN)Generating mocks for EC2 executor...$(RESET)"
	$(MOCKERY) --name=EC2Client --dir=./internal/executor/ec2 --output=./internal/executor/ec2/mocks --outpkg=mocks
	@echo "$(GREEN)EC2 mocks generated$(RESET)"

.PHONY: mocks-karpenter
mocks-karpenter: mockery ## Generate mocks for Karpenter executor client.
	@echo "$(CYAN)Generating mocks for Karpenter executor...$(RESET)"
	$(MOCKERY) --name=Client --dir=./internal/executor/karpenter --output=./internal/executor/karpenter/mocks --outpkg=mocks
	@echo "$(GREEN)Karpenter mocks generated$(RESET)"

.PHONY: mocks-rds
mocks-rds: mockery ## Generate mocks for RDS executor clients.
	@echo "$(CYAN)Generating mocks for RDS executor...$(RESET)"
	$(MOCKERY) --name=RDSClient --dir=./internal/executor/rds --output=./internal/executor/rds/mocks --outpkg=mocks
	$(MOCKERY) --name=STSClient --dir=./internal/executor/rds --output=./internal/executor/rds/mocks --outpkg=mocks
	@echo "$(GREEN)RDS mocks generated$(RESET)"

.PHONY: mocks-all
mocks-all: mocks-eks mocks-ec2 mocks-karpenter mocks-rds ## Generate all executor mocks.
	@echo "$(GREEN)All mocks generated successfully$(RESET)"

.PHONY: crd-ref-docs
crd-ref-docs: ## Download crd-ref-docs locally if necessary.
	@test -s $(CRD_REF_DOCS) || { \
		echo "$(CYAN)Installing crd-ref-docs...$(RESET)"; \
		go install github.com/elastic/crd-ref-docs@v0.3.0; \
	}

.PHONY: ginkgo
ginkgo: ## Download ginkgo CLI locally if necessary.
	@test -s $(GINKGO) || { \
		echo "$(CYAN)Installing ginkgo CLI...$(RESET)"; \
		go install github.com/onsi/ginkgo/v2/ginkgo@v2.34.0; \
	}

.PHONY: oapi-codegen
oapi-codegen: ## Download oapi-codegen locally if necessary.
	@test -s $(OAPI_CODEGEN) || { \
		echo "$(CYAN)Installing oapi-codegen...$(RESET)"; \
		go install github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.9.0; \
	}

.PHONY: tools
tools: controller-gen envtest ginkgo mockery protoc-gen-go protoc-gen-go-grpc crd-ref-docs oapi-codegen ## Install all required tools.

# ============================================================================
##@ Documentation
# ============================================================================

.PHONY: docs-serve
docs-serve: ## Serve the documentation site locally with live reload (requires Docker).
	@echo "$(CYAN)Starting docs server at http://localhost:8000 ...$(RESET)"
	docker run --rm -it -p 8000:8000 -v $(PWD):/app --workdir /app/$(DOCS_DIR) $(DOCS_IMAGE)

.PHONY: docs-api-gen
docs-api-gen: crd-ref-docs ## Generate API reference documentation from CRD types.
	@echo "$(CYAN)Generating API reference docs...$(RESET)"
	@$(CRD_REF_DOCS) \
		--source-path=api/v1alpha1 \
		--config=hack/tools/crd-ref-docs/config.yaml \
		--templates-dir=hack/tools/crd-ref-docs/templates \
		--output-path=$(DOCS_DIR)/docs/reference/api.md \
		--max-depth=100 \
		--renderer=markdown
	@echo "$(GREEN)API reference docs generated in $(DOCS_DIR)/docs/reference/api.md$(RESET)"

.PHONY: docs-executor-params-gen
docs-executor-params-gen: ## Generate executor parameters reference from Go types.
	@echo "$(CYAN)Generating executor parameters docs...$(RESET)"
	@$(GOCMD) run ./hack/tools/gen-executor-params-docs/
	@echo "$(GREEN)Executor parameters docs generated in $(DOCS_DIR)/docs/reference/executor-parameters.md$(RESET)"

.PHONY: docs-sink-gen
docs-sink-gen: ## Generate notification sink reference from Go types.
	@echo "$(CYAN)Generating notification sink docs...$(RESET)"
	@$(GOCMD) run ./hack/tools/gen-sink-docs/
	@echo "$(GREEN)Notification sink docs generated in $(DOCS_DIR)/docs/reference/notification-sinks.md$(RESET)"

.PHONY: docs-cli-gen
docs-cli-gen: ## Generate CLI command reference from the cobra tree.
	@echo "$(CYAN)Generating CLI reference docs...$(RESET)"
	@$(GOCMD) run ./hack/tools/gen-cli-docs/
	@echo "$(GREEN)CLI reference docs generated in $(DOCS_DIR)/docs/user-guides/cli.md$(RESET)"

.PHONY: docs-build
docs-build: ## Build the static documentation site into website/site/ (requires Docker).
	@echo "$(CYAN)Building documentation site...$(RESET)"
	docker run --rm -v $(PWD):/app --workdir=/app/$(DOCS_DIR) $(DOCS_IMAGE) build
	@echo "$(GREEN)Documentation built: $(DOCS_DIR)/site/$(RESET)"
