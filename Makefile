BINARY  := plugin
VERSION ?= $(shell jq -r .version manifest.json)
GOOS    ?= linux
GOARCH  ?= amd64
ZIP     := dist/silo-plugin-audiobook-requests-$(GOOS)-$(GOARCH).zip

.PHONY: test build package clean

test:
	go vet ./...
	go test -race ./...

build:
	CGO_ENABLED=0 GOOS=$(GOOS) GOARCH=$(GOARCH) go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(BINARY) .

# The archive for Silo's "Upload Plugin": the binary, and a manifest with its
# version and checksum.
package: build
	rm -rf dist/stage $(ZIP) && mkdir -p dist/stage
	jq --arg v "$(VERSION)" --arg c "$$(sha256sum $(BINARY) | cut -d' ' -f1)" \
	  '.version = $$v | .checksum = $$c' manifest.json > dist/stage/manifest.json
	cp $(BINARY) dist/stage/plugin
	cd dist/stage && zip -q ../$(notdir $(ZIP)) manifest.json plugin
	rm -rf dist/stage
	@echo "Built $(ZIP)"

clean:
	rm -rf $(BINARY) dist
