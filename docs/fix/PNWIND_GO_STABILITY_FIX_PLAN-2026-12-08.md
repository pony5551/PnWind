# PnWind 稳定性、内存安全、并发安全与句柄安全修正方案

> **编制日期**：2026-12-08  
> **对应报告**：[PNWIND_GO_STABILITY_REPORT-2026-12-08.md](../analyze/PNWIND_GO_STABILITY_REPORT-2026-12-08.md)（全覆盖 `STB-01` ~ `STB-20`，共 20 项）  
> **协同方案**：[PNWIND_SECURITY_FIX_PLAN-2026-12-08.md](./PNWIND_SECURITY_FIX_PLAN-2026-12-08.md)（共改同一批文件的项已标明联合施工批次，避免重复返工）  
> **遵循原则**：严格遵守仓库 `AGENTS.md` 与 `project-memory/` 约定——**认真、负责、严谨、简洁、高效、封装化**；**不打破「优雅退出绝对等待（不设停机强制超时）」红线**；**不擅自删减已有功能**（0 调用函数优先原位安全加固，是否移除交由维护者拍板）；不触碰真实 `conf/dbconfig.json`；每项均按「现在 → 建议 → 理由 → 代价」给出落地细节并过一遍 Windows / Linux / macOS 三平台表现。

---

## 一、施工前待维护者拍板清单

以下 6 项涉及项目红线、对外行为或配置契约变更，动手改代码前请逐项确认（其余项无行为破坏，可直接按批次实施）：

| 决策项 | 关联编号 | 现在 | 建议方案 | 代价与需确认点 |
|---|---|---|---|---|
| **D1：Fiber 连接超时与 `BodyLimit` 默认值** | `STB-01`, `STB-02` | `ReadTimeout`/`WriteTimeout`/`IdleTimeout` 均为 `0`；`Boot` 硬编码 `BodyLimit = 500MB` | `NewSysConfig` 设默认 `ReadTimeout: 30s`、`WriteTimeout: 60s`、`IdleTimeout: 60s`、`BodyLimit: 4MB`（`Boot` 不再覆盖调用方已设值），并支持从 `dbconfig.json` 可选读取覆盖 | **不违反优雅退出无超时红线**（限制的是单条 HTTP 连接读写/空闲等待，而非强杀停机）；若有超过 60s 的长响应或 >4MB 上传接口，需在配置中调大或拆独立流式上传。请确认默认值（30s/60s/60s/4MB） |
| **D2：Fiber `Immutable` 默认开关** | `STB-04` | `Immutable: false`（fasthttp 零拷贝视图） | **方案 A（推荐）**：底座默认 `Immutable: true`，换取全站防跨请求内存污染；**方案 B**：维持 `false`，仅对 `PnContext.Act`、`PnWsChat` 等导出/跨协程字段显式 `strings.Clone` | 方案 A 在每次请求多几次小字符串分配（对中后台 QPS 几乎无感知）；方案 B 零额外分配但要求所有下游业务严格自律。请确认选 A 还是 B |
| **D3：`Boot()` 退出链路与 Linux `SIGPIPE`** | `STB-16` | `ExitWatch` 只忽略 `SIGHUP` 未忽略 `SIGPIPE`；`<-ln.Ready()` 监听失败会死锁；退出清全局 `GConfig` | 1）修 `<-ln.Ready()` 监听失败退出与 `c.PagePool`/`c.DbPool` 引用（纯 bug 修复）；2）在非 Windows 平台忽略 `SIGPIPE` 并补 `defer signal.Stop` | 涉及退出流程红线（`AGENTS.md` 红线 1），须维护者明示同意后再动 `core/core.go` 与 `core/pnlibs/pnrelease.go` |
| **D4：`/ws` 模块是否保持默认挂载** | `STB-10`, `STB-13`, `SEC-09` | `main.go:180-181` 无条件启用 `/ws`（核查 `web/src/` 当前无任何 `/ws` 调用） | 保留全部功能不精简，彻底重构 `PnWsChat`（接入 `Tasks.Go`、强类型协议、每连接有界写队列）；同时询问是否加配置开关 `EnableWebSocket`（默认 `false` 或维持 `true`） | 保留功能满足红线 4；若默认关闭可缩小未用暴露面，请确认默认开关取值 |
| **D5：0 调用老工具函数的处理方式** | `STB-15`, `STB-19`, `SEC-01` | `core/util/httputil.go`、`UnGZipBytes`、`ParseParamSquareBrackets`、`pncaller.go`、`core/validation/validation.go`（`ValidateStruct`/`ValidateMap01~04`）、`syscore/utils` 部分函数当前全仓 0 外部调用 | 遵照红线 4 默认**全部原位安全加固、保留功能**；仅 `UnGZipBytes` 建议改签名为 `([]byte, error)`（调用方仅 `httputil.go` 两处） | 若维护者确认 `ValidateMap01~04`、`pncaller.Test2`、`GMin` 等演示/调试残留可直接删去，可进一步减重；请拍板 |
| **D6：跨天日志轮转方案** | `STB-18` | `dayFile` 每天换日新建一个 `lumberjack.Logger`，旧实例若发生过 >100MB 轮转则其 `millRun` 协程永不退出 | **方案 A（轻量推荐）**：保留 `lumberjack.v2` 现状，先修 `sugar` 原子化、停机关闭当天文件，并仅在单日超 100MB 高吞吐部署记录告警；**方案 B**：用自研约 120 行按天+大小切分器替换 `lumberjack.v2`（压缩任务入 `Tasks.Go` 优雅等待） | 方案 A 改动极小，每年最多泄漏数百个休眠协程（约几百 KB）；方案 B 彻底根除泄漏且消除停机压缩半截 `.gz` 风险，但需充分三平台实测。请确认选 A 还是 B |

---

## 二、总体分批施工规划与两方案联合施工矩阵

为避免对同一文件反复修改、产生冲突，将 `STB-01`~`STB-20` 与安全方案对应项编排为 **4 个递进批次**（每批均可独立编译、独立回归）：

| 批次 | 目标 | 稳定性编号 | 建议同步实施的安全编号（同文件合并） | 主要改动文件 | 是否改库 / 改前端 |
|---|---|---|---|---|---|
| **Batch S1（止血防崩）** | 清零全部 5 个 P0，消除进程崩溃、OOM 与停机挂死 | `STB-01`, `STB-02`, `STB-03`, `STB-10`, `STB-11` | `SEC-09`（`/ws` 协议同步）, `SEC-17`（`httputil` 同步） | `core/core.go`、`main.go`、`core/util/httputil.go`、`core/util/util.go`、`syscore/PnWebSocket/PnWsChat.go`、`sysmgr/sysmenus_service.go`、`sysmgr/sysmenus_controller.go`、`sysmgr/sysdept_service.go`、`sysmgr/sysrole_service.go` | **否**（前端零改动） |
| **Batch S2（`sqlx` 持久层与上下文）** | 补齐分页上限、`rows.Err()`、错误返回、事务化与 `Context` 传导 | `STB-04`, `STB-05`, `STB-06`, `STB-07`, `STB-08`, `STB-09` | `SEC-02`, `SEC-04`, `SEC-08`, `SEC-10` | `core/pncontext/pncontext.go`、`core/database/database.go`、`core/config.go`、`core/pnpartmgr/pnpartmgr.go`、`syscore/middleware/auth_jwt.go`、`sysauth/auth_service.go`、`sysmgr/models/base_model.go`、`sysmgr/*_service.go`、`sysmgr/*_controller.go` | **否**（前端零改动，分页参数保持兼容） |
| **Batch S3（实时通信与并发组件）** | 消除并发库、队列、WebSocket 与 AMQP 的 Data Race、死锁与协程泄漏 | `STB-12`, `STB-13`, `STB-14`, `STB-15`, `STB-17` | `SEC-09`, `SEC-16`（`pnamqp` 日志脱敏与 TLS） | `syscore/PnWebSocket/PnWsChat.go`、`core/pnlibs/pnatomicqueue.go`、`core/pnlibs/pnidgenerator.go`、`core/pnlibs/pnobjects.go`、`core/pnlibs/pncaller.go`、`core/pnamqp/pnmqclient.go`、`core/util/util.go`、`core/util/httputil.go`、`syscore/utils/utils_db.go`、`syscore/utils/mgr_funcs.go` | **否**（`UnGZipBytes` 仅内部调用方同步改） |
| **Batch S4（启停收尾、日志与测试门禁）** | 收敛启动/退出边界、日志、`WithPnContext` 及 `-race` 与 linter 门禁 | `STB-16`, `STB-18`, `STB-19`, `STB-20` | `SEC-21`, `SEC-22` | `core/core.go`、`core/pnlibs/pnrelease.go`、`core/pnlogrus/pnlogrus.go`、`core/pncontext/pncontext.go`、`core/pntask/manager.go`、`core/pnlibs/pnobjectsEx.go`、`core/validation/validation.go`、`syscore/utils/mgr_snowflake.go`、`.golangci.yml`、新增 `*_test.go` | **否**（同步更新 `core/CORE.md`、`AGENTS.md`） |

---

## 三、逐项详细修正方案（全覆盖 `STB-01` ~ `STB-20`）

### 第一组：Fiber v3（fasthttp）与上下文生命周期（`STB-01` ~ `STB-04`）

---

#### 1. `STB-01` & `STB-02`（P0）：Fiber 连接超时默认值与 `BodyLimit` 治理

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/core.go:25-32` 未设 `ReadTimeout`/`WriteTimeout`/`IdleTimeout`（均为 `0`），且 `core/core.go:105` 硬编码 `c.Fiber.BodyLimit = 500 * 1024 * 1024` 覆盖调用方配置；`core/core.go:175` 调用无超时 `app.Shutdown()`。
  - **建议**：
    1. `NewSysConfig()` 默认设置 `ReadTimeout: 30s`、`WriteTimeout: 60s`、`IdleTimeout: 60s`、`BodyLimit: 4 * 1024 * 1024`、`Concurrency: 64 * 1024`；
    2. `Boot()` 删除第 105 行硬编码覆盖，改为仅在 `c.Fiber.BodyLimit <= 0` 时补 `4MB` 默认值；
    3. `main.go` 支持从 `dbconfig.json` 可选读取 `ReadTimeoutSec`、`WriteTimeoutSec`、`IdleTimeoutSec`、`BodyLimitMB`（不写即走内核安全默认值，不强迫现有配置改动）。
  - **理由**：fasthttp `Shutdown()` 明确不主动关闭 Keep-Alive 空闲连接，若 `ReadTimeout`/`IdleTimeout` 为 `0`，在 PnWind 无超时停机策略下会**永久挂死**；同时 500MB 全局内存缓冲使未鉴权并发请求可轻易触发 OOM。
  - **代价**：单次请求体超过 4MB 或单次处理超过 60s 的业务接口（如大文件导入/导出）需显式在配置中调大或拆分为流式上传/异步导出任务；现有 8 个系统页面与前端零影响（最大表单为 200KB base64 头像，远小于 4MB）。
- **改动文件与具体代码设计**：
  - `core/core.go`：
    ```go
    const (
        defaultBodyLimit    = 4 * 1024 * 1024 // 4MB，防止未鉴权大 Body 全内存缓冲 OOM
        defaultReadTimeout  = 30 * time.Second
        defaultWriteTimeout = 60 * time.Second
        defaultIdleTimeout  = 60 * time.Second
        defaultConcurrency  = 64 * 1024
    )

    // NewSysConfig() 内 Fiber 配置：
    Fiber: fiber.Config{
        CaseSensitive: false,
        StrictRouting: false,
        ServerHeader:  "",
        AppName:       "PnWind v1.0.0",
        BodyLimit:     defaultBodyLimit,
        ReadTimeout:   defaultReadTimeout,
        WriteTimeout:  defaultWriteTimeout,
        IdleTimeout:   defaultIdleTimeout,
        Concurrency:   defaultConcurrency,
    },

    // Boot() 第 104-106 行替换为：
    if c.Fiber.BodyLimit <= 0 {
        c.Fiber.BodyLimit = defaultBodyLimit
    }
    app := fiber.New(c.Fiber)
    ```
  - `main.go`（可选读取覆盖，缺省不变）：
    ```go
    if mb := config.GetInt("BodyLimitMB"); mb > 0 {
        core.GConfig.Fiber.BodyLimit = mb * 1024 * 1024
    }
    if sec := config.GetInt("ReadTimeoutSec"); sec > 0 {
        core.GConfig.Fiber.ReadTimeout = time.Duration(sec) * time.Second
    }
    if sec := config.GetInt("WriteTimeoutSec"); sec > 0 {
        core.GConfig.Fiber.WriteTimeout = time.Duration(sec) * time.Second
    }
    if sec := config.GetInt("IdleTimeoutSec"); sec > 0 {
        core.GConfig.Fiber.IdleTimeout = time.Duration(sec) * time.Second
    }
    ```
- **三平台表现**：Windows / Linux / macOS 上均为标准 Go `net.Conn.SetReadDeadline` / `SetWriteDeadline`，行为完全一致；同步更新 `core/CORE.md`（修正第 145、444 行关于 500MB 硬编码的说明）。
- **验收测试**：
  1. `core/core_test.go`：测试 `ReadTimeout: 200ms, IdleTimeout: 200ms`，建一条发送半截 HTTP 头的 TCP 慢连接 + 一条空闲 Keep-Alive 连接，调用 `app.Shutdown()` 验证在 500ms 内顺利返回。
  2. 测试向 `/web/sysauth/auth/login` POST `4MB + 1B` 负载，断言返回 HTTP `413`。

---

#### 2. `STB-03`（P0）：修复 `core/util/httputil.go` fasthttp 响应头零拷贝逃逸

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/util/httputil.go:93`（`PnHttpPost`）与 `136`（`PnHttpGet`）将 `resp.Header.Header()` 直接赋给 `respData.RespHead`，而该方法返回 pooled `ResponseHeader.bufV`，函数返回 `defer fasthttp.ReleaseResponse(resp)` 后缓冲区立即被并发请求覆写。
  - **建议**：两处统一改为 `respData.RespHead = bytes.Clone(resp.Header.Header())`，同时入口校验 `if respData == nil { return errors.New("respData 不能为空") }`；与 `STB-15`、`SEC-17` 合并在同一批次改造 `httputil.go`。
  - **理由**：根除并发出站 HTTP 场景下的 Use-After-Release Data Race 与跨请求敏感响应头串扰。
  - **代价**：每次出站请求增加一次响应头长度（通常 <2KB）的堆拷贝，零接口签名变更。
- **改动文件**：`core/util/httputil.go`（第 55-148 行）。
- **三平台表现**：纯内存切片拷贝，三平台完全一致。
- **验收测试**：`core/util/httputil_test.go` 起本地 `httptest.NewServer`（按 query 回显唯一头），32 协程并发调 `PnHttpGet`/`PnHttpPost` 并在返回后 sleep 再比对 `RespHead`，运行 `go test -race -count=10 ./core/util` 零竞态、零串扰。

---

#### 3. `STB-04`（P1）：Fiber `Immutable` 策略与跨生命周期字符串隔离

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`Fiber.Immutable` 为 `false`；`core/pncontext/pncontext.go:189` 直接存 `ctx.Params("act")`；`syscore/PnWebSocket/PnWsChat.go:332, 353` 将含 `ctx.IP()` 的结构体值存入 `ctx.Locals("tokenList", tokenList)`，而 `websocket.Conn.capture` 仅深拷贝顶层 `string`/`[]byte`，不深拷贝结构体字段。
  - **建议**：
    - 若采纳 **D2 方案 A**：在 `core/core.go` 的 `NewSysConfig()` 置 `Fiber.Immutable = true`，从根源上消除所有 `Params`/`Query`/`Get`/`Path`/`IP`/`Body` 的零拷贝悬垂风险；
    - 无论 D2 选 A 还是 B，都在 `core/pncontext/pncontext.go:189` 写 `Act: strings.Clone(ctx.Params("act"))`，在 `PnWsChat.go:332` 写 `tokenList.Ip = strings.Clone(ctx.IP())`（防御调用方显式关掉 `Immutable`）；并在 `core/CORE.md` 补充 `fiber.Ctx`/`PnContext` 严禁逃逸进异步协程的说明。
  - **理由**：中后台底座首要目标是稳定性与不串用户数据；防御性 `strings.Clone` 开销微乎其微。
  - **代价**：开启 `Immutable: true` 会带来轻微内存分配增长，但对中后台业务完全可忽略。
- **改动文件**：`core/core.go`、`core/pncontext/pncontext.go`、`syscore/PnWebSocket/PnWsChat.go`、`core/CORE.md`。
- **验收测试**：`go test -race` 模拟开启 `ProxyHeader` 后高并发 `/ws` 握手 + HTTP 请求，校验连接存续期间 `tokenList.Ip` 不被覆写。

---

### 第二组：`sqlx` 持久层、事务与 Context 传导（`STB-05` ~ `STB-09`）

---

#### 4. `STB-05`（P1）：补齐 `PnContext` 数据库 `context.Context` 传导与默认 `statement_timeout`

- **现在 → 建议 → 理由 → 代价**
  - **现在**：全仓 60+ 处数据库操作无一使用 `*Context` 方法；`PnContext.Context()` 遮蔽了 `fiber.Ctx.Context()` 返回 `*fasthttp.RequestCtx`；PostgreSQL DSN 未设 `statement_timeout`。
  - **建议**：
    1. 保留 `PnContext.Context() *fasthttp.RequestCtx` 兼容现有调用，新增标准方法 `DBContext(timeout ...time.Duration) (context.Context, context.CancelFunc)`（以 `c.Ctx.Context()` 为父上下文，默认 15s 超时，写事务默认 30s）；
    2. `PnContext.Tx` 补判空 `if c.DB == nil` 并改用 `c.DB.BeginTxx(ctx, nil)`；新增 `TxContext(ctx context.Context, fn func(tx *sqlx.Tx) error) error` 供需要自定义超时的场景使用；
    3. `core/database/database.go` 的 `DBConfig` 新增可选 `StatementTimeoutMs int`（默认 `30000`，`postgresDSN` 拼入 `statement_timeout` 参数，值为 `-1` 可显式关闭），作为数据库侧兜底防线；
    4. 按优先级顺序将 `IsAuthenticated`、`sysauth`、`sysmgr`、`core/pnpartmgr` 全部迁移到 `GetContext`/`SelectContext`/`ExecContext`/`NamedQueryContext`/`NamedExecContext`。
  - **理由**：防止客户端断连或慢 SQL 拖死 50 连接上限的连接池，并避免慢查询无限期拖慢无超时 `app.Shutdown()`。
  - **代价**：若存在执行时间 >30s 的合法报表或维护 SQL（如大表分区统计），需显式传入更长超时或在事务内 `SET LOCAL statement_timeout`。
- **改动文件**：`core/pncontext/pncontext.go`、`core/database/database.go`、`core/config.go`、`syscore/middleware/auth_jwt.go`、`syscore/logutils/logutils.go`、`sysauth/*.go`、`sysmgr/*_service.go`、`core/pnpartmgr/pnpartmgr.go`。
- **代码片段（`core/pncontext/pncontext.go`）**：
  ```go
  const defaultDBTimeout = 15 * time.Second

  // DBContext 基于当前请求上下文派生带超时的标准 context.Context，用于 sqlx 的 *Context 方法。
  func (c *PnContext) DBContext(timeout ...time.Duration) (context.Context, context.CancelFunc) {
      d := defaultDBTimeout
      if len(timeout) > 0 && timeout[0] > 0 {
          d = timeout[0]
      }
      parent := context.Background()
      if c != nil && c.Ctx != nil {
          parent = c.Ctx.Context()
      }
      return context.WithTimeout(parent, d)
  }
  ```
- **三平台表现**：标准 `context` 与 `database/sql` 取消协议，三平台完全一致。
- **验收测试**：设 `PNWIND_TEST_DSN`，用 `DBContext(200 * time.Millisecond)` 执行 `SELECT pg_sleep(3)`，断言在 ~200ms 返回 `context.DeadlineExceeded` 且连接正常归还池。

---

#### 5. `STB-06`（P1）：统一分页上限防 OOM 与消除 `uint64` 偏移量溢出

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`PageParams` 及 4 个独立搜索结构使用无上限 `uint64`，`(PageSize * CurrentPage) - PageSize` 可溢出且超 `math.MaxInt64` 报错；请求传 `pageSize=1000000` 可全表拉取 `db_sys_logopt` / `db_sys_admin` 致 OOM。
  - **建议**：
    1. 在 `sysmgr/models/base_model.go` 将 `PageParams` 改为 `int64` 并添加校验与规范化方法：
       ```go
       const (
           DefaultPageSize int64 = 20
           MaxPageSize     int64 = 1000 // 与种子数据 web.pageSizeOptions 最大档 1000 一致
           MaxCurrentPage  int64 = 100000
       )

       type PageParams struct {
           PageSize    int64 `json:"pageSize"    default:"20" validate:"gte=0,lte=1000"   label:"每页条数"`
           CurrentPage int64 `json:"currentPage" default:"1"  validate:"gte=0,lte=100000" label:"当前页码"`
       }

       func (p *PageParams) Normalize(defSize int64) (limit, offset int64) {
           if p.PageSize <= 0 {
               p.PageSize = defSize
           }
           if p.PageSize > MaxPageSize {
               p.PageSize = MaxPageSize
           }
           if p.CurrentPage <= 0 {
               p.CurrentPage = 1
           }
           return p.PageSize, (p.CurrentPage - 1) * p.PageSize
       }
       ```
    2. `SysLogOptSearchParams`、`SysTokenListSearchParams`、`SysUsersSearchParams`、`SysMenusSearchParams` 统一嵌入或复用同一 `int64` + `validate:"gte=0,lte=1000"` 规则；
    3. 全量树查询（`SysDeptService.ReadAll`、`SysRoleService.ReadAll`、`SysMenusService.IntoTempMenu`、`GetSysConfig`）增加防御性硬上限 `LIMIT 10000`。
  - **理由**：彻底封堵单请求拉爆内存风险与 `uint64 -> int64` 转换故障；与前端最大可选每页 1000 条 100% 兼容。
  - **代价**：超过 1000 条/页的调用将返回 `-20002`（正常前端页面最高 1000 条，零影响）。
- **改动文件**：`sysmgr/models/base_model.go`、`syslogopt_model.go`、`systokenlist_model.go`、`sysusers_model.go`、`sysmenus_model.go`，及 5 个 `*_service.go`。
- **验收测试**：表驱动单测覆盖 `pageSize: 0 / -1 / 1000 / 1001 / MaxInt64` 与 `currentPage: 0 / 100001`，断言合法值正确算出 `limit/offset`，越界值返回 `-20002`。

---

#### 6. `STB-07`（P1）：全量补齐 8 处 `rows.Err()`、停止吞错并消除裸类型断言

- **现在 → 建议 → 理由 → 代价**
  - **现在**：8 处 `rows` 遍历均漏 `rows.Err()`；4 个 `ReadList`（`sysadmin`、`syslogopt`、`systokenlist`、`sysusers`）无 `error` 返回值直接吞错，且含 `sl[0].(int64)`、`JsonItem.(*XxxListRoot)` 裸断言；`sysconfigs_service.go:66-68` `StructScan` 失败 `continue` 静默丢行；`syscore/utils/mgr_funcs.go:481` `DbInsertReturnID` 把 `*sqlx.Rows` 裸露给调用方。
  - **建议**：
    1. 在 `syscore/utils` 新增 20 行公共助手 `NamedCount(ctx, db, sqlStr, params) (int64, error)`（内部用 `sqlx.Named` + `db.Rebind` + `db.GetContext`），替换 5 处繁琐的 `rows1` + `SliceScan` + `sl[0].(int64)`；
    2. 4 个 `ReadList` 方法签名改为返回 `error` 并接收强类型 `*SysXxxListRoot`（消除 `interface{}` 与裸断言），控制器见到 `err != nil` 直接 `return err` 交 `ErrorHandler` 处理；
    3. 全部 8 处 `rows.Next()` 循环末尾强制 `if err := rows.Err(); err != nil { return err }`；`sysconfigs_service.go:66` 遇到 `StructScan` 错误直接 `return` 不静默跳行；
    4. `sysauth/auth_service.go:49-67`（`InsertTokenList`）补齐 `if err := rows.Err(); err != nil { return 0, err }`；
    5. `DbInsertReturnID` 新增安全扫描版 `DbInsertReturnIDValue(ctx, db, table, idField, params) (int64, error)`，内部完成 `defer rows.Close()` 与 `rows.Err()`（原函数按 D5 确认保留或标记 Deprecated）。
  - **理由**：杜绝网络中断/扫描失败伪装成「空数据成功」，消除 panic 点并直接通过 `golangci-lint` 的 `rowserrcheck`、`sqlclosecheck`。
  - **代价**：仅改动内部 `XxxService.ReadList` 签名及对应控制器一行调用，HTTP 接口输入输出完全不变。
- **改动文件**：`sysauth/auth_service.go`、`sysmgr/sysadmin_{controller,service}.go`、`sysconfigs_service.go`、`sysdept_service.go`、`syslogopt_{controller,service}.go`、`sysrole_service.go`、`systokenlist_{controller,service}.go`、`sysusers_{controller,service}.go`。
- **验收测试**：运行 `golangci-lint`（开启 `rowserrcheck`/`sqlclosecheck`）验证零告警；模拟 SQL 报错时断言列表接口返回 `-90002` 而非空列表 `code: 0`。

---

#### 7. `STB-08` & `STB-09`（P2）：多步写事务化、并发 ID/分区 TOCTOU 修复、鉴权写放大与批量 `ANY($1)`

- **现在 → 建议 → 理由 → 代价**
  - **现在**：
    1. `SysAdminService.Insert` 靠 `SELECT MAX(id)+1` 拼 `user_id`（并发必撞唯一索引）；
    2. `SysAdminService.Update/Delete/SwitchState` 与 `dropTokens` 分离不在事务内；
    3. `SysMenusService.Update` / `SysRoleService.Update` 先 `SELECT id` 再 `GenerateUpsertSQL` 存在删除间隙 TOCTOU；
    4. `core/pnpartmgr/pnpartmgr.go:125` 建分区不带 `IF NOT EXISTS`，多节点并发报错；
    5. `IsAuthenticated` 每次请求强制 `UPDATE db_sys_tokenlist` 造成同行写锁放大；
    6. 8 处批量删除手写 `IN (%s)` 且 `DataIdsForm.Ids` 无上限；`InitDbPool` 部分失败时前序已开连接未释放。
  - **建议**：
    1. `SysAdminService.Insert` 改为在事务内用 `nextval('db_sys_admin_id_seq')`（或雪花 ID `utils.GenerateSnowFlakeId()`）生成唯一 `user_id`，并在 `dupErr` 补充 `db_sys_admin_user_id_key` 映射；
    2. 所有「改账号/改角色/改权限 + 删令牌」统一使用 `pnctx.Tx(func(tx *sqlx.Tx) error { ... })`（与 `SEC-08` 合并落刀）；
    3. `SysMenusService.Update` / `SysRoleService.Update` 将 `SELECT id ... FOR UPDATE` + `GenerateUpsertSQL` 包进同一 `pnctx.Tx` 事务（保留作者的 `GenerateUpsertSQL` 写法，消除并发删行 TOCTOU）；
    4. `core/pnpartmgr/pnpartmgr.go:125` 改为 `CREATE TABLE IF NOT EXISTS %s PARTITION OF %s ...`；
    5. `IsAuthenticated` 改为先读 `SELECT ... FROM db_sys_tokenlist WHERE token_id=$1`，仅当 `tokenList.Ip != ip || time.Since(tokenList.UpdatedAt) >= time.Minute` 时执行 `UPDATE`（节流 60 秒，大幅降低行锁竞争与 WAL 膨胀，在线状态精度仍有 1 分钟）；
    6. `DataIdsForm.Ids` 加上 `max=500`，8 处批量删除统一改为 `WHERE id = ANY($1)` + `pg.Array(ids)`；
    7. `core/config.go:94-140`（`dbsParser`）在 `len(errs) > 0` 时遍历释放本次已打开的连接池并清空对应 `DbPool` 条目。
  - **理由**：彻底消除并发冲突、状态割裂、数据库计划缓存碎片与写锁瓶颈。
  - **代价**：`db_sys_tokenlist.updated_at` 改为按分钟节流刷新（若 IP 变化仍实时刷新），无业务负面影响；批量删除单次上限 500 条。
- **三平台表现**：PostgreSQL 标准语法，三平台一致。
- **验收测试**：10 协程并发新增管理员零唯一键冲突；2 协程并发调用 `pm.CheckPartitions` 零 `duplicate_table` 错误；批量删除传入 501 个 ID 返回 `-20002`。

---

### 第三组：WebSocket、菜单树与底层并发组件（`STB-10` ~ `STB-15`, `STB-17`）

---

#### 8. `STB-10`（P0）& `STB-13`（P1）：重构 `syscore/PnWebSocket/PnWsChat.go`（与 `SEC-09` 合并一次改造）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`go c.runHub()` 为未托管裸协程且无 `recover()`；客户端任意发非字符串字段或 `msgevent="login"` 直接 Panic 打崩整个服务端进程；3 个无缓冲通道在单协程里做无超时同步 `WriteMessage` 造成队头阻塞；无 `SetReadLimit`/心跳；同 `sKey` 重连覆盖不关旧连接且 `go c.clients.Delete(cli.Key)` 误删新连接；`app.Shutdown()` 不等待也不关闭被 Hijack 的 WS 连接；导出的 `WsSendMsg` 非并发安全。
  - **建议**（保留对外消息 JSON 格式与 `NewPnChatCenter`/`UseWebSocket`/`WsSendMsg` 能力，重构内部模型）：
    1. **强类型消息结构体**：定义 `wsInboundMsg`（`msgtype`/`msgevent`/`target`/`msgdata` 均为 `string`），消灭所有裸类型断言；内部 `login`/`logout`/`onlinelist` 走独立内部结构体，严禁外部消息进入内部 `login` 分支。
    2. **每连接独立有界写队列 + 写协程 + 指针级精确删除**：
       ```go
       const (
           wsReadLimit      = 64 << 10        // 64KB 单消息上限，防 OOM
           wsWriteWait      = 10 * time.Second
           wsPongWait       = 60 * time.Second
           wsPingPeriod     = 45 * time.Second
           wsSendBufferSize = 64              // 每连接有界发送缓冲，满则断开慢消费者
       )

       type client struct {
           Key   string
           Conn  *websocket.Conn
           Send  chan []byte
           close sync.Once
       }
       ```
       - Hub 只做内存 map 维护与非阻塞 `select { case cli.Send <- payload: default: c.kickClient(cli) }`，**绝对不在 Hub 协程里做任何网络 I/O**；
       - 同 `Key` 新连接注册时若发现旧连接，主动关闭旧 `cli.Send` 使其平滑退出；注销时比对 `cur == cli` 才从 `clients` 删除，杜绝误删新连接；
       - 读协程设 `SetReadLimit(wsReadLimit)`、`SetReadDeadline` + `SetPongHandler`，写协程定时发 `PingMessage` 并在每次写前设 `SetWriteDeadline(time.Now().Add(wsWriteWait))`；
       - 导出 `WsSendMsg` 改为向有缓冲的 Hub 命令通道投递请求（不再直接写 `cli.Conn`），彻底实现并发安全。
    3. **纳入 `core.GConfig.Tasks.Go` 优雅停机**：
       - 在 `UseWebSocket` 启动（或改为独立 `Start`）时通过 `core.GConfig.Tasks.Go("ws-chat-hub", ...)` 运行 Hub（自带 `recover()` 与停机等待）；
       - 监听 `<-core.GConfig.Tasks.Quit()`：收到退出信号后向所有活跃客户端关闭 `Send` 通道并发送 `CloseGoingAway`、关闭底层连接，再等待全部连接读写协程退出（`hub.wg.Wait()`）。
    4. 新增 `KickByUserID(userID string)` 方法，供 `SEC-08` 在管理员踢人/封号/改密时即时断开对应 WS 会话。
  - **理由**：一次性彻底解决远程单帧打崩进程（P0）、队头阻塞死锁、单帧 OOM、重连误删、并发写竞态和停机泄漏，同时同步落地 `SEC-09` 安全加固。
  - **代价**：单连接积压超过 64 帧未消费的慢客户端会被主动断开；单条消息超过 64KB 会被断开。
- **改动文件**：`syscore/PnWebSocket/PnWsChat.go`、`main.go`（与 D4 开关联动）。
- **三平台表现**：基于标准 WebSocket 帧与超时，三平台完全一致。
- **验收测试**：
  1. 异常帧测试：发送非法 JSON、数字型字段 JSON、`msgevent="login"` 文本帧，断言服务零 Panic。
  2. 慢消费者与重连测试：建慢读连接 + 正常连接，广播 100 条消息后慢连接被踢出、正常连接不阻塞；同用户重连并发关闭旧连接，新连接保持在线。
  3. 优雅退出与 `-race` 测试：10 条活跃连接下调用 `Tasks.Stop()`，验证全部连接与 Hub 协程退出归零，`-race` 零告警。

---

#### 9. `STB-11`（P0）：菜单树（及部门/角色树）防环路校验与递归深度上限

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`SysMenusService.Update`（及 `SysDeptService.Update`、`SysRoleService.Update`）未校验 `parent_id == id` 或环路；`ReadLevelMenuMem` 与 `ReadLevelMenuMemForMain` 无 `visited` 集合与深度上限，一旦成环直接触发不可 `recover` 的 `stack overflow` 致命崩溃（且 `getmainmenu` 支持 `?parentId=` 任意节点）。
  - **建议**：
    1. **写时防环**：新增通用祖先环校验函数 `checkNoCycle(ctx, q, table, id, newParentID)`（利用 PostgreSQL 递归 CTE `WITH RECURSIVE anc AS (...)` 一步查出 `newParentID` 的所有祖先，若包含 `id` 或 `newParentID == id` 则返回 `pncontext.NewError(-20002, "上级节点不能是自身或其下级节点")`），应用到 `SysMenusService.Update`、`SysDeptService.Update`、`SysRoleService.Update`：
       ```sql
       WITH RECURSIVE anc(id, parent_id, depth) AS (
           SELECT id, parent_id, 1 FROM db_sys_menus WHERE id = $1
           UNION ALL
           SELECT m.id, m.parent_id, a.depth + 1
           FROM db_sys_menus m JOIN anc a ON m.id = a.parent_id
           WHERE a.depth < 32
       )
       SELECT EXISTS (SELECT 1 FROM anc WHERE id = $2)
       ```
    2. **读时兜底**：重构 `ReadLevelMenuMem` 与 `ReadLevelMenuMemForMain`，先按 `ParentId` 构建 `byParent map[int64][]models.SysMenus`（复杂度从 $O(N^2)$ 降至 $O(N)$），递归时传入 `visited map[int64]bool` 与 `maxDepth = 16`，发现环路或超深时记 `log.Warnf` 并跳过，绝不栈溢出。
    3. 同步审视 `sysmenus_service.go:29` 硬编码 `where id<>4`（建议向维护者确认该魔法 ID 是否历史残留，待确认后再决定是否去除）。
  - **理由**：写时拦截 + 读时防御双保险，即便有人手工改库制造了环路，服务也不会崩溃。
  - **代价**：修改父节点多一次轻量的递归 CTE 查询（菜单/部门/角色均为小表，<1ms）；前端零改动。
- **改动文件**：`sysmgr/sysmenus_service.go`、`sysmgr/sysdept_service.go`、`sysmgr/sysrole_service.go`。
- **验收测试**：单测构造自环（`10->10`）、二元环（`10->11->10`）及 20 层深树数据传入树组装函数，断言在 1ms 内安全返回且无栈溢出；集成测试提交自环/子孙作为父级返回 `-20002`。

---

#### 10. `STB-12`（P1）：修复 `core/pnlibs/pnatomicqueue.go` 数据竞争与多消费者唤醒丢失

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`Pop()` 在 `CAS(head, next)` 成功后原地清空 `next.data = zero`，与未赢 CAS 的并发消费者读 `val := next.data` 构成明确 Data Race；`PopWait()` 单次 `Pop` 返回且 `sema` 容量仅 1，多消费者并发时后续待处理元素会丢失唤醒。
  - **建议**：
    1. 将节点字段 `data` 改为 `data atomic.Pointer[T]`：`Push` 时 `node.data.Store(&val)`，`Pop` 时**不在 CAS 前读 `next.data`**，仅当 `q.head.CompareAndSwap(head, next)` 成功后由唯一赢家执行 `ptr := next.data.Swap(nil)` 并返回 `*ptr, true`——彻底消除读写竞争且保持指针立即可 GC；
    2. 修复 `PopWait()` 唤醒接力：收到 `<-q.sema` 且成功 `Pop()` 后，若 `q.size.Load() > 0`，立即执行非阻塞 `select { case q.sema <- struct{}{}: default: }`，把唤醒令牌接力传给下一个休眠消费者：
       ```go
       func (q *PnAtomicQueue[T]) PopWait() (T, bool) {
           for {
               if val, ok := q.Pop(); ok {
                   if q.size.Load() > 0 {
                       select {
                       case q.sema <- struct{}{}:
                       default:
                       }
                   }
                   return val, true
               }
               select {
               case <-q.sema:
               case <-q.done:
                   return q.Pop()
               }
           }
       }
       ```
  - **理由**：保持全无锁 Michael-Scott 架构与现有全部导出 API 零变化，彻底消除 MPMC 竞态与多消费者饥饿。
  - **代价**：`Push` 时 `val` 逃逸为指针（多一次极小对象分配，换取绝对内存安全）。
- **改动文件**：`core/pnlibs/pnatomicqueue.go`；新增 `core/pnlibs/pnatomicqueue_test.go`。
- **验收测试**：4 生产者 × 4 消费者（含 `T = string` 与结构体）+ 突发推送 2 条由 2 个慢消费者消费的场景，运行 `go test -race -count=20 ./core/pnlibs` 100% 通过无超时、无竞态。

---

#### 11. `STB-14`（P1）：修复 `core/pnamqp/pnmqclient.go` 并发关闭 Panic、协程泄漏与多处 Data Race（联合 `SEC-16`）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`Close()` 在锁外判 `GetIsReady()`，导致（a）并发 `Close()` 触发双重 `close(client.Done)` Panic；（b）断连时 `Close()` 返回 `errAlreadyClosed` 却不关 `Done`，`go client.handleReconnect` 协程永久泄漏；`handleReInit`/`Push`/`consumeMessages` 无锁读 `notifyConnClose`/`notifyChanClose`/`notifyConfirm`/`Channel` 存在多处 Data Race；并发 `Push` 争抢同一个 `notifyConfirm` 造成确认错乱；循环内 `time.After` 泄漏 Timer。
  - **建议**（保留 `PnMQClient` 导出类型与核心方法，内部线程安全化）：
    1. 增加 `closeOnce sync.Once`、`wg sync.WaitGroup` 与 `pushMu sync.Mutex`；
    2. `Close()` 移除前置 `if !client.GetIsReady()` 拦截，通过 `closeOnce.Do(func() { close(client.Done) })` 保证幂等安全关闭，关闭当前 `Channel`/`Connection` 后 `client.wg.Wait()` 等待 `handleReconnect` 退出（`handleReconnect` 内部用 `defer recover()` 兜底，且连接成功后若 `Done` 已关闭则立刻 `conn.Close()` 返回）；
    3. 抽取 `snapshot()` 辅助方法在 `client.m.RLock()` 下读取 `conn`/`ch`/`notifyConnClose`/`notifyChanClose` 快照后再进入 `select`；
    4. `Push()` 改为持有 `pushMu` 串行发布并使用 `channel.PublishWithDeferredConfirmWithContext(ctx, ...)` + `confirm.WaitContext(ctx)`（自带单次确认匹配，消除共享 `notifyConfirm` 串包），同时将 `select` 中所有 `time.After` 替换为可复用 `time.NewTimer` 并监听 `<-client.Done`；
    5. 同步落地 `SEC-16`：`publish`/`consume` 使用 `url.URL` 构造地址并仅打印脱敏 `u.Redacted()`，支持 `amqps://`。
  - **理由**：让可选 AMQP 组件达到生产级并发安全与可优雅停机标准。
  - **代价**：同客户端实例并发 `Push` 经 `pushMu` 串行化（符合 AMQP 单 Channel 协议约束；高吞吐并发发布应使用多 Channel/连接池）。
- **改动文件**：`core/pnamqp/pnmqclient.go`；新增 `core/pnamqp/pnmqclient_test.go`。
- **验收测试**：对不可达端口构造 `NewPnMQClient`，10 协程并发调用 `Close()` 配合 `go test -race ./core/pnamqp`，验证不 Panic、无 Data Race、协程数回归基线。

---

#### 12. `STB-15`（P1）：修复 `core/util` 与 `core/pnlibs/pncaller.go` 崩溃与资源隐患（联合 `SEC-17`）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`UnGZipBytes` 忽略错误致 `r.Close()` 空指针 Panic、先关后读且无上限解压 Gzip 炸弹 OOM；`httputil.go` 每请求调 `CloseIdleConnections()` 摧毁长连接池、Dial 超时 180s、重复写 Header、无响应体上限；`ParseParamSquareBrackets` 末尾 `'['` 越界 Panic；`UnsafeString` 用过时指针强转；`StructToMap`/`MapToStruct` 遇 nil 或非导出字段 Panic；`pncaller.go:57, 102` 忽略 `Callers` 长度致 `FuncForPC(0).Name()` Panic。
  - **建议**：
    1. `UnGZipBytes(data []byte) ([]byte, error)`：校验 `gzip.NewReader` 错误、`defer r.Close()`、`io.LimitReader(r, maxGunzipBytes+1)`（默认 32MB 上限）；同步更新 `httputil.go:97, 140` 调用点；
    2. `httputil.go`：移除每请求 `httpclientobject.CloseIdleConnections()`；`DialTimeout` 改为 `10 * time.Second`、`MaxIdleConnDuration: 30 * time.Second`、`MaxResponseBodySize: 10 * 1024 * 1024`（10MB）；删除 `PnHttpPost` 第 70-72 行重复 `Add` 循环；将 `idx` 重试修正或移除误导注释；同步接入 `SEC-17` 的 SSRF 安全 `Dial` 选项；
    3. `ParseParamSquareBrackets` 增加 `i+1 < len(kbytes)` 边界判断；
    4. `UnsafeString` 改为 `unsafe.String(unsafe.SliceData(b), len(b))`；
    5. `StructToMap` 判空并校验 `Kind() == reflect.Struct` 且跳过 `!field.IsExported()`；`MapToStruct` 遇到 `value == nil` 或 `!structFieldValue.CanSet()` 时 `continue`；
    6. `pncaller.go` 使用 `n := runtime.Callers(0, pcs)` 遍历 `i < n`，且校验 `fn := runtime.FuncForPC(...); fn != nil`。
  - **理由**：消灭所有可由畸形输入触发的 Panic 与 OOM，恢复出站 HTTP 连接池复用（缓解临时端口耗尽）。
  - **代价**：`UnGZipBytes` 签名增加 `error` 返回值（全仓仅 `httputil.go` 内部 2 处调用，无外部破坏）。
- **改动文件**：`core/util/util.go`、`core/util/httputil.go`、`core/pnlibs/pncaller.go`；新增 `core/util/util_test.go`。
- **验收测试**：表驱动单测覆盖非法 gzip、100MB 高压缩全零 gzip、`"a["`、`StructToMap(nil)`、`MapToStruct` 含 `nil` 值、`PnGetCaller()` 及并发 `PnHttpGet` 复用测试。

---

#### 13. `STB-17`（P2）：修复 `PnIDGenerator`、`PnObjects`、`utils_db.Mapper`、`LoadSysConfig` 并发与锁隐患

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`PnIDGenerator.GetStats()` 非原子读 `GeneratedCount`/`ClockBackwardCount`（与 `Generate` 原子写 Data Race），`NewPnIDGenerator` 无锁改写全局 `sf.Epoch`；`PnObjects.Clear()` 末尾 `p.size.Store(0)` 覆盖并发 `Store` 计数且持锁执行回调；`utils_db.Mapper` 值拷贝包含 32 把 `sync.RWMutex` 的 `PnObjects`；`LoadSysConfig` 持全局锁做 DB 查询。
  - **建议**：
    1. `core/pnlibs/pnidgenerator.go`：`GetStats()` 统一用 `atomic.LoadInt64` 读取 3 个计数；用包级 `var epochMu sync.Mutex` 保护 `sf.Epoch` 初始化（或校验不一致时报错，避免后建节点影响先建节点）；
    2. `core/pnlibs/pnobjects.go`：`Clear()` 在各分片锁内先拷贝需回调的 `vals := make([]V, 0, len(s.objs))`，清空 map 后立即 `p.size.Add(-int64(len(vals)))` 并**释放分片锁后再执行 `fn(v)`**（杜绝持锁回调死锁与持锁做 DB `Close` 等 I/O，同时计数精确不漂移）；`Clear` 回调错误改为 `log.Errorln`（替代不进日志文件的 `fmt.Println`）；
    3. `syscore/utils/utils_db.go`：`Mapper.cache` 改为指针 `*pnlibs.PnObjects[cacheKey, *structMeta]`，并在 `DbStructToMap` 入口检查 `if out == nil { return }`；
    4. `syscore/utils/mgr_funcs.go`（`LoadSysConfig`）：不持锁做 DB 查询——改为先查库得到 `confs`，再拿锁更新 `objs`（或改用单调递增版本号/时间戳保护后写覆盖先写，彻底避免慢 DB 阻塞所有调用方）。
  - **理由**：通过 `go vet copylocks` 与 `go test -race`，消除锁重入死锁与计数器漂移。
  - **代价**：零接口变更，完全向后兼容。
- **改动文件**：`core/pnlibs/pnidgenerator.go`、`core/pnlibs/pnobjects.go`、`syscore/utils/utils_db.go`、`syscore/utils/mgr_funcs.go`。
- **验收测试**：`go vet ./syscore/utils ./core/pnlibs` 零告警；并发单测 `Generate` + `GetStats`、`Store` + `Clear` 在 `go test -race` 下跑 20 轮零竞态、最终 `Size()` 精确。

---

### 第四组：启停边界、日志、调度边界与测试门禁（`STB-16`, `STB-18` ~ `STB-20`）

---

#### 14. `STB-16`（P2）：修复 `Boot()` 监听启动死锁、退出池错位与 Linux `SIGPIPE`（涉及红线 1，须确认 D3）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/core.go:151-160` 若 `app.Listener(ln)` 在 `Accept` 前失败，`<-ln.Ready()` 永久死锁；运行期 `Accept` 异常退出时进程不退出；第 177、181 行退出清理写死全局 `GConfig.PagePool`/`GConfig.DbPool` 而非参数 `c`；`core/pnlibs/pnrelease.go` 未忽略 `SIGPIPE` 且未 `signal.Stop`。
  - **建议**：
    1. `core/core.go:151-161` 用 `listenErr := make(chan error, 1)` 配合 `select { case <-ln.Ready(): case err := <-listenErr: _ = pprof.stop(); return err }`，打破启动死锁；
    2. `core/core.go:177, 181` 将 `GConfig.PagePool`、`GConfig.DbPool` 改为 `c.PagePool`、`c.DbPool`；
    3. 经维护者确认 D3 后，拆出平台文件 `core/pnlibs/pnrelease_unix.go`（`//go:build !windows`）与 `pnrelease_windows.go`（`//go:build windows`）：Unix 下 `signal.Ignore(syscall.SIGHUP, syscall.SIGPIPE)`，Windows 下保持原样（Windows 无 `SIGPIPE` 信号）；并在 `ExitWatch` 中补 `defer signal.Stop(quitChannel)`。
  - **理由**：严格保持「无超时绝对等待」语义不变，同时修复测试/多实例资源泄漏、启动边界死锁与 Linux 管道断裂强杀问题。
  - **代价**：Unix 管道写断后控制台写入将返回 `EPIPE` 错误（zap 控制台路静默或报 write error，文件日志照常写入，进程不崩且继续走完整优雅停机）。
- **三平台表现**：Windows 走 `pnrelease_windows.go` 行为不变；Linux / macOS 走 `pnrelease_unix.go` 忽略 `SIGPIPE`，需在 Linux（WSL Ubuntu）实跑检查脚本验证。
- **改动文件**：`core/core.go`、`core/pnlibs/pnrelease.go`（+ `_unix.go` / `_windows.go`）、`core/CORE.md`。

---

#### 15. `STB-18`（P2）：优化 `WithPnContext` 消除每请求读 `viper` 及治理 `pnlogrus` 并发与收尾

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/pncontext/pncontext.go:167` 每请求调用 `core.GConfig.Conf.GetStringMap("dbs")`（非并发写安全、高频分配、`Conf==nil` 会 Panic）；`core/pnlogrus/pnlogrus.go:38, 44` 包变量 `sugar` 无同步赋值；`dayFile.write` 换天起裸协程 `go removeExpired` 且停机不关闭当前 `lumberjack.Logger`（跨天轮转累积 `millRun` 协程，见 D6）。
  - **建议**：
    1. `core/pncontext/pncontext.go:163-183` 直接查并发安全的 `core.GConfig.DbPool`：
       ```go
       LDB1, err := core.GConfig.GetMainDB()
       if err != nil {
           return nil, err
       }
       LDB2, _ := core.GConfig.GetDBByName("db2") // db2 可选，未配置保持 nil
       ```
    2. `core/pnlogrus/pnlogrus.go`：`sugar` 改为 `atomic.Pointer[zap.SugaredLogger]`，新增 `Close() error`（锁内关闭当前 `logFile.out`）并在 `core.Boot` 退出收尾末尾调用；`removeExpired` 用 `atomic.Bool` 防并发重入并在其内部加 `defer recover()`。
    3. 按 D6 拍板结果：若选方案 B，则用约 120 行自研按天+100MB 轮转写入器替代 `lumberjack.v2`，压缩交由 `Tasks.Go` 或同步队列可控退出，彻底消灭跨天协程累积。
  - **理由**：消除每请求不必要的 `viper` map 构造（提升吞吐且便于无配置文件单元测试），消弭 `pnlogrus` 并发与退出收尾缺口。
  - **代价**：零外部行为变更，三平台兼容。
- **改动文件**：`core/pncontext/pncontext.go`、`core/pnlogrus/pnlogrus.go`、`core/core.go`。

---

#### 16. `STB-19`（P3）：边界防御与辅助工具健壮性逐项修复

- **改动清单（均为小范围防御性补丁，无破坏性变更）**：
  1. `core/pntask/manager.go:315`：在 `if d := t.next.Sub(now); d < wait` 外包裹 `if !t.next.IsZero()`，消除末次任务触发后的单次负等待唤醒。
  2. `core/pnpartmgr/pnpartmgr.go:28, 696`：`NewPnPartitionManager` 校验 `db != nil`（或注释契约）；`RunScheduledTask` 增加 `if interval <= 0 { log.Errorln("分区检查间隔必须大于 0"); return }` 防止 `NewTicker` Panic。
  3. `core/pnlibs/pnobjectsEx.go:27, 36, 43`：改用 `v, _ := value.(V)` 安全断言，防止存入 `nil` 触发 Panic。
  4. `core/validation/validation.go:20-34`：`ValidateStruct` 改为复用包级 `std.validate` 且用 `var verrs validator.ValidationErrors; if errors.As(err, &verrs)` 避免 `InvalidValidationError` 触发 Panic。
  5. `syscore/utils/mgr_funcs.go`：
     - `GMin` 修复为 `if x < y { return x }; return y`；
     - `IsSlice`、`IArrToString`、`CheckIsMapArray`、`CheckIsNumberArray`、`CheckIsStringArray`、`IdsSliceToStr`、`IdsSliceToStrV3` 全部补齐 `nil` 检查与 `ok` 类型断言；
     - `GoValidatorMap` 将 `CustomTypeTagMap.Set("numeric64", ...)` 与 `"IsSlice"` 移至 `init()` 仅注册一次，且回调内先判 `if i == nil { return false }`；
     - `IdsSliceToStrV2` 空切片直接 `return ""`（并同步按 `SEC-01` 消除 SQL 拼接风险）。
  6. `syscore/utils/mgr_snowflake.go:65`：先判 `if core.GConfig.IdGen == nil { return "", errors.New("雪花 ID 生成器尚未初始化") }`，且检查 `rand.Int` 返回错误、`big.NewInt(nMax - nMin + 1)` 包含上界 `999999`。

---

#### 17. `STB-20`（P3）：补齐 `-race` 单元测试与逐步解封 `.golangci.yml`

- **建议落地计划**：
  1. **新增测试文件矩阵**：
     - `core/core_test.go`（超时下 `Shutdown`、4MB `BodyLimit`、自定义 `SysConfig` 隔离退出）
     - `core/pnlibs/pnatomicqueue_test.go`、`pnidgenerator_test.go`、`pnobjects_test.go`
     - `core/util/util_test.go`、`httputil_test.go`
     - `core/pnamqp/pnmqclient_test.go`
     - `syscore/PnWebSocket/PnWsChat_test.go`
     - `sysmgr/sysmenus_tree_test.go`（环路与深度限制）
  2. **逐步解封 `.golangci.yml` 排除目录**：按批次修复完成后，依次将 `core/util/`、`syscore/utils/`、`syscore/PnWebSocket/`、`core/pnamqp/` 从 `.golangci.yml` 的 `exclusions.paths` 中移除，仅保留第三方副本 `core/validation/govalidator/`。

---

## 四、总交付验收清单

每次完成一个批次后执行（遵循 `AGENTS.md` 规范，测试前先征询维护者）：

1. **三平台静态编译校验**：
   ```powershell
   $env:CGO_ENABLED="0"
   $env:GOOS="windows"; go build ./...
   $env:GOOS="linux";   go build ./...
   $env:GOOS="darwin";  go build ./...
   ```
2. **格式与静态检查**：
   - `gofmt -l <全部改动文件>` 输出为空；
   - `go vet ./...`（排除 `core/validation/govalidator`）零告警；
   - `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...` 告警数逐批下降直至治理包清零。
3. **竞态与回归验证**（维护者同意后执行）：
   - `go test -race ./core ./core/database ./core/pnlogrus ./core/pntask ./core/validation ./core/pnlibs ./core/util ./core/pnamqp ./syscore/... ./sysmgr/...`；
   - 使用独立测试端口与临时运行目录执行业务回归与真实信号优雅退出验证；
   - 在 Linux（WSL Ubuntu）实跑信号、日志与退出码检查脚本。
4. **文档同步**：同步更新 `core/CORE.md`、`AGENTS.md` 与配置模板。
