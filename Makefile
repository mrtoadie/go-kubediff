# kubediff - Makefile
# Builds a static binary. Set COMPRESS=0 to skip UPX packing (debugging).

BINARY   := kubediff
VERSION  ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS  := -s -w -X main.version=$(VERSION)
COMPRESS ?= 1

.PHONY: build clean fmt vet tidy

build:
	CGO_ENABLED=0 go build -trimpath -ldflags '$(LDFLAGS)' -o $(BINARY) .
	@if [ "$(COMPRESS)" = "1" ] && command -v upx >/dev/null 2>&1; then \
		upx --best --lzma $(BINARY); \
	else \
		echo "skipping UPX compression"; \
	fi

clean:
	rm -f $(BINARY)

fmt:
	gofmt -l -w .

vet:
	go vet ./...

tidy:
	go mod tidy
