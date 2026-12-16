# Lqs

> go-tab 产品线下的独立开源专项：**可安装的 DuckDB 查询应用 + 可 import 的纯 Go 内核**。
> 一个 Go module（`github.com/go-tab/lqs`）：`go install .../cmd/lqs` 得到带 Web 控制台的二进制，`go get` 后 import `client` 得到查询内核、import `engine` 得到内嵌引擎的解压部署与守护；引擎始终在宿主进程之外。

模块路径：`github.com/go-tab/lqs` · 仓库：`github.com/go-tab/Lqs` · 许可证：GPL-3.0（与 go-tab 一致）

## 它解决什么问题

目标机常常是老旧 Linux（glibc 偏低），把 DuckDB 以 CGO 方式链进业务二进制很难部署。Lqs 把分析能力外包成**独立的官方 DuckDB CLI 进程**：

- 宿主只依赖纯 Go、`CGO_ENABLED=0` 的 `client` 包，不链接 `libduckdb`，不需要 CGO 工具链；
- DuckDB 引擎由官方预编译 CLI 单独运行，以 Quack 服务方式监听本机回环地址；
- 离线扩展、平台包、只读守卫、启停都由 Lqs 的产物工具准备，宿主不感知细节。

**边界**：Lqs 不认识任何宿主的业务文件、发布状态或编辑器；只认「文件路径 + 附件声明 + 一条只读 SQL」。它不提供公网服务，客户端与引擎只允许本机地址。

## 一个 module，三种用法

`github.com/go-tab/lqs` 是**一个 Go module**——`go get` 拉的是整个模块，不存在「只装内核」的独立包。Go 的发布单元是 module，依赖粒度才是 package。

1. **作为库 import（查询内核）**：`go get github.com/go-tab/lqs@<版本>` 后 `import "github.com/go-tab/lqs/client"`。公开 `QuackClient`、`Worker` 接口、请求/响应类型、结果适配。纯 Go、`CGO_ENABLED=0`；宿主只会把实际 import 的包编进去，不含 Web 模块。
2. **作为内嵌引擎库 import**：同上，`import "github.com/go-tab/lqs/engine"`。宿主主进程调一次 `engine.Start` 即获得「发现平台包 tarball → 运行时解压 → 启动 Quack 服务 → 守护与状态维护」全套能力，见下文「内嵌引擎库」。
3. **作为应用 install（带 Web）**：`go install github.com/go-tab/lqs/cmd/lqs@<版本>`，运行 `lqs serve` 后浏览器打开 `http://127.0.0.1:9080/lqs/`，填 Quack 地址/token/文件根目录、声明 Excel/Parquet 附件、执行 SQL 并直接看结果表格。二进制含内嵌单页，零外部前端资源。

三种使用方式（库 / CLI / Web）共用 `internal/service` 查询服务与 `client.Worker` 引擎抽象，不是三套实现：

```bash
lqs serve                       # Web 控制台（省略子命令同此）
lqs query -f query.sql          # CLI 执行 SQL，配置取 Web 已保存值
lqs query -sql "SELECT 1"
lqs daemon                      # 启动 DuckDB Quack 守护进程（监听 127.0.0.1:9495 起）
lqs version
```

Web 控制台是同一 module 里的应用入口，不是新的分析引擎：页面提交经 `internal/service` 再交给 `client.QuackClient`。CLI 的 `query` 子命令走同一服务，配置复用 Web 已保存的值。**配置持久化在 Web 壳层**：`os.UserConfigDir()/lqs/config.json`（权限 0600，可用 `LQS_CONFIG` 覆盖），`GET /lqs/api/config` 不回显 token 明文，查询留空地址/token 时自动用已保存值。**查询历史自动持久化**：`lqs serve` 启动时用纯 Go SQLite 建 `os.UserConfigDir()/lqs/history.sqlite3`（权限 0600，可用 `LQS_HISTORY_DB` 覆盖），页面可查看/回填/删除历史；只记录 SQL、执行摘要与附件 alias/type，不保存 token、附件路径或凭据。Web 服务只监听回环地址。

契约变更先在 `docs/contract.md` 定稿并发版，再被宿主升级消费。

## 组成

| 路径 | 作用 |
| --- | --- |
| `client/` | 公开 exports：纯 Go Quack 客户端、`Worker` 接口、`WorkerQueryResult` 适配 |
| `engine/` | 公开 exports：内嵌引擎门面，tarball 发现/解压/启动/守护一次 `Start` 搞定 |
| `cmd/lqs/` | 可安装应用入口：`go install` 后运行，含 `serve`/`query`/`daemon`/`version` 子命令 |
| `internal/web/` | Web 壳层：内嵌单页、配置持久化（0600）、查询历史 SQLite、`/lqs/api/config`、`/lqs/api/query` 与 `/lqs/api/history` |
| `internal/daemon/` | Quack 守护进程：引擎解析、进程启动、就绪探测、自动重启 |
| `internal/bundle/` | 平台包 tarball 的发现、平台选择与幂等解压（tar-slip 守卫） |
| `internal/sqlguard/` | 纯 Go 只读 SQL 守卫，客户端侧直接调用 |
| `cmd/fetch-cli/` | 下载官方 DuckDB CLI 预编译产物及 musl 加载器/运行时（纯 Go） |
| `cmd/fetch-extensions/` | 按版本/平台预置离线扩展（纯 Go，版本由参数传入） |
| `Makefile` | 构建平台产物、启动 Quack 服务、校验 |

仓库**不含**内嵌 DuckDB 引擎、不含 HTTP 服务；全部 Go 代码零 CGO。

## 安装与启动

```bash
go get github.com/go-tab/lqs@latest                       # 宿主侧，纯 Go
go install github.com/go-tab/lqs/cmd/lqs@latest           # 安装 Web 控制台
```

先准备本机 DuckDB CLI 的 Quack 服务：

```bash
make fetch-cli                                # 下载官方 DuckDB CLI（纯 Go）
make fetch-cli-extensions                     # 预置 quack/excel 离线扩展
make serve-cli                                # 以 quack://localhost:9494 启动
```

再启动 Web 控制台（另一个终端）：

```bash
lqs serve                                     # 打开 http://127.0.0.1:9080/lqs/
# 或在仓库里：make serve
```

页面里把 Quack 地址填 `quack://localhost:9494`，token 与 `make serve-cli` 的 `CLI_TOKEN` 一致，点「保存设置」后配置持久化到本机（用户配置目录，0600）；之后刷新页面或重启 `lqs` 无需重填，查询时自动使用已保存地址与 token。声明附件、写 SQL 即可看到表格结果；页面底部的「查询历史」会在每次查询后自动刷新，可回填 SQL、删除单条或清空全部。附件路径不入库，回填时需重新填写。

其他平台（初期仅本地构建验证，暂不在 GitHub Release 发布平台资产；发布边界见 `docs/contract.md` 7.5）：

```bash
make package:linux_amd64_musl
make package:osx_arm64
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
    worker := &client.QuackClient{
        URI:   "quack://localhost:9494",
        Token: os.Getenv("LQS_QUACK_TOKEN"),
    }
    raw, err := worker.Query(context.Background(), client.WorkerQueryRequest{
        SQL: `SELECT * FROM dataset`,
        Attachments: []client.WorkerAttachment{{
            Alias:  "dataset",
            Type:   "xlsx",
            Path:   "/srv/lqs/data/published.xlsx",
            Sheet:  "Sheet1",
            Range:  "A1:D5",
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

## 内嵌引擎库（engine）

宿主发行包只需携带未解压的平台包 tarball（`make package:<platform>` 产物），主进程启动时调一次 `engine.Start`，解压、部署、启动、守护全部由 Lqs 负责：

```go
import (
    "context"
    "log"

    "github.com/go-tab/lqs/client"
    "github.com/go-tab/lqs/engine"
)

func main() {
    ctx, cancel := context.WithCancel(context.Background())
    defer cancel()

    h, err := engine.Start(ctx, engine.Options{
        BundleDirs: []string{"analysis"},        // 发行包里的 tarball 目录
        ExtractDir: "analysis/runtime",          // 解压目标，幂等复用
        OnReady: func(uri, token string) {
            log.Printf("分析引擎已就绪: %s", uri) // token 不要写进日志
        },
    })
    if err != nil {
        log.Printf("分析引擎启动失败（不影响主流程）: %v", err)
    }
    if h == nil {
        // 未随包提供引擎（含 Windows 平台），跳过分析能力即可
        return
    }

    // 就绪后用句柄里的连接信息查询
    worker := &client.QuackClient{URI: h.URI(), Token: h.Token()}
    _, _ = worker.Query(ctx, client.WorkerQueryRequest{SQL: "SELECT 1"})
    // ctx 取消时引擎随之停止；异常退出会自动重启，h.Status() 可查状态
}
```

- 引擎解析优先级不变：`LQS_DUCKDB_BIN` → `PATH` 中的 `duckdb` → 随包引擎；命中前两项时不解压。
- Linux 优先选 `linux_<arch>_musl` 包（自带加载器，glibc/musl 宿主都能跑），macOS 选 `osx_<arch>`。
- 解压幂等：同版本已就位时直接复用；拒绝绝对路径与 `..` 穿越的包条目。
- 引擎守护当前支持 Linux（含 musl）与 macOS；Windows 上 `Start` 返回未启用，主程序不受影响。
- **单例与端口归属**：同一实例域内只允许一个内嵌引擎守护（跨进程锁）。启动前按「CLI 原始路径 + `quack_serve` 启动地址 + 锁内状态」多信号清扫**本域内**的历史遗留引擎（含连不上的僵死进程），整组 kill 并复用端口，保证每个实例域只留一个 duckdb serve；域内认不出归属的 Quack 服务则拒绝启动、不误杀，域外的服务一律不动。端口从 `9495` 起，被普通 TCP 服务占用才在区间内递增。宿主必须消费 `OnReady` / `h.URI()` 的实际端口，不要写死 `9495`。
- **进程组终止**：引擎自成进程组，取消、就绪超时、探活失败都整组终止；Linux 另设 `Pdeathsig`，主进程被强杀时由内核回收，systemd 部署用 `KillMode=control-group` 兜底。
- **同机多套系统**：实例域为 `(CLI 原始路径, 端口区间 [Port, PortMax])`，锁、遗留清扫、端口递增与拒绝判定都只在本域内生效。用 `Options.Port` / `Options.PortMax` 指定互不重叠的区间，`PortMax == Port` 即指定死端口（例：生产 9495、测试 9595）；默认 `9495` 起、`+100` 上限只适用于单机单实例。区间外的 Quack 服务不会被 kill，也不会触发拒绝。
- **两种形态的启用默认值不同是有意的**：`lqs serve`（及 `lqs daemon`）是 Lqs 自己的应用形态，默认自动启动引擎以支持 Web 控制台开箱即用，`-no-daemon` 可关；宿主 `import "engine"` 的内嵌形态默认不自动启动，由宿主开关决定是否调 `Start`，避免生产上凭空多出进程与端口。差异只在「是否调用 `Start`」这一层，守护实现只有一套。

详见 `docs/contract.md` 第 1.1、7.3.1、10、11 节。

## 附件与 SQL 守卫

- `xlsx` / `excel`：DuckDB `excel` 扩展的 `read_xlsx`，可声明 `sheet` / `range` / `header`；服务端显式写出 `header` 与 `stop_at_empty = false`。
- `parquet`：内建 `read_parquet`，不需要扩展。
- SQL 守卫是**可选安全策略，默认关闭**：`LQS_SQL_GUARD` 未设置或为 `0` / `false` / `off` / `no` 时不校验 SQL 正文，管理员可写任意 SQL，风险自担；设为 `1` / `true` / `on` / `yes`（或其他无法识别的非空值，按开启处理）才启用只读策略。开关只影响 SQL 正文，不影响本机 Quack 地址校验与附件声明校验。
- 开启守卫时，SQL 正文里写 `read_xlsx(...)` / `read_parquet(...)` 等文件读取函数，仅当字面量路径落在 `AllowedFileRoots` 内时放行；越根、`..` 穿越、相对路径一律拒绝，未配置允许根时 fail-closed。
- 跨源附件（mysql/postgres/mssql/odbc）不属于 Quack 客户端契约，详见 `docs/contract.md`。

## 平台产物与部署守护

`make package:<platform>` 一条命令产出该平台完整包（官方 CLI + 离线扩展 + musl 加载器/运行时 + 自描述清单 `lqs.env`）；`make serve-cli` 以 Quack 服务方式启动并预置离线扩展。产物只落在本仓 `dist/`（被 `.gitignore` 忽略），不进版本库。包按「一个平台一个 tarball」拆分：musl 运行时、ODBC 注册与专有驱动许可证只进 musl 包，通用第三方声明所有平台都带。

### `lqs daemon`：Quack 服务守护进程

`lqs daemon` 启动官方 DuckDB CLI 并以 Quack 协议监听 `127.0.0.1:9495`（被普通 TCP 服务占用时自动递增），进程异常退出时自动重启：

```bash
# token 优先取 LQS_QUACK_TOKEN，为空时用内置默认 token（开箱即用）
LQS_QUACK_TOKEN=my-secret-token lqs daemon

# 引擎解析优先级：LQS_DUCKDB_BIN → PATH duckdb → lqs.env 内置 CLI
LQS_ENV_FILE=dist/lqs.env lqs daemon
```

- 引擎选择优先级：`LQS_DUCKDB_BIN` → `PATH` 中的 `duckdb` → `lqs.env` 内置 CLI
- `lqs.env` 查找顺序：`LQS_ENV_FILE` 环境变量 → 可执行文件同目录 → 当前目录 → 当前目录的 `dist/`
- 服务只监听回环地址 `127.0.0.1`，端口从 `9495` 起，被普通 TCP 服务占用才递增；宿主经 `engine.Start` 的 `OnReady` 拿实际端口，不要写死 9495
- 实例域为 `(CLI 原始路径, 端口区间)`：`-p` 指定起始端口，`-pmax` 指定上限（`pmax == p` 即固定端口，缺省 `p+100`）；锁名按域派生，同域只允许一个守护，不同域互不影响，适合同机生产 + 测试两套部署（如 9495 / 9595，区间须不重叠）
- 启动前按 CLI 原始路径与 `quack_serve` 启动地址清扫**本域内**的历史遗留进程（连不上的僵死进程也整组 kill），锁内记录的 PID/端口作兜底，宁可复用端口也不多开服务；端口在区间外的同 CLI 进程一律跳过，认不出归属的本域 Quack 服务拒绝启动并记 `foreign_service` 事件，不 kill 别人的服务、不换端口
- 扩展目录指向包内 `extensions/duckdb`，运行时不联网安装
- 就绪后每 5s 执行一次 `SELECT 1` 探活，进程活着但服务失活时按进程组终止并自动重启；同一周期采集内存/临时目录占用、活动连接数与最近守护事件，只进内存快照、不落盘
- Quack 没有客户端连接池：服务端有会话租约（`quack_server_max_connections` / `quack_default_heartbeat_timeout`）与 HTTP keep-alive，ADBC 客户端心跳续租、关闭时断连；`client.QuackClient` 一查询一会话，无需宿主自建连接池
- 资源限额默认定死在守护内部（契约 7.2.1）：`memory_limit=4GB`、`max_temp_directory_size=4GB`、`threads=min(CPU 核数, 4)`、`preserve_insertion_order=false`、`max_execution_time=600000` 毫秒；集中在 `-cmd` 启动串一处设置，GLOBAL 生效，宿主不提供配置项。进程级硬边界由部署侧 systemd 单元 `MemoryMax` 兜底
- 收到 `SIGINT`/`SIGTERM` 时优雅退出

针对老旧 Linux，官方 release 提供 musl 平台 CLI；扩展仓库有对应 `linux_*_musl` 目录。`cmd/fetch-cli` 会自动从 Alpine 官方仓库提取 musl 加载器与 C++/运行时并随包，无需参数；只有用本地加载器覆盖时才设 `MUSL_LOADER`。详见 `docs/contract.md` 第 7 节。

### `lqs discover`：自动发现本机 Quack 服务器

扫描端口与路径，发现已运行或可启动的 DuckDB Quack 服务，输出 JSON 列表：

```bash
# 扫描 9495/9494（默认）与当前目录下的 lqs.env
lqs discover

# 自定义端口范围、扫描路径，并带 token 探测版本
lqs discover --port-range 9490-9500 --scan-paths /opt/lqs,. --token my-secret-token
```

发现结果分两类：
- **running**：端口扫描命中、正在运行的 Quack 服务，返回 `uri`（如 `quack://127.0.0.1:9495`）；提供有效 token 时额外返回版本号
- **potential**：路径扫描找到的 `lqs.env`，可由 `lqs daemon` 启动的潜在引擎，返回 CLI 路径、平台、DuckDB 版本等

宿主可直接用返回的 `uri` 填充连接配置，无需用户手填。详见 `docs/contract.md` 第 8 节。

## Web 管理台

`lqs serve` 启动的 Web 控制台由独立前端项目 `web/`（Vite + React + TypeScript）构建，构建产物内嵌进 Go 二进制，一个文件即用。

四个页面（左侧菜单 + 右侧内容布局，hash 导航）：
- **服务器发现**：调用 `GET /lqs/api/discover`，列表展示运行中/可启动的服务器，点击自动填入连接
- **查询控制台**：手动或自动填入 URI + token，执行只读 SQL，表格展示结果
- **引擎状态**：`GET /lqs/api/engine/status` 只读快照，30 秒刷新，展示状态机、部署位置、资源/限额与最近守护事件；无图表、无历史库、无控制操作
- **连接配置**：持久化 URI、token、文件根目录、最大行数、超时

### 快速开始

```bash
make dev          # 前端：Vite HMR(15183，/lqs/ 前缀)，/lqs/api 代理到 9080
make serve        # 单二进制模式：构建前端内嵌后启动 lqs serve
make build        # 产出 dist/lqs 二进制（含内嵌前端）
```

### 手动构建前端

```bash
cd web && npm install && npm run build   # 产物到 internal/web/static/dist/
```

## 开发

```bash
make check                                    # gofmt + CGO_ENABLED=0 vet/test/build
CGO_ENABLED=0 go test ./...
CGO_ENABLED=0 go build ./...
```

## 许可证

GPL-3.0，与 go-tab 一致。
