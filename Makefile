SHELL := /usr/bin/env bash

# Image coordinates (override on the command line to retag)
REGISTRY                  ?= localhost:5000
CONTROLLER_IMG            ?= $(REGISTRY)/tokenpool-controller:latest
VIRTUAL_NODE_IMG          ?= $(REGISTRY)/tokenpool-virtual-node-provider:latest
AUTH_SERVICE_IMG          ?= $(REGISTRY)/tokenpool-auth-service:latest
LITELLM_CONFIG_MANAGER_IMG?= $(REGISTRY)/tokenpool-litellm-config-manager:latest
KV_ATLAS_IMG              ?= $(REGISTRY)/kv-atlas:latest

# Tools
CONTROLLER_GEN ?= $(shell go env GOPATH)/bin/controller-gen
CRD_BASES_DIR   = config/crd/bases

.PHONY: help
help:
	@echo "Build:"
	@echo "  build                Build the controller manager binary"
	@echo "  docker-build         Build controller container image"
	@echo "  docker-push          Push controller container image"
	@echo "  build-all            Build all component binaries"
	@echo "  docker-build-all     Build all component container images"
	@echo ""
	@echo "Codegen:"
	@echo "  manifests            Generate CRDs + RBAC"
	@echo "  generate             Generate deepcopy code"
	@echo ""
	@echo "Test:"
	@echo "  test                 Run all Go tests"
	@echo "  test-controller      Run controller tests"
	@echo "  vet                  Run go vet"
	@echo "  fmt                  Run go fmt"
	@echo ""
	@echo "Local dev (Kind):"
	@echo "  kind-up              Create the Kind cluster"
	@echo "  kind-tilt            Start Tilt against the Kind cluster"
	@echo "  kind-down            Tear down the Kind cluster"
	@echo ""
	@echo "Helm:"
	@echo "  helm-lint            Lint all Helm charts"

# ---- build ----

.PHONY: build
build:
	CGO_ENABLED=0 go build -o bin/manager ./cmd/manager

.PHONY: build-all
build-all: build
	$(MAKE) -C virtual-node-provider build
	$(MAKE) -C litellm-config-manager build
	@test -d tokenpool-auth-service && $(MAKE) -C tokenpool-auth-service build || true

.PHONY: docker-build
docker-build:
	docker build -t $(CONTROLLER_IMG) .

.PHONY: docker-push
docker-push:
	docker push $(CONTROLLER_IMG)

.PHONY: docker-build-all
docker-build-all: docker-build
	docker build -t $(VIRTUAL_NODE_IMG) virtual-node-provider
	docker build -t $(LITELLM_CONFIG_MANAGER_IMG) litellm-config-manager
	@test -f tokenpool-auth-service/Dockerfile && docker build -t $(AUTH_SERVICE_IMG) tokenpool-auth-service || true
	@test -f kv-atlas/Dockerfile && docker build -t $(KV_ATLAS_IMG) kv-atlas || true

# ---- codegen ----

.PHONY: controller-gen
controller-gen:
	@command -v $(CONTROLLER_GEN) >/dev/null 2>&1 || go install sigs.k8s.io/controller-tools/cmd/controller-gen@latest

.PHONY: manifests
manifests: controller-gen
	$(CONTROLLER_GEN) rbac:roleName=manager-role crd paths="./api/..." output:crd:artifacts:config=$(CRD_BASES_DIR)

.PHONY: generate
generate: controller-gen
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/..."

# ---- test ----

.PHONY: fmt
fmt:
	go fmt ./...

.PHONY: vet
vet:
	go vet ./...

.PHONY: test
test: fmt vet
	go test ./... -coverprofile=coverage.out

.PHONY: test-controller
test-controller:
	go test ./internal/controller/... -v

# ---- local dev ----

.PHONY: kind-up
kind-up:
	bash hack/local/setup-kind.sh

.PHONY: kind-tilt
kind-tilt:
	cd hack/local && tilt up

.PHONY: kind-down
kind-down:
	kind delete cluster --name tokenpool

# ---- helm ----

.PHONY: helm-lint
helm-lint:
	@if [ -d charts ]; then \
		for chart in charts/*/; do helm lint "$$chart" || exit $$?; done; \
	else \
		echo "charts/ not yet ported"; \
	fi
