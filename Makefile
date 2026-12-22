GO ?= go
BIN ?= $(HOME)/.local/bin
.PHONY: build test verify install smoke linux
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags='-s -w' -o bin/swarmctl ./cmd/swarmctl
	ln -sf swarmctl bin/swarm
	ln -sf swarmctl bin/swarmd
	ln -sf swarmctl bin/swarm-mcp
test:
	$(GO) test -race ./...
verify: test
	python3 -B integrations/test_boundaries.py "$(GO)"
	$(GO) vet ./...
	$(GO) mod verify
smoke: build
	python3 integrations/smoke.py bin/swarmctl
linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags='-s -w' -o bin/swarmctl-linux-amd64 ./cmd/swarmctl
install: build
	mkdir -p "$(BIN)"
	test ! -e "$(BIN)/swarm" && test ! -e "$(BIN)/swarmctl" && test ! -e "$(BIN)/swarmd" && test ! -e "$(BIN)/swarm-mcp"
	install -m 755 bin/swarmctl "$(BIN)/swarmctl"
	ln -s swarmctl "$(BIN)/swarmd"
	ln -s swarmctl "$(BIN)/swarm-mcp"
	ln -s swarmctl "$(BIN)/swarm"

.PHONY: acceptance demo-acp release-check
acceptance: verify build
	python3 -B integrations/test_release_inputs.py
	python3 -B integrations/test_release_inventory.py
	python3 -B integrations/test_peer_pin.py
	python3 -B integrations/test_python_node.py bin/swarmctl
	python3 -B integrations/test_stability_gate.py
	python3 -B integrations/test_managed_live.py
	python3 -B integrations/test_managed_soak.py bin/swarmctl
	python3 -B integrations/test_contract.py bin/swarmctl
	python3 -B integrations/test_studio_setup.py bin/swarmctl
	python3 -B integrations/test_workbench.py bin/swarmctl
	python3 -B integrations/multica/test_receipts.py
	python3 -B integrations/smoke.py bin/swarmctl
	python3 -B integrations/orca/test_bridge.py
	python3 -B integrations/fault_injection.py bin/swarmctl
	python3 -B integrations/handoff_fault.py bin/swarmctl
	python3 -B integrations/candidate_channel.py bin/swarmctl
	python3 -B integrations/test_bundle.py bin/swarmctl
	python3 -B integrations/benchmark_cost.py --check

demo-acp: build
	python3 -B examples/swarm-demo/test_t3.py

# Local candidate only: require cached modules and an unused destination.
release-check:
	python3 -B integrations/release_check.py "$(RELEASE_DIR)" --go "$(GO)"
