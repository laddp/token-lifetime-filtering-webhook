.DEFAULT_GOAL := help

# Image to build/push
IMG ?= quay.io/pladd/token-lifetime-webhook:latest

# Workload YAML; deploy-local supplies a temporary copy pinned to its pushed digest.
DEPLOY_MANIFEST ?= config/deploy/manifests.yaml

# Get the currently used golang install path if not defined
GOBIN ?= $(shell go env GOBIN)
ifeq ($(GOBIN),)
GOBIN := $(shell go env GOPATH)/bin
endif

CONTROLLER_GEN ?= $(GOBIN)/controller-gen
CONTROLLER_TOOLS_VERSION ?= v0.16.5

.PHONY: help all build test test-race test-generated test-integration fmt vet image-build image-push image-clean deploy deploy-local undeploy generate manifests clean

help: ## Show available targets and descriptions (default)
	@awk 'BEGIN { FS = ":.*## "; print "Usage: make <target>\n" } /^[a-zA-Z][a-zA-Z0-9_-]*:.*## / { printf "  %-20s %s\n", $$1, $$2 }' $(MAKEFILE_LIST)

all: build ## Build the webhook binary (alias for build)

build: ## Build bin/token-lifetime-webhook
	CGO_ENABLED=0 go build -o bin/token-lifetime-webhook ./cmd/webhook

test: ## Run local tests
	go test ./...

test-race: ## Run local tests with the race detector
	go test -race ./...

test-generated: $(CONTROLLER_GEN) ## Check that CRD regeneration preserves the API contract
	CONTROLLER_GEN="$(abspath $(CONTROLLER_GEN))" go test -count=1 -run '^TestCRDRegeneration$$' ./test/workflow

test-integration: ## Run OpenShift integration tests (requires WEBHOOK_TEST_KUBECONFIG)
	@test -n "$(WEBHOOK_TEST_KUBECONFIG)" || { echo "Set WEBHOOK_TEST_KUBECONFIG to an OpenShift test cluster"; exit 1; }
	go test -tags=integration -count=1 -timeout=15m -v ./test/integration

fmt: ## Format Go source files
	go fmt ./...

vet: ## Check Go code for common errors
	go vet ./...

generate: $(CONTROLLER_GEN) ## Regenerate API deepcopy code
	$(CONTROLLER_GEN) object:headerFile="hack/boilerplate.go.txt" paths="./api/..."

manifests: $(CONTROLLER_GEN) ## Regenerate the CRD YAML
	$(CONTROLLER_GEN) crd paths="./api/..." output:crd:artifacts:config=config/crd

image-build: ## Build the container image with Podman (IMG selects the image)
	podman build -t "$(IMG)" .

image-push: ## Push the container image with Podman (IMG selects the image)
	podman push "$(IMG)"

image-clean: ## Remove the local container image selected by IMG
	podman image rm --ignore "$(IMG)"

deploy: ## Apply YAML and restart the workload to pull the current image
	oc apply -f config/crd
	oc wait --for=condition=Established crd/tokenlifetimepolicies.tokenfiltering.openshift.io --timeout=120s
	oc apply -f "$(DEPLOY_MANIFEST)"
	oc rollout restart deployment/token-lifetime-webhook -n token-lifetime-webhook
	oc rollout status deployment/token-lifetime-webhook -n token-lifetime-webhook --timeout=180s
	oc apply -f config/samples/tokenlifetimepolicy-cluster.yaml
	oc apply -f config/webhook
	oc wait --for=jsonpath='{.webhooks[0].clientConfig.caBundle}' mutatingwebhookconfiguration/token-lifetime-webhook --timeout=120s

deploy-local: ## Push the local IMG and deploy its exact registry digest
	@set -eu; \
	  deploy_dir=$$(mktemp -d); \
	  trap 'rm -rf "$$deploy_dir"' EXIT; \
	  podman push --digestfile "$$deploy_dir/digest" "$(IMG)"; \
	  image="$(IMG)"; image="$${image%@*}"; \
	  case "$${image##*/}" in *:*) image="$${image%:*}";; esac; \
	  digest=$$(cat "$$deploy_dir/digest"); test -n "$$digest"; \
	  sed "s|^\([[:space:]]*image:[[:space:]]*\).*|\1$$image@$$digest|" \
	    config/deploy/manifests.yaml > "$$deploy_dir/manifests.yaml"; \
	  make deploy DEPLOY_MANIFEST="$$deploy_dir/manifests.yaml"

undeploy: ## Remove the webhook, policy, workload namespace, and CRD
	oc delete -f config/webhook --ignore-not-found
	oc delete -f config/samples/tokenlifetimepolicy-cluster.yaml --ignore-not-found
	oc delete -f config/deploy/manifests.yaml --ignore-not-found
	oc delete -f config/crd --ignore-not-found

$(CONTROLLER_GEN):
	go install sigs.k8s.io/controller-tools/cmd/controller-gen@$(CONTROLLER_TOOLS_VERSION)

clean: ## Remove compiled binaries from bin/
	rm -rf bin/
