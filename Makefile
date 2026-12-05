APP := duckdb-worker
GOOS_NAME := $(shell go env GOOS | sed 's/^darwin$$/osx/')
HOST_PLATFORM := $(GOOS_NAME)_$(shell go env GOARCH)
PLATFORM ?= $(HOST_PLATFORM)
DUCKDB_VERSION ?= 2.0.1
# DuckDB 的 SELECT version() 带 v 前缀，扩展目录也按 v<version> 组织。
DUCKDB_VERSION_DIR ?= v$(DUCKDB_VERSION)
# 独立仓：交付产物只落在本仓 dist/，不写工作区根或其他仓库。
DIST_ROOT ?= $(abspath $(CURDIR)/dist)
BUNDLE ?= dist/duckdb-extensions-$(PLATFORM).tar.gz
CLI_ROOT := $(DIST_ROOT)/bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)
CLI_BIN := $(CLI_ROOT)/duckdb
CLI_EXT_DIR := $(DIST_ROOT)/extensions/duckdb
CLI_EXTENSIONS ?= quack,httpfs,excel,mysql,postgres_scanner,odbc
CLI_BUNDLE ?= $(DIST_ROOT)/duckdb-cli-$(DUCKDB_VERSION_DIR)-$(PLATFORM).tar.gz
CLI_TOKEN ?= probe-token
# Microsoft ODBC 驱动为专有软件，构建期下载、产物落 dist/；可用本地 apk 覆盖。
MSSQL_ODBC_DRIVER_URL ?=
FETCH_CLI_ODBC_ARG := $(if $(strip $(MSSQL_ODBC_DRIVER_URL)),-odbc-driver-url "$(MSSQL_ODBC_DRIVER_URL)",)
EXTENSIONS ?= mysql,postgres_scanner,excel,quack,httpfs,odbc
# musl CLI 是动态链接的，官方压缩包里没有加载器；fetch-cli 会自动从 Alpine 官方仓库下载。
# 只有需要用本地已有的加载器覆盖自动下载时，才设置 MUSL_LOADER。
MUSL_LOADER ?=
FETCH_CLI_LOADER_ARG := $(if $(strip $(MUSL_LOADER)),-loader-from "$(MUSL_LOADER)",)

ifeq ($(PLATFORM),linux_amd64_musl)
LOADER_FILE := ld-musl-x86_64.so.1
else ifeq ($(PLATFORM),linux_arm64_musl)
LOADER_FILE := ld-musl-aarch64.so.1
else
LOADER_FILE :=
endif

# make package:<platform>：一条命令产出该平台的完整包（CLI + 离线扩展 + lqs.env）。
# musl 平台的加载器由 fetch-cli 自动下载，不需要任何参数。
PLATFORM_BUNDLES := osx_arm64 linux_amd64 linux_arm64 linux_amd64_musl linux_arm64_musl
.PHONY: all build run test check tidy clean fetch-extensions extensions extension-bundle fetch-cli fetch-cli-extensions cli-bundle serve-cli package $(foreach p,$(PLATFORM_BUNDLES),package\:$(p))

package: cli-bundle

define PLATFORM_BUNDLE_TARGET
package\:$1:
	$$(MAKE) PLATFORM=$1 cli-bundle
endef
$(foreach p,$(PLATFORM_BUNDLES),$(eval $(call PLATFORM_BUNDLE_TARGET,$(p))))

all: check build

build:
	CGO_ENABLED=1 go build -o $(APP) ./cmd/duckdb-worker

# Download the DuckDB extensions once, for the current OS/CPU, into ./extensions.
# The worker then only LOADs them and never touches the network.
fetch-extensions:
	CGO_ENABLED=1 go run ./cmd/fetch-extensions -dir ./extensions

extensions: fetch-extensions

# Cross-platform offline bundle: download Linux/other-platform binaries on an
# internet-connected machine, then copy the tarball into the intranet.
extension-bundle:
	mkdir -p dist
	CGO_ENABLED=1 go run ./cmd/fetch-extensions -dir ./dist/extensions -platform $(PLATFORM) -extensions $(EXTENSIONS) -bundle $(BUNDLE)

# Official DuckDB CLI: the standalone analysis process. Pure-Go downloader,
# no cgo needed. Binary lands in <repo>/dist/bin/duckdb/v<version>/<platform>/.
fetch-cli:
	CGO_ENABLED=0 go run ./cmd/fetch-cli -dir $(DIST_ROOT) -platform $(PLATFORM) -version $(DUCKDB_VERSION_DIR) $(FETCH_CLI_LOADER_ARG) $(FETCH_CLI_ODBC_ARG)

# Extensions required by the standalone CLI Quack service, stored next to the CLI
# under <repo>/dist/extensions/duckdb/v<version>/<platform>/.
fetch-cli-extensions:
	CGO_ENABLED=1 go run ./cmd/fetch-extensions -dir $(CLI_EXT_DIR) -platform $(PLATFORM) -extensions $(CLI_EXTENSIONS)

# One tarball per platform: CLI + offline extensions + musl runtime (optional).
cli-bundle: fetch-cli fetch-cli-extensions
	mkdir -p $(dir $(CLI_BUNDLE))
	@loader=""; if [ -n "$(LOADER_FILE)" ] && [ -f "$(CLI_ROOT)/$(LOADER_FILE)" ]; then loader="bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)/$(LOADER_FILE)"; fi; \
	 lib_dir=""; if [ -d "$(DIST_ROOT)/lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)" ]; then lib_dir="lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)"; fi; \
	 odbc_conf=""; if [ -f "$(DIST_ROOT)/etc/odbcinst.ini" ]; then odbc_conf="etc/odbcinst.ini"; fi; \
	 printf 'LQS_PLATFORM=%s\nLQS_DUCKDB_VERSION=%s\nLQS_CLI=%s\nLQS_EXT_DIR=%s\nLQS_LOADER=%s\nLQS_LIB_DIR=%s\nLQS_ODBC_CONF=%s\n' \
	   '$(PLATFORM)' '$(DUCKDB_VERSION_DIR)' \
	   'bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)/duckdb' \
	   'extensions/duckdb' "$$loader" "$$lib_dir" "$$odbc_conf" > $(DIST_ROOT)/lqs.env
	@assets="lqs.env bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM) extensions/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)"; \
	 for extra in lib etc licenses; do if [ -d "$(DIST_ROOT)/$$extra" ]; then assets="$$assets $$extra"; fi; done; \
	 tar -czf $(CLI_BUNDLE) -C $(DIST_ROOT) $$assets
	@echo "platform bundle: $(CLI_BUNDLE)"

# Start the standalone DuckDB CLI as a Quack server. Keep stdin open so the
# CLI process stays alive; the client must use quack://localhost:9494.
# LOAD excel 是 read_xlsx 的前提；离线环境要先 make fetch-cli-extensions。
# musl 平台且随包带加载器时，用加载器启动动态链接的 CLI。
serve-cli:
	@if [ -n "$(LOADER_FILE)" ] && [ -f "$(CLI_ROOT)/$(LOADER_FILE)" ]; then \
	   set -- "$(CLI_ROOT)/$(LOADER_FILE)" "$(CLI_BIN)"; \
	 else \
	   set -- "$(CLI_BIN)"; \
	 fi; \
	 sleep 3600 | "$$@" -cmd "SET extension_directory='$(CLI_EXT_DIR)'; LOAD quack; LOAD excel; CREATE OR REPLACE SECRET probe (TYPE QUACK, TOKEN '$(CLI_TOKEN)');" -serve quack:probe

run:
	CGO_ENABLED=1 go run ./cmd/duckdb-worker

test:
	CGO_ENABLED=1 go test ./...

check:
	@test -z "$$(gofmt -l .)" || (echo '请先运行 gofmt -w .'; exit 1)
	CGO_ENABLED=1 go vet ./...
	CGO_ENABLED=1 go test ./...
	CGO_ENABLED=0 go build ./client/...

tidy:
	go mod tidy

clean:
	rm -f $(APP)
