GRAFT_REV := c5c7a4e93171bd79be40699ec65b3caa33830d7c
.PHONY: build test local
build:
	mkdir -p bin
	GOBIN=$(CURDIR)/bin go install github.com/atharvamhaske/graft@$(GRAFT_REV)
	go build -o bin/worker ./cmd/worker
	go build -o bin/ ./cmd/pilot ./cmd/controller

test:
	go vet ./...
	go test -race ./...

local: build
	bin/pilot local

# Build on Linux or cross-compile from macOS. Supply the matching FerretDB binary separately.
ARCH ?= amd64
.PHONY: linux
linux:
	mkdir -p bin/linux-$(ARCH)
	GOMODCACHE=$$(go env GOMODCACHE); export GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0; \
	go mod download github.com/atharvamhaske/graft@$(GRAFT_REV) && \
	cd "$$GOMODCACHE/github.com/atharvamhaske/graft@"$$(go list -m -f '{{.Version}}' github.com/atharvamhaske/graft@$(GRAFT_REV)) && \
	go build -trimpath -o $(CURDIR)/bin/linux-$(ARCH)/graft .
	GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 go build -trimpath -o bin/linux-$(ARCH)/ ./cmd/worker ./cmd/fixture ./cmd/pilot ./cmd/controller
