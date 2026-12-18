# AGENTS.md

本文件写给在本仓库工作的 AI agent，人也适用。动手之前先读完，再读 `project-memory/README.md`：开发规范和 agent 工作规范在那里，每条规矩都带着理由，和本文件有出入时以那里为准。

文中的"维护者"指你正在为之工作的人。在维护者自己的工作区里，就是他本人。你是外部贡献者、或者在替贡献者干活时，就是这位贡献者：在自己的分支上提交、走 pull request，测不测由他定，发 pull request 时写明测了什么、没测什么。

## 项目

PnWind：Go 中后台用户管理框架（Fiber v3 · pgx/v5/pgxpool · PostgreSQL），配套管理前端（`frontend/mgr-vue/`，基于 vue-pure-admin）。卖点排序：轻量 → 易上手 → 性能强。

现在有：内核、登录与鉴权、八个系统页面、任务管理、分区表管理和一张演示用的分区表。怎么编译、怎么跑起来、接口长什么样，见 `README.md`。

## 中心思想

这个项目给代码定的标准，每次动代码都适用：**认真，负责，严谨，简洁，高效，封装化**。

- **只做被要求的那一件事**：不顺手添类型、参数、开关或多余包装层；现有实现能用就不整段改写，照已有写法补齐。
- **加任何东西前先答三问**：现在有没有人用得上；会带来什么别的后果；Windows、Linux、macOS 上各是什么表现。
- **动手前四步防错印证（严禁无脑改代码）**：先读透现行代码与依赖库源码（默认假设既有代码有历史保护理由）→ 反向枚举被改入口的全部调用方与正常业务路径 → 推演三平台及存量/跨版本兼容边界 → 严禁静默吞错（不忽略 `err`、不漏 `rows.Err()`、前端请求配 `try/finally`），关键状态变更须回读权威态确认生效。
- **详细规范化注释与反误删门禁**：编写或修改代码必须补齐文件头职责/锁序、导出契约与复杂分支“为什么这样写、防什么竞态或回归”的中文注释；未证实原有代码或注释有误前严禁删除。
- **并发、资源与体量红线**：`core/pnlibs` 外禁用 `sync.Map`；杜绝无界缓存/队列、绕过 `core.GConfig.Tasks` 的裸后台 `go func()`、`log.Fatal` 及脱离请求取消链的 `context.Background()`；单 Go 文件 `> 1,000` 行、单函数 `> 200` 行、内联长脚本 `> 150` 行（改 `//go:embed`）、单 Vue SFC `> 1,000` 行应按职责水平拆解。

## 工程流程与质量门禁

详细执行细则见 `project-memory/规范/工程工作流与质量审查.md` 与 `project-memory/规范/开发规范与约束.md`：

1. **L0–L4 风险分级执行**：动手前按风险定级（**风险优先于行数**，涉及鉴权、RBAC、口令、并发、退出或表结构迁移一律提级至 L3–L4），按级走最小必要流程；不以省 token 牺牲正确性。
2. **代码修后只读复核（L0 外零豁免）**：交付前必须针对最终 `git diff` 逐项复核改动边界、逐句需求对齐、反向调用链零破坏、零静默吞错、资源与锁序安全、三平台与跨版本兼容、规范注释完整性及文档实时同步。
3. **结构与契约变更同提交同步文档**：凡增删改包/模块/路由/扩展契约/数据表/升级脚本/配置项或前端公共原语，必须在同一提交内同步更新 `docs/architecture/`、`AGENTS.md`、`core/CORE.md`、`README.md` 与 `project-memory/`。
4. **模块单向边界（AST 自动化测试门禁）**：根目录非测试 Go 文件仅保留 `main.go`（辅以架构门禁测试 `arch_test.go`）；`core/` 严禁反向依赖 `syscore/`，`syscore/` 严禁反向依赖页面业务包（共享模型契约统一沉至 `syscore/models/`），独立业务模块间严禁互相 `import`（跨模块解耦统一经 `core.RegisterExt` / `syscore/hooks` / `syscore/settings`）。
5. **叫停无条件立即停一切**：维护者发出“停 / 停止”指令时，立即中止当前动作并逐个终止确认全部后台子代理、工作流与测试进程，此后不再执行任何编译、改文件或提交，仅汇报现状。
6. **常态化质量审查口令**：收到 **`全仓代码质量审查`**、**`代码质量审查 <模块>`** 或 **`提交前增量快检`** 时，先只读六维审查并全仓反查调用链去误报，按 `Batch 1 零风险止血 / Batch 2 拍板清理 / Batch 3 渐进模块化` 交维护者拍板后再分批落地。

## 目录

| 路径 | 内容 |
|---|---|
| `main.go` | 装配清单：读配置、连数据库、加载系统参数、检查分区、挂中间件和路由、启动 |
| `core/` | 内核，只做基础设施。文件结构、`Boot` 的启动流程、配置、连接池、任务管理、日志等都写在 `core/CORE.md` 里；**动了内核，这份文档跟着改** |
| `core/pncontext/` | 请求上下文 `PnContext`：`Bind`、`RespOK`、`RespErr`、`Tx`/`TxOptions`、`Pool`、`DBByName`/`ClickHouseByName`，业务错误 `NewError` |
| `core/validation/` | 请求参数的解析和校验，`pnctx.Bind` 用的就是它 |
| `core/database/` | 原生数据库访问层：`Manager` 多库管理（PostgreSQL 原生 `pgx/v5/pgxpool` + 独立 ClickHouse `*sql.DB`）、`Querier`/`Batcher`/`DB` 接口、泛型 `Select`/`Get`/`GetScalar`/`Tx`/`ReadTx`/`ExecBatch` 及 PG 原生切片数组/错误归类 |
| `core/cache/` | 16 分片有界内存键值缓存（`Store`/`AtomicPopStore`/`MemoryStore`）、`Singleflight` 防击穿与零拷贝泛型缓存 `TypedCache[K, V]`（多活可经 `app.SetCache` 替换为 Redis） |
| `core/clustersync/` | 三模式跨实例轻量广播总线（默认单机 `LocalBus` / 配置 `ClusterSync="pg"` 启用 PG 原生 `LISTEN/NOTIFY` / 可经 `app.SetClusterSync` 注入 Redis Pub/Sub） |
| `core/pnlogrus/` | 日志：`log.Println`、`log.Errorf` 这一套函数，基于 `zap.AtomicLevel` 支持运行期动态调级（`SetLevel`/`SetLevelString`/`Debug`） |
| `core/pntask/` | 任务管理：定时任务和常驻的后台协程 |
| `core/pnpartmgr/` | 按月 RANGE 分区表管理（按职责拆分为 `manager.go`/`ident.go`/`ddl.go`/`retention.go`/`inspect.go`） |
| `core/pnmigrate/` | 命名空间 SQL 迁移引擎（`db_sys_migrations`、PG 咨询锁、SHA-256 校验和、`Status`/`Up`/`Baseline`） |
| `core/pnlibs/` | 通用库：并发 map `PnObjects`、雪花 ID、`ExitWatch` 等 |
| `syscore/models/` | 平台级共享身份、令牌、菜单与配置数据契约（彻底阻断 `syscore -> sys*` 反向依赖，配合根级 `arch_test.go` AST 门禁） |
| `syscore/session/` | 统一会话认证存储（`Principal` 只读缓存 + 16 分片有界 `TypedCache` L1 + `Singleflight` + `revokeGen` 代际防旧会话复活 + 可选外部 L2 + 20s 批量 `UNNEST` 异步活跃时间刷新器 + 集群即时吊销广播） |
| `syscore/routers/` | 页面注册（`RegisterController`、`WithPermPrefix`、`LoginOnly`、`AuditActs`、`RegisteredPages`、按 `core.App` 隔离路由索引）、路由安装、act 分发 |
| `syscore/hooks/` | 平台级强类型多播事件总线（登录前后、会话吊销、用户/角色/配置变更） |
| `syscore/settings/` | Schema 化分组系统配置注册中心（`Registry`/`Default`/`GroupSpec`/`FieldSpec`，支持业务模块动态注册配置分组） |
| `syscore/middleware/` | 登录校验（`NewAuth(app)` 接入 `syscore/session` 零 DB 热路径鉴权，支持 `JwtPreviousSecret` 双密钥无感轮换）、30s 菜单权限快照与集群同步、操作日志审计入口（`auth_jwt.go`） |
| `syscore/logutils/` | 操作日志入库（脱敏 + 有界异步 `pgx.Batch` 批写 + `Stats()` 运行期队列指标快照） |
| `syscore/utils/` | 响应码（`mgr_define.go`）、统一的错误出口（`ErrorHandler`）、双轨 Argon2id/bcrypt 口令引擎（`password.go`，内置全局 `[2, 8]` 有界并发信号量防高并发 OOM）、部门数据权限与子树缓存（`datascope.go`，命中内联 `DeptID` 免查库）、泛型分页助手 `QueryPage[T]`、页面常用的助手函数 |
| `syscore/PnWebSocket/` | WebSocket（`/ws`，拆分为 `hub.go`/`client.go`/`handler.go`，`UseWebSocketForApp` 仅限管理员 `user_type=1` 接入，登录广播至多 2 次序列化，经 `hooks.OnSessionRevoked` 与集群总线同步踢线，关闭码 `4001`） |
| `syscore/service/authservice/` | 登录增强核心与 `authservice.Module()`：LDAP/OIDC 外部认证、TOTP 两步验证（支持 `DataEncKey` AES-256-GCM 静态信封加密）、受信浏览器登记与过期清理、基于泛型 `dualLRU[V]` 的管理员与用户登录/改密独立限流、异步日志与会话活跃刷写托管及普通用户登录核对（`CheckLogin` / `CheckLoginWithMode`） |
| `sysauth/` | 管理员登录/退出（本地/LDAP/OIDC/TOTP/受信浏览器）、管理员个人中心（`/sysauth/profile`）、普通用户登录（`/sysuser/auth`），导出 `Module()` |
| `sysuser/` | 普通用户端页面（用户个人中心 `/sysuser/myprofile`，`menu_class = 1`），导出 `Module()` |
| `sysmgr/` | 八个系统页面（系统管理侧栏含基础设置、纯 Tab 容器「账号与权限」[管理员管理/角色管理/部门管理/在线用户]、菜单管理；角色仅超管删除、菜单权限扫描同步 `syncpreview`/`syncapply`、基础设置 Schema 分组接口 `schemaget`/`schemasave`）与通道隔离工作台概览（`/sysmgr/dashboard/overview`），导出 `Module()`（附带底座 SQL 迁移源） |
| `sql/` | `0001_create_tables.sql` 建表，`0002_seed_data.sql` 初始数据，`embed.go` 嵌入迁移源，`upgrade_<日期>_<表名>.sql` 升级脚本 |
| `docs/architecture/` | 系统整体架构实现文档与 Mermaid 链路/时序/ER 导图（`README.md` 及 `01`–`04` 分册）；**改结构与契约同提交同步更新** |
| `examples/ext-demo/` | 外部业务项目直接 `go get` 引入 PnWind 挂载自定义 `Module()` 的完整示例 |
| `conf/` | 配置文件 `dbconfig.json`。运行时用的那一份里有数据库口令和签名密钥：内容不要输出，不要复制到别处 |
| `views/` | 模板目录 |
| `frontend/mgr-vue/` | 管理前端（基于 vue-pure-admin，沉淀 `PnWind Vue Core` 原语：`src/core/registry.ts` 插槽注册中心、`PnAuthBtn`、`PnFilterBar`、`PnCrudPage`、`PnCommandPalette` `Ctrl+K`，以及 `menu_type=4` Tab 菜单标准嵌套子路径路由 `/<container>/<slug>`） |
| `project-memory/` | 开发规范和 agent 工作规范，入口 `project-memory/README.md` |
| `_bin/` | 编译产物和运行目录，不进仓库。服务进到这里启动 |

内核只做基础设施，业务的约定放 `syscore/`。往 `core/` 里加代码之前先问：它是不是在拆地址、取 act、判断登录、算权限、碰具体的表？是就不属于内核。新增代码放进已有的对应目录，不另起一层。

## 命令

在仓库根目录执行：

| 命令 | 作用 |
|---|---|
| `build_win.cmd` | 编译成 `_bin\PnWind.exe`。先停掉正在跑的服务 |
| `build_linux.cmd` | 在 Windows 上交叉编译出 Linux 用的 `_bin\PnWind` |
| `go build ./...` | 只检查编不编得过。交出去之前三个系统都要过：`GOOS` 设成 `windows`、`linux`、`darwin` 各编一遍（加 `CGO_ENABLED=0`） |
| `gofmt -l <改过的文件>` | 检查格式，应当没有输出 |
| `go vet <改过的包>` | 静态检查，连测试文件一起 |
| `go test ./...` | 全量单元测试（25 个测试包，含 `arch_test.go` 架构门禁）。连数据库的要设 `PNWIND_TEST_DSN`，没设时自动跳过 |
| `pnpm install`、`pnpm build`（在 `frontend/mgr-vue/` 里） | 构建前端，产物在 `frontend/mgr-vue/dist/mgr`，复制成 `_bin/public/mgr`（访问地址 `/mgr/`） |
| `pnpm dev`（在 `frontend/mgr-vue/` 里） | 前端开发服务器，8848 端口，`/web` 开头的请求转给 `http://127.0.0.1:9001` |

需要 Go 1.26.12 及以上。

静态检查另有 golangci-lint，配置是仓库根目录的 `.golangci.yml`。不用安装，直接从源码运行（第一次要下载、构建，之后走缓存）：`go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...`。不在检查范围里的仅有一处：项目自带的通用库 `core/pnlibs/`（`core/util/` 与 `syscore/utils/` 均已纳入全仓门禁）。

要起服务做测试时，用自己的端口和运行目录，不占 9001；收尾只结束自己启动的那个进程，不按名字结束。

## 写一个页面

照 `sysmgr/` 里部门管理的三个文件写（`sysdept_controller.go`、`sysdept_service.go`、`models/sysdept_model.go`），再在 `sysmgr/00_registercontroller.go` 里加一段。

- **结构体**（`sysmgr/models/<页面>_model.go`）：和表对应的结构体带 `db`、`json` 标签，接口里的字段名和列名一样。表单结构体另外带校验用的标签：`validate`（规则，写法见 go-playground/validator）、`label`（字段的中文名，校验不通过时用它生成提示）、`trim:"true"`（先去掉首尾空白再校验）、`default`（没传时的默认值）、`msg`（直接指定提示）。
- **服务**（`<页面>_service.go`）：结构体内嵌 `pageservice.PageService`（页面服务的基类，在 `core/pageservice`；`core/service` 是服务插件的接口，不是它），方法的第一个参数是 `pnctx *pncontext.PnContext`，用 `pnctx.DB`（生产环境恒为 `*pgxpool.Pool`）配合 `database.Select[T]` / `database.Get[T]` / `database.GetScalar[T]` 查库；高并发批处理与导入可直接调用 `database.ExecBatch`（`pgx.Batch`）或 `pnctx.Pool()` / `CopyFrom`。SQL 手写，值一律走参数（位置参数 `$1` 或原生命名参数 `@name` + `pgx.NamedArgs`，批量条件用 `ANY($1)` + `database.Array(...)`，动态表名/列名必须过 `utils.QuoteIdent`，手写 `WHERE` 含 `OR` 条件时必须显式加外层括号防止数据权限条件短路）；`LIKE` 的值先过 `utils.EscapeLikeParam`；标准分页可直接调用泛型 `utils.QueryPage[T]`。需要部门数据隔离时调用 `utils.ResolveAdminScope`（非事务查询走 `core/cache` 部门子树缓存，`pgx.Tx` 事务内实时查库；修改部门后须调用 `utils.InvalidateDeptScopeCache`）+ `utils.ScopeDeptClause` / `utils.CheckDeptInScope`，严禁信任前端传入的部门/租户标识。口令存储一律走 `utils.HashPasswordForMode` / `utils.VerifyPasswordForMode`（`plain` 模式 Argon2id，兼容 `md5x3` 模式 bcrypt 并支持登录原地升级与拒降级）。要事务用 `pnctx.Tx(func(tx pgx.Tx) error { ... })`，查无记录用 `database.IsNoRows(err)`。违反唯一约束的错误过 `utils.DupErr(err, map[约束名]提示)`，前端看到的是说得出原因的提示（见部门管理的 `dupErr`）。
- **控制器**（`<页面>_controller.go`）：结构体内嵌 `controller.ControllerBase`。一个操作一个方法 `Page_<act>(pnctx *pncontext.PnContext) error`，act 是方法名去掉 `Page_` 再转成小写。方法里必须用强类型表单结构体配合 `pnctx.Bind(&表单)` 取参数并校验，严禁直接绑定 `map[string]any` 或将数据库实体结构体裸绑入库；成功 `pnctx.RespOK(数据, 提示)`，业务上不行 `pnctx.RespErr(错误码, 提示)`（错误码一律为负数，参见 `syscore/utils/mgr_define.go`）；别的错误直接 `return err`，由统一的错误出口转成响应、记日志。删除类操作（物理删除）先看 `core.GConfig.OpenDataDelete`（为 `false` 时拦截非超管，`utils.IsSuperAdmin(pnctx)` 超级管理员不受此开关限制）；角色删除（`sysrole/del`）与用户删除（`sysusers/del`）等高危操作进一步限定仅 `superadmin` 可执行。列表没有数据时返回 `[]`，不返回 `null`。
- **注册与模块化**：实现 `core.Module`（按需实现 `Initializer` / `RouteRegistrar` / `Starter` / `Stopper` / `MigrationProvider`）并通过 `app.Use(...)` 显式装配，不依赖隐式 `init()` 副作用。页面注册调用 `routers.RegisterController(app, "web", 页面地址, 控制器, opts...)`（不用登录用 `routers.RegisterPublicController`）。接口地址是 `/web<页面地址>/<act>`，**默认仅允许 POST**；确需允许 GET 的只读接口须链式调用 `.AllowGet("act名")`，非白名单 GET 返回 `405`；仅需登录免按钮配置的接口链式调用 `.LoginOnly("act名")`；不同路径若末段同名可通过 `routers.WithPermPrefix("m_custom")` 指定独立权限前缀避免启动期碰撞。控制器写了 `PageMain` 方法时，这个页面的请求全部交给它，不按 act 分。
- **权限**：每个 act 要在菜单表 `db_sys_menus` 里有一行按钮（`menu_type = 3`，`name` 是 `m_<页面地址的最后一段>:<act>`，`menu_class` 为 `0` 管理菜单或 `1` 用户菜单），没有的话登录校验回 `-30001` 未配置权限。这一行的 `loged` 为真才记操作日志。鉴权先核对 `menu_class` 与登录身份是否匹配（`user_type = 1` 管理员仅可访问 `menu_class = 0`，`user_type = 2` 普通用户仅可访问 `menu_class = 1`，超级管理员也不例外），再核对个人权限：超级管理员（`user_type = 1` 且 `user_id` 是 `superadmin` 的账号，不是角色 `r_AdminSuper`）之外的人，菜单权限里要有这个 `name`，否则回 `-30002`；菜单权限在登录时由账号的各个角色合起来，改了角色权限、改密、禁用或踢下线时会立即清理受影响账号的令牌并断开在线 WebSocket。取主菜单（`/web/sysmgr/sysset/sysmenus/getmainmenu`）、取公开系统参数（`/web/sysmgr/sysset/sysconfigs/getsysconfig`，仅返回 `sys.*`/`web.*` 白名单分组）例外，登录了就能调，参数表里仍不要放口令、密钥。主菜单只给登录者所属菜单分组内有权限的菜单：页面行或它下面某个按钮的 `name` 在菜单权限里，这个页面就给；目录要下面有给出去的菜单才给；`meta.auths` 只放有权限的按钮；`meta.roles` 按分组分别输出 `r_Admin` / `r_Users`；超级管理员在管理菜单组全给。新加的页面要在角色管理里给角色勾上，不然只有超级管理员看得到。手写 SQL 加菜单行时每一列都要给值（照 `0002` 的写法）：哪一列是 NULL，所有人的菜单都读不出来。
- **前端**：照部门管理写；通用按钮鉴权/确认、筛选栏、CRUD 页面外壳与全局命令优先复用 `frontend/mgr-vue/src/components/{PnAuthBtn,PnFilterBar,PnCrudPage,PnCommandPalette}/`，业务模块需要往工作台加卡片、往 `Ctrl+K` 加动作、往「基础设置」加自定义标签页、往「个人中心-安全设置」加安全项或放行免登录公开确认页时，通过 `frontend/mgr-vue/src/core/registry.ts`（`registerDashboardWidget`、`registerCommand`、`registerSettingTab`、`registerSecurityAction`、`registerPublicRoute`）注入而无需修改底座页面。管理端页面文件放在 `frontend/mgr-vue/src/views/sysmgr/<组>/<页面>/`（`index.vue`、`form.vue`、`utils/`），接口文件是 `frontend/mgr-vue/src/api/sysmgr/<组>/<页面>.ts`，接口地址常量加在 `frontend/mgr-vue/src/api/sysmgr/sysmgr_define.ts` 里（管理员个人中心在 `frontend/mgr-vue/src/views/sysauth/profile/`，合并了账户设置，顶部按「个人信息 / 偏好设置 / 安全设置」分标签页并附动态安全评分）；用户端页面文件放在 `frontend/mgr-vue/src/views/sysuser/<页面>/`（如 `myprofile/`，同结构 3 标签页，与管理员端完全独立），接口文件在 `frontend/mgr-vue/src/api/sysuser/`，接口地址常量加在 `frontend/mgr-vue/src/api/sysuser/sysuser_define.ts` 里；请求地址都是常量后接 `/<act>`。登录密码与管理员二次密码支持可协商双轨明文协议（`X-Pwd-Mode: plain`，服务端 Argon2id 落库并兼容存量 3 重 MD5 静默升级）。菜单表里页面那一行的 `path` 就是页面文件的位置（部门管理是 `/sysmgr/sysset/sysdept/index`，对应 `frontend/mgr-vue/src/views/sysmgr/sysset/sysdept/index.vue`）；`index.vue` 里 `defineOptions` 的 `name` 要和菜单这一行的 `name` 一样（`m_sysdept`）。管理前端构建到 `frontend/mgr-vue/dist/mgr`，部署在 `_bin/public/mgr/`，访问路径为 `/mgr/`。

## 数据库

- 表结构以 `sql/0001_create_tables.sql` 为准。改表结构要两处一起改：`0001` 改成新的样子，再加一个 `sql/upgrade_<日期>_<表名>.sql` 给已有的库用。初始数据（`0002`）改了、已有的库也要跟着改的，同样加一个升级脚本。升级脚本的写法：开头说明做什么、和别的脚本的先后、执行之前要不要停服务；整个放在一个事务里；先检查库是不是处在该升级的状态，对不上就中止、什么都不改。
- 列名用下划线分词（`user_id`、`created_at`）；时间列用带时区的类型（`timestamptz`）。
- 分区表照 `db_demo_partition` 的样子：没有自增的 `id`；第一列是单号（`bigint`，雪花 ID，由程序给）；`created_at` 记创建的时刻；另有一列日期 `created_date` 专门当分区键；主键是 `(单号, created_date)`。每个月的分区由分区管理器建，见 `core/CORE.md` 的"分区表管理"。
- PostgreSQL 底层直接使用原生 `pgx/v5/pgxpool`（配置文件 `DBDriver` 仍写 `"postgres"`，零 `database/sql` 桥接、无 `sqlx` 依赖，支持 `MinConns` 预热、`MaxConnLifetimeJitter`、`QueryExecMode` 适配 PgBouncer、`SearchPath` 与零开销可选慢 SQL 追踪；原生支持扩展协议、管道批处理 `pgx.Batch`、`CopyFrom` 与 `jsonb` 写入；空 `[]byte` 传给 jsonb 列可过 `utils.JsonbParam` 归一化为 SQL `NULL`；`text[]`/`bigint[]` 读写统一使用原生切片别名 `database.StringArray`、`database.Int64Array` 与 `database.Array(...)`）。
- 连接池同时支持 PostgreSQL 和 ClickHouse。ClickHouse 的支持必须保留。

## 日志、后台任务、启动和退出

- 日志：`import log "github.com/pony5551/PnWind/core/pnlogrus"`，用 `log.Println`、`log.Printf`、`log.Warnf`、`log.Errorf` 这一套。失败记 Error，警告记 Warn。不要用 `log.Fatal` 那一组：它直接结束进程，绕过优雅退出。
- 后台的活（定时任务、常驻的循环）一律登记到任务管理器 `core.GConfig.Tasks`（`AddTask`、`Go`），不要自己起 `go` 循环：退出时内核只等登记过的。常驻协程要看 `Tasks.Quit()`，它关闭了就返回。
- `main.go` 里启动失败的写法是定好的：把错误赋给开头声明的 `err`、记一条日志、`return`，由开头那个 `defer` 给退出码 1。`if` 里要写 `err = …`，写成 `err := …` 退出码就成了 0，编译器不报。只记日志、接着往下走的地方用 `:=`。
- 退出信号到 `Boot` 的最后一步才登记：启动完成之前收到的，进程按系统默认直接结束；之后收到的走优雅退出。不要加"提前登记信号"。

## 红线：改动之前必须先得到维护者同意

1. **优雅退出绝对等待。** 退出时必须等后台任务和在途请求全部完成。不加超时，不加强制退出，第二个信号也不能打断等待。动到退出流程之前先问。
2. **凭据不外流。** 密码、密钥、内网地址、数据库连接串不写进代码、示例、测试、文档，不打印到输出里。运行时用的配置文件，内容不输出、不复制。
3. **疑点先问（自造问题当场修）。** 现有代码里看起来像缺陷的行为，先报告 `路径:行号` 证据和两种可能的解释，等维护者确认，不擅自“修复”；但自己改动引发的编译错误、文档断链或规则失配须当场修净。
4. **不精简掉已有的功能。** 现在没有人调用不等于可以删，代码可以改进。要去掉什么，先全仓检索调用方、说清能力去向与恢复代价，报给维护者定。历史 `sql/upgrade_*.sql` 为存量库升级必需资产，严禁随意删除。

## 做完一件事

1. **编译与复核**：三个系统的 `CGO_ENABLED=0 go build ./...` 全过，改过的文件 `gofmt` 干净、`go vet` 通过，并完成针对最终 `git diff` 的只读修后复核（含规范注释完整性与结构/契约变更文档同步核查）。
2. **结构化汇报**：分开写——改了什么与预期/未变核心行为、三个系统上各是什么表现、修后复核结论、顺带看到的值得改的事（只报正常使用会碰到、后果实打实的真问题，等维护者回一句再动）、实际验证命令与未验证项（严禁使用“绝对安全/保证零回归”等绝对化表述）。
3. 测试先问维护者。他说测再测；说这次先不测的，记进 `project-memory/` 下的待验证清单（第一次用到时建这个文件），下次一起测；说不需要测的，不记。
4. 在维护者的工作区里不替他提交，提交由他自己做。
5. 新定下的规矩写进 `project-memory/`，不写到别处。

## 环境变量

| 变量 | 用途 |
|---|---|
| `PNWIND_TEST_DSN` | 连数据库的测试用的连接串，形如 `postgres://账号:口令@地址:端口/库名`。值不要打印出来 |
