GRAFT_REV := c5c7a4e93171bd79be40699ec65b3caa33830d7c
.PHONY: build test local
build:
	mkdir -p bin
	GOBIN=$(CURDIR)/bin go install github.com/atharvamhaske/graft@$(GRAFT_REV)
	go build -o bin/worker ./cmd/worker
	go build -o bin/pilot ./cmd/pilot

test:
	go vet ./...
	go test -race ./...

local: build
	bin/pilot local
