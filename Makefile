GO ?= go
BIN ?= $(HOME)/.local/bin
.PHONY: build test verify install smoke linux
build:
	CGO_ENABLED=0 $(GO) build -trimpath -ldflags='-s -w' -o bin/swarmctl .
test:
	$(GO) test -race ./...
verify: test
	$(GO) vet ./...
	$(GO) mod verify
smoke: build
	python3 integrations/smoke.py bin/swarmctl
linux:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 $(GO) build -trimpath -ldflags='-s -w' -o bin/swarmctl-linux-amd64 .
install: build
	mkdir -p "$(BIN)"
	test ! -e "$(BIN)/swarmctl" && test ! -e "$(BIN)/swarmd" && test ! -e "$(BIN)/swarm-mcp"
	install -m 755 bin/swarmctl "$(BIN)/swarmctl"
	ln -s swarmctl "$(BIN)/swarmd"
	ln -s swarmctl "$(BIN)/swarm-mcp"
