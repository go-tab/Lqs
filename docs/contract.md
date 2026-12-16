# Lqs 对外契约 v2（Quack-only）

> 本文件是 Lqs 与宿主之间的**唯一契约真源**。变更先在这里定稿、随 Lqs 发版，宿主再升级消费。
> 宿主不得引用 Lqs 源码、不得 `replace` 到本地路径、不得把两个仓库放进同一 workspace。
>
> v2 收敛为单一路线：**纯 Go 的 QuackClient + 独立 DuckDB CLI 的 Quack 服务**。
> 仓库不含内嵌 DuckDB 引擎，整体 `CGO_ENABLED=0` 可编译。

## 1. 一个 module，三种用法

`github.com/go-tab/lqs` 是**一个 Go module**：`go get` 拉的是整个模块（含 `client/`、`cmd/lqs/`、`internal/`），不存在「只装内核」的独立发布包。Go 的发布单元是 module，依赖粒度才是 package。

| 用法 | 入口 | 说明 |
| --- | --- | --- |
| 作为库 import（内核） | `go get github.com/go-tab/lqs@<版本>` 后 `import ".../client"` | 纯 Go、`CGO_ENABLED=0`；只链接用到的包，不会把 Web 模块编进宿主 |
| 作为内嵌引擎库 import | 同上，`import ".../engine"` | 宿主主进程调用 `engine.Start` 即获得「发现平台包 → 解压 → 启动 → 守护」全套能力，见第 10、11 节 |
| 作为应用 install | `go install github.com/go-tab/lqs/cmd/lqs@<版本>` 后运行 `lqs serve` / `lqs query` / `lqs version` | 得到带 Web 控制台与 CLI 的单个二进制；Web 只监听 `127.0.0.1:9080`，零 CGO |

分析引擎是**独立的官方 DuckDB CLI 进程**（以 Quack 服务方式启动），宿主进程不链接 `libduckdb`、不需要 CGO 工具链。`client.QuackClient` 经 ADBC 协议访问该进程，只允许本机地址。

Web 控制台是同一 module 里的可安装应用：浏览器表单配置 Quack 地址/token/文件根目录、声明附件、提交 SQL，`POST /lqs/api/query` 经 `internal/service`（统一查询服务）调用 `client.Worker` 引擎适配器执行，并把 `WorkerQueryResult` 回给前端表格。CLI 的 `lqs query` 走同一服务层；更换引擎只替换 `WorkerFactory`，Web 与 CLI 不受影响。`internal/service` 属内部实现，不是公开契约。配置持久化在 Web 壳层（用户配置目录 `os.UserConfigDir()/lqs/config.json`，权限 0600，`LQS_CONFIG` 可覆盖）；`GET /lqs/api/config` 不回显 token 明文，查询请求留空地址/token 时回退到已保存配置。Web 服务只允许本机访问。它不改变 `client` 包的库契约。

Web 控制台整体挂在 **`/lqs/` 路径前缀**下（如 `http://127.0.0.1:9080/lqs/#query`），与同一主机/同一反代入口上的其他项目共存；项目内导航用 hash（`#discover` / `#query` / `#engine` / `#config`），服务器不需要为前端路由配置 SPA history fallback。前端资源路径与 API 路径都带该前缀，后端只注册 `/lqs/` 下的路由，不再占用根路径。

### Web 壳层本地 API（应用内部，不属于 `client` 公开契约）

| 方法 | 路径 | 用途 |
| --- | --- | --- |
| `GET` / `POST` | `/lqs/api/config` | 读取/更新本机配置；GET 不回显 token，POST 用 `__CLEAR__` 清除 token |
| `POST` | `/lqs/api/query` | 执行一条只读查询；成功与失败都会写入历史 |
| `GET` | `/lqs/api/history?limit=50` | 按时间倒序读取历史；`limit` 默认 50、上限 500 |
| `DELETE` | `/lqs/api/history/<id>` | 删除单条历史 |
| `DELETE` | `/lqs/api/history` | 清空全部历史 |
| `GET` | `/lqs/api/engine/status` | 只读返回内嵌引擎的运行状态快照（`engine.Status()` 原样），供状态页轮询 |

`lqs serve` 启动时自动用纯 Go SQLite（`modernc.org/sqlite`，零 CGO）创建 `os.UserConfigDir()/lqs/history.sqlite3`，权限 0600，可用 `LQS_HISTORY_DB` 覆盖；只保留最近 500 条。每条历史包含 `id` / `created_at` / `sql` / `ok` / `row_count` / `truncated` / `duration_ms` / `error` / `attachments`（仅 alias/type）。token、附件 path/sheet/range/header、允许根目录与数据源凭据不得入库；已知敏感串会从入库的 SQL 与错误文本中替换为 `[已脱敏]`。这些 API 仅供内嵌单页调试使用，宿主不得依赖它们作为业务接口。`/lqs/api/engine/status` 只读、不含控制语义，宿主侧的状态真源始终是 `engine.Handle.Status()`（见 10.4）。

### 1.1 应用形态与内嵌形态的自动启动差异（设计约定）

「作为应用 install」与「作为内嵌引擎库 import」都会走同一个 `engine.Start`，但**默认是否自动启动按形态区别对待，这是设计约定，不是配置不一致**：

| 形态 | 入口 | 默认行为 | 关闭方式 | 设计理由 |
| --- | --- | --- | --- | --- |
| 应用形态 | `lqs serve`（默认子命令）、`lqs daemon` | 自动启动内嵌 Quack 引擎 | `lqs serve -no-daemon`；`daemon` 子命令本身就是显式启动 | 这就是 Lqs 自己的产品形态：Web 控制台的发现、查询与引擎状态页都以「本机有一个由本进程管理的 Quack 服务」为前提，要求开箱即用；进程生命周期完全由该 CLI 承担，单例锁（7.3.1）保证不会重复拉起 |
| 内嵌形态 | 宿主主进程 `import ".../engine"` 后调用 `Start` | **默认不自动启动**，由宿主自己的开关决定是否调用 | 宿主不调用 `Start` | 引擎是随宿主发行包选配的分析能力，不是宿主主流程依赖：宿主可能没带 `plugins/lqs/` 平台包、跑在不支持的平台，或客户未授权开启。默认开启会在生产上凭空多出进程、端口、内存与临时目录占用 |

- 宿主示例（go-table1）用 `[analysis_engine] enabled=false` 作默认关闭开关，显式开启时才调一次 `engine.Start`；关闭时不解压、不拉起进程、不占端口，宿主行为与未集成时一致。
- 两种形态的差异**只在「是否调用 `Start`」这一层**：端口选择、单例锁、限额、进程组终止与只读状态语义全部由 `engine.Start` 统一负责，不存在第二套守护实现，也不需要把 CLI 侧的默认值改成与宿主侧相同。
- 因此「`lqs serve` 默认自动启动、宿主默认关闭」是长期约定；改变任一形态的默认启用行为属契约变更，须先改本文件、随 Lqs 发版，宿主再升级消费。

## 2. Go module 公开 exports（`client` 包）

| 符号 | 用途 |
| --- | --- |
| `Worker` | 只读查询能力接口：`Query(ctx, WorkerQueryRequest) (*WorkerQueryResult, error)` |
| `QuackClient` | 纯 Go ADBC 客户端，连官方 DuckDB CLI 的 Quack 服务；字段 `URI` / `Token` / `AllowedFileRoots` / `Timeout` |
| `WorkerQueryRequest` | `sql` / `attachments` / `max_rows` / `timeout_ms` |
| `WorkerAttachment` | `alias` / `type` / `path` / `sheet` / `range` / `header` |
| `WorkerQueryResult` | `columns` / `rows` / `row_count` / `truncated` / `duration_ms` |
| `WorkerError` | `Status` / `Code` / `Message`，用于区分「危险 SQL 被拒」与引擎故障 |
| `QueryResult` / `ResultColumn` | 与 go-tab `backend/mount.QueryResult` 对齐的列描述（`field` / `title` / `type`） |
| `AdaptWorkerResult` | 把 `WorkerQueryResult` 转成可直接给表格组件消费的 `QueryResult` |

`client` 包整体纯 Go、`CGO_ENABLED=0` 可编译；`internal/*` 与 `cmd/*` 不属于公开契约。

## 3. QuackClient 行为

- `URI` 只放行 `localhost` / `127.0.0.1` / `::1`（`validateQuackURI`），避免 SSRF 与 token 外发到任意主机。
- SQL 先经 `internal/sqlguard` 校验（纯 Go 守卫，禁写操作；文件读取函数仅当字面量路径落在 `AllowedFileRoots` 内时放行）；不通过则返回 `WorkerError{Status:400}`。
- 每次查询新建 ADBC database/connection/statement；附件先注册成临时表或视图，再执行查询。
- 结果按 `max_rows` 截断，`truncated=true` 标记；列来自 Arrow schema，值适配成 Go 原生类型。
- `AllowedFileRoots` 限制附件路径与 SQL 正文文件读取函数的字面量路径必须位于允许根目录内，防止读取任意本地文件；未配置允许根时文件读取函数一律拒绝（fail-closed）。

### 附件类型（Quack 路线）

| type | 展开方式 | 扩展 |
| --- | --- | --- |
| `xlsx` / `excel` | `CREATE OR REPLACE TEMP TABLE <alias> AS SELECT * FROM read_xlsx(<path>, sheet=..., range=..., header=<bool>, stop_at_empty=false)` | `excel` |
| `parquet` | `read_parquet(<path>)` | 无（内建） |

文件路径两种写法等价可选：① `attachments` 声明后查临时表别名；② SQL 正文直接写 `read_xlsx(<路径>, ...)` / `read_parquet(<路径>)` 等原生函数，字面量路径（调用内第一个字符串实参）须落在 `AllowedFileRoots` 内，越根、`..` 穿越、相对路径一律拒绝。宿主可在调用前把部署根占位符（如 `${data.root}`）替换为真实物理路径，守卫只认替换后的字面量。跨源附件（mysql/postgres/mssql/odbc）不属于 Quack 客户端契约。

## 4. SQL 守卫（可选安全策略）

- **默认关闭**：`LQS_SQL_GUARD` 未设置或取 `0` / `false` / `off` / `no` 时，客户端不做 SQL 内容守卫；调用方（管理员）可写任意 SQL，包括写操作、DDL、引擎参数 `SET` / `RESET`、`INSTALL` 与字面量文件路径，风险由调用方自担。此开关只放宽 SQL 正文校验，不放松 `client` 的本机 Quack 地址校验，也不绕过附件声明的别名、区域与路径校验。
- **显式开启**：`LQS_SQL_GUARD` 取 `1` / `true` / `on` / `yes` 或其他无法识别的非空值时启用下列只读策略；无法识别的值按启用处理（fail-closed），避免拼写错误意外关闭守卫。
- 开启守卫时，SQL 正文允许 `SELECT` / `WITH` / `LOAD` / `ATTACH` / `DETACH` / `SET VARIABLE` / `RESET VARIABLE` 及多语句组合。
- 多语句按分号拆分后在同一个连接上按原顺序逐条执行；客户端返回**最后一条 `SELECT` / `WITH`** 的结果，前置语句只执行、不返回结果。同一连接内由 `SET VARIABLE` 设置的变量对后续语句可见。若没有结果语句，返回空列空行；任一句失败即整体失败。该语义不受守卫开关影响。
- 开启守卫时，禁止写操作（`INSERT` / `UPDATE` / `DELETE` / `DROP` / `CREATE` / `COPY` / `EXPORT` / `IMPORT` / `ALTER` / `TRUNCATE` 等）与 `INSTALL`（保持离线预置约束）；引擎参数类 `SET` / `RESET` 一律禁止，只允许窄口径的 `SET VARIABLE` / `RESET VARIABLE`。`read_*` 文件读取函数仅当字面量路径落在 `AllowedFileRoots` 内时放行（`IsReadOnlySQLWithRoots`），未配置允许根时一律拒绝。
- 数据源凭据不得明文写在 SQL 正文里，避免进入 AI 上下文、prompt 与日志。
- `client` 侧的 `validateQuackURI` 只放行本机地址，避免 token 外发。
- 多语句拆分是词法级处理（字符串、标识符引号与注释内的分号不拆），不是完整 SQL 语法树；dollar-quoted 字符串与过程式块中的分号不做特殊识别。

## 5. 兼容性与变更流程

- 请求/响应字段、附件类型与状态语义以本文件为准；新增字段只能向后兼容地追加，删除或改义须升大版本。
- 契约变更顺序：改 `docs/contract.md` → 实现 → Lqs 发版 → 宿主升级 `go get` 版本 → 宿主全量验证。
- 宿主侧不得依赖 `internal/*`、`cmd/*` 或 `Makefile` 的具体目标名。

## 6. 已知限制

- `QuackClient` 只放行本机 Quack 服务；若分析引擎部署在另一台机器，需先在本文件定义远端访问与 TLS/token 契约，再放开校验。
- Quack 客户端把附件路径原样交给服务端解析，因此客户端与 Quack 服务需同机、共享同一路径。
- 仅支持 xlsx/parquet 附件；跨源查询不在本契约范围。

## 7. 平台产物包与部署守护

宿主发行包**可以**把 Lqs 的 `make cli-bundle PLATFORM=<platform>` 产物一并带上。这是可选能力：不带时宿主行为不变，分析查询能力需另行部署。

### 7.1 包结构

`cli-bundle` 产出 `<repo>/dist/duckdb-cli-v<version>-<platform>.tar.gz`，解压后顶层为：

| 路径 | 说明 |
| --- | --- |
| `lqs.env` | 自描述清单：`LQS_PLATFORM` / `LQS_DUCKDB_VERSION` / `LQS_CLI` / `LQS_EXT_DIR` / `LQS_LOADER` / `LQS_LIB_DIR` / `LQS_ODBC_CONF`；路径值均为包内相对路径 |
| `bin/duckdb/v<version>/<platform>/duckdb` | 官方 DuckDB CLI（musl 平台为 musl 动态链接二进制） |
| `bin/duckdb/v<version>/<platform>/ld-musl-<arch>.so.1` | musl 动态加载器，仅 musl 平台存在；由 `cmd/fetch-cli` 自动从 Alpine 官方包提取 |
| `lib/duckdb/v<version>/<platform>/` | musl 运行时：C++ 运行时等，仅 musl 平台存在 |
| `etc/odbcinst.ini` | unixODBC 驱动注册，仅 musl 平台存在 |
| `licenses/` | 随包第三方许可证与声明 |
| `extensions/duckdb/v<version>/<platform>/*.duckdb_extension` | 离线扩展（默认 `quack` / `httpfs` / `excel`） |

平台名沿用 DuckDB 官方目录名：`osx_arm64`、`linux_amd64`、`linux_arm64`、`linux_amd64_musl`、`linux_arm64_musl`、`windows_amd64`。

### 7.2 引擎选择优先级

部署守护按顺序选引擎，命中即用；全部未命中则跳过分析能力，不影响宿主主程序：

1. `LQS_DUCKDB_BIN` 显式指定的可执行文件（对方已有 DuckDB 时优先复用）；
2. `PATH` 中可执行的 `duckdb`；
3. 随包内置的 `bin/duckdb/v<version>/<platform>/duckdb`。

musl 平台且包内带加载器时，内置引擎通过 `ld-musl-<arch>.so.1 <duckdb> -cmd "..."` 启动，其中 `-cmd` 包含 `CALL quack_serve('quack:127.0.0.1:<port>', token => '<token>', allow_other_hostname => true)`；`<port>` 为实际监听端口（见 7.3）。不带加载器则要求目标机已装 musl libc，否则启动失败并如实报错。

`LQS_LIB_DIR` 非空且目录存在时，守护须把该目录加入 musl 加载器的库搜索路径；`LQS_ODBC_CONF` 非空且文件存在时写入 `ODBCINSTINI`。两者只作用于分析引擎进程，不得影响宿主主进程。

### 7.2.1 启动期资源限额（默认定死）

引擎以 **Quack 服务方式**运行：一个 `duckdb -cmd "..."` 进程里由 `quack` 扩展起 `quack_serve`，所有经 quack 协议接入的客户端共享**同一个 DuckDB 实例**。因此 `memory_limit`、`max_temp_directory_size`、`threads` 等设置统一在 `-cmd` 串里、**在 `quack_serve` 之前**一次性设好，均为 `GLOBAL` scope（可用 `duckdb_settings()` 核对），对服务实例全局生效；不需要每个客户端或每条查询重复设置，宿主也不得自行设置或覆盖。

默认值定死在守护内部，集中在一处（不提供宿主配置项）：

| 设置 | 定值 | 说明 |
| --- | --- | --- |
| `memory_limit` | `4GB` | 引擎缓冲管理器/中间结果上限；`4GB` 即 4×10⁹ 字节（`current_setting` 显示为 `3.7 GiB`）。**只约束缓冲管理器**，不是进程 RSS 硬上限 |
| `max_temp_directory_size` | `4GB` | 溢写临时文件总量上限，避免吃满磁盘 |
| `threads` | 运行时 CPU 核数与 4 的较小值 | 限制并发线程 |
| `preserve_insertion_order` | `false` | 大结果集减少缓冲 |
| `max_execution_time` | `600000`（毫秒） | 单查询兜底超时 |
| `temp_directory` | 不额外设置 | 沿用包内默认；`max_temp_directory_size` 仍生效 |

`memory_limit` 是引擎内软限制（官方 OOM 指南指出部分算子绕过缓冲管理器）。要形成进程级硬边界，由部署侧 systemd 单元的 `MemoryMax` / `CPUQuota` / `TasksMax` 兜底；这属部署选型，不改变本节的库契约。限额值在只读状态快照中回显，便于核对实际生效值。

### 7.3 启用与认证

- 包解压到宿主发行目录的 `plugins/lqs/runtime/` 后，守护读到该目录下的 `lqs.env` 才视为「随包提供了引擎」；没有则守护不启动任何额外进程。宿主也可把已解压 bundle 直接放在 `plugins/lqs/`，由 `LQS_ENV_FILE` 指向该目录的 `lqs.env`。
- 服务**只监听回环地址** `127.0.0.1`，起始端口 `9495`，候选端口被普通 TCP 服务占用时自动递增，上限 `Options.PortMax`（缺省 `起始端口 +100`）；`PortMax == Port` 即把端口**指定死**。守护通过 `quack_serve('quack:127.0.0.1:<port>', ...)` 显式绑定，避免 macOS 等环境下 `localhost` 解析为 IPv6 `::1` 导致 IPv4 客户端连接失败。宿主不得假定端口恒为 9495：实际端口由 `engine.Start` 的 `Options.OnReady` 回调 uri 或 `Handle.URI()` / `Status().Port` 给出。递增不会越过一个已有的 Quack 服务，见 7.3.1。
- 同一台机器允许部署**多套系统**（如生产 + 测试），每套一个 duckdb serve：由部署方为每套显式指定**互不重叠**的端口区间（例：生产 `Port=9495, PortMax=9495`，测试 `Port=9595, PortMax=9595`）。缺省区间 `9495–9595` 只适用于单机单实例；多实例时不显式指定会因区间重叠而互相拒绝。实例域的完整定义见 7.3.1。
- token 优先取 `LQS_QUACK_TOKEN`，为空时使用内置默认 token（开箱即用，保证 go-table1 等宿主可免手动配置连接）；token 直接传入 `quack_serve` 的 `token` 参数，不经 `CREATE SECRET`。token 管理与多 token/RBAC 属未来能力（见第 9 节）。
- 扩展目录固定指向包内 `extensions/duckdb`，运行时不联网安装；运行时库目录指向 `lqs.env` 声明的 `LQS_LIB_DIR`，ODBC 注册指向 `LQS_ODBC_CONF`。
- 就绪后守护按固定周期（默认 5s）用 `client.QuackClient` 执行 `SELECT 1` 探活；探活失败视为失活，按进程组终止引擎并进入重启流程，重启次数与最近错误可通过 `Status().Restarts` / `Status().LastError` 观察。周期探活属守护内部行为，不构成公开 exports。
- 同一周期采集只读运行指标：引擎内 `duckdb_memory()` / `duckdb_temporary_files()` 的合计字节数、`duckdb_settings()` 里的实际限额、`quack_server_list()` / `quack_active_connections()` 的活动连接数，以及进程 RSS 与临时目录占用；采样失败只记录、不影响探活与重启。快照与最近事件通过 `Status()` 只读暴露，不落盘、不提供控制端点。
- 宿主侧通过 `client.QuackClient` 用 `quack://127.0.0.1:<port>` 访问；URI 只允许本机。宿主必须消费 `OnReady` / `Handle.URI()` 给出的实际端口，不得写死 `9495`。

### 7.3.1 单例、遗留清扫与进程组终止

- **实例域**：`(CLI 原始绝对路径, 端口区间 [Port, PortMax])`。单例锁、遗留清扫、端口选择与拒绝判定**全部只在本实例域内生效**，区间外的 Quack 服务一律不识别、不 kill、不参与递增判断。这样一台机器上可以有多个实例域（每套系统一个 duckdb serve），每个端口仍只对应一个服务；部署方须保证各域区间不重叠（见 7.3）。
- 守护启动时先取按实例域派生的**跨进程单例锁**（临时目录下的锁目录，内含属主 PID 与引擎运行状态）；同域属主进程仍存活时**直接拒绝启动**并如实报错，不递增端口、不拉起第二个引擎（事件 `instance_busy`）。不同域的锁互不干扰。锁与状态文件属内部实现，宿主不得依赖其路径或格式。
- **启动前遗留清扫**：目标是「本实例域内只留一个由本守护管理的 duckdb serve」，宁可复用既有端口也不新开服务、不多占资源。守护用多信号识别本域内历史遗留的 Quack 引擎进程，**按进程组整组 `SIGKILL`** 并等待端口释放后再选端口（事件 `orphan_reclaimed`，消息含清理数量）：
  - 进程命令行含**本引擎 CLI 原始绝对路径**且含 `quack_serve(`（Linux 读 `/proc/<pid>/cmdline`，Darwin 用 `pgrep -fl`，Windows 无实现），并且从 `quack:127.0.0.1:<port>` 解析出的启动地址落在本域端口区间内 → 判定为本域的历史遗留；
  - 端口解析失败或落在区间外时**不 kill**（只记日志）：前者由锁内状态兜底，后者属于别的实例域，避免两套系统互相 kill；
  - 单例锁内记录的引擎 PID / 端口作为**兜底信号**：进程枚举不可用或漏检时，只要该 PID 仍存活且端口在本域内就整组终止；
  - 上述信号彼此独立、任一项失败只记录日志不中断启动（检测容错优先）；重复命中同一 PID 只 kill 一次。
- **连接不上也 kill**：清扫只看进程身份，不要求目标服务仍可连接；僵死、无响应、握手失败的遗留引擎同样整组终止。运行期同理：`ctx` 取消、就绪超时、周期探活失败（含连接不上）与进程异常退出都走同一进程组终止路径并重启。
- 清扫后若**本域端口范围内**仍存在认不出归属的 Quack 服务：**拒绝启动**（事件 `foreign_service`），不 kill 别人的服务、也不换端口另起一个，避免同一实例域里出现两个 duckdb serve；端口只被非 Quack 的普通 TCP 服务占用时才按 7.3 递增。区间外的 Quack 服务属于别的实例域，不触发本域拒绝。
- 引擎进程自成进程组，终止一律对整个进程组发 `SIGKILL`；Linux 上另设 `Pdeathsig`，父进程被强杀时由内核终止引擎进程。systemd 部署以显式声明的 `KillMode=control-group`（默认值）作部署级兜底。
- **Quack 没有客户端连接池**：协议基于 HTTP，服务端有会话注册与租约（`quack_server_max_connections`、`quack_default_heartbeat_timeout`）、HTTP keep-alive（`quack_server_keep_alive_timeout`）；ADBC 客户端按会话心跳续租、关闭时发 `DisconnectMessage`，`http.Transport` 复用空闲连接。`client.QuackClient` 每次查询新建并关闭一个会话，不存在需要宿主治理的连接池；只读采样用 `quack_server_list()` 的 `active_connections` 观察活动连接数（`quack_active_connections()` 可核对明细），不改变任何服务端连接设置。

### 7.4 变更顺序

包结构、`lqs.env` 字段、引擎优先级、启用/认证条件、单例与端口归属（7.3.1）、进程组终止与就绪后的周期探活行为都属契约；变更先改本文件、随 Lqs 发版，宿主再升级消费。宿主不得依赖包内未在本节声明的路径或文件名。

`LQS_LIB_DIR` / `LQS_ODBC_CONF` 与 `lib/duckdb/...` / `etc/odbcinst.ini` / `licenses/` 属向后兼容追加：不含这些内容的旧包仍可被新宿主消费；删除或改义已有字段须升大版本。

### 7.5 GitHub Release 平台资产（初期不发布）

`dist/` 只是本地构建目录，已被 `.gitignore` 忽略，不进入版本库。同一工作区可同时存在多个 DuckDB 版本与多个平台目录，例如 `dist/bin/duckdb/v<version>/<platform>/duckdb` 与 `dist/extensions/duckdb/v<version>/<platform>/`；但 Release 资产按「一个 DuckDB 版本 + 一个平台」拆分，不上传整个 `dist/` 目录，也不把多个平台塞进同一个 tarball。

初期阶段**不发布** DuckDB 平台资产；需要时由本地 `make cli-bundle PLATFORM=<platform>` 构建，或由宿主发行包按第 7 节约定携带。后续补发时遵守：

- 资产名沿用 `duckdb-cli-v<version>-<platform>.tar.gz`；Lqs 版本由 Release tag 标识，DuckDB 版本由资产名与 `lqs.env` 标识。
- 同一个 Lqs Release tag 下可挂多个平台资产，每个资产内只含对应平台的 `lqs.env`、CLI、扩展与许可证。`lib/duckdb/v<version>/<platform>/`、`etc/odbcinst.ini` 与专有 ODBC 驱动许可证只出现在 musl 平台资产中，不得混入非 musl 平台资产；`licenses/THIRD_PARTY_NOTICES.txt` 等通用声明所有平台均需随包。连续构建多个平台时 `dist/lqs.env` 会被重写，但各 tarball 是当场生成的，内容仍与各自平台一致。
- GitHub 限制：单个 Release 资产必须小于 2 GiB，单个 Release 最多 1000 个资产，总大小不受限制；建议同时上传 `SHA256SUMS`。
- 发布前必须核对第三方许可证：DuckDB 核心/CLI 为 MIT，需随包保留版权与许可声明；musl 平台包含 Microsoft ODBC Driver 18 专有二进制及 EULA，未确认再分发条款前不得公开发布该资产。首批可只发布 `osx_arm64` / `linux_amd64` / `linux_arm64` 等非 musl 平台。
- 平台包是否发布、何时发布不属于运行契约；宿主不得因缺少某个 Release 资产而改变行为，仍按 7.2 的引擎选择优先级处理。

## 8. 服务器自动发现

Lqs 提供本机 DuckDB Quack 服务器的自动发现能力，供宿主在「填写连接信息」之外提供「从已发现列表选择」的交互。发现是**只读探测**，不修改任何运行中的服务。

### 8.1 发现来源

发现结果分两类：

| 类型 | 来源 | 说明 |
| --- | --- | --- |
| `running` | 端口扫描 | 对本机回环地址的候选端口发 `GET /`，靠响应体含 `"DuckDB Quack RPC endpoint"` 特征串判定为 Quack 服务；**无需 token** 即可识别是否在运行 |
| `potential` | 路径扫描 | 在指定目录下（默认当前目录与可执行文件所在目录）搜索 `lqs.env`，按第 7 节契约解析出可由 `lqs daemon` 启动的潜在引擎 |

端口扫描的候选端口：`9495`（内嵌服务端口）始终排最前，其次 `9494`；可追加 `Ports` 列表或 `PortRange` 范围。HTTP 客户端**不走环境代理**（`Proxy: nil`），避免 `http_proxy` 干扰本机回环判断。

内嵌服务（`9495`）的 token 由 Lqs 管理（`LQS_QUACK_TOKEN` 或默认值），发现结果中会自动填入 `token` 字段，宿主可直接使用；外部发现的服务器 `token` 为空，需调用方自行提供。

### 8.2 DiscoveredServer 实体

```json
{
  "id": "running-127.0.0.1-9495",
  "type": "running",
  "name": "Quack @ 127.0.0.1:9495",
  "reachable": true,
  "address": "127.0.0.1",
  "port": 9495,
  "uri": "quack://127.0.0.1:9495",
  "version": "v2.0.1",
  "token": "lqs-quack-token",
  "token_required": true,
  "discovered_at": "2026-12-13T13:30:32+08:00"
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `id` | string | 唯一标识：`running-<addr>-<port>` 或 `potential-<env绝对路径>` |
| `type` | string | `running`（已在运行）或 `potential`（可由 daemon 启动） |
| `name` | string | 展示名 |
| `reachable` | bool | 是否可达（running 为 true，potential 为 false） |
| `address` / `port` / `uri` | string/int/string | 仅 running：连接信息，`uri` 形如 `quack://127.0.0.1:9495` |
| `version` | string | 仅 running 且提供了有效 token 时填充：`SELECT version()` 结果 |
| `token` | string | 仅 running：Lqs 已知时填充（如内嵌服务），外部发现的为空 |
| `cli_path` / `env_path` / `ext_dir` / `platform` / `duckdb_version` | string | 仅 potential：从 `lqs.env` 解析的引擎信息 |
| `token_required` | bool | 始终 true（Quack 服务需要 token） |
| `error` | string | 探测失败时的错误信息，可选 |
| `discovered_at` | string | 发现时间（RFC3339） |

宿主拿到 `uri` 与 `token`（若有）后，可直接填入 QuackClient 的连接配置；内嵌服务的 token 由 Lqs 自动提供，无需用户手动输入。

### 8.3 HTTP 端点

`GET /lqs/api/discover` 查询参数（全部可选）：

| 参数 | 说明 |
| --- | --- |
| `ports` | 逗号分隔端口列表，如 `9495,9494` |
| `port_range` | 端口范围，如 `9490-9500` |
| `scan_paths` | 逗号分隔扫描目录 |
| `scan_depth` | 路径扫描深度，默认 3 |
| `timeout_ms` | 单端口探测超时，默认 500 |
| `token` | 可选，用此 token 探测运行中服务器版本 |

响应：`{"ok": true, "servers": [...]}`

### 8.4 CLI 子命令

`lqs discover [flags]` 输出 JSON 格式的发现列表，便于脚本化调试：

```bash
lqs discover --ports 9495,9494 --scan-paths . --token my-token
```

### 8.5 变更顺序

发现来源、`DiscoveredServer` 字段、端点参数均属契约；新增字段只能向后兼容追加，删除或改义须升大版本。宿主不得依赖 `internal/discovery` 的内部实现。

## 9. 未来展望（非契约，仅供路线图参考）

以下能力**不属于当前契约**，仅记录方向，待设计成熟后以大版本升级引入。宿主不得依赖这些尚未落地的行为。

### 9.1 Token 管理与 RBAC

当前内嵌服务使用单一 token（`LQS_QUACK_TOKEN` 或内置默认值），所有客户端共享。未来将引入：

- **多 token 管理**：一台 Quack 服务可颁发多个 token，每个 token 绑定不同权限（只读文件范围、最大行数、超时上限、可访问的数据源等）。
- **RBAC 权限模型**：角色（Role）→ 权限（Permission）→ token 的三级模型，支持按数据源、按查询类型（只读/DDL/写入）细分。
- **Token 生命周期**：创建、吊销、过期轮换、使用审计日志。
- **Web 管理台集成**：在现有 Web 控制台中提供 token 管理界面，与 RBAC 模型联动。

### 9.2 独立权限系统

Lqs 未来可能演进为一套具有独立 RBAC 的系统，同时提供：

- **HTTP API**：被宿主（如 go-table1）通过发布版本消费。
- **Web 管理台**：独立的前端项目（当前 `web/`），用于调试开发与权限管理。

当前阶段（v0.3.x）的目标是**先跑通**：Web 能调试、宿主能通过发布版本消费 `client` 与 `engine`。RBAC 等能力待核心链路稳定后再设计落地。

## 10. 公开引擎包（engine）

`github.com/go-tab/lqs/engine` 是面向宿主的内嵌引擎门面：把「发现平台包 tarball → 运行时解压 → 选择引擎 → 启动 Quack 服务 → 守护与状态维护」收敛为一次 `Start` 调用。宿主只 `go get` 本模块并 import 该包即可，不需要自行解压、拉起或看管引擎进程。包整体纯 Go、`CGO_ENABLED=0` 可编译；内部复用 `internal/daemon`，后者仍非公开契约。

### 10.1 公开 exports

| 符号 | 用途 |
| --- | --- |
| `Options` | 启动配置：`BundleDirs` / `ExtractDir` / `Token` / `Port` / `PortMax` / `OnReady` / `Logger` |
| `Start(ctx, Options) (*Handle, error)` | 解析并启动内嵌引擎，守护 goroutine 随 ctx 取消而停止 |
| `Handle` | 运行句柄：`URI()` / `Token()` / `CLIPath()` / `Status()` |
| `Status` | 状态快照：`State` / `Port` / `Restarts` / `LastError` 与 10.4 节追加的只读运行字段 |
| `EngineEvent` | 最近守护事件：`At` / `Kind` / `Message` |
| `DefaultToken` | 内置默认 token 常量（`lqs-quack-token`） |

### 10.2 Options 字段

| 字段 | 说明 |
| --- | --- |
| `BundleDirs []string` | tarball 搜索目录（只扫顶层，不递归），如宿主发行根的 `plugins/lqs/`；为空时不做 tarball 发现 |
| `ExtractDir string` | 解压根目录；为空时缺省为第一个搜索目录下的 `runtime/` |
| `Token string` | Quack token；为空时依次回退环境变量 `LQS_QUACK_TOKEN`、`DefaultToken` |
| `Port int` | 起始端口，默认 9495；被普通 TCP 服务占用时自动递增；遇到已有 Quack 服务按 7.3.1 处理 |
| `PortMax int` | 递增上限，默认 `Port + 100`；`PortMax == Port` 表示固定端口。与 `Port` 一起定义实例域的端口区间（向后兼容追加） |
| `OnReady func(uri, token string)` | 服务就绪后回调一次，uri 形如 `quack://127.0.0.1:<port>`，可直接用于配置 `client.QuackClient` |
| `Logger *log.Logger` | 守护日志输出；为空时用标准 log |

### 10.3 Start 行为

- 引擎解析沿用第 7.2 节优先级：`LQS_DUCKDB_BIN` → `PATH` 中的 `duckdb` → 随包引擎。命中前两项时**不解压**任何 tarball。
- 前两项未命中时，在 `BundleDirs` 中按第 11 节规则发现并解压 tarball，再按第 7 节解析 `lqs.env` 得到引擎。
- **未发现任何可用引擎（含不支持的平台）时返回 `(nil, nil)`**，不视为错误；宿主据此跳过分析能力，其余行为不变。
- 启动成功后守护 goroutine 持续运行：进程异常退出自动重启，就绪探测失败终止并重试；就绪后按 7.3 节周期探活，失活同样终止并重启；ctx 取消时停止引擎并退出。终止一律按 7.3.1 的进程组语义执行。
- 单例锁、启动前遗留清扫与端口归属判定沿用 7.3.1 的实例域语义；同域已有认不出归属的 Quack 服务或别的守护实例时拒绝启动，`Start` 仍返回句柄，守护 goroutine 结束后 `Status().State` 为 `stopped`、`LastError` 与 `Events` 记录原因，宿主其余行为不变。不同域（不同 CLI 路径或互不重叠端口区间）可同时各起一个实例。
- 就绪判定必须确认本守护刚拉起的引擎进程仍在，避免把同端口上的残留 Quack 服务误判为就绪。
- 引擎只监听 `127.0.0.1`，认证与扩展约束沿用第 7.3 节。

### 10.4 Handle 与 Status

- `URI()`：就绪后返回 `quack://127.0.0.1:<实际端口>`，就绪前为空串。
- `Token()`：实际生效的 token。宿主不得把 token 明文写入日志。
- `CLIPath()`：实际使用的 DuckDB CLI 绝对路径（供宿主做发现去重等辅助用途）。
- `Status()` 返回快照：`State` 取 `starting` / `running` / `restarting` / `stopped`；`Port` 为实际监听端口（就绪前为 0）；`Restarts` 为累计重启次数；`LastError` 为最近一次失败原因（可空）。以下均为**向后兼容追加**的只读字段，供状态页展示，宿主不得据此改写引擎行为：
  - 部署位置：`Platform` / `DuckDBVersion` / `CLIPath` / `EnvPath` / `ExtractDir` / `PID`；
  - 限额与资源：`MemoryLimit` / `MaxTempDirSize` / `Threads` / `RSSBytes` / `EngineMemoryBytes` / `TempBytes` / `LastSampleAt`；
  - 连接只读观测（向后兼容追加）：`ActiveConnections`（本端口 `quack_server_list().active_connections`）/ `MaxConnections`（`quack_server_max_connections` 实际生效值）；未采样到时为 0；
  - `Events []EngineEvent`：最近守护事件（启动、就绪、探活失败、重启、停止），最多 20 条、只存内存；`At` 为 RFC3339 时间串，`Kind` 为事件类别，`Message` 为脱敏描述（不含 token）。

### 10.5 平台边界

引擎守护当前仅支持 **linux（含 musl）与 darwin**。windows 上 `Start` 直接返回 `(nil, nil)`，宿主主程序编译与运行不受影响；Windows 引擎守护待后续版本引入。其余 Unix 平台可编译，行为不在本契约承诺范围内。

## 11. 平台包运行时解压

宿主发行包可以携带**未解压**的平台包 tarball，由 `engine.Start` 在运行时解压部署；包结构与 `lqs.env` 字段沿用第 7 节，不变。

### 11.1 发现与选择

- tarball 命名沿用 `duckdb-cli-v<version>-<platform>.tar.gz`；只扫描 `BundleDirs` 顶层符合该命名的文件，不递归。
- 多 tarball 选择规则（`<arch>` 取运行时 GOARCH）：
  - linux：优先 `linux_<arch>_musl`（自带加载器，glibc/musl 宿主均可运行），其次 `linux_<arch>`；
  - darwin：取 `osx_<arch>`；
  - 其余平台不匹配，跳过。
- 同一平台命中多个版本时取最高版本。

### 11.2 解压与幂等

- 解压目标为 `<ExtractDir>/v<version>-<platform>/`。
- 幂等：目标目录已有 `lqs.env` 且其 `LQS_DUCKDB_VERSION` 与 tarball 版本一致时直接复用，不重复解压；不一致时先解压到同级临时目录，再替换目标目录。
- 解压守卫：拒绝绝对路径与 `..` 穿越（tar-slip），只接受目录与普通文件；解压后恢复 `lqs.env` 声明的 CLI 与加载器的可执行位。
- 解压失败时清理临时目录并如实报错，不启动引擎；宿主主程序不受影响。

### 11.3 变更顺序

公开 exports、Options/Status 字段、发现与选择规则、解压目标布局均属契约；新增字段只能向后兼容追加，删除或改义须升大版本。宿主不得依赖 `internal/bundle`、`internal/daemon` 的内部实现。
