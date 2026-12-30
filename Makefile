.PHONY: build build-app package-dmg install clean test run help

# Variables
BINARY_NAME=stash
INSTALL_PATH=/usr/local/bin
VERSION=$(shell git describe --tags --always --dirty 2>/dev/null || echo "dev")
BUILD_TIME=$(shell date -u '+%Y-%m-%d_%H:%M:%S')
LDFLAGS=-ldflags "-X main.Version=$(VERSION) -X main.BuildTime=$(BUILD_TIME)"

help: ## Show this help message
	@echo 'Usage: make [target]'
	@echo ''
	@echo 'Available targets:'
	@awk 'BEGIN {FS = ":.*?## "} /^[a-zA-Z_-]+:.*?## / {printf "  %-15s %s\n", $$1, $$2}' $(MAKEFILE_LIST)

build: ## Build the pure-Go CLI binary (CGO_ENABLED=0)
	@echo "Building $(BINARY_NAME)..."
	@CGO_ENABLED=0 go build $(LDFLAGS) -o $(BINARY_NAME) .
	@echo "✓ Build complete: ./$(BINARY_NAME)"

build-app: ## Build native macOS Stash.app bundle in dist/Stash.app
	@chmod +x scripts/build-macos-app.sh
	@./scripts/build-macos-app.sh

package-dmg: ## Build universal Stash.app + Stash.dmg release artifacts in dist/
	@chmod +x scripts/build-macos-app.sh
	@./scripts/build-macos-app.sh --universal --dmg

install: build ## Install to /usr/local/bin
	@echo "Installing $(BINARY_NAME) to $(INSTALL_PATH)..."
	@sudo mv $(BINARY_NAME) $(INSTALL_PATH)/
	@echo "✓ Installed to $(INSTALL_PATH)/$(BINARY_NAME)"

uninstall: ## Remove from /usr/local/bin
	@echo "Removing $(INSTALL_PATH)/$(BINARY_NAME)..."
	@sudo rm -f $(INSTALL_PATH)/$(BINARY_NAME)
	@echo "✓ Uninstalled"

clean: ## Remove build artifacts
	@echo "Cleaning..."
	@rm -f $(BINARY_NAME)
	@go clean
	@echo "✓ Clean complete"

test: ## Run tests
	@echo "Running tests..."
	@go test -v ./...

run: build ## Build and run
	@./$(BINARY_NAME)

fmt: ## Format code
	@echo "Formatting code..."
	@go fmt ./...
	@echo "✓ Format complete"

vet: ## Run go vet
	@echo "Running go vet..."
	@go vet ./...
	@echo "✓ Vet complete"

lint: fmt vet ## Run formatting and vetting

deps: ## Download dependencies
	@echo "Downloading dependencies..."
	@go mod download
	@go mod tidy
	@echo "✓ Dependencies ready"

release: clean test build ## Clean, test, and build for release
	@echo "✓ Release build complete"
