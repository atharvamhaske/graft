.PHONY: build test local
build:
	mkdir -p bin
	go build -o bin/graft ..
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
	GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 go build -trimpath -o bin/linux-$(ARCH)/graft ..
	GOOS=linux GOARCH=$(ARCH) CGO_ENABLED=0 go build -trimpath -o bin/linux-$(ARCH)/ ./cmd/worker ./cmd/fixture ./cmd/pilot ./cmd/controller
