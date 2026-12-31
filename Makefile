# Image URL to use all building/pushing image targets
IMG ?= controller:latest
# Version of the binaries and images, read from the VERSION file.
APP_VERSION ?= $(shell tr -d '[:space:]' < VERSION)
# YEAR defines the year value used for substituting the YEAR placeholder in the boilerplate header.
YEAR ?= $(shell date +%Y)

# Get the currently used golang install path (in GOPATH/bin, unless GOBIN is set)
ifeq (,$(shell go env GOBIN))
GOBIN=$(shell go env GOPATH)/bin
else
GOBIN=$(shell go env GOBIN)
endif

# CONTAINER_TOOL defines the container tool to be used for building images.
# It defaults to podman when it is installed, otherwise docker. Override it on
# the command line if needed, e.g. make docker-build CONTAINER_TOOL=docker.
CONTAINER_TOOL ?= $(shell command -v podman >/dev/null 2>&1 && echo podman || echo docker)

# Setting SHELL to bash allows bash commands to be executed by recipes.
# Options are set to exit when a recipe line exits non-zero or a piped command fails.
SHELL = /usr/bin/env bash -o pipefail
.SHELLFLAGS = -ec

.PHONY: all
all: build

##@ General

# The help target prints out all targets with their descriptions organized
# beneath their categories. The categories are represented by '##@' and the
# target descriptions by '##'. The awk command is responsible for reading the
# entire set of makefiles included in this invocation, looking for lines of the
# file as xyz: ## something, and then pretty-format the target and help. Then,
# if there's a line with ##@ something, that gets pretty-printed as a category.
# More info on the usage of ANSI control characters for terminal formatting:
# https://en.wikipedia.org/wiki/ANSI_escape_code#SGR_parameters
# More info on the awk command:
# http://linuxcommand.org/lc3_adv_awk.php

.PHONY: help
help: ## Display this help.
	@awk 'BEGIN {FS = ":.*##"; printf "\nUsage:\n  make \033[36m<target>\033[0m\n"} /^[a-zA-Z_0-9-]+:.*?##/ { printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2 } /^##@/ { printf "\n\033[1m%s\033[0m\n", substr($$0, 5) } ' $(MAKEFILE_LIST)

##@ Development

.PHONY: manifests
manifests: controller-gen ## Generate WebhookConfiguration, ClusterRole and CustomResourceDefinition objects.
	"$(CONTROLLER_GEN)" rbac:roleName=manager-role crd webhook paths="./..." output:crd:artifacts:config=config/crd/bases

.PHONY: generate
generate: controller-gen ## Generate code containing DeepCopy, DeepCopyInto, and DeepCopyObject method implementations.
	"$(CONTROLLER_GEN)" object:headerFile="hack/boilerplate.go.txt",year=$(YEAR) paths="./..."

.PHONY: fmt
fmt: ## Run go fmt against code.
	go fmt ./...

.PHONY: vet
vet: ## Run go vet against code.
	go vet ./...

.PHONY: test
test: manifests generate fmt vet setup-envtest ## Run tests.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile=_build/coverage.out && grep -v -E '/zz_generated\.[^/]*:' _build/coverage.out > _build/coverage.tmp && mv _build/coverage.tmp _build/coverage.out

.PHONY: test-unit
test-unit: setup-envtest ## Run unit tests (envtest, no cluster required) and write coverage.out.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test $$(go list ./... | grep -v /e2e) -coverprofile=_build/coverage.out && grep -v -E '/zz_generated\.[^/]*:' _build/coverage.out > _build/coverage.tmp && mv _build/coverage.tmp _build/coverage.out

.PHONY: test-integration
test-integration: ## Run k3d integration specs against the current kubeconfig cluster (controller must already be deployed).
	E2E_EXTERNAL_CLUSTER=true go test -tags=e2e ./test/e2e/ -v -ginkgo.v -ginkgo.focus="Experiment Controller on k3d"

.PHONY: test-verbose
test-verbose: setup-envtest ## Run unit tests with verbose output.
	KUBEBUILDER_ASSETS="$(shell "$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path)" go test -v $$(go list ./... | grep -v /e2e) -coverprofile=_build/coverage.out && grep -v -E '/zz_generated\.[^/]*:' _build/coverage.out > _build/coverage.tmp && mv _build/coverage.tmp _build/coverage.out

# The e2e suite runs against a k3d cluster that is already deployed, so test-e2e is
# the full k3d flow from test-k3d.
.PHONY: test-e2e
test-e2e: test-k3d ## Run the e2e tests on a k3d cluster (same as test-k3d).

K3D_CLUSTER ?= expo-test
K3D_IMG ?= localhost/expo:k3d
K3D_PODMAN_SOCKET ?= /run/podman/podman.sock

# k3d runs on rootful podman (sudo); see test/run-k3d-tests.sh.
.PHONY: test-k3d
test-k3d: ## Run e2e tests on a k3d cluster; the cluster is deleted when the run ends.
	@./test/run-k3d-tests.sh $(K3D_CLUSTER) $(K3D_IMG) true

.PHONY: test-k3d-gateway
test-k3d-gateway: ## Run the gateway traffic e2e specs on a k3d cluster with Envoy Gateway; the cluster is deleted when the run ends.
	@TRAFFIC_BACKEND=gateway ./test/run-k3d-tests.sh $(K3D_CLUSTER) $(K3D_IMG) true

.PHONY: test-k3d-shared-host
test-k3d-shared-host: ## Run only the shared canary host e2e spec on a k3d cluster; the cluster is deleted when the run ends.
	@E2E_FOCUS="Shared canary host through ingress-nginx" ./test/run-k3d-tests.sh $(K3D_CLUSTER) $(K3D_IMG) true

.PHONY: test-k3d-keep
test-k3d-keep: ## Run e2e tests on a k3d cluster and keep the cluster for debugging.
	@./test/run-k3d-tests.sh $(K3D_CLUSTER) $(K3D_IMG) false

# k3d needs the podman API service to see the cluster, so the service is started
# for the delete (a second start on a live socket fails harmlessly). The [p] in
# the pkill pattern keeps it from matching the recipe's own shell, whose command
# line contains the pattern text; a plain pattern killed make.
.PHONY: k3d-cleanup
k3d-cleanup: ## Delete the k3d test cluster and stop the rootful podman API service.
	@sudo podman system service --time=0 unix://$(K3D_PODMAN_SOCKET) > /dev/null 2>&1 & sleep 2
	@sudo env DOCKER_HOST=unix://$(K3D_PODMAN_SOCKET) k3d cluster delete $(K3D_CLUSTER) || true
	@sudo pkill -f "[p]odman system service --time=0 unix://$(K3D_PODMAN_SOCKET)" || true

.PHONY: k3d-logs
k3d-logs: ## View controller logs from k3d cluster
	@kubectl logs -f deployment/expo-controller-manager -n expo-system

##@ Lint

.PHONY: lint
lint: lint-copyright lint-fmt golangci-lint ## Run all checks: copyright headers, formatting, and golangci-lint
	"$(GOLANGCI_LINT)" run

.PHONY: lint-fmt
lint-fmt: golangci-lint ## Fail if Go files are not formatted (gofmt, goimports)
	"$(GOLANGCI_LINT)" fmt --diff

.PHONY: lint-fix
lint-fix: golangci-lint ## Format code and run golangci-lint with autofixes
	"$(GOLANGCI_LINT)" fmt
	"$(GOLANGCI_LINT)" run --fix

.PHONY: lint-config
lint-config: golangci-lint ## Verify golangci-lint linter configuration
	"$(GOLANGCI_LINT)" config verify

.PHONY: lint-copyright
lint-copyright: ## Verify every Go source file has a copyright header
	hack/check-copyright.sh

# Run the lint tools with the Go version from go.mod, the same version CI uses.
# The linter type-checks against the standard library of the toolchain it runs
# under, so a local Go that is newer or older than go.mod produces false
# typecheck errors. Setting GOTOOLCHAIN makes that version explicit.
GO_MOD_VERSION := $(shell awk '/^go /{print $$2; exit}' go.mod)
LINT_GOTOOLCHAIN ?= go$(GO_MOD_VERSION)

lint lint-fmt lint-fix lint-config: export GOTOOLCHAIN = $(LINT_GOTOOLCHAIN)

##@ Build

.PHONY: build
build: manifests generate fmt vet ## Build manager binary.
	go build -ldflags "-X main.version=$(APP_VERSION)" -o _build/manager cmd/main.go

.PHONY: build-cli
build-cli: ## Build the expo CLI into _build/expo, reporting the version from VERSION.
	mkdir -p _build
	go build -trimpath -ldflags "-s -w -X github.com/saleyn/expo/cmd/exp/cmd.version=$(APP_VERSION)" -o _build/expo ./cmd/exp

.PHONY: run
run: manifests generate fmt vet ## Run a controller from your host.
	go run ./cmd/main.go

# If you wish to build the manager image targeting other platforms you can use the --platform flag.
# (i.e. docker build --platform linux/arm64). However, you must enable docker buildKit for it.
# More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# Override BASE_IMAGE to build from another registry, e.g.
# make docker-build IMG=<img> BASE_IMAGE=docker.io/library/golang:1.26
.PHONY: docker-build
docker-build: ## Build docker image with the manager.
	$(CONTAINER_TOOL) build $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) --build-arg VERSION=$(APP_VERSION) -t ${IMG} .

.PHONY: docker-push
docker-push: ## Push docker image with the manager.
	$(CONTAINER_TOOL) push ${IMG}

# PLATFORMS defines the target platforms for the manager image be built to provide support to multiple
# architectures. (i.e. make docker-buildx IMG=myregistry/mypoperator:0.0.1). To use this option you need to:
# - be able to use docker buildx. More info: https://docs.docker.com/build/buildx/
# - have enabled BuildKit. More info: https://docs.docker.com/develop/develop-images/build_enhancements/
# - be able to push the image to your registry (i.e. if you do not set a valid value via IMG=<myregistry/image:<tag>> then the export will fail)
# To adequately provide solutions that are compatible with multiple platforms, you should consider using this option.
PLATFORMS ?= linux/arm64,linux/amd64,linux/s390x,linux/ppc64le
.PHONY: docker-buildx
docker-buildx: ## Build and push docker image for the manager for cross-platform support
	# copy existing Dockerfile and insert --platform=${BUILDPLATFORM} into Dockerfile.cross, and preserve the original Dockerfile
	sed -e '1 s/\(^FROM\)/FROM --platform=\$$\{BUILDPLATFORM\}/; t' -e ' 1,// s//FROM --platform=\$$\{BUILDPLATFORM\}/' Dockerfile > Dockerfile.cross
	- $(CONTAINER_TOOL) buildx create --name expo-builder
	$(CONTAINER_TOOL) buildx use expo-builder
	- $(CONTAINER_TOOL) buildx build --push --platform=$(PLATFORMS) $(if $(BASE_IMAGE),--build-arg BASE_IMAGE=$(BASE_IMAGE)) --build-arg VERSION=$(APP_VERSION) --tag ${IMG} -f Dockerfile.cross .
	- $(CONTAINER_TOOL) buildx rm expo-builder
	rm Dockerfile.cross

.PHONY: build-installer
build-installer: manifests generate kustomize ## Generate a consolidated YAML with CRDs and deployment.
	mkdir -p dist
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default > dist/install.yaml

##@ Deployment

ifndef ignore-not-found
  ignore-not-found = false
endif

.PHONY: install
install: manifests kustomize ## Install CRDs into the K8s cluster specified in ~/.kube/config.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" apply -f -; else echo "No CRDs to install; skipping."; fi

.PHONY: uninstall
uninstall: manifests kustomize ## Uninstall CRDs from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	@out="$$( "$(KUSTOMIZE)" build config/crd 2>/dev/null || true )"; \
	if [ -n "$$out" ]; then echo "$$out" | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -; else echo "No CRDs to delete; skipping."; fi

.PHONY: deploy
deploy: manifests kustomize ## Deploy controller to the K8s cluster specified in ~/.kube/config.
	cd config/manager && "$(KUSTOMIZE)" edit set image controller=${IMG}
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" apply -f -

.PHONY: undeploy
undeploy: kustomize ## Undeploy controller from the K8s cluster specified in ~/.kube/config. Call with ignore-not-found=true to ignore resource not found errors during deletion.
	"$(KUSTOMIZE)" build config/default | "$(KUBECTL)" delete --ignore-not-found=$(ignore-not-found) -f -

##@ Dependencies

## Location to install dependencies to
LOCALBIN ?= $(shell pwd)/_build
$(LOCALBIN):
	mkdir -p "$(LOCALBIN)"

## Tool Binaries
KUBECTL ?= kubectl
KUSTOMIZE ?= $(LOCALBIN)/kustomize
CONTROLLER_GEN ?= $(LOCALBIN)/controller-gen
ENVTEST ?= $(LOCALBIN)/setup-envtest
GOLANGCI_LINT = $(LOCALBIN)/golangci-lint
GOLANGCI_LINT_CUSTOM_STAMP = $(LOCALBIN)/.golangci-lint-custom-$(GOLANGCI_LINT_VERSION)

## Tool Versions
KUSTOMIZE_VERSION ?= v5.8.1
CONTROLLER_TOOLS_VERSION ?= v0.22.0

#ENVTEST_VERSION is the controller-runtime version to use for setup-envtest, derived from go.mod
ENVTEST_VERSION ?= $(shell v='$(call gomodver,sigs.k8s.io/controller-runtime)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_VERSION manually (controller-runtime replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v")

#ENVTEST_K8S_VERSION is the version of Kubernetes to use for setting up ENVTEST binaries (i.e. 1.31)
ENVTEST_K8S_VERSION ?= $(shell v='$(call gomodver,k8s.io/api)'; \
  [ -n "$$v" ] || { echo "Set ENVTEST_K8S_VERSION manually (k8s.io/api replace has no tag)" >&2; exit 1; }; \
  printf '%s\n' "$$v" | sed -E 's/^v?[0-9]+\.([0-9]+).*/1.\1/')

GOLANGCI_LINT_VERSION ?= v2.13.1
.PHONY: kustomize
kustomize: $(KUSTOMIZE) ## Download kustomize locally if necessary.
$(KUSTOMIZE): $(LOCALBIN)
	$(call go-install-tool,$(KUSTOMIZE),sigs.k8s.io/kustomize/kustomize/v5,$(KUSTOMIZE_VERSION))

.PHONY: controller-gen
controller-gen: $(CONTROLLER_GEN) ## Download controller-gen locally if necessary.
$(CONTROLLER_GEN): $(LOCALBIN)
	$(call go-install-tool,$(CONTROLLER_GEN),sigs.k8s.io/controller-tools/cmd/controller-gen,$(CONTROLLER_TOOLS_VERSION))

.PHONY: setup-envtest
setup-envtest: envtest ## Download the binaries required for ENVTEST in the local bin directory.
	@echo "Setting up envtest binaries for Kubernetes version $(ENVTEST_K8S_VERSION)..."
	@"$(ENVTEST)" use $(ENVTEST_K8S_VERSION) --bin-dir "$(LOCALBIN)" -p path || { \
		echo "Error: Failed to set up envtest binaries for version $(ENVTEST_K8S_VERSION)."; \
		exit 1; \
	}

.PHONY: envtest
envtest: $(ENVTEST) ## Download setup-envtest locally if necessary.
$(ENVTEST): $(LOCALBIN)
	$(call go-install-tool,$(ENVTEST),sigs.k8s.io/controller-runtime/tools/setup-envtest,$(ENVTEST_VERSION))

.PHONY: golangci-lint
golangci-lint: $(GOLANGCI_LINT) ## Download golangci-lint locally if necessary.
$(GOLANGCI_LINT): $(LOCALBIN)
	$(call go-install-tool,$(GOLANGCI_LINT),github.com/golangci/golangci-lint/v2/cmd/golangci-lint,$(GOLANGCI_LINT_VERSION))
	@if [ -f .custom-gcl.yaml ]; then \
		if [ ! -f "$(GOLANGCI_LINT_CUSTOM_STAMP)" ] || [ "$(GOLANGCI_LINT)-$(GOLANGCI_LINT_VERSION)" -nt "$(GOLANGCI_LINT_CUSTOM_STAMP)" ]; then \
			echo "Building custom golangci-lint with plugins..." && \
			$(GOLANGCI_LINT) custom --destination $(LOCALBIN) --name golangci-lint-custom && \
			mv -f $(LOCALBIN)/golangci-lint-custom "$(GOLANGCI_LINT)-$(GOLANGCI_LINT_VERSION)" && \
			touch "$(GOLANGCI_LINT_CUSTOM_STAMP)"; \
		fi; \
	fi

# go-install-tool will 'go install' any package with custom target and name of binary, if it doesn't exist
# $1 - target path with name of binary
# $2 - package url which can be installed
# $3 - specific version of package
##@ Release

# Usage: make bump-version            (increments the patch number, e.g. 0.1.0 -> 0.1.1)
#        make bump-version VSN=0.2.0  (sets the version explicitly)
# It also sets appVersion in dist/chart/Chart.yaml and charts/expo-experiments/Chart.yaml.
# Afterwards it asks whether to commit those files; only y or Y commits.
.PHONY: bump-version
bump-version: ## Set VERSION (patch bump by default, or VSN=<x.y.z>) and update README version references.
	@OLD=$$(tr -d '[:space:]' < VERSION); \
	if [ -n "$(VSN)" ]; then NEW="$(VSN)"; \
	else NEW=$$(echo "$$OLD" | awk -F'[.-]' '{print $$1"."$$2"."$$3+1}'); fi; \
	if ! echo "$$NEW" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+([-.][0-9A-Za-z.]+)?$$'; then \
		echo "ERROR: '$$NEW' is not a semantic version (e.g. 0.2.0)" >&2; exit 1; \
	fi; \
	if [ "$$NEW" = "$$OLD" ]; then echo "ERROR: VERSION is already $$OLD" >&2; exit 1; fi; \
	OLD_RE=$$(echo "$$OLD" | sed 's/\./\\./g'); \
	printf '%s\n' "$$NEW" > VERSION; \
	sed -i.bak -e "s/\\b$$OLD_RE\\b/$$NEW/g" README.md && rm -f README.md.bak; \
	for c in dist/chart/Chart.yaml charts/expo-experiments/Chart.yaml; do \
		sed -i.bak -e "s/^appVersion: \"$$OLD_RE\"/appVersion: \"$$NEW\"/" $$c && rm -f $$c.bak; \
		grep -q "^appVersion: \"$$NEW\"" $$c || { echo "ERROR: $$c appVersion is not $$NEW" >&2; exit 1; }; \
	done; \
	echo "Bumped version $$OLD -> $$NEW (VERSION, README.md and chart appVersion updated)"; \
	printf 'Commit VERSION, README.md and the chart files as "Bump version to %s"? [y/N] ' "$$NEW"; \
	read -r ANSWER || ANSWER=; \
	case "$$ANSWER" in \
		[yY]) git commit -m "Bump version to $$NEW" -- VERSION README.md dist/chart/Chart.yaml charts/expo-experiments/Chart.yaml && echo "Committed version $$NEW" ;; \
		*) echo "Not committed. To commit later: git commit -m 'Bump version to $$NEW' -- VERSION README.md dist/chart/Chart.yaml charts/expo-experiments/Chart.yaml" ;; \
	esac

define go-install-tool
@[ -f "$(1)-$(3)" ] && [ "$$(readlink -- "$(1)" 2>/dev/null)" = "$(1)-$(3)" ] || { \
set -e; \
package=$(2)@$(3) ;\
echo "Downloading $${package}" ;\
rm -f "$(1)" ;\
GOBIN="$(LOCALBIN)" go install $${package} ;\
mv "$(LOCALBIN)/$$(basename "$(1)")" "$(1)-$(3)" ;\
} ;\
ln -sf "$$(realpath "$(1)-$(3)")" "$(1)"
endef

define gomodver
$(shell go list -m -f '{{if .Replace}}{{.Replace.Version}}{{else}}{{.Version}}{{end}}' $(1) 2>/dev/null)
endef

HELM ?= helm
CHART_DIR ?= charts/expo-experiments
CHART_INPUTS ?= examples/experiments/dual-mode-example.yaml examples/experiments/dual-mode-warnings.yaml $(wildcard examples/apply/*.yaml)
CHART_GLOBALS ?= examples/config/globals.yaml
CHART_REPO_DIR ?= examples/experiment-repo
CHART_REPO_INPUTS ?= $(wildcard $(CHART_REPO_DIR)/experiments/*/*.yaml)
CHART_REPO_GLOBALS ?= $(CHART_REPO_DIR)/config/globals.yaml
# Each case is <globals file>,<experiment file>: the sample repository has its own globals.
CHART_CASES = $(foreach f,$(CHART_INPUTS),$(CHART_GLOBALS),$(f)) $(foreach f,$(CHART_REPO_INPUTS),$(CHART_REPO_GLOBALS),$(f))
CHART_GOLDEN_DIR ?= charts/expo-experiments/testdata
CHART_RENDER_DIR ?= _build/chart

.PHONY: chart-check
chart-check: build-cli ## Lint the Helm chart, render it for every example file, and lint those files with expo.
	@mkdir -p $(CHART_RENDER_DIR)
	$(HELM) lint $(CHART_DIR) --strict
	@for c in $(CHART_CASES); do \
		g=$${c%%,*}; f=$${c#*,}; \
		$(HELM) template check $(CHART_DIR) -f $$g -f $$f > /dev/null || { echo "helm template failed: $$f"; exit 1; }; \
	done
	@$(HELM) template check $(CHART_DIR) --set 'experiments[0].branch=feature/a' --set 'experiments[0].mode=synced' \
		--set 'experiments[0].image=app:1' --set 'experiments[0].traffic=split' --set 'experiments[0].host=a.example.com' \
		--set 'experiments[0].router=external' > /dev/null 2> "$(CHART_RENDER_DIR)/refused.txt" || true
	@grep -q 'router: external needs mode dynamic' "$(CHART_RENDER_DIR)/refused.txt" || \
		{ echo "a synced experiment with router: external must fail the render"; exit 1; }
	./_build/expo lint $(CHART_INPUTS) $(CHART_REPO_INPUTS) > /dev/null

.PHONY: chart-golden
chart-golden: ## Fail if the chart output for an example differs from its saved golden file.
	@mkdir -p $(CHART_RENDER_DIR)
	@for c in $(CHART_CASES); do \
		g=$${c%%,*}; f=$${c#*,}; b=$$(echo $${f#examples/} | tr / _); \
		$(HELM) template check $(CHART_DIR) -f $$g -f $$f > "$(CHART_RENDER_DIR)/$$b" || { echo "helm template failed: $$f"; exit 1; }; \
		diff -u "$(CHART_GOLDEN_DIR)/$$b" "$(CHART_RENDER_DIR)/$$b" || { echo "golden mismatch: $$f (run make chart-golden-update if the change is intended)"; exit 1; }; \
	done

.PHONY: chart-golden-update
chart-golden-update: ## Regenerate the golden files from the current chart output.
	@mkdir -p $(CHART_GOLDEN_DIR)
	@for c in $(CHART_CASES); do \
		g=$${c%%,*}; f=$${c#*,}; b=$$(echo $${f#examples/} | tr / _); \
		$(HELM) template check $(CHART_DIR) -f $$g -f $$f > "$(CHART_GOLDEN_DIR)/$$b" || { echo "helm template failed: $$f"; exit 1; }; \
	done

.PHONY: chart-schema
chart-schema: ## Validate the rendered objects against Kubernetes schemas (needs kubeconform).
	@mkdir -p $(CHART_RENDER_DIR)
	@for c in $(CHART_CASES); do \
		g=$${c%%,*}; f=$${c#*,}; \
		$(HELM) template check $(CHART_DIR) -f $$g -f $$f > "$(CHART_RENDER_DIR)/schema.yaml" && \
		hack/kubeconform-retry.sh -strict -summary -ignore-missing-schemas -kubernetes-version 1.30.0 "$(CHART_RENDER_DIR)/schema.yaml" || { echo "schema check failed: $$f"; exit 1; }; \
	done

.PHONY: controller-chart-check
controller-chart-check: ## Lint the controller Helm chart (dist/chart), render it for each traffic backend, and validate the output (needs kubeconform)
	@grep -q '^appVersion: "$(APP_VERSION)"' $(HELM_CHART_DIR)/Chart.yaml || \
		{ echo "$(HELM_CHART_DIR)/Chart.yaml appVersion must equal VERSION ($(APP_VERSION))"; exit 1; }
	$(HELM) lint $(HELM_CHART_DIR) --strict
	@mkdir -p "$(CHART_RENDER_DIR)"
	@for b in nginx gateway auto; do \
		$(HELM) template check $(HELM_CHART_DIR) --set manager.trafficBackend=$$b > "$(CHART_RENDER_DIR)/controller.yaml" || exit 1; \
		grep -q -- "--traffic-backend=$$b" "$(CHART_RENDER_DIR)/controller.yaml" || { echo "manager args lack --traffic-backend=$$b"; exit 1; }; \
		hack/kubeconform-retry.sh -strict -summary -ignore-missing-schemas -kubernetes-version 1.30.0 "$(CHART_RENDER_DIR)/controller.yaml" || exit 1; \
	done
	@if $(HELM) template check $(HELM_CHART_DIR) --set manager.trafficBackend=istio > /dev/null 2>&1; then \
		echo "an unknown manager.trafficBackend must fail the render"; exit 1; \
	fi
	@$(HELM) template check $(HELM_CHART_DIR) --set manager.defaultHostTrafficPercent=0 | \
		grep -q -- "--default-host-traffic-percent=0" || { echo "manager args lack --default-host-traffic-percent=0"; exit 1; }
	@if $(HELM) template check $(HELM_CHART_DIR) --set manager.defaultHostTrafficPercent=51 > /dev/null 2>&1; then \
		echo "a manager.defaultHostTrafficPercent over 50 must fail the render"; exit 1; \
	fi
	@$(HELM) template check $(HELM_CHART_DIR) --set manager.externalRouterDrain=2m | \
		grep -q -- "--external-router-drain=2m" || { echo "manager args lack --external-router-drain=2m"; exit 1; }
	@if $(HELM) template check $(HELM_CHART_DIR) --set manager.externalRouterDrain=-1s > /dev/null 2>&1; then \
		echo "a negative manager.externalRouterDrain must fail the render"; exit 1; \
	fi

EDGE_BUCKETS_CHART_DIR ?= charts/expo-edge-buckets

.PHONY: edge-buckets-chart-check
edge-buckets-chart-check: ## Lint the chart of the edge filter and render it
	$(HELM) lint $(EDGE_BUCKETS_CHART_DIR) --strict --set 'targetRefs[0].name=shop'
	@mkdir -p "$(CHART_RENDER_DIR)"
	@$(HELM) template check $(EDGE_BUCKETS_CHART_DIR) --namespace shop --set 'targetRefs[0].name=shop' \
		--set cookie.domain=example.com > "$(CHART_RENDER_DIR)/edge-buckets.yaml"
	@for want in 'namespace: shop' 'kind: HTTPRoute' 'local USER_ID_HEADER = "x-user-id"' 'Domain=example.com' \
		'function envoy_on_request'; do \
		grep -q "$$want" "$(CHART_RENDER_DIR)/edge-buckets.yaml" || { echo "the rendered policy lacks: $$want"; exit 1; }; \
	done
	@for bad in 'cookie.maxAge=0' 'cookie.domain=a;b' 'userIdHeader=a b' 'targetRefs=null'; do \
		if $(HELM) template check $(EDGE_BUCKETS_CHART_DIR) --set 'targetRefs[0].name=shop' --set "$$bad" > /dev/null 2>&1; then \
			echo "--set $$bad must fail the render"; exit 1; \
		fi; \
	done

##@ Helm Deployment

## Helm binary to use for deploying the chart (must be on PATH)
## Namespace to deploy the Helm release
HELM_NAMESPACE ?= expo-system
## Name of the Helm release
HELM_RELEASE ?= expo
## Path to the Helm chart directory
HELM_CHART_DIR ?= dist/chart
## Additional arguments to pass to helm commands
HELM_EXTRA_ARGS ?=

.PHONY: helm-deploy
helm-deploy: ## Deploy manager to the K8s cluster via Helm. Specify an image with IMG.
	IMG="$(IMG)"; $(HELM) upgrade --install $(HELM_RELEASE) $(HELM_CHART_DIR) \
		--namespace $(HELM_NAMESPACE) \
		--create-namespace \
		--set manager.image.repository=$${IMG%:*} \
		--set manager.image.tag=$${IMG##*:} \
		--wait \
		--timeout 5m \
		$(HELM_EXTRA_ARGS)

.PHONY: helm-uninstall
helm-uninstall: ## Uninstall the Helm release from the K8s cluster.
	$(HELM) uninstall $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-status
helm-status: ## Show Helm release status.
	$(HELM) status $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-history
helm-history: ## Show Helm release history.
	$(HELM) history $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: helm-rollback
helm-rollback: ## Rollback to previous Helm release.
	$(HELM) rollback $(HELM_RELEASE) --namespace $(HELM_NAMESPACE)

.PHONY: update-ci-versions
update-ci-versions: ## Update the pinned CI tool versions (k3d, Helm 3, kubeconform, Envoy Gateway) to the latest releases.
	python3 hack/update-ci-versions.py
