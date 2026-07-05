GOBIN ?= $(shell go env GOPATH)/bin
VERSION ?= 0.2.0
OS_ARCH ?= linux_amd64
PLUGIN_DIR := $(HOME)/.terraform.d/plugins/registry.terraform.io/geek0ps/secret-sync/$(VERSION)/$(OS_ARCH)

.PHONY: build fmt vet test install docs

build:
	go build -o terraform-provider-secret-sync .

fmt:
	gofmt -w .

vet:
	go vet ./...

test:
	go test ./...

docs:
	tfplugindocs generate --provider-name secretsync --rendered-provider-name secretsync

# Installs the built binary into a local filesystem mirror so Terraform can
# find it via `source = "geek0ps/secret-sync"` without hitting the
# real registry.
install: build
	mkdir -p $(PLUGIN_DIR)
	cp terraform-provider-secret-sync $(PLUGIN_DIR)/terraform-provider-secret-sync_v$(VERSION)
