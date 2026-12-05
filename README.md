# Lqs

> go-tab 产品线下的独立开源专项：**分析引擎 + DuckDB 部署守护**。
> 一个 Go module、一个独立 HTTP 分析服务、一组平台产物工具；引擎始终在宿主进程之外。

模块路径：`github.com/go-tab/lqs` · 仓库：`github.com/go-tab/Lqs` · 许可证：GPL-3.0（与 go-tab 一致）

## 它解决什么问题

目标机常常是老旧 Linux（glibc 偏低），把 DuckDB 以 CGO 方式链进业务二进制很难部署。Lqs 把这块整体外包成**独立进程**：

- 宿主程序只需要纯 Go、`CGO_ENABLED=0` 的客户端，不链接 `libduckdb`；
- DuckDB 引擎由 Lqs 以官方预编译二进制（或自带产物）单独运行、单独限制资源、单独升级；
- 扩展预置、平台包、只读守卫、健康检查、服务启停都由 Lqs 负责，宿主不感知这些细节。

**边界**：Lqs 不认识任何宿主的业务文件、发布状态或编辑器；只认「一个文件路径 + 附件声明 + 一条只读 SQL」。它不提供公网服务，默认只监听回环地址。

## 对外契约

Lqs 对外只发两样东西，宿主通过**发布版本**单向消费，不引用本仓源码：

1. **Go module**：`go get github.com/go-tab/lqs@<版本>`，公开包 `client`（HTTP 客户端、Quack/ADBC 客户端、请求/响应类型、结果适配）。
2. **HTTP `POST /v1/query`**：请求体、响应体、附件类型、错误码与只读规则见 [`docs/contract.md`](docs/contract.md)。

契约变更先在 `docs/contract.md` 定稿并发版，再被宿主升级消费。

## 组成

| 路径 | 作用 |
| --- | --- |
| `client/` | 公开 exports：纯 Go `/v1/query` 客户端、Quack/ADBC 客户端、`Worker` 抽象、`QueryResult` 适配 |
| `internal/engine/` | 每查询一个内存 DuckDB 实例，附件展开成 `CREATE TABLE ... read_xlsx/read_parquet/...`，只读守卫 |
| `internal/httpapi/` | `GET /healthz` 与 `POST /v1/query`，Bearer token fail-closed |
| `internal/sqlguard/` | 单条 `SELECT/WITH` 校验，拦截 `ATTACH/LOAD/COPY/read_*` 等危险语句 |
| `internal/config/` | 监听地址、token、扩展目录、并发/超时/行数/内存/文件根目录等环境变量 |
| `cmd/duckdb-worker/` | HTTP 分析服务二进制（CGO 进程，独立部署） |
| `cmd/fetch-cli/` | 下载官方 DuckDB CLI 预编译产物（纯 Go 下载器） |
| `cmd/fetch-extensions/` | 按版本/平台预置离线扩展 |
| `Makefile` | 构建、扩展包、CLI 平台包、Quack 服务启动 |

## 安装与启动

```bash
go get github.com/go-tab/lqs@latest          # 宿主侧，只需纯 Go
```

分析服务本体（独立进程，需要 CGO 工具链）：

```bash
CGO_ENABLED=1 go build -o duckdb-worker ./cmd/duckdb-worker
make fetch-extensions                        # 预置离线扩展，运行时不联网

DUCKDB_WORKER_LISTEN=127.0.0.1:9010 \
DUCKDB_WORKER_TOKEN=change-me \
DUCKDB_FILE_ROOTS=/srv/lqs/data \
./duckdb-worker
```

健康检查：

```bash
curl -s http://127.0.0.1:9010/healthz
```

## Go module 用法

```go
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/go-tab/lqs/client"
)

func main() {
	worker := &client.Client{
		BaseURL: "http://127.0.0.1:9010",
		Token:   os.Getenv("LQS_TOKEN"),
	}
	raw, err := worker.Query(context.Background(), client.WorkerQueryRequest{
		SQL: `SELECT * FROM dataset`,
		Attachments: []client.WorkerAttachment{{
			Alias: "dataset",
			Type:  "xlsx",
			Path:  "/srv/lqs/data/published.xlsx",
			Sheet: "Sheet1",
			Range: "A1:D5",
			Header: true,
		}},
	})
	if err != nil {
		log.Fatal(err)
	}
	result := client.AdaptWorkerResult(raw) // columns 带 field/title/type，可直接给表格组件
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
```

`client.QuackClient` 用同样的 `Worker` 接口直连官方 DuckDB CLI 的 Quack 服务：
`URI` / `Token` / `AllowedFileRoots` 由调用方注入，地址只允许本机，避免 token 发给任意主机。

## 附件与扩展

- `xlsx` / `excel`：DuckDB `excel` 扩展的 `read_xlsx`。可声明 `sheet` / `range` / `header`；服务端显式写出 `header` 与 `stop_at_empty = false`，避免按首行宽度猜列数或遇到空行提前停止。
- `parquet`：内建 `read_parquet`，不需要扩展。
- `mysql` / `postgres`：跨源 `ATTACH`，`dsn` 由附件声明。
- `mssql` / `sqlserver`：经 `odbc_scanner` 与 Microsoft ODBC Driver 18 执行 `odbc_query(<dsn>, <query>)`，注册成视图；需要 `query`，可选 `materialize`。
- `odbc` / `dm` / `dameng`：源端 `SELECT/WITH` 结果注册成视图，详见 `docs/contract.md`。
- SQL 正文里写 `read_xlsx(...)` / `read_parquet(...)` / `ATTACH` 等一律由只读守卫拒绝；文件路径只能由 `attachments` 声明，并受 `DUCKDB_FILE_ROOTS` 限制。

## 平台产物与守护

`make package:<platform>` 一条命令产出该平台完整包（官方 CLI + 离线扩展 + musl 加载器 + C++/ODBC 运行时 + 自描述清单 `lqs.env`）；`make serve-cli` 以 Quack 服务方式启动并预置离线扩展。产物只落在本仓 `dist/`（被 `.gitignore` 忽略），不进版本库。

musl 包随包携带 mysql / postgres_scanner / odbc_scanner 扩展，以及 unixODBC、krb5 与 Microsoft ODBC Driver 18 的 musl 版运行时；`lqs.env` 用 `LQS_LIB_DIR` 与 `LQS_ODBC_CONF` 声明包内相对路径。微软驱动是专有软件：构建期从官方 apk 下载，许可证与第三方声明落在 `licenses/`，二进制不进版本库。可用 `MSSQL_ODBC_DRIVER_URL=<apk>` 指向内网镜像或本地文件服务的同名 apk。

```bash
make package:linux_amd64_musl
make package:osx_arm64
```

针对老旧 Linux，官方 release 提供 `duckdb-cli-linux-{amd64,arm64}-musl.tar.gz`，扩展仓库有对应的 `linux_*_musl` 平台目录；`cmd/fetch-cli` 与 `cmd/fetch-extensions` 均已支持这两个平台。musl CLI 是动态链接的，官方压缩包不含加载器，`cmd/fetch-cli` 会自动从 Alpine 官方仓库的 musl 包提取 `ld-musl-*.so.1` 并随包携带，**不需要任何参数**；只有要用本地已有加载器覆盖时才设 `MUSL_LOADER=<文件>`。`serve-cli` 会自动经加载器启动。

包结构与「优先复用对方已有 DuckDB、否则用随包内置引擎」的守护契约见 [`docs/contract.md`](docs/contract.md) 第 8 节；宿主发行包按该契约选配接入，不带平台包时宿主行为不变。

## 开发

```bash
make test          # CGO_ENABLED=1 go test ./...
make tidy
make check         # 见 Makefile
CGO_ENABLED=0 go build ./client/...   # 公开客户端零 CGO
```

## 许可证

GPL-3.0，与 go-tab 一致。
