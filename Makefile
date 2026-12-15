GOOS_NAME := $(shell go env GOOS | sed 's/^darwin$$/osx/')
HOST_PLATFORM := $(GOOS_NAME)_$(shell go env GOARCH)
PLATFORM ?= $(HOST_PLATFORM)
DUCKDB_VERSION ?= 2.0.1
# DuckDB 的扩展目录按 v<version> 组织；fetch-cli 与 fetch-extensions 共用此版本目录。
DUCKDB_VERSION_DIR ?= v$(DUCKDB_VERSION)
# 独立仓：交付产物只落在本仓 dist/，不写工作区根或其他仓库。
DIST_ROOT ?= $(abspath $(CURDIR)/dist)
BUNDLE ?= dist/duckdb-extensions-$(PLATFORM).tar.gz
CLI_ROOT := $(DIST_ROOT)/bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)
CLI_BIN := $(CLI_ROOT)/duckdb
CLI_EXT_DIR := $(DIST_ROOT)/extensions/duckdb
# Quack 客户端只需 quack（CLI 分析服务）与 excel（read_xlsx）；httpfs 供跨机扩展获取备选。
CLI_EXTENSIONS ?= quack,httpfs,excel
CLI_BUNDLE ?= $(DIST_ROOT)/duckdb-cli-$(DUCKDB_VERSION_DIR)-$(PLATFORM).tar.gz
CLI_TOKEN ?= probe-token
# Microsoft ODBC 驱动为专有软件，构建期下载、产物落 dist/；可用本地 apk 覆盖。
MSSQL_ODBC_DRIVER_URL ?=
FETCH_CLI_ODBC_ARG := $(if $(strip $(MSSQL_ODBC_DRIVER_URL)),-odbc-driver-url "$(MSSQL_ODBC_DRIVER_URL)",)
EXTENSIONS ?= quack,httpfs,excel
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
# 全仓纯 Go：所有 Go 工具均以 CGO_ENABLED=0 运行，不链接 libduckdb。
PLATFORM_BUNDLES := osx_arm64 linux_amd64 linux_arm64 linux_amd64_musl linux_arm64_musl
.PHONY: all test check tidy clean dev air serve build install web-build serve-cli fetch-extensions extensions extension-bundle fetch-cli fetch-cli-extensions cli-bundle package $(foreach p,$(PLATFORM_BUNDLES),package\:$(p))

package: cli-bundle

define PLATFORM_BUNDLE_TARGET
package\:$1:
	$$(MAKE) PLATFORM=$1 cli-bundle
endef
$(foreach p,$(PLATFORM_BUNDLES),$(eval $(call PLATFORM_BUNDLE_TARGET,$(p))))

all: check

# ===== 开发与运行 =====

# make dev：前端开发模式——启动 Vite dev server（15183，/lqs/ 前缀，/lqs/api 代理到 127.0.0.1:9080）。
# 配合 make air 使用：一个终端 make air（Go 后端热重载），另一个终端 make dev（前端热更新）。
ADDR ?= 127.0.0.1:9080
dev:
	cd web && npm run dev

# make air：Go 后端热重载模式（需先安装 air）。
# 改 .go 文件自动重新构建并重启 lqs serve。前端改代码请另开终端 make dev。
# 安装 air：go install github.com/air-verse/air@latest
air:
	@command -v air >/dev/null 2>&1 || (echo '未安装 air，请先运行：go install github.com/air-verse/air@latest'; exit 1)
	air

# make serve：单二进制模式——先构建前端并内嵌，再启动 lqs serve。
# 适合不需要改前端时的调试与部署预览。
serve: web-build
	CGO_ENABLED=0 go run -tags embed_frontend ./cmd/lqs serve -addr $(ADDR)

# make build：构建含内嵌前端的 lqs 二进制到 dist/lqs。
build: web-build
	@mkdir -p dist
	CGO_ENABLED=0 go build -tags embed_frontend -o dist/lqs ./cmd/lqs
	@echo "二进制已生成：dist/lqs"

# Web 控制台：go install 后可在本机直接运行，纯 Go、零 CGO。
# 需先运行 make web-build 构建前端产物。
install:
	CGO_ENABLED=0 go install -tags embed_frontend ./cmd/lqs

# 前端：独立 Vite + React 项目，构建产物内嵌进 Go 二进制
web-build:
	cd web && npm install && npm run build

# 下载扩展到本地 ./extensions（纯 Go 下载器，版本显式传入）。
fetch-extensions:
	CGO_ENABLED=0 go run ./cmd/fetch-extensions -dir ./extensions -version $(DUCKDB_VERSION_DIR) -extensions $(EXTENSIONS)

extensions: fetch-extensions

# 跨平台离线扩展包：在联网机器上下载，再把 tarball 拷进内网。
extension-bundle:
	mkdir -p dist
	CGO_ENABLED=0 go run ./cmd/fetch-extensions -dir ./dist/extensions -platform $(PLATFORM) -version $(DUCKDB_VERSION_DIR) -extensions $(EXTENSIONS) -bundle $(BUNDLE)

# 官方 DuckDB CLI：独立分析进程，纯 Go 下载器，no cgo。
# 二进制落在 <repo>/dist/bin/duckdb/v<version>/<platform>/。
fetch-cli:
	CGO_ENABLED=0 go run ./cmd/fetch-cli -dir $(DIST_ROOT) -platform $(PLATFORM) -version $(DUCKDB_VERSION_DIR) $(FETCH_CLI_LOADER_ARG) $(FETCH_CLI_ODBC_ARG)

# CLI Quack 服务所需扩展，落到 CLI 旁的 <repo>/dist/extensions/duckdb/...。
fetch-cli-extensions:
	CGO_ENABLED=0 go run ./cmd/fetch-extensions -dir $(CLI_EXT_DIR) -platform $(PLATFORM) -version $(DUCKDB_VERSION_DIR) -extensions $(CLI_EXTENSIONS)

# 一平台一个压缩包：CLI + 离线扩展 + musl 运行时（可选）。
cli-bundle: fetch-cli fetch-cli-extensions
	mkdir -p $(dir $(CLI_BUNDLE))
	@loader=""; if [ -n "$(LOADER_FILE)" ] && [ -f "$(CLI_ROOT)/$(LOADER_FILE)" ]; then loader="bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)/$(LOADER_FILE)"; fi; \
	 lib_dir=""; if [ -d "$(DIST_ROOT)/lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)" ]; then lib_dir="lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)"; fi; \
	 odbc_conf=""; if [ -n "$(LOADER_FILE)" ] && [ -f "$(DIST_ROOT)/etc/odbcinst.ini" ]; then odbc_conf="etc/odbcinst.ini"; fi; \
	 printf 'LQS_PLATFORM=%s\nLQS_DUCKDB_VERSION=%s\nLQS_CLI=%s\nLQS_EXT_DIR=%s\nLQS_LOADER=%s\nLQS_LIB_DIR=%s\nLQS_ODBC_CONF=%s\n' \
	   '$(PLATFORM)' '$(DUCKDB_VERSION_DIR)' \
	   'bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)/duckdb' \
	   'extensions/duckdb' "$$loader" "$$lib_dir" "$$odbc_conf" > $(DIST_ROOT)/lqs.env
	@assets="lqs.env bin/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM) extensions/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)"; \
	 if [ -f "$(DIST_ROOT)/licenses/THIRD_PARTY_NOTICES.txt" ]; then assets="$$assets licenses/THIRD_PARTY_NOTICES.txt"; fi; \
	 case "$(PLATFORM)" in *musl) \
	   if [ -d "$(DIST_ROOT)/lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)" ]; then assets="$$assets lib/duckdb/$(DUCKDB_VERSION_DIR)/$(PLATFORM)"; fi; \
	   if [ -f "$(DIST_ROOT)/etc/odbcinst.ini" ]; then assets="$$assets etc/odbcinst.ini"; fi; \
	   if [ -f "$(DIST_ROOT)/licenses/msodbcsql18-LICENSE.txt" ]; then assets="$$assets licenses/msodbcsql18-LICENSE.txt"; fi; \
	 ;; esac; \
	 tar -czf $(CLI_BUNDLE) -C $(DIST_ROOT) $$assets
	@echo "platform bundle: $(CLI_BUNDLE)"

# 以 Quack 服务方式启动官方 DuckDB CLI。保持 stdin 打开以便进程存活；
# 客户端必须用 quack://localhost:9494。LOAD excel 是 read_xlsx 的前提。
# musl 平台且随包带加载器时，用加载器启动动态链接的 CLI。
serve-cli:
	@if [ -n "$(LOADER_FILE)" ] && [ -f "$(CLI_ROOT)/$(LOADER_FILE)" ]; then \
	   set -- "$(CLI_ROOT)/$(LOADER_FILE)" "$(CLI_BIN)"; \
	 else \
	   set -- "$(CLI_BIN)"; \
	 fi; \
	 sleep 3600 | "$$@" -cmd "SET extension_directory='$(CLI_EXT_DIR)'; LOAD quack; LOAD excel; CREATE OR REPLACE SECRET probe (TYPE QUACK, TOKEN '$(CLI_TOKEN)');" -serve quack:probe

test:
	CGO_ENABLED=0 go test ./...

check:
	@test -z "$$(gofmt -l .)" || (echo '请先运行 gofmt -w .'; exit 1)
	CGO_ENABLED=0 go vet ./...
	CGO_ENABLED=0 go test ./...
	CGO_ENABLED=0 go build ./...

tidy:
	go mod tidy

clean:
	rm -rf dist
