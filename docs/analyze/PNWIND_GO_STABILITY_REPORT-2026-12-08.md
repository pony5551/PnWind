# PnWind 后端稳定性、内存安全、并发安全与句柄安全深度审查报告

> **审查日期**：2026-12-08  
> **审查对象**：`github.com/pony5551/PnWind`（Go `1.26.11` · Fiber `v3.7.0` / fasthttp `v1.78.0` · `sqlx v1.4.0` · PostgreSQL / ClickHouse）  
> **审查范围**：全量 Go 后端源码（`main.go`、`core/`、`syscore/`、`sysauth/`、`sysmgr/` 共 73 个核心 `.go` 文件）、数据库建表与初始脚本（`sql/0001_create_tables.sql`、`sql/0002_seed_data.sql`）、配置模板（`conf/dbconfig.json` 示例）及依赖库真实源码核验；严格排除前端（`web/`）、编译产物（`_bin/`）、第三方副本（`core/validation/govalidator/`）及含真实凭据的运行时配置文件（`conf/dbconfig.json`）。

---

## 一、执行摘要

`PnWind` 的内核分层清晰、依赖克制，且已在若干关键基础设施上具备良好的工程底子（如 `core/pntask` 并发安全的单轮防重叠调度、`core/pncontext.Tx` 的 panic 回滚封装、`core/middleware.go` 的双层 `recoverPanic` 兜底、`core/database` 的连接池基线配置、全仓零 `Preparex` 语句句柄泄漏）。

但作为面向多业务系统的通用中后台底座，本次全量逐行审查并结合 `fiber/v3@v3.7.0`、`fasthttp@v1.78.0`、`lumberjack.v2@v2.2.1`、`gofiber/contrib/v3/websocket@v1.2.14` 源码核验后，发现 **20 项** 实质性稳定性与并发隐患（**P0 致命 5 项、P1 高危 8 项、P2 中危 5 项、P3 低危 2 项**），核心风险集中在五个方面：

1. **Fiber v3 / fasthttp 生命周期与抗耗尽致命缺陷**：`ReadTimeout`/`WriteTimeout`/`IdleTimeout` 全部未配置（值为 `0`），结合 PnWind「优雅退出绝对等待（无超时）」的核心设计红线，经核验 Fiber v3 / fasthttp 源码确认，单个空闲 HTTP/1.1 Keep-Alive 连接或慢速客户端即可令 `app.Shutdown()` 永久挂死；同时 `core/core.go:105` 硬编码全局 `BodyLimit = 500MB`（非流式全内存缓冲），未鉴权请求即可 OOM；`core/util/httputil.go` 直接返回池化 `fasthttp.Response` 的内部头切片 `resp.Header.Header()`，存在真实的 Use-After-Release 跨请求内存污染。
2. **远程可触发不可恢复进程崩溃**：默认挂载的 `/ws` 聊天中心（`syscore/PnWebSocket/PnWsChat.go`）在裸协程 `go c.runHub()` 中无 `recover()` 且对外部 JSON 字段执行无保护类型断言，任意登录用户发送一帧畸形 JSON 即可打崩整个进程；`sysmgr/sysmenus_service.go` 的菜单树递归组装无环检测与深度限制，菜单父子成环即触发不可 `recover` 的 `stack overflow` 致命崩溃。
3. **`sqlx` Context 断层、无上限分页与结果集错误静默**：全仓 60+ 处数据库操作无一传入 `context.Context`（且 `PnContext.Context()` 遮蔽了 Fiber v3 标准 `Context()` 接口）；5 个分页列表接口无 `PageSize` 上限且存在 `uint64` 溢出隐患，可被单请求拉爆内存；8 处结果集遍历遗漏 `rows.Err()` 检查。
4. **基础并发库与可选组件存在 Data Race / 死锁 / 泄漏**：无锁队列 `PnAtomicQueue.Pop()` 存在经典 Michael-Scott 队列数据竞争且多消费者 `PopWait()` 存在唤醒丢失；`PnMQClient` 存在并发 `Close()` 双重关闭 channel Panic、断连关闭协程永久泄漏及多处字段 Data Race；`PnIDGenerator.GetStats` 存在原子/非原子混用 Data Race；`utils_db.Mapper` 值拷贝包含 32 把 `sync.RWMutex` 的结构体；`UnGZipBytes` 存在 nil 解引用 Panic 与无上限解压 OOM。
5. **优雅停机链路边界漏洞**：`Boot()` 中 `<-ln.Ready()` 在监听异常提前返回时可能永久死锁，退出清理误用全局 `GConfig` 池而非入参 `c`，`/ws` 劫持连接与 `runHub()` 脱离任务管理器管控，Linux 管道断裂 `SIGPIPE` 可绕过优雅退出直接终止进程，跨天日志切分持续累积 `lumberjack` 后台协程。

---

## 二、按模块和等级划分的问题统计总表

| 所属模块 | 路径范围 | P0（致命） | P1（高危） | P2（中危） | P3（低危） | 合计 |
|---|---|---:|---:|---:|---:|---:|
| Fiber 内核、启动与退出 | `main.go`、`core/`、`core/pncontext/`、`core/pnlibs/pnrelease.go` | 2 | 1 | 1 | 0 | **4** |
| 数据库与 `sqlx` 持久层 | `core/database/`、`core/pnpartmgr/`、`sysauth/`、`sysmgr/` | 0 | 3 | 2 | 0 | **5** |
| 菜单树与业务稳定性 | `sysmgr/sysmenus_*.go`、`sysmgr/*_service.go` | 1 | 0 | 0 | 0 | **1** |
| WebSocket 实时通信 | `syscore/PnWebSocket/` | 1 | 1 | 0 | 0 | **2** |
| 底层并发库、队列与工具 | `core/pnlibs/`、`core/pnamqp/`、`core/util/`、`syscore/utils/` | 1 | 3 | 1 | 1 | **6** |
| 日志、调度与测试基线 | `core/pnlogrus/`、`core/pntask/`、全仓测试 | 0 | 0 | 1 | 1 | **2** |
| **合计** | **全量后端 Go 源码** | **5** | **8** | **5** | **2** | **20** |

### 问题速查索引

| 编号 | 等级 | 模块 | 问题标题 | 关键位置 |
|---|---|---|---|---|
| `STB-01` | **P0** | Fiber 内核 | `ReadTimeout`/`WriteTimeout`/`IdleTimeout` 全为 0，与无超时退出叠加致 `app.Shutdown()` 永久挂死与慢连接耗尽 | `core/core.go:25-32, 175` |
| `STB-02` | **P0** | Fiber 内核 | 全局硬编码 `BodyLimit = 500MB` 且全内存缓冲，未鉴权大请求可致 OOM | `core/core.go:105` |
| `STB-03` | **P0** | HTTP 工具 | fasthttp 池化响应头切片 `resp.Header.Header()` 逃逸导致 Use-After-Release 与跨请求数据污染 | `core/util/httputil.go:78-93, 121-136` |
| `STB-10` | **P0** | WebSocket | 裸协程 `go c.runHub()` 无 `recover()` 且对客户端 JSON 裸做类型断言，单帧可打崩整个服务端进程 | `syscore/PnWebSocket/PnWsChat.go:106-108, 263-268, 361` |
| `STB-11` | **P0** | 菜单模块 | 菜单树递归组装无环检测与深度上限，父子成环即触发不可恢复 `stack overflow` 崩溃 | `sysmgr/sysmenus_service.go:38-78, 102-174, 207-227` |
| `STB-04` | **P1** | Fiber/Ctx | `Immutable: false` 下零拷贝视图缺少隔离边界，`PnWsChat` 结构体存入 `Locals` 存在字段复用隐患 | `core/core.go:25-32`、`syscore/PnWebSocket/PnWsChat.go:332, 353` |
| `STB-05` | **P1** | sqlx 持久层 | 全仓 60+ 处数据库操作零 `context.Context` 传导，`PnContext.Context()` 遮蔽标准接口 | `core/pncontext/pncontext.go:41-43, 124`、全仓 DB 调用点 |
| `STB-06` | **P1** | sqlx 持久层 | 分页参数 `PageSize` 无上限导致全表拉取 OOM 及 `uint64` 偏移量溢出 | `sysmgr/sysadmin_service.go:38-48` 等 5 处 `ReadList` |
| `STB-07` | **P1** | sqlx 持久层 | 8 处结果集遍历遗漏 `rows.Err()`，4 个 `ReadList` 静默吞错且含无保护类型断言 | `sysauth/auth_service.go:49-67`、`sysmgr/*_service.go` |
| `STB-12` | **P1** | 底层并发库 | `PnAtomicQueue.Pop()` 存在 Michael-Scott 数据竞争，`PopWait()` 多消费者下唤醒丢失 | `core/pnlibs/pnatomicqueue.go:108-131, 138-153` |
| `STB-13` | **P1** | WebSocket | `/ws` 协程与连接脱离优雅停机管控、无缓冲通道队头阻塞、无读写限额及重连删键竞态 | `syscore/PnWebSocket/PnWsChat.go:46-48, 118-125, 361-389` |
| `STB-14` | **P1** | 消息队列 | `PnMQClient` 存在多处 Data Race、`Close()` 并发双重关通道 Panic、断连关闭协程永久泄漏及并发 `Push` 错乱 | `core/pnamqp/pnmqclient.go:190, 228-368, 474-610` |
| `STB-15` | **P1** | 底层工具库 | `UnGZipBytes` 空指针 Panic 与 Gzip 炸弹 OOM、`ParseParamSquareBrackets` 越界 Panic、`httputil` 销毁连接池等 | `core/util/util.go:138-150, 208`、`core/util/httputil.go:31-46, 90` |
| `STB-08` | **P2** | sqlx 事务 | 多步写操作未使用事务、并发新增 `MAX(id)+1` 冲突及多节点分区创建 TOCTOU 竞态 | `sysmgr/sysadmin_service.go:118-202`、`core/pnpartmgr/pnpartmgr.go:113-131` |
| `STB-09` | **P2** | sqlx 性能 | 每次鉴权写锁 `UPDATE` 令牌表、`IN (%s)` 拼接导致计划缓存碎片、`InitDbPool` 部分失败连接未收尾 | `syscore/middleware/auth_jwt.go:119-121`、`core/config.go:94-140` |
| `STB-16` | **P2** | 启动/退出 | `Boot()` 中 `<-ln.Ready()` 死锁风险、监听异常不退出、退出清全局 `GConfig`、Linux `SIGPIPE` 绕过优雅停机 | `core/core.go:151-160, 177-187`、`core/pnlibs/pnrelease.go:33-54` |
| `STB-17` | **P2** | 底层并发库 | `PnIDGenerator.GetStats` Data Race、`PnObjects.Clear` 计数竞态、`Mapper` 值拷贝锁、`LoadSysConfig` 持锁 DB I/O | `core/pnlibs/pnidgenerator.go:257-274`、`syscore/utils/utils_db.go:33` 等 |
| `STB-18` | **P2** | 日志/上下文 | 跨天新建 `lumberjack` 后台协程持续泄漏、持锁同步磁盘 I/O、`WithPnContext` 每请求调用 `viper.GetStringMap` | `core/pnlogrus/pnlogrus.go:151-172`、`core/pncontext/pncontext.go:167` |
| `STB-19` | **P3** | 边界健壮性 | `pntask.fireDue` 零时间负等待、`RunScheduledTask` 非法间隔 Panic、`PnObjectsEx`/`ValidateStruct`/`mgr_funcs` 边界 Panic | `core/pntask/manager.go:313-317`、`syscore/utils/mgr_funcs.go` 等 |
| `STB-20` | **P3** | 质量基线 | 竞态与稳定性单元测试覆盖率极低，仅 4 个内核子包存在单测 | 全仓 `*_test.go` |

---

## 三、分阶段改造路线图

| 阶段 | 时间目标 | 优先级 | 核心交付项 | 对应编号 |
|---|---|---|---|---|
| **阶段 1：止血与防崩溃** | 第 1 周 | **P0 全部清零** | 为 Fiber 配置合理的 `ReadTimeout`/`WriteTimeout`/`IdleTimeout` 及可配置小默认值 `BodyLimit`（如 4MB~10MB，上传接口单独放宽）；修复 `httputil.go` 响应头零拷贝逃逸；加固 `PnWsChat` 的 `recover()` 与安全类型断言；为菜单树编辑与递归构建加上环路校验与最大深度上限。 | `STB-01`, `STB-02`, `STB-03`, `STB-10`, `STB-11` |
| **阶段 2：并发、资源与 `sqlx` 加固** | 第 2~3 周 | **P1 全部清零** | 统一 `PageSize` 上限（如 ≤1000）与 `uint64` 安全分页；补齐 8 处 `rows.Err()` 并向上返回 DB 错误；为 `PnContext` 提供标准 `ReqContext()` 并逐步改造核心查询走 `*Context`；重构 `PnWsChat`（接入 `Tasks.Go`、有界发送队列、写超时、`SetReadLimit`、防同 Key 误删）；修复 `PnAtomicQueue` 数据竞争与唤醒丢失、`PnMQClient` 并发关闭与竞态、`UnGZipBytes`/`ParseParamSquareBrackets`/`httputil` 缺陷。 | `STB-04`, `STB-05`, `STB-06`, `STB-07`, `STB-12`, `STB-13`, `STB-14`, `STB-15` |
| **阶段 3：架构收敛与长跑稳定** | 第 4~5 周 | **P2/P3 收敛** | 多步写操作纳入 `pnctx.Tx` 事务、`pnpartmgr` 改为 `CREATE TABLE IF NOT EXISTS`、批量操作改 `= ANY($1)` + 切片上限；修复 `Boot()` 启动/退出边界、`GConfig` 引用错位、Linux `SIGPIPE` 处理；修复 `PnIDGenerator`/`PnObjects`/`utils_db.Mapper`/`LoadSysConfig`/`WithPnContext` 并发与锁问题；治理 `pnlogrus` 跨天协程累积与退出收尾；补齐 `-race` 回归测试矩阵。 | `STB-08`, `STB-09`, `STB-16`, `STB-17`, `STB-18`, `STB-19`, `STB-20` |

---

## 四、底座架构与并发模型总览

### 4.1 核心目录与公共组件清单

| 组件分类 | 目录 / 文件 | 核心职责 | 并发与资源模型 |
|---|---|---|---|
| 启动装配层 | `main.go` | 加载 `dbconfig.json`、初始化日志目录/保留天数、校验 `JwtSecret`、初始化连接池、加载系统参数、注册分区表检查任务与路由组、启动 `core.Boot` | 单主协程顺序装配，首行 `defer` 控制失败退出码 `1` |
| 内核生命周期 | `core/core.go`、`core/config.go`、`core/listen.go`、`core/middleware.go` | 全局 `GConfig`、雪花 ID、Fiber 实例、三明治中间件（健康检查 → 基础中间件 → `PreSetup` → 业务路由 → `Setup`）、PROXY 协议监听、独立 `pprof`、优雅停机编排 | `app.Listener` 与 `pprof` 各占独立协程；`ExitWatch` 监听信号后按「任务 → `exitFn` → HTTP → 池与 DB → pprof」无超时顺序收尾 |
| 请求上下文与参数校验 | `core/pncontext/pncontext.go`、`core/validation/` | `PnContext` 封装 `fiber.Ctx`、`DB`/`DB2`、`TokenList`、`Bind`、`RespOK`/`RespErr`、`Tx`；`validation` 缓存反射 `plan` 完成默认值、JSON 解析、`\u0000` 拦截、`trim` 与 `validator/v10` 校验 | `binder.plans` 使用 32 分片 `PnObjects` 并发安全缓存；每次请求新建 `PnContext` |
| 数据库连接池 | `core/database/database.go` | 封装 PostgreSQL（`lib/pq`，`binary_parameters=yes`）与 ClickHouse 连接池；默认 `MaxOpen=50`、`MaxIdle=10`、`Lifetime=30m`、`IdleTime=10m` | `database/sql` 连接池，统一存放在 `GConfig.DbPool`（`PnObjects`） |
| 定时任务与常驻协程 | `core/pntask/` | 6 段 cron 调度与 `Tasks.Go` 常驻协程托管；同名防重叠、panic 兜底、`Stop()` 关闭 `Quit()` 并 `wg.Wait()` 无超时等待 | 单调度协程 `schedule()` + 每任务轮次/常驻协程独立 goroutine，`mu` 保护元数据 |
| 分区表管理 | `core/pnpartmgr/pnpartmgr.go` | PostgreSQL 按月 `RANGE` 分区自动预建、统计查询与建表日志记录 | 启动时同步检查一次 + 每日 03:00 `pntask` 触发，建分区单事务 `lock_timeout='5s'` |
| 并发数据结构与工具 | `core/pnlibs/`、`core/util/`、`core/pnamqp/` | 分片并发 map `PnObjects`、`sync.Map` 封装 `PnObjectsEx`、有锁队列 `PnQueue`、无锁队列 `PnAtomicQueue`、雪花 ID 生成器、信号守护 `ExitWatch`、fasthttp 客户端、RabbitMQ 客户端 | 混合使用分片锁、CAS 无锁算法、`sync.Pool`、`fasthttp.Client` 全局连接池 |
| 日志系统 | `core/pnlogrus/pnlogrus.go` | 封装 `zap` + `lumberjack.v2`，控制台与按天目录 JSON 文件双路输出、超 100MB 轮转压缩、定期删过期目录 | `dayFile.mu` 互斥写文件，`fileOnly` 原子开关，换天时异步 `go removeExpired` |
| 业务公共层 | `syscore/routers/`、`syscore/middleware/`、`syscore/logutils/`、`syscore/PnWebSocket/`、`syscore/utils/` | 页面反射扫描注册（启动期一次）、`/:act?` 分发、JWT + `db_sys_tokenlist` + `db_sys_menus` 鉴权、同步 `defer` 操作日志入库、`/ws` 聊天中心、统一 `ErrorHandler` 与 SQL/映射助手 | `Page.acts` 启动期只读；`/ws` 为单 `runHub()` 协程 + 每连接独立读协程 |
| 认证与八大系统页面 | `sysauth/`、`sysmgr/`、`sysmgr/models/` | 登录/单点顶替/退出；管理员、角色、菜单、部门、参数、在线用户、操作日志、用户 8 套 CRUD 页面 | 无状态控制器单例，并发请求经 `pnctx.DB` 直接访问 PostgreSQL |

### 4.2 请求处理与停机并发链路

```mermaid
flowchart TD
    A["TCP Listener / optional proxyproto.Listener"] --> B["Fiber v3 / fasthttp Worker Pool"]
    B --> C{"路由入口"}
    C -->|/livez, /readyz| D["健康检查（不经基础中间件）"]
    C -->|业务请求| E["recoverPanic -> requestID -> accessLog -> recoverPanic"]
    E --> F["PreSetup: compress -> Content-Type 中间件 -> /ws"]
    F -->|/ws 升级| G["Hijack 脱离 fasthttp -> 每连接读协程 <-> 裸协程 runHub()"]
    F -->|业务组 /web/*| H["IsAuthenticated: JWT 验签 -> DB UPDATE tokenlist -> 查菜单权限 -> defer 写操作日志"]
    H --> I["Page.Dispatch -> Controller -> Service -> sqlx(无 Context)"]
    F -->|未匹配| J["Setup: noAccessLog -> static(./public) -> static(./uploads)"]

    S["SIGINT / SIGTERM / SIGQUIT"] --> W["ExitWatch (SetProcessQuitReady=true)"]
    W --> S1["1. Tasks.Stop(): 停调度并无超时等任务与常驻协程"]
    S1 --> S2["2. exitFn(): 业务清理（此时 HTTP 仍在线）"]
    S2 --> S3["3. app.Shutdown(): 无超时等连接关闭（ReadTimeout=0 时可永久挂起）"]
    S3 --> S4["4. 清空 PagePool 与 DbPool（误用全局 GConfig）"]
    S4 --> S5["5. pprof.stop(): 等剖析请求结束"]
```

### 4.3 核验通过的正向稳定性实践

以下项经全量代码核验未发现缺陷，作为后续演进时应继续保持的底座基线：
- **零 `*sqlx.Stmt` 句柄泄漏**：全仓未调用 `Prepare` / `Preparex` / `PrepareNamed`，不存在请求路径或循环内反复创建预处理语句耗尽数据库 `max_prepared_stmt_count` 的问题。
- **`PnContext.Tx` 事务安全收尾**：`core/pncontext/pncontext.go:123-144` 在错误返回与 `panic` 路径均正确调用 `tx.Rollback()` 并在 `panic` 后重新抛出，无挂死事务风险；`core/pnpartmgr/pnpartmgr.go:150-165` 亦正确使用 `defer tx.Rollback()` 并显式设置 `SET LOCAL lock_timeout = '5s'`。
- **`pntask` 调度器并发安全**：`core/pntask/manager.go` 对 `wg.Add(1)` 与 `m.stopped` 均在同一把 `m.mu` 锁内完成，避免 `wg.Add`/`wg.Wait` 竞态；Go 1.26 下 `timer.Reset` 无旧版 channel 排空隐患；任务函数与常驻协程均内置 `recover()` 与 `runtime.Goexit` 感知。
- **双层 `recoverPanic` 保护**：`core/middleware.go:113` 在 `accessLog` 内外双层包裹 `recoverPanic`，避免普通 HTTP 请求中 panic 击穿进程。

---

## 五、任务一详细审查问题清单

### 第一部分：Fiber v3（fasthttp）专属内存、生命周期与抗耗尽审查

---

#### `[STB-01]` `[P0]` Fiber `ReadTimeout`/`WriteTimeout`/`IdleTimeout` 全为 0，在无超时优雅退出下可致 `app.Shutdown()` 永久挂死与慢连接耗尽

- **精确位置**：`core/core.go:25-32`（`NewSysConfig`）、`core/core.go:106`（`Boot`）、`core/core.go:175`（`Boot` 退出回调）
- **关键代码与依赖库源码证据**：
  ```go
  // core/core.go:25-32
  Fiber: fiber.Config{
      CaseSensitive: false,
      StrictRouting: false,
      ServerHeader:  "PnWind",
      AppName:       "PnWind v1.0.0",
  },
  // ReadTimeout / WriteTimeout / IdleTimeout 全部为零值 0（无超时）
  ```
  ```go
  // core/core.go:175
  err := app.Shutdown() // 无超时等待全部连接退出
  ```
  经核验 `fiber/v3@v3.7.0/app.go:1400` 与 `fasthttp@v1.78.0/server.go:2198-2200` 真实源码注释及实现：
  ```go
  // fasthttp@v1.78.0/server.go:2198-2199
  // ShutdownWithContext does not close keepalive connections so it's recommended to set ReadTimeout and IdleTimeout
  // to something else than 0.
  ```
  同时 `core/listen.go:42` 使用 `go-proxyproto` 时仅对 PROXY 头读取具备默认 10s 超时（`go-proxyproto@v0.16.0/protocol.go:28`），进入 HTTP 读取阶段后仍完全受 fasthttp `ReadTimeout = 0` 控制。
- **触发条件与影响路径**：
  1. **优雅停机永久挂死**：PnWind 明确要求「优雅退出必须绝对等待，不设停机强制超时」。在此前提下，只要有任意一个正常的浏览器 HTTP/1.1 Keep-Alive 空闲连接（或发送了半个请求头后不再发送数据的慢连接）保持打开，由于 `ReadTimeout == 0` 且 `IdleTimeout == 0`，fasthttp 的 `serveConn` 永不返回，`app.Shutdown()` 就会**永久阻塞**，服务无法正常退出、数据库连接永远无法释放，最终只能被 systemd/Kubernetes 强行 `SIGKILL`。
  2. **Slowloris 连接与协程耗尽**：攻击者仅需建立大量 TCP 连接并每隔几分钟发送 1 字节，即可零成本占满 `DefaultConcurrency`（256K）与 OS 文件描述符上限，拒绝所有合法请求。
- **代码级修复方案**：
  在不违反「优雅停机本身不设强制超时」红线的前提下，为 HTTP 连接层设置合理的读/写/空闲超时（并支持从 `dbconfig.json` 覆盖，提供安全默认值）：
  ```go
  // core/core.go — NewSysConfig() 中提供安全的连接级超时默认值
  Fiber: fiber.Config{
      CaseSensitive: false,
      StrictRouting: false,
      ServerHeader:  "", // 详见安全报告 SEC-21
      AppName:       "PnWind v1.0.0",
      ReadTimeout:   30 * time.Second, // 限制单次完整请求读取时间，防止 Slowloris 与 Shutdown 挂起
      WriteTimeout:  60 * time.Second, // 限制响应写出时间，防止慢速读客户端长期占用连接
      IdleTimeout:   60 * time.Second, // 限制 Keep-Alive 空闲连接存活时间，确保 Shutdown 可在有界时间内自然排空
      Concurrency:   64 * 1024,        // 按单机内存与 FD 上限约束最大并发连接数
  },
  ```
  > 注：若业务存在大文件上传或长耗时导出接口，建议将这类路由拆分为流式处理或在反向代理层与配置项中显式调优，而不是在底座全局放任 `0` 超时。
- **验证方式**：
  1. 编写 Go 集成测试：使用 `net.Dial` 连上测试端口并发送不完整 HTTP 头（`POST /web/sysauth/auth/login HTTP/1.1\r\n`）后保持连接静默，同时触发 `app.Shutdown()`，验证连接在 `ReadTimeout` 内被服务端断开且 `app.Shutdown()` 正常返回而非死等。
  2. 保持一条 HTTP/1.1 Keep-Alive 空闲连接，触发退出信号，验证在 `IdleTimeout`（或更短的测试值如 2s）内优雅退出完毕。

---

#### `[STB-02]` `[P0]` 全局硬编码 `BodyLimit = 500MB` 且全内存缓冲，未鉴权大请求即可引发 OOM

- **精确位置**：`core/core.go:104-106`（`Boot`）
- **关键代码**：
  ```go
  // core/core.go:104-106
  // post 数据限制
  c.Fiber.BodyLimit = 500 * 1024 * 1024
  app := fiber.New(c.Fiber)
  ```
- **触发条件与影响路径**：
  1. `Boot()` 直接覆盖了调用方在 `c.Fiber.BodyLimit` 上设置的任何值（`core/CORE.md:444` 也记录了该现状），将全局所有路由（包括公开路由 `/web/sysauth/auth/login`、`/livez` 甚至不存在的 404 路径）的请求体上限硬编码为 **500 MB**。
  2. Fiber v3 / fasthttp 默认 `StreamRequestBody: false`，会在进入任何中间件（包括 `IsAuthenticated` 鉴权中间件）**之前**将整个 HTTP Body 读入进程堆内存。
  3. 仅需 4~8 个未鉴权并发请求各上传 500 MB 数据，即可瞬间占用 2~4 GB 物理内存（叠加 `json.Unmarshal` 或日志截断分配可达数倍），直接触发 Linux OOM Killer 杀死 `PnWind` 进程。
- **代码级修复方案**：
  ```go
  // core/core.go — NewSysConfig() 设置安全默认 BodyLimit（如 4MB）
  const DefaultBodyLimit = 4 * 1024 * 1024 // 4MB，覆盖常规中后台 JSON 与表单请求

  // Boot() 中仅在调用方未显式设置时补默认值，不再硬编码覆盖为 500MB
  if c.Fiber.BodyLimit <= 0 {
      c.Fiber.BodyLimit = DefaultBodyLimit
  }
  app := fiber.New(c.Fiber)
  ```
  若业务确有大文件上传需求，应通过配置文件显式设置（并仅对已鉴权的专用上传路由采用流式读取 `StreamRequestBody: true` + `io.LimitReader` 写临时文件，严禁全量读入内存）。
- **验证方式**：
  编写 `httptest` / `app.Test` 单测：向未鉴权接口发送超过 `DefaultBodyLimit`（例如 `4MB + 1B`）的 `POST` 请求，断言服务端直接返回 HTTP `413 Request Entity Too Large` 且不进入业务处理器、内存峰值无异常暴涨。

---

#### `[STB-03]` `[P0]` fasthttp 池化响应头切片 `resp.Header.Header()` 逃逸导致 Use-After-Release 与跨请求数据污染

- **精确位置**：`core/util/httputil.go:78-93`（`PnHttpPost`）、`core/util/httputil.go:121-136`（`PnHttpGet`）
- **关键代码与依赖库源码证据**：
  ```go
  // core/util/httputil.go:78-104 (PnHttpGet:121-147 同理)
  resp := fasthttp.AcquireResponse()
  defer fasthttp.ReleaseResponse(resp)
  ...
  if err = httpclientobject.DoTimeout(req, resp, time.Second*30); err != nil {
      return err
  }
  httpclientobject.CloseIdleConnections()

  respData.StatusCode = resp.StatusCode()
  respData.RespHead = resp.Header.Header() // 致命：未拷贝！直接引用 pooled resp 内部缓冲区
  ```
  核验 `fasthttp@v1.78.0/header.go:3071-3074` 真实实现：
  ```go
  func (h *ResponseHeader) Header() []byte {
      h.bufV = h.AppendBytes(h.bufV[:0])
      return h.bufV // 直接返回 ResponseHeader 内部复用切片
  }
  ```
- **触发条件与影响路径**：
  - `PnHttpPost` / `PnHttpGet` 对 `respData.RespBody` 显式执行了 `make` + `copy`，却遗漏了 `respData.RespHead`。
  - 函数返回触发 `defer fasthttp.ReleaseResponse(resp)` 后，`resp` 立即归还至 fasthttp 全局对象池。
  - 在并发场景下，下一条任意出站 HTTP 请求复用该 `resp` 对象并覆写 `h.bufV`，导致前一调用方持有的 `respData.RespHead` 发生 **Data Race、数据撕裂**，甚至将**其他用户/其他上游接口的敏感响应头（如 `Set-Cookie`、Token）泄露给无关请求**。
- **代码级修复方案**：
  使用标准库 `bytes.Clone` 显式深拷贝响应头（同时修复 `PnHttpPost`/`PnHttpGet` 中的 `nil` 判空）：
  ```go
  if respData == nil {
      return errors.New("respData must not be nil")
  }
  respData.StatusCode = resp.StatusCode()
  respData.RespHead = bytes.Clone(resp.Header.Header())
  ```
- **验证方式**：
  使用 `httptest.NewServer` 启动本地测试上游（按请求参数回显不同自定义头），启动 32 个并发 goroutine 反复调用 `PnHttpGet` 并在返回后延迟 5ms 读取 `respData.RespHead`，运行 `go test -race ./core/util`，修复前可稳定复现 `-race` 报错或响应头内容串扰，修复后零竞态、内容 100% 匹配。

---

#### `[STB-04]` `[P1]` Fiber `Immutable: false` 零拷贝风险面与 `PnWsChat` 结构体字段未深拷贝隐患

- **精确位置**：`core/core.go:25-32`、`core/pncontext/pncontext.go:189`、`syscore/PnWebSocket/PnWsChat.go:295-299, 332, 353`
- **关键代码与调用链核验**：
  1. `core/core.go:25-32` 未开启 `Fiber.Immutable: true`（默认 `false`）。在 Fiber v3 中，`ctx.Params()`、`ctx.Query()`、`ctx.Get()`、`ctx.Path()`、`ctx.Method()`、`ctx.BodyRaw()` 返回的字符串/字节切片均直接指向 fasthttp 可复用缓冲区（已核验 `fiber/v3@v3.7.0/req.go:125, 693, 758, 852`）。
  2. **逐点排查当前底座既有调用链**：
     - `syscore/middleware/auth_jwt.go:148-159`：虽然构造 `logItem` 时引用了 `act := ctx.Params("act")`、`ip := ctx.IP()`，但通过**同步 `defer logutils.DbInsertLogOpt(db, &logItem)`** 在当前请求返回前执行完毕，且 `logutils.Body` / `QueryString` 已做 `string(...)` 拷贝，因此**当前同步路径暂无逃逸**；但一旦业务或后续优化将 `DbInsertLogOpt` 改为异步协程，若不显式 `strings.Clone` 即会立刻发生跨请求日志串扰。
     - `core/pncontext/pncontext.go:75-77`：`pnctx.Bind` 将 `c.BodyRaw()` 传入 `encoding/json.Unmarshal`，后者对所有 `string` 与 `json.RawMessage` 均分配独立副本，当前路径安全。
     - **真实隐患点 1（`PnWsChat.go:332, 353`）**：
       ```go
       // syscore/PnWebSocket/PnWsChat.go:332, 353
       tokenList.Ip = ctx.IP()
       ...
       ctx.Locals("tokenList", tokenList) // 存入结构体值 models.SysTokenList
       ```
       核验 `gofiber/contrib/v3/websocket@v1.2.14/websocket.go:250-256`：`conn.capture()` 仅对 `Locals` 顶层类型为 `string` 或 `[]byte` 的值做 `CopyString`/`CopyBytes`，**不会递归拷贝结构体内部的字符串字段**。当 `ProxyHeader == ""` 时 `ctx.IP()` 走 `RemoteIP().String()` 尚能分配新串；但一旦上层业务启用 `Fiber.ProxyHeader`（如 `X-Real-IP`），`ctx.IP()` 返回零拷贝子串，`tokenList.Ip` 随结构体进入长生命周期 WebSocket 连接后即发生内存复用污染。
     - **真实隐患点 2（`PnContext.Act` 等底座导出字段）**：`core/pncontext/pncontext.go:189` 将零拷贝 `ctx.Params("act")` 直接赋给导出的 `pnctx.Act`，且底座未在 `PnContext` 或文档中提供拷贝约束或安全默认值，极易被上层业务开发者直接传入 `go func()` 或全局缓存。
- **代码级修复方案**：
  - **方案 A（推荐用于通用中后台底座 — 安全优先）**：在 `core/core.go` 的 `NewSysConfig()` 默认开启 `Fiber.Immutable = true`（对中后台管理系统，请求量远未达百万 QPS 瓶颈，拷贝请求头/参数字符串的纳秒级开销远低于跨请求串数据事故风险），并允许有极致性能需求的业务通过配置显式关闭。
  - **方案 B（若需维持 `Immutable: false`）**：在 `PnContext` 初始化时对导出字段执行 `strings.Clone(ctx.Params("act"))`，并在 `PnWsChat.go:332` 显式 `strings.Clone(ctx.IP())`；同时在 `core/CORE.md` 与 `AGENTS.md` 明文警示 `fiber.Ctx` 与 `PnContext` 严禁逃逸进异步协程。
- **验证方式**：
  编写并发回归测试（`go test -race`），开启 `ProxyHeader` 后并发建立大量 `/ws` 与 HTTP 请求，断言连接持有期 `tokenList.Ip` 始终与握手时一致且无竞态告警。

---

### 第二部分：`sqlx` 数据库连接、句柄、事务与 Context 安全审查

---

#### `[STB-05]` `[P1]` 全仓 60+ 处数据库操作零 `context.Context` 传导，且 `PnContext.Context()` 遮蔽标准接口

- **精确位置**：`core/pncontext/pncontext.go:41-43, 123-144`、`syscore/middleware/auth_jwt.go:119, 135`、`syscore/logutils/logutils.go:55`、`sysauth/auth_controller.go:63, 106, 126, 153, 190`、`sysauth/auth_service.go:49`、`sysmgr/*_service.go` 全部数据库查询、`core/pnpartmgr/pnpartmgr.go` 全部数据库查询
- **关键代码**：
  ```go
  // core/pncontext/pncontext.go:41-43
  func (c *PnContext) Context() *fasthttp.RequestCtx {
      return c.Ctx.RequestCtx() // 遮蔽了 fiber.Ctx.Context() context.Context
  }

  // core/pncontext/pncontext.go:123-124
  func (c *PnContext) Tx(fn func(tx *sqlx.Tx) error) error {
      tx, err := c.DB.Beginx() // 未使用 BeginTxx(ctx, nil)
  ```
- **触发条件与影响路径**：
  1. 全仓所有 `Get` / `Select` / `Exec` / `NamedQuery` / `NamedExec` / `Queryx` / `Beginx` 均未调用 `*Context` 版本，且 `core/database/database.go` 也未设置 PostgreSQL `statement_timeout`。
  2. 当慢查询（如大范围 `db_sys_logopt` 模糊搜索 `LIKE '%...%'` 全表扫描）遇到客户端断开或用户反复刷新页面时，旧查询不会随请求取消，而是持续占满 `MaxOpenConns = 50` 连接池与 PostgreSQL CPU，引发雪崩级联超时；同时在 `app.Shutdown()` 时，无超时慢 SQL 也会直接拉长甚至阻塞优雅退出。
  3. `PnContext.Context()` 返回 `*fasthttp.RequestCtx`，虽然 fasthttp 的 `RequestCtx` 实现了 `context.Context`，但语义混杂（且 `RequestCtx` 仅在请求生命周期内有效），阻碍业务层直观获取带超时的标准 `context.Context`。
- **代码级修复方案**：
  1. 在 `PnContext` 新增 `QueryContext(timeout time.Duration) (context.Context, context.CancelFunc)` 助手（基于 `c.Ctx.Context()` 派生超时上下文，例如默认 15s），并改造 `Tx` 使用 `c.DB.BeginTxx(ctx, nil)`（先判空 `c.DB == nil`）。
  2. 在 `core/database/database.go` 的 `postgresDSN()` 中增加可配置的默认 `statement_timeout`（例如 `30000` ms，作为最后一道兜底防线）。
  3. 逐步将 `IsAuthenticated`、`sysauth`、`sysmgr`、`pnpartmgr` 全部迁移至 `GetContext`/`SelectContext`/`ExecContext`/`NamedQueryContext`/`NamedExecContext`。
  ```go
  // core/pncontext/pncontext.go 新增推荐封装
  func (c *PnContext) DBContext(timeout ...time.Duration) (context.Context, context.CancelFunc) {
      d := 15 * time.Second
      if len(timeout) > 0 && timeout[0] > 0 {
          d = timeout[0]
      }
      return context.WithTimeout(c.Ctx.Context(), d)
  }

  func (c *PnContext) Tx(fn func(tx *sqlx.Tx) error) error {
      if c.DB == nil {
          return errors.New("主数据库连接不可用")
      }
      ctx, cancel := c.DBContext(30 * time.Second)
      defer cancel()
      tx, err := c.DB.BeginTxx(ctx, nil)
      ...
  }
  ```
- **验证方式**：
  在测试数据库上执行 `SELECT pg_sleep(5)`，分别验证：（1）传入 500ms `DBContext` 后查询在 ~500ms 取消并立刻归还连接池；（2）压测中途断开 HTTP 客户端后 `pg_stat_activity` 中无残留慢查询。

---

#### `[STB-06]` `[P1]` 分页参数 `PageSize` 无上限导致全表拉取 OOM 及 `uint64` 偏移量溢出

- **精确位置**：
  - `sysmgr/models/base_model.go:19-22`（`PageParams`）
  - `sysmgr/sysadmin_service.go:38-48`（`SysAdminService.ReadList`）
  - `sysmgr/sysconfigs_service.go:25-34`（`SysConfigsService.ReadList`）
  - `sysmgr/syslogopt_service.go:38-48`（`SysLogOptService.ReadList`）
  - `sysmgr/systokenlist_service.go:37-47`（`SysTokenListService.ReadList`）
  - `sysmgr/sysusers_service.go:41-51`（`SysUsersService.ReadList`）
- **关键代码**：
  ```go
  // sysmgr/models/base_model.go:19-22
  type PageParams struct {
      PageSize    uint64 `json:"pageSize"    default:"20"`
      CurrentPage uint64 `json:"currentPage" default:"1"`
  }

  // sysmgr/syslogopt_service.go:38-48（其余 4 个 ReadList 同理）
  if params.PageSize == 0 {
      params.PageSize = 100
  }
  if params.CurrentPage == 0 {
      params.CurrentPage = 1
  }
  nOffset := (params.PageSize * params.CurrentPage) - params.PageSize
  dbParams := map[string]interface{}{
      "pageSize": params.PageSize,
      "offset":   nOffset,
  }
  ```
- **触发条件与影响路径**：
  1. **单请求全表拉取 OOM**：所有 5 个分页接口均未限制 `PageSize` 最大值。以 `db_sys_logopt`（单行 `page_form` 最大 64 KB）与 `db_sys_admin`（单行 `avatar` 最大 200 KB+）为例，传入 `{"pageSize": 1000000, "currentPage": 1}` 将把整张大表全部扫入切片并做 JSON 序列化，迅速打爆进程内存。
  2. **`uint64` 溢出与 `lib/pq` 参数越界**：`params.PageSize * params.CurrentPage` 无溢出检查；且 PostgreSQL `LIMIT`/`OFFSET` 接受有符号 `int64`（`bigint`），当传入 `pageSize > math.MaxInt64` 时 `database/sql` / `lib/pq` 直接报错，而 4 个吞错的 `ReadList`（见 `STB-07`）会静默返回空列表。
  3. 另：`SysDeptService.ReadAll`、`SysRoleService.ReadAll`、`SysMenusService.IntoTempMenu` 与 `SysConfigsCont.Page_getsysconfig` 均为无 `LIMIT` 全量拉取（对中小规模配置/部门/菜单可接受，但底座应设防御性硬上限如 `LIMIT 10000` 防止异常数据膨胀击垮内存）。
- **代码级修复方案**：
  在 `sysmgr/models/base_model.go` 统一使用 `int64` 并加校验标签与规范化方法（同步应用到所有自定义分页搜索结构）：
  ```go
  const (
      DefaultPageSize int64 = 20
      MaxPageSize     int64 = 1000 // 与种子参数 web.pageSizeOptions 最大值 1000 对齐
      MaxPageNum      int64 = 100000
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
- **验证方式**：
  对 5 个 `list` 接口分别传入 `pageSize: 100000`、`pageSize: 18446744073709551615`、`currentPage: 18446744073709551615`，验证校验层返回 `-20002` 参数校验错误且不触发数据库全表扫描。

---

#### `[STB-07]` `[P1]` 8 处结果集遍历遗漏 `rows.Err()` 检查，4 个 `ReadList` 静默吞错且含无保护类型断言

- **精确位置**：
  - `sysauth/auth_service.go:49-67`（`InsertTokenList`）
  - `sysmgr/sysadmin_service.go:74-106`（`ReadList`，无 `error` 返回值 + 遗漏 `rows1.Err()` / `rows.Err()` + `sl[0].(int64)` 裸断言）
  - `sysmgr/sysconfigs_service.go:42-80`（`ReadList`，遗漏 `countRows.Err()` / `rows.Err()` + `StructScan` 错误 `continue` 静默跳过）
  - `sysmgr/sysdept_service.go:37-49`（`ReadAll`，遗漏 `rows.Err()`）
  - `sysmgr/syslogopt_service.go:37, 79-113`（`ReadList`，无 `error` 返回值 + `JsonItem.(*SysLogOptListRoot)` 与 `sl[0].(int64)` 裸断言 + 遗漏 `rows.Err()`）
  - `sysmgr/sysrole_service.go:63-75`（`ReadAll`，遗漏 `rows.Err()`）
  - `sysmgr/systokenlist_service.go:36, 73-106`（`ReadList`，无 `error` 返回值 + 裸断言 + 遗漏 `rows.Err()`）
  - `sysmgr/sysusers_service.go:40, 81-116`（`ReadList`，无 `error` 返回值 + 裸断言 + 遗漏 `rows.Err()`）
  - `syscore/utils/mgr_funcs.go:481-492`（`DbInsertReturnID` 将 `*sqlx.Rows` 直接返回调用方，极易导致未关闭泄漏）
- **关键代码**：
  ```go
  // sysmgr/sysadmin_service.go:74-106
  rows1, err := pnctx.DB.NamedQuery(strSQL1, dbParams)
  if err != nil {
      log.Errorln(err)
      return // 吞掉错误！Controller 直接 RespOK 返回空列表
  }
  defer rows1.Close()
  for rows1.Next() {
      sl, err := rows1.SliceScan()
      if err != nil { continue }
      dataRoot.Data.Total = uint64(sl[0].(int64)) // 无 ok 检查的类型断言
  }
  // 缺少 rows1.Err() 检查；同样下方 rows 缺少 rows.Err() 检查
  ```
- **触发条件与影响路径**：
  1. **数据静默截断与假成功**：PostgreSQL 在流式发送结果集途中若发生网络闪断、连接被杀或内存超限，`rows.Next()` 仅返回 `false`，真实错误挂在 `rows.Err()` 上。遗漏检查会使前端收到 `code: 0` 的不完整半截数据。
  2. **数据库故障被掩盖**：4 个无返回值的 `ReadList` 在查询出错时直接 `return`，控制器照常返回 `code: 0` 空列表，运维监控与前端均无法感知故障。
  3. **连接占用窗口拉长**：先 `NamedQuery` 查 `COUNT(*)` 再用 `defer rows1.Close()` 到函数末尾，虽在正常遍历至 EOF 时 `database/sql` 会提前归还连接，但若查总数改用 `sqlx.Named` + `Rebind` + `GetContext` 可彻底避免手动管理 `rows1` 句柄与 `SliceScan` 断言。
- **代码级修复方案**：
  统一 `ReadList` 返回 `error`，总数查询改用 `sqlx.Named` + `Rebind` + `GetContext`，结果集遍历后强制返回 `rows.Err()`：
  ```go
  // 示例：安全查总数 + 强类型扫描 + 检查 rows.Err()
  qCount, args, err := sqlx.Named(strSQL1, dbParams)
  if err != nil {
      return err
  }
  qCount = pnctx.DB.Rebind(qCount)
  var total int64
  if err = pnctx.DB.GetContext(ctx, &total, qCount, args...); err != nil {
      return err
  }
  dataRoot.Data.Total = uint64(total)

  rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
  if err != nil {
      return err
  }
  defer rows.Close()
  for rows.Next() {
      var v models.SysAdmin
      if err = rows.StructScan(&v); err != nil {
          return err
      }
      dataRoot.Data.List = append(dataRoot.Data.List, v)
  }
  return rows.Err()
  ```
- **验证方式**：
  运行 `.golangci.yml` 已启用的 `rowserrcheck` 与 `sqlclosecheck` 检查（`go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...`），验证上述 8 处告警清零；通过模拟断开数据库测试验证 `ReadList` 返回 `-90002` 而非伪装成功。

---

#### `[STB-08]` `[P2]` 多步写操作未使用事务、并发新增 `MAX(id)+1` 冲突及多节点分区创建 TOCTOU 竞态

- **精确位置**：
  - `sysmgr/sysadmin_service.go:114-120`（`Insert` 生成 `user_id`）
  - `sysmgr/sysadmin_service.go:151-202`（`Update`、`Delete`、`SwitchState` 与 `dropTokens` 分离执行）
  - `sysmgr/sysmenus_service.go:207-227`、`sysmgr/sysrole_service.go:95-111`（先 `SELECT id` 再 `INSERT ... ON CONFLICT DO UPDATE`）
  - `core/pnpartmgr/pnpartmgr.go:113-131`（`createPartition` 先查后建）
  - `core/pncontext/pncontext.go:123-125`（`Tx` 缺少 `c.DB == nil` 判空）
- **关键代码**：
  ```go
  // sysmgr/sysadmin_service.go:118-119
  _ = pnctx.DB.Get(&mr, "SELECT COALESCE(MAX(id),100000) AS maxid FROM db_sys_admin")
  userId := fmt.Sprintf("u%d", mr.MaxId+1) // 并发新增必然碰撞 db_sys_admin_user_id_key

  // core/pnpartmgr/pnpartmgr.go:124-127
  createSQL := fmt.Sprintf(`
      CREATE TABLE %s PARTITION OF %s
      FOR VALUES FROM ('%s') TO ('%s')
  `, partitionName, tableName, ...) // 无 IF NOT EXISTS，多节点并发触发必报 duplicate_table
  ```
- **触发条件与影响路径**：
  1. `SysAdminService.Insert` 靠 `SELECT MAX(id)` 拼 `user_id`，在双并发新增管理员时必然碰撞唯一索引 `db_sys_admin_user_id_key`（且 `dupErr` 未映射该约束，直接报错 `-90002`）；且该查询还忽略了返回错误。
  2. `SysAdminService` 停用/删除管理员后在事务外调用 `dropTokens`，若第二次语句失败，出现「账号已停用/已删但旧会话依然有效」的不一致状态。
  3. `SysMenusService.Update` 与 `SysRoleService.Update` 先 `SELECT id` 再执行 `GenerateUpsertSQL`（`INSERT ... ON CONFLICT (id) DO UPDATE`），若期间该行被并发删除，会反常变成重新插入僵尸行或因缺 NOT NULL 列报错。
  4. 多节点部署时（PnWind 明确支持多 `DeviceId` 实例），各节点同时启动或 03:00 同时跑「检查分区」定时任务，先 `checkPartitionExists` 再 `CREATE TABLE` 存在 TOCTOU，后落库的节点报 `duplicate_table` 错误。
- **代码级修复方案**：
  1. `SysAdminService.Insert` 改为数据库序列 `nextval('db_sys_admin_id_seq')` 或雪花 ID 生成 `user_id`。
  2. `Update`/`Delete`/`SwitchState` + `dropTokens` 统一包进 `pnctx.Tx(func(tx *sqlx.Tx) error { ... })`。
  3. `pnpartmgr.go:125` 改为 `CREATE TABLE IF NOT EXISTS %s PARTITION OF %s ...`（PostgreSQL 11+ 原生支持）。
  4. `SysMenusService.Update` / `SysRoleService.Update` 改为标准 `UPDATE ... WHERE id=:id` 并检查 `RowsAffected()`（若作者保留 `GenerateUpsertSQL`，需将其包进事务并对目标行加 `SELECT id ... FOR UPDATE`）。
- **验证方式**：
  编写并发测试：10 协程同时调用 `SysAdminService.Insert` 与 2 节点同时调用 `pm.CheckPartitions`，均应 100% 成功无唯一键或重复表冲突。

---

#### `[STB-09]` `[P2]` 鉴权每请求行锁 `UPDATE` 写放大、`IN (%s)` 计划缓存碎片及 `InitDbPool` 部分失败连接未收尾

- **精确位置**：
  - `syscore/middleware/auth_jwt.go:119-121`（`IsAuthenticated`）
  - `sysmgr/sysadmin_service.go:187`、`sysconfigs_service.go:118`、`sysdept_service.go:87`、`syslogopt_service.go:125`、`sysmenus_service.go:238`、`sysrole_service.go:122`、`systokenlist_service.go:118`、`sysusers_service.go:208`
  - `sysmgr/models/base_model.go:9-11`（`DataIdsForm` 无长度上限）
  - `core/config.go:94-140`（`dbsParser`）
- **关键代码**：
  ```go
  // syscore/middleware/auth_jwt.go:119-121
  err = db.Get(&tokenList, `update db_sys_tokenlist set updated_at=$1, ip=$2 where token_id=$3
      returning id, token_id, user_type, user_id, roles, menuset, ip, created_at, updated_at`,
      time.Now(), ip, payload.ID)
  ```
- **触发条件与影响路径**：
  1. **高频鉴权行锁竞争与 WAL 写放大**：前端单次页面切换常并发发出 3~6 个 API 请求，每个请求都在 `db_sys_tokenlist` 的同一行上执行 `UPDATE`，导致 PostgreSQL 行级锁串行化等待、大量死元组（dead tuples）与 WAL 写入。
  2. **`IN (%s)` 文本拼接与无界切片**：`DataIdsForm.Ids` 仅校验 `min=1` 无 `max`，传入 10 万个 ID 将拼接数 MB SQL 文本；不同长度的 `IN` 子句无法复用解析缓存。
  3. **`InitDbPool` 部分失败连接残留**：配置多库（`db1`、`db2`）时，若 `db1` 成功、`db2` 失败，`db1` 已打开并存入 `c.DbPool` 但函数直接返回错误未关闭（进程退出时由 OS 回收，但在库复用/单测场景会泄漏连接池）。
- **代码级修复方案**：
  1. `IsAuthenticated` 对 `updated_at` 采取节流更新（例如先只读查询，仅当 `ip != tokenList.Ip || time.Since(tokenList.UpdatedAt) > time.Minute` 时再 `UPDATE`，或单条条件更新配合只读快路径），显著降低写锁竞争与表膨胀。
  2. `DataIdsForm.Ids` 增加 `max=500` 标签；全部批量操作统一改为 `WHERE id = ANY($1)` 配合 `pq.Array(ids)`。
  3. `dbsParser` 检测到 `len(errs) > 0` 时遍历释放本次已打开的 `DBConn`。
- **验证方式**：
  使用并发基准压测同一账号 50 并发请求对比 `pg_stat_user_tables` 中 `n_tup_upd` 与 P99 延迟变化；测试 `DataIdsForm` 传入 501 个 ID 时返回 `-20002`。

---

### 第三部分：通用 Go 内存、Goroutine 并发、Panic 与优雅停机审查

---

#### `[STB-10]` `[P0]` 裸协程 `go c.runHub()` 无 `recover()` 且对客户端 JSON 裸做类型断言，单帧可打崩整个服务端进程

- **精确位置**：`syscore/PnWebSocket/PnWsChat.go:105-110, 210-290, 361`（默认在 `main.go:180-181` 启用）
- **关键代码**：
  ```go
  // syscore/PnWebSocket/PnWsChat.go:361
  go c.runHub() // 裸协程：无 recover()，不归 core.GConfig.Tasks 管控

  // syscore/PnWebSocket/PnWsChat.go:263-268
  msgtype := MsgInfo["msgtype"].(string)   // 裸类型断言！传数字/null/对象直接 Panic
  msgevent := MsgInfo["msgevent"].(string)
  sender := MsgInfo["sender"].(string)
  target := MsgInfo["target"].(string)
  msgdata := MsgInfo["msgdata"].(string)
  c.WsSendMsg(msgtype, msgevent, sender, target, msgdata)

  // syscore/PnWebSocket/PnWsChat.go:105-108
  if msgevent == "login" {
      userInfo = msgData.(map[string]interface{}) // 传入 string msgdata 且 target="all", msgevent="login" 直接 Panic！
      usersid := userInfo["usersid"].(string)
  ```
- **触发条件与影响路径**：
  - `main.go:180-181` 默认无条件挂载 `/ws` 路由并启动 `go c.runHub()`。
  - 在 Go 语言中，**任意非主协程发生未捕获 `panic` 会直接终止整个进程**，Fiber 的 `recoverPanic` 中间件无法捕获 `runHub()` 内的 panic。
  - 触发路径极其简单（任选其一即可 100% 触发进程立即崩溃）：
    1. 任意已登录用户向 `/ws` 发送合法 JSON 文本帧，其中 `msgtype`/`msgevent`/`sender`/`target`/`msgdata` 任一字段不为字符串（如 `{"msgtype":1,"msgevent":"a","sender":"b","target":"c","msgdata":"d"}`），第 263 行直接 panic。
    2. 任意已登录用户发送全字符串 JSON：`{"msgtype":"x","msgevent":"login","sender":"a","target":"all","msgdata":"hello"}`，第 267 行将 `msgdata` 作为 `string` 传给 `WsSendMsg`，第 106 行对其断言 `map[string]interface{}`，立刻触发致命 panic。
    3. 另：`PnWsChat.go:237-240` 在 `json.Unmarshal` 失败后仅打日志未 `continue`（幸好后面缺键检查会 `continue`），但若输入合法 JSON 后类型不对必崩。
- **代码级修复方案**：
  1. 定义强类型入站消息结构体并用 `json.Unmarshal` 解析，彻底消除 `map[string]interface{}` 与裸类型断言。
  2. 将 `runHub` 注册进 `core.GConfig.Tasks.Go("ws-chat-hub", ...)`（自带 `recover()` 与优雅退出等待），并在单条消息处理函数内部增加 `defer recover()` 避免单条异常消息导致 Hub 退出。
  3. 区分内部系统通知方法与客户端消息转发方法，禁止外部消息进入 `msgevent == "login"` 的内部类型分支。
  ```go
  type wsClientMsg struct {
      MsgType  string `json:"msgtype"`
      MsgEvent string `json:"msgevent"`
      Target   string `json:"target"`
      MsgData  string `json:"msgdata"`
  }
  ```
- **验证方式**：
  编写 WebSocket 集成单测，分别发送非 JSON 文本、字段为整数/null/数组的 JSON、以及 `msgevent: "login"` + `target: "all"` 消息，断言服务端进程存活、Hub 持续正常转发后续合法消息。

---

#### `[STB-11]` `[P0]` 菜单树递归组装无环检测与深度上限，父子成环即触发不可恢复 `stack overflow` 崩溃

- **精确位置**：`sysmgr/sysmenus_service.go:38-78`（`ReadLevelMenuMem`）、`sysmgr/sysmenus_service.go:102-174`（`ReadLevelMenuMemForMain`）、`sysmgr/sysmenus_service.go:207-227`（`Update`）、`sysmgr/sysmenus_controller.go:21-27, 36-48, 122-139`
- **关键代码**：
  ```go
  // sysmgr/sysmenus_service.go:45-60（ReadLevelMenuMemForMain:109-146 相同模式）
  for _, v := range menusData {
      if v.ParentId == ParentId {
          ...
          c.ReadLevelMenuMem(pnctx, menusData, &mn, v.Id, menuclass, menutag, false) // 无 visited、无深度上限！
  ```
- **触发条件与影响路径**：
  1. `SysMenusCont.Page_edit` / `SysMenusService.Update` 未校验 `dataForm.ParentId == dataForm.Id` 或 `ParentId` 是否为 `Id` 的子孙节点（同款问题亦存在于 `sysdept_service.go:68-76` 与 `sysrole_service.go:95-111`）。
  2. 一旦某个菜单被误改（或恶意改为）`parent_id = id` 或两节点互为父级（`A.parent_id = B.id` 且 `B.parent_id = A.id`）：
     - 若环挂在 `0` 下方，**下一次任意用户登录调用 `getmainmenu` 或打开菜单管理页即刻触发无限递归**；
     - 即使环脱离根节点，由于 `Page_getmainmenu`（`sysmenus_controller.go:22, 46`）对所有登录用户免权限开放并接收查询参数 `?parentId=<环节点ID>`，任意普通登录用户传该 `parentId` 同样立刻触发无限递归。
  3. Go 运行时的 `runtime: goroutine stack exceeds 1000000000-byte limit / fatal error: stack overflow` **无法被 `recover()` 捕获**，直接杀死整个进程；且因为脏数据已持久化在 PostgreSQL 中，重启后依然一访问就崩。
- **代码级修复方案**：
  1. **写时防御**：在 `SysMenusService.Update`（以及 `SysDeptService.Update`、`SysRoleService.Update`）中校验 `parentId != id`，并查询祖先链确保 `parentId` 不在当前节点的子树中（建议在事务内检查）。
  2. **读时防御**：在 `ReadLevelMenuMem` 与 `ReadLevelMenuMemForMain` 中传入 `visited map[int64]bool` 与最大递归深度 `maxMenuDepth = 16`（同时按 `parent_id` 预建索引 `map[int64][]models.SysMenus`，把复杂度从 $O(N^2)$ 降到 $O(N)$）：
  ```go
  const maxMenuDepth = 16

  func buildMenuTree(byParent map[int64][]models.SysMenus, parentID int64, depth int, visited map[int64]bool) []SysMenusListItem {
      if depth >= maxMenuDepth {
          log.Warnf("菜单树深度超过上限 %d，已截断 parent_id=%d", maxMenuDepth, parentID)
          return nil
      }
      var res []SysMenusListItem
      for _, v := range byParent[parentID] {
          if visited[v.Id] {
              log.Warnf("检测到菜单环路，已跳过 id=%d parent_id=%d", v.Id, v.ParentId)
              continue
          }
          visited[v.Id] = true
          // ... 组装节点并递归 depth+1 ...
          delete(visited, v.Id)
          res = append(res, mn)
      }
      return res
  }
  ```
- **验证方式**：
  编写单元测试构造 `A(id=10, parent=11)` 与 `B(id=11, parent=10)` 及自环 `C(id=12, parent=12)` 内存切片调用树构建函数，验证其在微秒内安全返回并记录告警日志，不发生栈溢出；测试 `Update` 提交自环/祖先环返回 `-20002`。

---

#### `[STB-12]` `[P1]` `PnAtomicQueue.Pop()` 存在 Michael-Scott 数据竞争，且多消费者 `PopWait()` 存在唤醒丢失

- **精确位置**：`core/pnlibs/pnatomicqueue.go:107-132`（`Pop`）、`core/pnlibs/pnatomicqueue.go:138-153`（`PopWait`）
- **关键代码**：
  ```go
  // core/pnlibs/pnatomicqueue.go:121-130
  } else {
      val := next.data                       // 1) 消费者 G2 正在读取 next.data
      if q.head.CompareAndSwap(head, next) { // 2) 消费者 G1 先 CAS 成功
          var zero T
          next.data = zero                   // 3) G1 立刻写入 next.data = zero -> DATA RACE！
          q.size.Add(-1)
          return val, true
      }
  }
  ```
  ```go
  // core/pnlibs/pnatomicqueue.go:93-96 & 138-153
  select {
  case q.sema <- struct{}{}: // 容量为 1
  default:
  }
  ...
  func (q *PnAtomicQueue[T]) PopWait() (T, bool) {
      for {
          if val, ok := q.Pop(); ok {
              return val, true // 取出 1 个元素后直接返回，并未循环排空或接力唤醒其他等待者
          }
          select {
          case <-q.sema:
          case <-q.done:
              return q.Pop()
          }
      }
  }
  ```
- **触发条件与影响路径**：
  1. **MPMC Data Race（内存撕裂风险）**：在多消费者并发 `Pop()` 时，G1 赢得 `head.CompareAndSwap(head, next)` 后立即覆写 `next.data = zero`，而未赢得 CAS 的 G2 可能恰好在执行 `val := next.data`。在 Go 内存模型下这是明确的 Data Race（`go test -race` 必报）；对多字长泛型 `T`（`string`、`[]byte`、`interface{}`、结构体），可能读取到半清零的损坏接口/切片头。
  2. **多消费者 `PopWait()` 唤醒丢失（永久挂起）**：当 2 个消费者阻塞在 `PopWait()` 上，生产者连续 `Push` 2 个元素但第 2 个信号因 `q.sema`（缓冲 1）已满被丢弃；消费者 1 被唤醒后只 `Pop` 了第 1 个元素就返回去处理耗时业务，消费者 2 仍阻塞在 `<-q.sema` 上，第 2 个元素滞留在队列中**直到下次恰好又有新 `Push` 或永久饥饿**。
- **代码级修复方案**：
  1. **消除 `Pop()` Data Race**：不在 `Pop()` 中覆盖 `next.data`（而是在 `CAS` 成功后，仅当 `head` 节点完全脱离链表且不再有读取——实际上 `head` 的 `data` 字段在成为哨兵前已被读完，因此**清空的是被替换掉的旧哨兵 `head` 或将 `data` 存为 `atomic.Pointer[T]`**；更简洁的做法是节点内 `data` 使用 `atomic.Pointer[T]`，`CAS` 成功后用 `next.data.Swap(nil)` 原子取出并置空，0 竞态且辅助 GC）：
  ```go
  type pnAtomicNode[T any] struct {
      data atomic.Pointer[T]
      next atomic.Pointer[pnAtomicNode[T]]
  }
  // Pop() CAS 成功后：
  if q.head.CompareAndSwap(head, next) {
      ptr := next.data.Swap(nil) // 仅赢家执行一次，其他失败协程根本不读 data
      q.size.Add(-1)
      return *ptr, true
  }
  ```
  2. **修复 `PopWait()` 唤醒丢失**：在 `PopWait()` 收到 `<-q.sema` 且成功 `Pop()` 后，若 `q.size.Load() > 0`，立即非阻塞补发一次 `q.sema <- struct{}{}` 接力唤醒下一个等待的消费者（或改用 `sync.Cond` / 带容量缓冲的原生 Go `chan T`）。
- **验证方式**：
  编写 `core/pnlibs/pnatomicqueue_test.go`：起 4 个生产者 + 4 个 `PopWait()` 消费者（`T = string`），分别验证：（1）`go test -race -count=20 ./core/pnlibs` 零竞态；（2）2 生产者突发推送 2 条后停止，2 个慢消费者在 1 秒内全部拿到对应消息无饥饿超时。

---

#### `[STB-13]` `[P1]` WebSocket `/ws` 协程与连接脱离优雅停机、无缓冲通道队头阻塞、无消息大小限制及重连删键竞态

- **精确位置**：`syscore/PnWebSocket/PnWsChat.go:46-48, 118-125, 169-185, 215-219, 361-389`
- **关键代码**：
  ```go
  // syscore/PnWebSocket/PnWsChat.go:46-48
  register:   make(chan *websocket.Conn), // 无缓冲
  broadcast:  make(chan string),          // 无缓冲
  unregister: make(chan *websocket.Conn), // 无缓冲

  // syscore/PnWebSocket/PnWsChat.go:118-125
  if err := cli.Conn.WriteMessage(websocket.TextMessage, []byte(message)); err != nil { // 无写超时，且在 runHub 单协程同步阻塞
      log.Println("write error:", err)
      cli.Conn.WriteMessage(websocket.CloseMessage, []byte{})
      cli.Conn.Close()
      go func() {
          c.clients.Delete(cli.Key) // 异步删除竞态：可能误删同 Key 的新重连客户端！
      }()
  }
  ```
- **触发条件与影响路径**：
  1. **无优雅停机与 Goroutine 永久泄漏**：`go c.runHub()` 无退出信号；`gofiber/contrib/v3/websocket` 会开启 `server.KeepHijackedConns = true`（已核验 `websocket.go:118`），因此 `app.Shutdown()` **既不关闭已升级的 `/ws` 连接也不等待它们退出**，停机时所有 `/ws` 读协程与 `runHub()` 全部强行残留至进程退出。
  2. **队头阻塞与级联死锁**：`runHub()` 在单协程中向全部客户端同步执行无 `WriteDeadline` 的 `WriteMessage`；只要有 1 个客户端网络半开/卡死导致 TCP 写缓冲满，`runHub()` 永久阻塞，随后所有新连接 `c.register <- con`、断开 `c.unregister <- con` 和消息 `c.broadcast <- ...` 全部在无缓冲通道上永久挂起，大量泄漏协程。
  3. **无读消息大小限制与心跳保活**：未调用 `con.SetReadLimit(...)`、`SetReadDeadline` 及 Ping/Pong 机制，单个客户端发送超大文本帧即可耗尽内存；半开死连接永不回收。
  4. **同 Key 覆盖泄漏与异步删除竞态**：`sKey = fmt.Sprintf("%s%d", tokenList.UserId, tokenList.Id)`。同账号多标签页打开或顶替登录（`ON CONFLICT DO UPDATE` 沿用同一行 `id`）时 `sKey` 完全相同：新连接覆盖旧连接却未关闭旧连接；旧连接断开时 `c.UnReg(sKey)` 或 `go c.clients.Delete(cli.Key)` 会把**当前活跃的新连接从在线表中误删**！
  5. **导出 `WsSendMsg` 并发写 `websocket.Conn` 非线程安全**：`fasthttp/websocket` 禁止并发 `WriteMessage`，而 `WsSendMsg` 是导出方法且无单连接写锁/写队列，若外部业务调用即发生 Data Race 与帧损坏。
- **代码级修复方案**：
  采用标准的「Hub + 每连接独立有界写队列（`send chan []byte`）+ 独立写协程 + `Tasks.Go` 托管」架构：
  - 每个连接设 `con.SetReadLimit(64 * 1024)`、读超时 + Ping/Pong 心跳、写超时（如 10s）；
  - `clients` 键按连接实例 `*client` 或 `(sKey, connID)` 管理，删除时比对指针 `cur == cli`，杜绝误删新连接；
  - `WsSendMsg` 向各 `cli.send` 非阻塞投递（满则剔除慢消费者），绝不在 Hub 协程里做网络 I/O；
  - `runHub` 经 `core.GConfig.Tasks.Go("ws-hub", ...)` 启动，监听 `Tasks.Quit()` 后主动向所有活跃连接发 `CloseGoingAway` 并关闭底层连接，再等待全部读写协程收敛。
- **验证方式**：
  启动慢读客户端（建连后不读 TCP 缓冲）同时让正常客户端持续收发与重连，运行 `go test -race` 验证正常客户端不受阻塞、慢客户端按期被剔除、触发 `Tasks.Stop()` 后所有协程归零（可用 `runtime.NumGoroutine()` 断言）。

---

#### `[STB-14]` `[P1]` `PnMQClient` 存在多处 Data Race、`Close()` 双重关闭 Panic、断连关闭协程泄漏及并发 `Push` 错乱

- **精确位置**：`core/pnamqp/pnmqclient.go:190, 228-233, 274-368, 474-506, 585-610`
- **关键代码**：
  ```go
  // core/pnamqp/pnmqclient.go:585-594
  func (client *PnMQClient) Close() error {
      if !client.GetIsReady() { // 1) 未连上时直接返回 -> handleReconnect 协程永不退出！
          return errAlreadyClosed
      }
      client.m.Lock()
      defer client.m.Unlock()
      close(client.Done) // 2) 两协程并发 Close 同时过 GetIsReady() -> 第二次 close(Done) 致命 Panic！
  ```
  ```go
  // core/pnamqp/pnmqclient.go:350, 361, 364, 495, 230
  case <-client.notifyConnClose: // 无锁读，与 changeConnection 持锁写存在 Data Race
  case <-client.notifyChanClose: // 无锁读，与 changeChannel 持锁写存在 Data Race
  case confirm := <-client.notifyConfirm: // 无锁读，且多并发 Push 争抢同一个 confirm 通道！
  ```
- **触发条件与影响路径**：
  1. **并发 `Close()` 致命 Panic**：`GetIsReady()` 判断在加锁前执行，两协程并发关闭或重连间隙关闭会触发 `panic: close of closed channel`。
  2. **断连状态下无法关闭（协程与连接永久泄漏）**：RabbitMQ 不可达时 `isReady` 恒为 0，此时调用 `Close()` 仅返回 `errAlreadyClosed` 而不关闭 `Done`，`NewPnMQClient:190` 起的裸协程 `go client.handleReconnect(addr)`（既无 `recover()` 也不受 `Tasks` 管控）将永久重连空转直到进程结束。
  3. **多处 Data Race**：`handleReInit`、`Push`、`consumeMessages` 无锁读取由 `changeConnection`/`changeChannel` 持锁替换的 `notifyConnClose`、`notifyChanClose`、`notifyConfirm`、`Channel`。
  4. **并发 `Push()` 确认错乱与 Timer 泄漏**：RabbitMQ Confirm 模式下单个 `amqp.Channel` 不允许并发 `Push` 无序争抢同一 `notifyConfirm`（A 请求会错收 B 请求的 Ack/Nack）；且循环内 `<-time.After(pushTimeout)`（第 501 行）及 `handleReconnect` 中 `time.After`（第 289、301、353 行）在非自然到期分支会留存未触发 Timer。
- **代码级修复方案**：
  1. 用 `sync.Once` 保护 `close(client.Done)` 并移除 `Close()` 入口对 `GetIsReady()` 的前置拦截；同时用 `sync.WaitGroup` 等待 `handleReconnect` 退出（或经 `core.GConfig.Tasks.Go` 托管），确保断连期间创建的连接在 `Done` 关闭后也能立即 `conn.Close()`。
  2. 所有读取 `Connection`/`Channel`/`notify*` 字段处均通过 `client.m.RLock()` 取局部快照再进入 `select`。
  3. 对 `Push()` 串行化发布与确认（`PublishWithDeferredConfirmWithContext` 并 `WaitContext`），并在 `select` 中补齐 `case <-client.Done:`，将循环内 `time.After` 改为可复用的 `time.NewTimer`。
- **验证方式**：
  针对不可达端口构造 `NewPnMQClient`，并发调用 2 次 `Close()` 并配合 `go test -race ./core/pnamqp` 验证不 Panic、无 Data Race、且 `handleReconnect` 协程在 100ms 内退出。

---

#### `[STB-15]` `[P1]` 底层工具库多处崩溃与内存/连接池隐患（`UnGZipBytes`、`ParseParamSquareBrackets`、`httputil`、`pncaller`）

- **精确位置**：
  - `core/util/util.go:138-150`（`UnGZipBytes`，被 `httputil.go:97, 140` 直接调用）
  - `core/util/util.go:197-199`（`UnsafeString`）、`core/util/util.go:201-224`（`ParseParamSquareBrackets`）、`core/util/util.go:75-121`（`StructToMap`/`MapToStruct`）
  - `core/util/httputil.go:31-46, 70-76, 90, 133`
  - `core/pnlibs/pncaller.go:53-58, 100-102`
- **关键代码**：
  ```go
  // core/util/util.go:138-150
  func UnGZipBytes(data []byte) []byte {
      var out bytes.Buffer
      var in bytes.Buffer
      in.Write(data)
      r, _ := gzip.NewReader(&in) // 1) 忽略 err：畸形 gzip 返回 r == nil
      r.Close()                   // 2) r == nil 时直接 Panic！且在 io.Copy 前关闭 Reader
      io.Copy(&out, r)            // 3) 无解压大小上限：10KB Gzip 炸弹可瞬间解压数 GB 致 OOM
      return out.Bytes()
  }

  // core/util/util.go:206-212
  for i, b := range kbytes {
      if b == '[' && kbytes[i+1] != ']' { // 末尾为 '[' 时 kbytes[i+1] 直接越界 Panic！
  ```
  ```go
  // core/util/httputil.go:34-41, 90, 133
  idx := 1 // 注释写重试三次，实际 idx-- 后首次即为 0，零重试；且 DialTimeout 为 180s（6倍于 DoTimeout 30s）
  ...
  httpclientobject.CloseIdleConnections() // 每次请求结束清空全局客户端空闲连接池，彻底破坏长连接复用！
  ```
- **触发条件与影响路径**：
  1. `PnHttpGet`/`PnHttpPost` 收到上游带 `Content-Encoding: gzip` 的损坏响应体时调用 `UnGZipBytes` 必然触发 nil 解引用 Panic；收到恶意高压缩比 Gzip 炸弹则无限解压致 OOM；同时 `httpclientobject` 未配置 `MaxResponseBodySize`，上游返回超大响应体亦直接 OOM。
  2. `PnHttpPost` 第 70-76 行重复遍历 `ReqHeaders` 两次（先 `Add` 再 `Set`）；且每次请求调用 `httpclientobject.CloseIdleConnections()` 会撕毁其他并发协程复用的长连接，引发高并发下的 `TIME_WAIT` 端口耗尽。
  3. `ParseParamSquareBrackets("a[")` 直接 slice index out of range Panic；`pncaller.go:53-57` 忽略 `runtime.Callers` 返回深度 `n` 导致 `runtime.FuncForPC(0).Name()` 必然 nil Panic；`UnsafeString` 采用已被 Go 1.20+ 淘汰的 `*(*string)(unsafe.Pointer(&b))` 非规范强转（且无长度校验）；`MapToStruct` 遇到 map 中 `nil` 值时 `reflect.ValueOf(nil).Type()` Panic。
- **代码级修复方案**：
  ```go
  // core/util/util.go — 安全版 UnGZipBytes（带错误返回与 32MB 解压上限）
  const maxGunzipBytes = 32 << 20

  func UnGZipBytes(data []byte) ([]byte, error) {
      r, err := gzip.NewReader(bytes.NewReader(data))
      if err != nil {
          return nil, err
      }
      defer r.Close()
      limited := io.LimitReader(r, maxGunzipBytes+1)
      out, err := io.ReadAll(limited)
      if err != nil {
          return nil, err
      }
      if int64(len(out)) > maxGunzipBytes {
          return nil, errors.New("gzip 解压数据超过大小限制")
      }
      return out, nil
  }

  // core/util/util.go — UnsafeString 改用 Go 1.20+ 标准安全写法
  func UnsafeString(b []byte) string {
      return unsafe.String(unsafe.SliceData(b), len(b))
  }

  // core/util/util.go — ParseParamSquareBrackets 补齐边界检查
  if b == '[' && i+1 < len(kbytes) && kbytes[i+1] != ']' { ... }
  ```
  在 `core/util/httputil.go` 中：移除 `httpclientobject.CloseIdleConnections()`，将 `DialTimeout` 调为 `10 * time.Second`、设置 `MaxResponseBodySize: 10 * 1024 * 1024`、`MaxIdleConnDuration: 30 * time.Second`、删除第 70-72 行重复 `Add` 循环；在 `pncaller.go` 中使用 `n := runtime.Callers(0, pcs)` 并校验 `fn := runtime.FuncForPC(pcs[i]); fn != nil`。
- **验证方式**：
  为 `core/util` 与 `core/pnlibs` 增加单元测试：分别输入非法 gzip 数据、构造 100MB 全零高压缩 gzip 包、`"foo["`、map 含 `nil` 值、以及并发 100 次 `PnHttpGet` 验证连接复用与零 Panic。

---

#### `[STB-16]` `[P2]` `Boot()` 启动竞态死锁、监听异常不退出、退出清理硬编码全局 `GConfig` 及 Linux `SIGPIPE` 风险

- **精确位置**：`core/core.go:151-160, 177-187`、`core/listen.go:88-103`、`core/pnlibs/pnrelease.go:28-55`
- **关键代码**：
  ```go
  // core/core.go:151-160
  go func() {
      defer ln.Close()
      if err := app.Listener(ln); err != nil {
          log.Errorln("app.Listen Error:", err)
      }
  }()
  <-ln.Ready() // 若 app.Listener 在首次 Accept 前返回错误或 panic，永久死锁！
  ```
  ```go
  // core/core.go:177-187
  GConfig.PagePool.Range(...) // 误用全局变量 GConfig，而非入参 c！
  GConfig.DbPool.Clear(...)
  ```
- **触发条件与影响路径**：
  1. **启动期 `<-ln.Ready()` 死锁**：若 `app.Listener(ln)` 在进入 `Accept()` 之前发生错误或 panic，`ln.ready` 永不关闭，`Boot()` 卡死在 160 行；另外运行期若底层监听意外返回致命错误退出，HTTP 服务已死但主协程仍永远阻塞在 `ExitWatch` 中（`/livez` 不可达却进程不退出）。
  2. **清理错位与泄漏**：`Boot(c *SysConfig, ...)` 全程使用入参 `c`，唯独在退出清理（第 177、181 行）硬编码全局 `GConfig`，导致测试或多实例传入自定义 `c` 时泄漏 `c.DbPool` 并误清空全局池。
  3. **Linux `SIGPIPE` 绕过优雅退出**：`pnrelease.go:31` 仅忽略了 `SIGHUP` 未忽略 `SIGPIPE`（`core/CORE.md:443` 已有提示），在 Linux 下标准输出/错误接管道（如 `| tee`、部分容器/CI 采集器）且对端先退出时，写日志触发 `SIGPIPE` 以退出码 141 直接终止进程，跳过 `Tasks.Stop()` 与 `app.Shutdown()`。
  4. `ExitWatch` 未在退出时调用 `defer signal.Stop(quitChannel)`（重复调用时残留注册）。
- **代码级修复方案**：
  1. `app.Listener(ln)` 协程内使用 `listenErr := make(chan error, 1)`，并在退出时通知 `Boot()`：
     ```go
     listenErr := make(chan error, 1)
     go func() {
         defer ln.Close()
         listenErr <- app.Listener(ln)
     }()
     select {
     case <-ln.Ready():
     case err := <-listenErr:
         _ = pprof.stop()
         return fmt.Errorf("HTTP 服务启动失败: %w", err)
     }
     ```
  2. 将 `core/core.go:177, 181` 的 `GConfig` 改为 `c.PagePool` 与 `c.DbPool`。
  3. 经维护者确认后，在非 Windows 平台的 `ExitWatch` 中补充 `signal.Ignore(syscall.SIGPIPE)` 与 `defer signal.Stop(quitChannel)`（注意：改动退出信号前须按 `AGENTS.md` 红线 1 先征得维护者同意）。
- **验证方式**：
  使用自定义 `*core.SysConfig` 单元测试 `Boot()` 启动失败分支与正常退出分支，验证 `c.DbPool` 被正确关闭且不触碰全局 `GConfig`；在 WSL Linux 下使用管道测试确认 `SIGPIPE` 行为。

---

#### `[STB-17]` `[P2]` 基础并发组件 Data Race、值拷贝锁、`Clear()` 计数错乱与持锁执行 DB I/O

- **精确位置**：
  - `core/pnlibs/pnidgenerator.go:95, 185, 223, 257-274`（`NewPnIDGenerator`、`Generate`、`GetStats`）
  - `core/pnlibs/pnobjects.go:96-127`（`Range`、`Clear`）
  - `syscore/utils/utils_db.go:27-35`（`Mapper` / `NewMapper`）
  - `syscore/utils/mgr_funcs.go:407-434`（`LoadSysConfig`）
- **关键代码**：
  ```go
  // core/pnlibs/pnidgenerator.go:185 & 269-271
  atomic.AddInt64(&g.metrics.GeneratedCount, 1) // 写：无锁原子操作
  ...
  func (g *PnIDGenerator) GetStats() map[string]any {
      g.mu.RLock()
      defer g.mu.RUnlock()
      return map[string]any{
          "generated_count":      g.metrics.GeneratedCount,     // 读：非原子读 -> DATA RACE！
          "clock_backward_count": g.metrics.ClockBackwardCount, // 读：非原子读 -> DATA RACE！
  ```
  ```go
  // syscore/utils/utils_db.go:27-35
  type Mapper struct {
      cache pnlibs.PnObjects[cacheKey, *structMeta] // 值类型嵌入含 32 把 sync.RWMutex 与 atomic.Int64 的结构体
  }
  func NewMapper() *Mapper {
      return &Mapper{
          cache: *pnlibs.NewPnObjects[cacheKey, *structMeta](cacheKeyHash), // go vet copylocks 违规！
      }
  }
  ```
  ```go
  // core/pnlibs/pnobjects.go:112-127
  func (p *PnObjects[K, V]) Clear(fn func(V) error) {
      for i := range p.shards { ... delete(s.objs, k) ... }
      p.size.Store(0) // 覆盖并发 Store 进已完成分片的新元素计数 -> Size() 漂移甚至变负
  }
  ```
- **触发条件与影响路径**：
  1. 监控接口或定时巡检在并发生成雪花 ID 期间调用 `IdGen.GetStats()`，立刻触发 Go Data Race；同时 `NewPnIDGenerator:95` 无锁改写全局 `sf.Epoch`；另已核验 `bwmarrin/snowflake@v0.3.0/snowflake.go:135-162`，`node.Generate()` 不返回错误，文件内 `isClockBackwardError` 与 `handleClockBackward` 为死代码（`time.After` 位于死代码分支中）。
  2. `utils_db.Mapper` 值拷贝 `PnObjects` 违反 `go vet copylocks`（因 `.golangci.yml` 排除了 `syscore/utils/` 才未被检出）。
  3. `PnObjects.Clear` 末尾 `p.size.Store(0)` 会丢失清除期间并发写入前序分片的计数，随后 `Delete` 会令 `Size()` 变为负数；`Range` 与 `Clear` 在持分片锁期间执行外部回调，若回调操作同一 `PnObjects` 则直接同分片自死锁（`LoadSysConfig:422` 注释已不得不绕开该陷阱）。
  4. `LoadSysConfig`（`mgr_funcs.go:412-418`）持有全局 `sysConfigLoad.Lock()` 期间执行同步数据库全表查询 `GetSysConfig(db, confs)`，一旦数据库慢或卡住，所有并发重载请求阻塞在锁上。
- **代码级修复方案**：
  1. `GetStats()` 中改用 `atomic.LoadInt64(&g.metrics.GeneratedCount)`、`atomic.LoadInt64(&g.metrics.ErrorCount)`、`atomic.LoadInt64(&g.metrics.ClockBackwardCount)`。
  2. `utils_db.Mapper` 改为持有指针 `cache *pnlibs.PnObjects[cacheKey, *structMeta]`。
  3. `PnObjects.Clear()` 在每个分片锁内统计本次删除条数 `n := int64(len(s.objs))`，使用 `clear(s.objs)`（或遍历后清空）并执行 `p.size.Add(-n)`，而非末尾粗暴 `p.size.Store(0)`；`fn` 回调宜在拷贝当前分片值切片并释放分片锁后执行，避免持锁回调死锁及持锁做关闭 DB 等 I/O。
- **验证方式**：
  运行 `go vet ./syscore/utils` 验证 `copylocks` 清零；编写并发单测（`Generate` + `GetStats`、`Store` + `Clear`）并以 `go test -race` 跑 20 轮验证零竞态、最终 `Size()` 与实际元素数严格相等。

---

#### `[STB-18]` `[P2]` 日志模块跨天新建 `lumberjack` 协程持续泄漏、持锁同步写盘及 `WithPnContext` 每请求读 `viper`

- **精确位置**：
  - `core/pnlogrus/pnlogrus.go:38-45`（`sugar` 无同步赋值）
  - `core/pnlogrus/pnlogrus.go:131-172`（`dayFile.write` 跨天重建 `lumberjack.Logger`、持锁磁盘 I/O、裸协程 `go removeExpired`）
  - `core/pncontext/pncontext.go:163-183`（`WithPnContext` 每请求调用 `core.GConfig.Conf.GetStringMap("dbs")`）
- **关键代码与依赖库源码证据**：
  ```go
  // core/pnlogrus/pnlogrus.go:150-171
  func (f *dayFile) write(now time.Time, p []byte) (int, error) {
      f.mu.Lock()
      defer f.mu.Unlock()
      y, m, d := now.Date()
      if day := y*10000 + int(m)*100 + d; day != f.day {
          if f.out != nil {
              f.out.Close() // 注意：lumberjack.v2 Close() 不会关闭 millCh！
              go removeExpired(f.logDir, f.keepDays, now) // 裸协程，退出时不等
          }
          ...
          f.out = &lumberjack.Logger{..., Compress: true}
      }
      return f.out.Write(p) // 持互斥锁执行同步磁盘写入/轮转
  }
  ```
  经核验 `lumberjack.v2@v2.2.1/lumberjack.go:378-396`：`l.mill()` 经 `sync.Once` 启动 `go l.millRun()` 永久阻塞在 `for range l.millCh`，而 `l.Close()` 从不关闭 `l.millCh`。因此服务长期运行中**凡发生过超过 100MB 轮转的每一天都会永久泄漏 1 个 goroutine**，且停机时既不关闭当前 `logFile.out` 也不等待后台 gzip 压缩完成（停机瞬间可能产生残缺 `.gz` 包）。
  另看 `core/pncontext/pncontext.go:167`：
  ```go
  dbs := core.GConfig.Conf.GetStringMap("dbs") // 每个业务 HTTP 请求都全量解析并分配一份 map！
  ```
- **触发条件与影响路径**：
  1. 高吞吐长期运行服务（持续数月且日日志 >100MB）持续缓慢泄漏 `lumberjack` 协程；高并发下每条访问日志竞争 `dayFile.mu` 并持锁执行同步磁盘写入，磁盘抖动时会直接放大全站 P99 延迟。
  2. `InitZapLog` 为导出函数但无锁重写包级指针 `sugar`，若启动后误调即产生全站 Data Race。
  3. `WithPnContext` 每次请求都调用 `viper.GetStringMap("dbs")`（`viper` 实例非并发写安全且高频构造临时 map），既浪费分配又会在测试环境 `GConfig.Conf == nil` 时直接 nil Panic；而实际上直接调用 `core.GConfig.GetDBByName("db1")` / `GetDBByName("db2")` 即可（`DbPool` 本身已是 32 分片并发安全 map）。
- **代码级修复方案**：
  1. `core/pncontext/pncontext.go:163-183` 直接查 `core.GConfig.GetDBByName("db1")` 与 `GetDBByName("db2")`（`db2` 未配置时忽略），消除每请求访问 `viper` 与 map 分配：
     ```go
     LDB1, err := core.GConfig.GetMainDB()
     if err != nil {
         return nil, err
     }
     LDB2, _ := core.GConfig.GetDBByName("db2") // db2 为可选库
     ```
  2. `pnlogrus` 中：`sugar` 改用 `atomic.Pointer[zap.SugaredLogger]`；对高并发场景可考虑引入 `zapcore.BufferedWriteSyncer` 并在优雅退出末步调用 `Sync()` + 关闭 `logFile.out`；对于 `lumberjack.v2` 跨天协程累积，可评估升级至支持关闭后台协程的轮转实现或自维护轻量按天+大小切分器。
- **验证方式**：
  对 `WithPnContext` 跑 `go test -bench` 对比每请求内存分配次数，验证 `Conf == nil` 仅配 `DbPool` 时正常工作；验证 `InitZapLog` 并发调用在 `-race` 下无告警。

---

#### `[STB-19]` `[P3]` 边界防御与辅助工具健壮性缺陷汇总

- **精确位置与具体问题**：
  1. `core/pntask/manager.go:313-317`（`fireDue`）：当某任务本轮执行完后 `t.next = t.sched.next(now)` 返回零值 `time.Time{}`（未来 5 年无下一次触发）时，紧接着第 315 行 `t.next.Sub(now)` 得到极大负值，令 `wait < 0` 触发一次多余的立即唤醒（应在 `if !t.next.IsZero()` 内计算 `d`）。
  2. `core/pnpartmgr/pnpartmgr.go:28-48, 697`：`NewPnPartitionManager(nil)` 未判空；`RunScheduledTask` 未校验 `interval <= 0`，传入 `<= 0` 时 `time.NewTicker(interval)` 直接 Panic。
  3. `core/pnlibs/pnobjectsEx.go:27, 36, 43`：若泛型 `V` 为具体类型或非空接口且调用方存入 `nil`，`value.(V)` 触发 Panic；应使用 `v, _ := value.(V)` 或泛型约束。
  4. `core/validation/validation.go:20-34`（`ValidateStruct`）：未做 ok 断言 `err.(validator.ValidationErrors)`，传入 `nil` 或非结构体时直接 Panic（`InvalidValidationError`），且每次调用新建 `validator.New()`；同文件 `ValidateMap01~04` 为演示残余代码。
  5. `syscore/utils/mgr_funcs.go:170, 229-231, 259, 341-362, 373-383`：
     - `GMin` 返回 `x + y` 而非较小值；
     - `IsSlice(nil)`、`IArrToString(nil, ...)`、`CheckIsMapArray(nil)` 及 `GoValidatorMap` 内 `reflect.TypeOf(i).Kind()` 遇到 `nil` 均直接 Panic；
     - `GoValidatorMap` 每次调用都对全局 `govalidator.CustomTypeTagMap` 加写锁重复注册 2 个标签（已核验 `types.go:101-105` 含 `sync.RWMutex`，虽非 map 崩溃但为全局串行瓶颈，应挪至 `init()` 注册一次）；
     - `IdsSliceToStrV2` 传入空切片时 `s[:len(s)-1]` 越界 Panic。
  6. `syscore/utils/mgr_snowflake.go:65`：在 `Boot()` 完成前调用 `GenerateSnowFlakeId()` 会因 `core.GConfig.IdGen == nil` 触发空指针 Panic。
- **代码级修复方案**：逐项补齐 `nil` / 边界 / `ok` 断言校验；将 `GoValidatorMap` 的自定义标签注册移至 `init()`；`pntask.fireDue` 补充 `if !t.next.IsZero()` 守卫。
- **验证方式**：针对上述边界输入补充表驱动单元测试并运行 `go test -race`。

---

#### `[STB-20]` `[P3]` 竞态与稳定性自动化测试基线不足

- **精确位置**：全仓仅 `core/database`、`core/pnlogrus`、`core/pntask`、`core/validation` 4 个包存在 `*_test.go`，而 `core/` 根包、`core/pncontext`、`core/pnpartmgr`、`core/pnlibs`、`core/pnamqp`、`core/util`、`syscore/*`、`sysauth/*`、`sysmgr/*` 均无 Go 自动化单测；同时 `.golangci.yml:50-56` 将 `core/pnlibs/`、`core/pnamqp/`、`core/util/`、`syscore/utils/`、`syscore/PnWebSocket/` 全部排除在静态检查之外——本次发现的多项 P0/P1 严重缺陷（`STB-03`, `STB-10`, `STB-12`, `STB-13`, `STB-14`, `STB-15`, `STB-17`）恰好高度集中在这些被排除目录中。
- **修复与演进建议**：
  1. 在修复 `STB-01`~`STB-18` 的同时，逐模块从 `.golangci.yml` 的 `exclusions.paths` 中移除已治理目录，恢复 `errcheck`/`govet`/`rowserrcheck`/`sqlclosecheck`/`staticcheck` 守护。
  2. 将 `go test -race ./core/database ./core/pnlogrus ./core/pntask ./core/validation ./core/pnlibs ./core/util ./core/pnamqp ./syscore/... ./sysauth/... ./sysmgr/...` 纳入常规回归与 CI 门禁。
  3. 建立基于 `pprof` 的长跑稳定性压测基线（检查 `/debug/pprof/goroutine`、`/debug/pprof/heap` 在 1 小时压测 + 跨日切换 + 多次优雅重启前后无单调递增泄漏）。
