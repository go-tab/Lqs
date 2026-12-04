# Lqs 对外契约 v1

> 本文件是 Lqs 与宿主之间的**唯一契约真源**。变更先在这里定稿、随 Lqs 发版，宿主再升级消费。
> 宿主不得引用 Lqs 源码、不得 `replace` 到本地路径、不得把两个仓库放进同一 workspace。

## 1. 两种消费方式

| 方式 | 入口 | 宿主要求 |
| --- | --- | --- |
| Go module | `go get github.com/go-tab/lqs@<版本>`，公开包 `client` | 纯 Go、`CGO_ENABLED=0` 可编译 |
| HTTP | `POST /v1/query`，Bearer token | 任意语言，只需 HTTP 客户端 |

Lqs 自带的分析服务是**独立进程**；宿主进程内不链接 `libduckdb`。

## 2. Go module 公开 exports（`client` 包）

| 符号 | 用途 |
| --- | --- |
| `Worker` | 只读查询能力接口：`Query(ctx, WorkerQueryRequest) (*WorkerQueryResult, error)` |
| `Client` | `/v1/query` HTTP 客户端；字段 `BaseURL` / `Token` / `HTTPClient`，地址只允许本机 |
| `QuackClient` | 直连官方 DuckDB CLI 的 Quack 服务（纯 Go ADBC）；字段 `URI` / `Token` / `AllowedFileRoots` / `Timeout`，URI 只允许 `localhost` / `127.0.0.1` / `::1` |
| `WorkerQueryRequest` | `sql` / `attachments` / `max_rows` / `timeout_ms` |
| `WorkerAttachment` | `alias` / `type` / `path` / `sheet` / `range` / `header` |
| `WorkerQueryResult` | `columns` / `rows` / `row_count` / `truncated` / `duration_ms` |
| `WorkerError` | `Status` / `Code` / `Message`，用于区分「危险 SQL 被拒」与服务故障 |
| `QueryResult` / `ResultColumn` | 与 go-tab `backend/mount.QueryResult` 对齐的列描述（`field` / `title` / `type`） |
| `AdaptWorkerResult` | 把 `WorkerQueryResult` 转成可直接给表格组件消费的 `QueryResult` |

`client` 包在 `CGO_ENABLED=0` 下可编译；`internal/*` 与 `cmd/*` 是服务端实现，不属于公开契约。

## 3. HTTP 端点

- `GET /healthz`：返回 `{"code":0,"message":"ok","data":{"ok":true,"version":"<DuckDB 版本>"}}`。
- `POST /v1/query`：请求体上限 2 MiB，`Content-Type: application/json`，拒绝未知字段。

认证：`Authorization: Bearer <token>`，token 由 `DUCKDB_WORKER_TOKEN` 配置；为空时不鉴权（仅限本机开发）。服务默认只监听 `127.0.0.1:9010`，不对公网暴露。

### 请求体

```json
{
  "sql": "SELECT * FROM dataset",
  "extensions": ["excel"],
  "attachments": [
    {
      "alias": "dataset",
      "type": "xlsx",
      "path": "/srv/lqs/data/published.xlsx",
      "sheet": "Sheet1",
      "range": "A1:D5",
      "header": true
    }
  ],
  "max_rows": 5000,
  "timeout_ms": 30000
}
```

| 字段 | 说明 |
| --- | --- |
| `sql` | 单条只读 `SELECT` / `WITH` |
| `extensions` | 需要 `LOAD` 的扩展名；附件也会自动推导所需扩展 |
| `attachments[].alias` | 查询里引用的表名/视图名，必须是合法标识符 |
| `attachments[].type` | 见第 4 节 |
| `attachments[].path` | 本地文件绝对路径；只能由附件声明，并受 `DUCKDB_FILE_ROOTS` 限制 |
| `attachments[].sheet` / `range` / `header` | `read_xlsx` 选项；`range` 形如 `A1:D5`，`header` 默认为 `false` |
| `max_rows` / `timeout_ms` | 单次返回行数上限与超时；缺省取服务端配置 |

### 响应体

成功：

```json
{
  "code": 0,
  "message": "ok",
  "data": {
    "columns": ["region", "amount"],
    "rows": [{"region": "华东", "amount": 3200.75}],
    "row_count": 1,
    "truncated": false,
    "duration_ms": 12
  }
}
```

失败：`code` 非 0、`message` 为原因，`data` 省略。

| HTTP 状态 | 含义 |
| --- | --- |
| 400 | 请求体非法，或只读守卫拒绝（`only read-only SELECT/WITH queries are allowed`）、附件参数非法 |
| 401 / 403 | token 缺失或不匹配 |
| 429 | 并发队列已满 |
| 500 / 503 | 引擎故障或健康检查失败 |
| 504 | 查询超时 |

## 4. 附件类型

| type | 展开方式 | 扩展 |
| --- | --- | --- |
| `xlsx` / `excel` | `CREATE TABLE <alias> AS SELECT * FROM read_xlsx(<path>, sheet=..., range=..., header=<bool>, stop_at_empty=false)` | `excel` |
| `parquet` | `read_parquet(<path>)` | 无（内建） |
| `mysql` | `ATTACH ... (TYPE mysql, READ_ONLY)` | `mysql` |
| `postgres` / `postgresql` | `ATTACH ... (TYPE postgres)` | `postgres_scanner` |
| `mssql` / `sqlserver` | `ATTACH ... (TYPE mssql)` | `mssql` |
| `odbc` / `dm` / `dameng` | 源端 `SELECT/WITH` 结果注册成 `alias` 视图，可选 `materialize` | `odbc_scanner` |
| `duckdb` | `ATTACH ... (READ_ONLY)` | 无 |

`xlsx` 分支显式写出 `header` 与 `stop_at_empty = false`，避免 DuckDB 按首行宽度猜列数、或遇到美化表里的空行提前停止。

## 5. 只读守卫（安全基线）

- 只允许单条 `SELECT` / `WITH`；`ATTACH`、`LOAD`、`COPY`、`DELETE`、`DROP` 以及 SQL 正文里的 `read_*` 一律拒绝。
- 文件路径只能由 `attachments` 声明；`DUCKDB_FILE_ROOTS` 限制可读取的目录范围。
- `client` 侧的 `validateWorkerURL` / `validateQuackURI` 只放行本机地址，避免 SSRF 与 token 外发。
- `QuackClient` 复用同一份 `internal/sqlguard` 守卫，危险 SQL 在进入分析进程前被拒。
- 服务默认不联网安装扩展；离线扩展需按目标平台预置。

## 6. 兼容性与变更流程

- 请求/响应字段、附件类型与状态语义以本文件为准；新增字段只能向后兼容地追加，删除或改义须升大版本。
- 契约变更顺序：改 `docs/contract.md` → 实现 → Lqs 发版 → 宿主升级 `go get` 版本 → 宿主全量验证。
- 宿主侧不得依赖 `internal/*`、`cmd/*` 或 `Makefile` 的具体目标名。

## 7. 已知限制（v1）

- `client.Client` 只放行本机 HTTP 地址；`client.QuackClient` 只放行本机 Quack URI。若分析引擎部署在另一台机器，需要先在本文件定义远端访问与 TLS/token 契约，再放开校验。
- `QuackClient` 把附件路径原样交给服务端解析，因此客户端与 Quack 服务端需同机、共享同一路径。
- musl 动态加载器不在官方 CLI 压缩包内；`cmd/fetch-cli` 从 Alpine 官方 musl 包自动提取并随包，构建机需能访问 Alpine CDN，也可用 `-loader-from` 指定本地文件覆盖。
- CLI + 真实 XLSX 附件的端到端验证尚未完成；当前端到端基线是内存 worker + DuckDB 驱动。
- 第 8 节的平台产物包与部署守护只定义了契约与产物结构，Linux 目标机上的端到端启停尚未实测。

## 8. 平台产物包与部署守护（可选，v1 追加）

宿主发行包**可以**把 Lqs 的 `make cli-bundle PLATFORM=<platform>` 产物一并带上。这是可选能力：不带时宿主行为不变，分析查询能力需另行部署。

### 8.1 包结构

`cli-bundle` 产出 `<repo>/dist/duckdb-cli-v<version>-<platform>.tar.gz`，解压后顶层为：

| 路径 | 说明 |
| --- | --- |
| `lqs.env` | 自描述清单：`LQS_PLATFORM` / `LQS_DUCKDB_VERSION` / `LQS_CLI` / `LQS_EXT_DIR` / `LQS_LOADER`（可为空）；路径值均为包内相对路径 |
| `bin/duckdb/v<version>/<platform>/duckdb` | 官方 DuckDB CLI（musl 平台为 musl 动态链接二进制） |
| `bin/duckdb/v<version>/<platform>/ld-musl-<arch>.so.1` | musl 动态加载器，仅 musl 平台存在；由下载器自动从 Alpine 官方包提取，可用 `-loader-from` 覆盖 |
| `extensions/duckdb/v<version>/<platform>/*.duckdb_extension` | 离线扩展（quack / httpfs / excel） |

平台名沿用 DuckDB 官方目录名：`osx_arm64`、`linux_amd64`、`linux_arm64`、`linux_amd64_musl`、`linux_arm64_musl`、`windows_amd64`。

### 8.2 引擎选择优先级

部署守护按顺序选引擎，命中即用；全部未命中则跳过分析能力，不影响宿主主程序：

1. `LQS_DUCKDB_BIN` 显式指定的可执行文件（对方已有 DuckDB 时优先复用）；
2. `PATH` 中可执行的 `duckdb`；
3. 随包内置的 `bin/duckdb/v<version>/<platform>/duckdb`。

musl 平台且包内带加载器时，内置引擎通过 `ld-musl-<arch>.so.1 <duckdb> ...` 启动；不带加载器则要求目标机已装 musl libc，否则启动失败并如实报错。

### 8.3 启用与认证

- 包解压到宿主发行目录的 `analysis/` 后，守护读到 `analysis/lqs.env` 才视为「随包提供了引擎」；没有该目录或文件时守护不启动任何额外进程。
- 服务只监听回环地址；v1 的 Quack 端口固定为 CLI `-serve` 默认的 `9494`，改端口需先在本节定义 CLI 参数映射再发版。
- token 由 `LQS_QUACK_TOKEN` 注入，**为空时 fail-closed，不启动服务**；为便于拼进 DuckDB `CREATE SECRET` 语句，token 字符集限定为字母、数字、下划线、点与连字符。
- 扩展目录固定指向包内 `extensions/duckdb`，运行时不联网安装。
- 宿主侧通过 `client.QuackClient` 用 `quack://localhost:9494` 访问；URI 只允许本机（见第 5 节）。

### 8.4 变更顺序

包结构、`lqs.env` 字段、引擎优先级与启用条件都属契约；变更先改本文件、随 Lqs 发版，宿主再升级消费。宿主不得依赖包内未在本节声明的路径或文件名。
