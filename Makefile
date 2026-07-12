GO ?= go
GOTOOLCHAIN ?= local

.PHONY: build fmt-check mod-verify vet verify clean linux-amd64 linux-arm64

build:
	mkdir -p bin
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) build -trimpath -o bin/pingprober ./cmd/pingprober

fmt-check:
	@test -z "$$(gofmt -l cmd internal)" || (gofmt -l cmd internal && exit 1)

mod-verify:
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) mod verify

vet:
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) vet ./...

verify: fmt-check mod-verify vet
	GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) build ./...

linux-amd64:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) build -trimpath -o bin/pingprober-linux-amd64 ./cmd/pingprober

linux-arm64:
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 GOTOOLCHAIN=$(GOTOOLCHAIN) $(GO) build -trimpath -o bin/pingprober-linux-arm64 ./cmd/pingprober

clean:
	rm -rf bin
