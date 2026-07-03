GOBIN ?= $(shell go env GOPATH)/bin
VERSION ?= 0.1.0
OS_ARCH ?= linux_amd64
PLUGIN_DIR := $(HOME)/.terraform.d/plugins/local/gresham/secretsync/$(VERSION)/$(OS_ARCH)

.PHONY: build fmt vet install

build:
	go build -o terraform-provider-secretsync .

fmt:
	gofmt -w .

vet:
	go vet ./...

# Installs the built binary into a local filesystem mirror so Terraform can
# find it via `source = "local/gresham/secretsync"` without a registry.
install: build
	mkdir -p $(PLUGIN_DIR)
	cp terraform-provider-secretsync $(PLUGIN_DIR)/terraform-provider-secretsync_v$(VERSION)
