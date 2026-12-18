# PnWind 2.0 系统架构与实现文档

本目录为 **PnWind 2.0** 的权威系统架构与模块实现文档，全部内容与 Mermaid 导图严格对照当前真实源码编写并随结构变更同步维护。

> **设计哲学**：**轻量 → 易上手 → 性能强**。保留平铺直叙的 Go + 手写 SQL 风格与绝对无超时优雅退出机制，同时以 `core.App` + `Module` + 泛型扩展 + 多播事件总线 + 命名空间 SQL 迁移器 + `PnWind Vue Core` 构建面向企业中后台的可导入开发底座。

---

## 一、分册导览

| 分册 | 覆盖范围 | 适用场景 |
|---|---|---|
| **本页（总览）** | 系统全景架构图、模块单向依赖图、请求全链路与全仓工程资产索引 | 新人/AI Agent 5 分钟建立全局心智模型 |
| [01-内核与装配生命周期](01-内核与装配生命周期.md) | `main.go` 装配、`core.App` / `Module` / `RegisterExt`、`Boot` 启动与无超时优雅退出、`pnmigrate` / `cache` / `database` / `pntask` / `pnpartmgr` | 理解内核启动退出、配置优先级、并发与迁移机制 |
| [02-认证鉴权与安全链路](02-认证鉴权与安全链路.md) | 管理员/普通用户双通道隔离（`menu_class`）、双轨口令（Argon2id/bcrypt 原地升级）、LDAP/OIDC/TOTP/受信浏览器、会话吊销与 `/ws` `4001` 实时踢线、RBAC 与 `DataScope` 缓存 | 排查登录鉴权、权限越权、实时踢线与安全加固 |
| [03-系统管理模块与数据模型](03-系统管理模块与数据模型.md) | PostgreSQL 核心数据表 ER 图、`sysmgr/` 八大页面 + `sysuser/` + 工作台概览、菜单路由权限同步、Schema 分组配置中心、异步脱敏操作日志与分区表 | 开发业务页面、扩展表结构、配置菜单与系统参数 |
| [04-前端架构与二次开发扩展指南](04-前端架构与二次开发扩展指南.md) | `PnWind Vue Core` 前端启动/动态路由/401 熔断/`/ws` 守护/插槽注册中心，以及外部项目 `go get` 引入 PnWind 挂载自定义业务模块的完整扩展导图 | 二次开发新业务模块与前端页面扩展 |

> 补充参考：内核配置项与导出函数字典见 [`core/CORE.md`](../../core/CORE.md)；日常编码规矩与质量门禁见 [`AGENTS.md`](../../AGENTS.md) 与 [`project-memory/规范/`](../../project-memory/规范/开发规范与约束.md)。

---

## 二、系统整体全景架构图

```mermaid
flowchart TB
    subgraph Client["前端与接入层 (frontend/mgr-vue · PnWind Vue Core)"]
        AdminUI["管理端界面 (/mgr/ · menu_class=0)"]
        UserUI["普通用户端界面 (/mgr/ · menu_class=1)"]
        WSClient["实时会话守护 (wsSession.ts · /ws)"]
        SlotReg["前端插槽中心 (src/core/registry.ts)"]
    end

    subgraph Entry["统一装配入口 (main.go)"]
        AppAsm["core.App 装配: 配置 -> 模块 -> DB -> 迁移 -> 插件 -> 路由 -> Boot"]
    end

    subgraph Biz["业务模块层 (实现 core.Module · 互不 import)"]
        ModAuth["sysauth (管理员/用户登录退出 · 管理员个人中心)"]
        ModMgr["sysmgr (8 个系统页 · 工作台 · 菜单同步 · Schema设置 · 底座迁移源)"]
        ModUser["sysuser (普通用户个人中心 · menu_class=1)"]
        ModExt["外部业务模块 (如 examples/ext-demo/todo · 经 go get 装配)"]
    end

    subgraph SysCore["平台业务约定层 (syscore/ · 严禁反向引用 sys*)"]
        Models["syscore/models (平台共享身份/令牌/菜单/配置契约)"]
        Sess["syscore/session (Principal L1 TypedCache · Singleflight · 20s UNNEST 异步刷新)"]
        Routers["syscore/routers (每 App 独立注册 · AllowGet · LoginOnly · WithPermPrefix · act 分发)"]
        AuthMW["syscore/middleware (JWT · SessionStore 零DB热路径 · menu_cache 30s · 通道隔离)"]
        AuthSvc["syscore/service/authservice (authservice.Module · LDAP · OIDC · TOTP · 受信浏览器 · 限流守卫)"]
        Hooks["syscore/hooks (强类型多播事件总线)"]
        Settings["syscore/settings (Schema 分组配置注册中心)"]
        WSHub["syscore/PnWebSocket (单一 Hub · 订阅 hooks/ClusterSync · 踢线码 4001)"]
        LogOpt["syscore/logutils (脱敏 · 有界异步批量写审计日志)"]
        Utils["syscore/utils (ErrorHandler · 双轨口令 · RBAC · DataScope · QueryPage)"]
    end

    subgraph Core["纯基础设施内核层 (core/ · 零业务感知)"]
        AppBoot["core (App/SysConfig · Module · RegisterExt · Boot · 绝对无超时退出)"]
        PnCtx["core/pncontext + validation (PnContext · Bind · RespOK/RespErr · Tx · 无锁主库快照)"]
        DBPool["core/database (Manager · 原生 pgx/v5/pgxpool + ClickHouse · Select/Get/Tx/ExecBatch)"]
        Migrate["core/pnmigrate (db_sys_migrations · 咨询锁 · SHA-256 校验)"]
        Cache["core/cache (16 分片 MemoryStore · Singleflight · TypedCache · 可换 Redis)"]
        CSync["core/clustersync (三模式总线: LocalBus / PG LISTEN-NOTIFY / 可插拔 Redis)"]
        Tasks["core/pntask + pnpartmgr + pnlogrus + pnlibs (任务 · 分区 · 日志 · PnObjects)"]
    end

    subgraph Infra["外部存储与身份源"]
        PG[("PostgreSQL 主库 db1")]
        CH[("ClickHouse 可选库")]
        ExtIDP["LDAP / OIDC 外部身份源 (可选)"]
        Redis[("Redis 可选缓存")]
    end

    AdminUI -->|"HTTPS JSON / X-Pwd-Mode: plain"| AppAsm
    UserUI -->|"HTTPS JSON / X-Pwd-Mode: plain"| AppAsm
    WSClient -->|"Sec-WebSocket-Protocol: token"| WSHub
    SlotReg -.->|"注入卡片/命令/设置页"| AdminUI

    AppAsm --> Biz
    Biz --> SysCore
    SysCore --> Core
    ModExt -.->|"core.RegisterExt / hooks / settings"| SysCore

    DBPool --> PG
    DBPool --> CH
    Migrate --> PG
    Cache -.->|"默认进程内 / 可插拔"| Redis
    AuthSvc -.-> ExtIDP
```

---

## 三、模块单向依赖与解耦约束图

PnWind 2.0 严格执行**单向分层依赖**：下层绝不反向引用上层，独立业务模块间绝不互相 `import`，跨模块协同统一通过三大解耦通道完成。

```mermaid
flowchart LR
    Main["main.go (唯一根目录 Go 文件)"]
    subgraph Mods["业务模块层 (模块间零横向 import)"]
        SA["sysauth"]
        SM["sysmgr"]
        SU["sysuser"]
        EX["外部业务模块"]
    end
    subgraph Decouple["跨模块解耦三通道"]
        Ext["core.RegisterExt / GetExt"]
        Hook["syscore/hooks 多播总线"]
        Set["syscore/settings 配置中心"]
    end
    SC["syscore/ (平台约定与插件)"]
    CR["core/ (纯基础设施内核)"]

    Main --> SA & SM & SU & EX
    SA & SM & SU & EX --> SC
    SA & SM & SU & EX --> CR
    SC --> CR

    SA -.->|"发布/订阅"| Hook
    SM -.->|"发布/订阅"| Hook
    EX -.->|"注册/订阅"| Ext & Hook & Set
```

---

## 四、单次 HTTP 业务请求全链路概览

```mermaid
flowchart LR
    Req["HTTP 请求"] --> Proxy["L4 PROXY / L7 TrustProxy 解析真实 IP"]
    Proxy --> Health{"/livez 或 /readyz?"}
    Health -->|"是"| HealthOK["直返健康态 (不记访问日志)"]
    Health -->|"否"| BaseMW["内核中间件: recoverPanic -> securityHeaders -> requestID -> accessLog -> recoverPanic"]
    BaseMW --> PreSetup["PreSetup: compress -> 可选限流 -> 静态头 -> /ws 挂载"]
    PreSetup --> MethodChk{"HTTP 方法校验"}
    MethodChk -->|"非 AllowGet 的 GET"| M405["405 Method Not Allowed (Allow: POST)"]
    MethodChk -->|"允许"| AuthChk{"需鉴权?"}
    AuthChk -->|"公开页"| Dispatch["SysRouter 分发 Page_act / PageMain"]
    AuthChk -->|"需鉴权"| AuthMW["NewAuth(app): JWT -> SessionStore L1/L2 -> 异步 Touch -> menu_cache -> 通道隔离 -> O(1) PermMap -> 审计 defer"]
    AuthMW -->|"失败"| AuthErr["401 (-10010/-10009) 或 200 (-30001/-30002)"]
    AuthMW -->|"通过"| Dispatch
    Dispatch --> Bind["pnctx.Bind 强类型参数校验"]
    Bind --> Svc["Service: DataScope + 参数化 SQL / Tx"]
    Svc --> Resp["RespOK / RespErr / ErrorHandler 统一 JSON 出口"]
```

---

## 五、全仓源码与工程资产索引

| 目录 / 包 | 职责定位 | 关联分册 |
|---|---|---|
| `main.go` | 独立运行装配清单（配置、模块、DB、迁移 CLI、分区、插件、中间件、路由、`app.Run`） | [01](01-内核与装配生命周期.md) |
| `core/` | 应用容器 `App`/`SysConfig`、`Module` 生命周期、泛型 `Ext`、`Boot` 与绝对无超时退出、代理与基础中间件 | [01](01-内核与装配生命周期.md) · [`CORE.md`](../../core/CORE.md) |
| `core/pncontext/`、`core/validation/` | 请求上下文 `PnContext`（`Bind`/`RespOK`/`RespErr`/`Tx`/`DBContext`）与结构体标签校验 | [01](01-内核与装配生命周期.md) |
| `core/database/`、`core/pnmigrate/`、`core/cache/`、`core/clustersync/` | 多库 `Manager`（原生 `pgx/v5/pgxpool` 与独立 ClickHouse `*sql.DB`）、泛型查询/事务/管道批处理原语、命名空间 SQL 迁移器、16 分片有界缓存与 `TypedCache`、三模式集群同步总线 | [01](01-内核与装配生命周期.md) |
| `core/pntask/`、`core/pnpartmgr/`、`core/pnlogrus/`、`core/pnlibs/` | 定时与常驻任务调度、按月分区表管理、日志、并发容器 `PnObjects`/雪花 ID/`ExitWatch` | [01](01-内核与装配生命周期.md) |
| `syscore/models/`、`syscore/session/`、`arch_test.go` | 平台共享数据契约、统一只读会话缓存（有界 L1 `TypedCache` + `Singleflight` + `revokeGen` 防旧会话复活 + 20s `UNNEST` 批量刷活 + 集群吊销）与 AST 架构分层门禁 | [02](02-认证鉴权与安全链路.md) |
| `syscore/routers/`、`syscore/middleware/` | 每 App 隔离路由注册、方法白名单、`LoginOnly`/`WithPermPrefix`/`RegisteredPages`、JWT 鉴权、30s 菜单权限快照缓存（集群联动失效） | [02](02-认证鉴权与安全链路.md) |
| `syscore/service/authservice/`、`syscore/PnWebSocket/` | LDAP/OIDC 认证、TOTP、受信浏览器、双端独立限流守卫、`/ws` 单一 Hub 与 `4001` 实时踢线 | [02](02-认证鉴权与安全链路.md) |
| `syscore/hooks/`、`syscore/settings/`、`syscore/logutils/`、`syscore/utils/` | 多播事件总线、Schema 分组配置中心、单遍扫描脱敏异步批量审计日志、双轨口令（含 Argon2id 并发信号量护栏）/RBAC/`DataScope`/泛型分页 `QueryPage[T]` | [02](02-认证鉴权与安全链路.md) · [03](03-系统管理模块与数据模型.md) |
| `sysauth/`、`sysuser/`、`sysmgr/` | 三大内置业务模块（均导出标准 `Module()`，详见各分册） | [02](02-认证鉴权与安全链路.md) · [03](03-系统管理模块与数据模型.md) |
| `sql/` | `0001_create_tables.sql`、`0002_seed_data.sql`、`embed.go` 嵌入迁移源与历史存量升级脚本 `upgrade_*.sql` | [03](03-系统管理模块与数据模型.md) |
| `frontend/mgr-vue/` | 基于 Vue 3 + Element Plus 的 `PnWind Vue Core` 管理与用户双端前端 | [04](04-前端架构与二次开发扩展指南.md) |
| `examples/ext-demo/` | 外部项目直接导入 PnWind 并挂载自定义模块 `todo.Module()` 的端到端可运行范例 | [04](04-前端架构与二次开发扩展指南.md) |
