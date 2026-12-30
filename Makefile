GO ?= go
BIN ?= $(HOME)/.local/bin
SWARM_BUILD_DIR := bin
SWARM_BUILD = GOWORK=off CGO_ENABLED=0 $(GO) build -mod=readonly -buildvcs=false -trimpath -ldflags='-s -w'
.PHONY: build test verify install uninstall smoke linux darwin
build:
	$(SWARM_BUILD) -o "$(SWARM_BUILD_DIR)/swarmctl" ./cmd/swarmctl
	ln -sf swarmctl "$(SWARM_BUILD_DIR)/swarm"
	ln -sf swarmctl "$(SWARM_BUILD_DIR)/swarmd"
	ln -sf swarmctl "$(SWARM_BUILD_DIR)/swarm-mcp"
test:
	$(GO) test -race ./...
verify: test
	python3 -B integrations/test_boundaries.py "$(GO)"
	python3 -B integrations/test_product_hygiene.py
	python3 -B integrations/test_service_environment.py
	$(GO) vet ./...
	$(GO) mod verify
smoke: build
	python3 integrations/smoke.py bin/swarmctl
linux:
	GOOS=linux GOARCH=amd64 $(SWARM_BUILD) -o bin/swarmctl-linux-amd64 ./cmd/swarmctl
darwin:
	GOOS=darwin GOARCH=arm64 $(SWARM_BUILD) -o bin/swarmctl-darwin-arm64 ./cmd/swarmctl
install uninstall: export BIN := $(BIN)
install:
	python3 -B integrations/install.py build --bin="$$BIN" env $(SWARM_BUILD)
uninstall:
ifneq ($(origin BIN),command line)
	$(error Specify the original install directory with BIN=/path/to/bin)
endif
	python3 -B integrations/install.py uninstall --bin="$$BIN"

.PHONY: acceptance test-core test-adapters test-release demo-acp demo-t3 demo-multica release-check schema-check
schema-check: build
	python3 -B integrations/test_public_schema.py bin/swarmctl

test-core: verify build
	python3 -B integrations/test_native_routes.py bin/swarmctl
	python3 -B integrations/test_remote_continuity.py
	python3 -B integrations/test_managed_live.py
	python3 -B integrations/test_managed_soak.py bin/swarmctl
	python3 -B integrations/test_contract.py bin/swarmctl
	python3 -B integrations/fault_injection.py bin/swarmctl
	python3 -B integrations/handoff_fault.py bin/swarmctl
	python3 -B integrations/candidate_channel.py bin/swarmctl
	python3 -B integrations/smoke.py bin/swarmctl

test-adapters: build
	python3 -B integrations/test_peer_pin.py
	python3 -B integrations/test_peer_bundle.py
	python3 -B integrations/test_python_node.py bin/swarmctl
	python3 -B integrations/test_studio_setup.py bin/swarmctl
	python3 -B integrations/test_workbench.py bin/swarmctl
	python3 -B integrations/multica/test_receipts.py
	python3 -B integrations/orca/test_bridge.py

test-release: build
	python3 -B integrations/test_install.py
	python3 -B integrations/test_release_inputs.py
	GO="$(GO)" python3 -B integrations/test_release_build.py
	python3 -B integrations/test_release_inventory.py
	python3 -B integrations/test_stability_gate.py
	python3 -B integrations/test_bundle.py bin/swarmctl
	python3 -B integrations/benchmark_cost.py --check

acceptance: test-core test-adapters test-release

demo-acp: build
	python3 -B integrations/acp_demo.py --bin bin/swarm

demo-t3: build
	python3 -B integrations/acp_demo.py --bin bin/swarm --t3

demo-multica: build
	SWARM_TEST_BIN=bin/swarmctl python3 -B integrations/multica/lab.py "$${MULTICA_SOURCE:?Set MULTICA_SOURCE to a clean Multica v0.16.1 checkout}"

# Local candidate only: require cached modules and an unused destination.
release-check:
	python3 -B integrations/release_check.py "$(RELEASE_DIR)" --go "$(GO)"
