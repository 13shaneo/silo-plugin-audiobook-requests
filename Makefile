NAME    := silo-plugin-audiobook-requests
VERSION ?= $(shell jq -r .version manifest.json)
REPO    ?= https://github.com/13shaneo/$(NAME)
ARCHES  := amd64 arm64
OUT     := dist/$(VERSION)

.PHONY: test release

test:
	go vet ./...
	go test -race ./...

# Everything a GitHub release needs, in dist/<version>: the binaries and the
# catalog that Silo reads, and a zip for each machine for Silo's "Install from
# a file".
release: $(ARCHES:%=build-%)
	go run ./cmd/catalog -version $(VERSION) -repo $(REPO) $(ARCHES:%=$(OUT)/plugin-linux-%) > $(OUT)/catalog.json

build-%:
	mkdir -p $(OUT)/zip-$*
	CGO_ENABLED=0 GOOS=linux GOARCH=$* go build -trimpath -ldflags="-s -w -X main.version=$(VERSION)" -o $(OUT)/plugin-linux-$* .
	cp $(OUT)/plugin-linux-$* $(OUT)/zip-$*/plugin
	jq --arg v "$(VERSION)" --arg c "$$(sha256sum $(OUT)/plugin-linux-$* | cut -d' ' -f1)" \
	  '.version = $$v | .checksum = $$c' manifest.json > $(OUT)/zip-$*/manifest.json
	cd $(OUT)/zip-$* && zip -q ../$(NAME)-linux-$*.zip manifest.json plugin
