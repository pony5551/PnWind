# PnWind

PnWind 是一个 Go 后端框架，用来快速搭建企业中后台的用户管理系统：内核轻量、上手快、性能好。后端基于 Fiber v3、原生 `pgx/v5/pgxpool` 和 PostgreSQL（同时保留独立 ClickHouse 连接池支持），配套基于 vue-pure-admin 的管理前端。

> **版本说明：** 当前 `main` / `2.0` 分支（标签 `v2.0`）为 v2.0 模块化架构主线；原 1.0 架构已归档至 `1.0` 分支（标签 `v1.0`）。

## 特性

- **轻量。** 内核只做基础设施：配置、数据库连接池、启动和优雅退出、基础中间件、日志、任务管理。代码平铺直叙，没有多余的抽象。
- **上手快。** 一个页面三个文件（控制器、服务、结构体），照着现成的页面写。接口地址、参数校验、权限、操作日志都按约定自动对上。
- **性能好。** HTTP 层是 Fiber v3（fasthttp），PostgreSQL 数据层直接使用原生 `pgx/v5/pgxpool`（零 `database/sql` 桥接、支持管道批处理 `pgx.Batch` 与 `CopyFrom`，异步审计日志单 RTT 批量落库，同时保留独立 ClickHouse 连接池），并内置 16 分片有界缓存 `core/cache`（`TypedCache` + `Singleflight` 防击穿）、统一会话热路径缓存 `syscore/session`（含 20s `UNNEST` 批量异步活跃时间刷新）以及三模式 `core/clustersync` 集群广播总线（默认单机零开销 / `ClusterSync="pg"` 启用 PG 原生 `LISTEN/NOTIFY` 零中间件多活 / 可插拔 Redis）。
- **模块化底座与迁移引擎。** 支持以标准 Go Module 引入（`core.App` + `app.Use(Module)` + 泛型 `core.GetExt[T]` + `syscore/hooks` 多播事件），内置 `core/pnmigrate` 命名空间 SQL 迁移器（支持 `PnWind migrate status / up / baseline`）与 `PNWIND_*` 环境变量覆盖。
- **双轨安全认证与鉴权。** JWT 登录（支持 `JwtPreviousSecret` 双密钥无感轮换），支持 `X-Pwd-Mode: plain` 明文传输（HTTPS）+ 服务端 Argon2id 慢哈希落库并兼容存量 3×MD5 静默原地升级与防降级；管理员（`user_type=1`）与普通用户（`user_type=2`）双通道隔离及双菜单分组（管理菜单 `menu_class=0`、用户菜单 `menu_class=1`），一个账号只能有一处登录，权限细到按钮，操作日志入库；可选配置 LDAP、OIDC（一次性票据存 `core/cache` 支持多活）外部认证，支持本地管理员两步验证（TOTP，可选 `DataEncKey` AES-256-GCM 静态加密）与 30 天受信浏览器。
- **八个系统页面、真实工作台与前端可插拔底座。** 内置基础设置（Schema 分组表单 + 原始键值双视图）、管理员、角色（含权限统计角标与一键只读勾选）、菜单（渐进折叠表单 + 后端路由权限一键同步）、部门、在线用户、操作日志、用户，以及彻底隔离的管理员/用户双个人中心（附动态账户安全评分）；首页提供通道隔离的真实聚合工作台与 `Ctrl+K` 全局命令面板，并提供 `src/core/registry.ts`（工作台卡片 / 命令 / 设置标签页注册中心）及 `PnAuthBtn` / `PnFilterBar` / `PnCrudPage` 底座原语。
- **优雅退出。** 退出时等定时任务、后台协程和进行中的请求全部做完，不设超时。
- **任务管理。** 按 cron 表达式定时执行的任务，和常驻的后台协程，都由内核管着。
- **分区表管理。** 给按月分区的表提前建好后面几个月的分区，并自动清理过期按月分区（默认保留 6 个月，可按表调整或关闭），带一张演示表。
- **运维用得上的。** 健康检查（`/livez`、`/readyz`）、请求编号、访问日志、PROXY 协议、性能剖析（pprof）、按天分目录的日志。
- **三个系统。** Windows、Linux、macOS 都能编译，主要面向 Linux 部署。Windows 上整套实测过，Linux 上实测过内核部分（日志、信号、退出码），macOS 只验证过编译。
- **便于 AI agent 开发。** 开发约定写在 [AGENTS.md](AGENTS.md) 和 [project-memory/](project-memory/README.md) 里，人和 agent 共用。

## 技术栈

| 部分 | 用到的 |
|---|---|
| 后端 | Go 1.26、Fiber v3、pgx/v5/pgxpool、clickhouse-go、zap、viper、golang-jwt、go-playground/validator |
| 前端 | Vue 3、Vite、TypeScript、Element Plus、Pinia（vue-pure-admin 7.0.0） |
| 数据库 | PostgreSQL；ClickHouse 可选 |

## 目录

| 路径 | 内容 |
|---|---|
| `main.go` | 装配清单：读配置、连数据库、挂中间件和路由、登记定时任务、启动 |
| `core/` | 内核，只做基础设施，不知道业务的约定。说明见 [core/CORE.md](core/CORE.md) |
| `syscore/` | 业务层的公共部分：共享契约（`models`）、统一会话缓存与异步刷新（`session`）、页面注册和分发（`routers`）、多播事件总线（`hooks`）、Schema 分组配置注册中心（`settings`）、登录校验和权限（`middleware`）、操作日志（`logutils`）、响应码/双轨口令/泛型分页和助手函数（`utils`）、WebSocket（`PnWebSocket`）、登录增强模块（`service/authservice`） |
| `sysauth/` | 管理员登录与退出（本地/LDAP/OIDC/两步验证/受信浏览器）、管理员个人中心（`/sysauth/profile`）、普通用户登录（`/sysuser/auth`），导出 `Module()` |
| `sysuser/` | 普通用户端受鉴权页面（用户个人中心 `/sysuser/myprofile`，`menu_class = 1`），导出 `Module()` |
| `sysmgr/` | 八个系统页面（含菜单权限自动扫描同步、基础设置 Schema 分组接口）与真实工作台聚合接口（`/sysmgr/dashboard/overview`），导出 `Module()` |
| `sql/` | 建表（`0001_create_tables.sql`）、初始数据（`0002_seed_data.sql`）与 `embed.go` 迁移源 |
| `examples/ext-demo/` | 外部业务项目直接导入 PnWind 并扩展自定义模块的参考工程 |
| `conf/` | 配置文件 `dbconfig.json` |
| `views/` | 模板目录：服务启动时加载当前目录下 `views/` 里的 `.tpl` 模板（现在的页面都不渲染模板） |
| `frontend/mgr-vue/` | 管理前端（含 `PnWind Vue Core` 原语、`src/core/registry.ts` 扩展注册中心与 `Ctrl+K` 命令面板） |
| `docs/` | 文档里用的图片 |
| `build_win.cmd`、`build_linux.cmd` | 编译脚本，产物放进 `_bin/` |
| `project-memory/` | 开发规范和 agent 工作规范 |

## 快速开始

需要 Go 1.26.11 及以上、PostgreSQL（开发和测试用的是 17；建表脚本里分区表带主键，至少要 11）；构建前端另需 Node.js（`^20.19.0` 或 `>=22.13.0`）和 pnpm 9 及以上。

```sh
git clone https://github.com/pony5551/PnWind.git
cd PnWind
```

编译好的东西都放在仓库根目录的 `_bin/` 里，调试和发布都用它。这个目录整个不进仓库：

```
_bin/
├── PnWind.exe        后端的可执行文件（Linux、macOS 上是 PnWind）
├── conf/             它自己的一份配置文件 dbconfig.json
├── views/            模板目录
├── public/mgr/       管理前端的构建产物
├── logs/             运行时的日志（程序自己建）
└── uploads/          上传的文件（用到时才有）
```

1. **建库与迁移。** 建一个空的 PostgreSQL 数据库，可直接用内置迁移命令行初始化（`./PnWind migrate up`；存量已建表库先执行 `./PnWind migrate baseline` 登记基线；查看状态用 `./PnWind migrate status`），也可依次手工执行 `sql/0001_create_tables.sql`（建表）和 `sql/0002_seed_data.sql`（初始数据）。以后表结构或初始数据有变化时，`sql/` 里会多出 `upgrade_<日期>_<表名>.sql`：已经建过表的库，按脚本开头写的先后和注意事项执行。

2. **配置。** 新建 `_bin/conf/`，把 `conf/dbconfig.json` 复制进去，填上数据库的地址、账号、口令、库名，把 `JwtSecret` 换成自己随机生成的一串。常用的几项：

   | 配置项 | 说明 |
   |---|---|
   | `ServerAddr` | 监听地址，例如 `:9001`。一定要写 |
   | `dbs` | 数据库，一个标签一组：`DBDriver`（`postgres` 或 `clickhouse`）、`DBHost`、`DBPort`、`DBUser`、`DBPass`、`DBName`。主库的标签是 `db1`，必须有 |
   | `JwtSecret` | 登录令牌的签名密钥，至少 32 个字符（支持 `PNWIND_JWT_SECRET` 环境变量覆盖，生产建议走环境变量不落盘）。不够长服务不启动 |
   | `JwtPreviousSecret` | 可选，JWT 双密钥无感轮换的旧密钥（支持 `PNWIND_JWT_PREVIOUS_SECRET`，设置时须至少 32 字符；新签发只用 `JwtSecret`，验签先验主密钥再平滑回退旧密钥） |
   | `DataEncKey` | 可选，敏感凭据静态信封加密主密钥（支持 `PNWIND_DATA_ENC_KEY`，支持 64 位 Hex / 32B Base64 / `>= 32` 字符口令，当前用于 TOTP 密钥 AES-256-GCM 落库加密并向下兼容既有明文） |
   | `LogLevel` | 可选，日志输出级别（`debug`/`info`/`warn`/`error`，支持 `PNWIND_LOG_LEVEL`；`Debug: true` 时默认开启 `debug`） |
   | `LoadRouters` | 装哪几组路由（平滑兼容 `LoadRuters`），每一项是组名和地址前缀，例如 `{"name": "web", "prefix": "/web"}` |
   | `DeviceId` | 节点号（0 到 1023），用来生成雪花 ID，几个实例不能相同 |
   | `OpenDataDelete` | 是否对非超级管理员开放删除数据（超级管理员 `superadmin` 不受此开关限制，生产环境推荐 `false`） |
   | `ClusterSync` | 可选，多实例缓存/踢线同步模式（支持 `PNWIND_CLUSTER_SYNC`）：默认 `""`/`"local"` 单机模式；设为 `"pg"` 自动启用 PostgreSQL 原生 `LISTEN/NOTIFY` 零中间件多活；也可经 `app.SetClusterSync` 注入 Redis Pub/Sub |
   | `Ldap`、`Oidc` | 可选，外部认证配置节，默认都不启用；启用后启动期自动校验必填项与默认角色 |

   其余的（`ProxyProtocol`、`ProxyTrusted`、`PprofAddr`、`LogDir`、`LogFileOnly`、`LogKeepDays` 等）见 [core/CORE.md](core/CORE.md)。

3. **编译后端。** Windows 上在仓库根目录执行 `build_win.cmd`，产物是 `_bin\PnWind.exe`；`build_linux.cmd` 在 Windows 上交叉编译出 Linux 用的 `_bin\PnWind`。在 Linux、macOS 上直接执行 `go build -o _bin/PnWind .`。重新编译之前要先停掉正在跑的服务。第一次把仓库里的 `views/` 也复制成 `_bin/views/`（没有它服务照样启动，只是多一条加载模板失败的警告）。

4. **构建前端。** 产物在 `frontend/mgr-vue/dist/mgr`，复制成 `_bin/public/mgr`：

   ```sh
   cd frontend/mgr-vue
   pnpm install
   pnpm build
   ```

5. **启动。** 进到 `_bin/` 里启动，用浏览器打开 `http://127.0.0.1:9001/mgr/`（访问 `/mgr` 会 301 重定向到 `/mgr/`）：

   ```sh
   cd _bin
   ./PnWind.exe
   ```

   一定要先进到 `_bin/` 里再启动：服务按当前目录找 `conf/`、`views/`、`public/` 和 `uploads/`。日志写在可执行文件旁边的 `logs/[日期]/` 里。

   启动之后，控制台里大致是这样：先是日志保留几天、时区、分区检查的结果，接着列出装了哪几组路由、每个页面有哪些操作，然后是 Fiber 的启动信息（监听地址、进程号）；之后每个请求一行访问日志：方法、地址、状态码、耗时、来源地址、请求编号。

   ![启动之后的控制台](docs/images/startup.png)

6. **登录。** 默认管理员的登录名是 `admin`，密码是 `admin123`（写在 `sql/0002_seed_data.sql` 开头的说明里）。上线前必须改。

开发前端时不用每次构建：后端照上面启动，在 `frontend/mgr-vue/` 里执行 `pnpm dev`，开发服务器监听 8848 端口，把 `/web` 开头的请求转给 `http://127.0.0.1:9001`。

## 接口

路由按组装，一组一个地址前缀，由配置项 `LoadRouters`（平滑兼容 `LoadRuters`）决定。现在的页面都注册在 `web` 这一组，前缀是 `/web`。

- **登录：**
  - 管理员登录：`POST /web/sysauth/auth/login`，请求体 `{"username": "...", "password": "..."}`（可选 `password2`、`auth:"ldap"`、`totp`、`remember`）。新客户端统一携带请求头 `X-Pwd-Mode: plain`（经 HTTPS 直传明文，服务端 Argon2id 核验并对存量 bcrypt/MD5 摘要自动原地升级）；未升级账号默认兼容传统 3×MD5 提交（可经 `PwdAllowLegacyMD5=false` 关闭）。响应的 `data.accessToken` 放进之后每个请求的 `Authorization: Bearer <令牌>` 头里。一个账号只能有一处登录：已经在别处登录着时回 `-10034`，带上二次密码 `password2` 再登录，会把那一处踢下线。登录入口与协议配置查询为 `POST /web/sysauth/auth/config`；启用 OIDC 时支持 `GET /web/sysauth/auth/oidclogin`、`GET /web/sysauth/auth/oidccallback` 与 `POST /web/sysauth/auth/oidcticket`。
  - 普通用户登录：`POST /web/sysuser/auth/login`，请求体 `{"account": "...", "password": "..."}`（支持手机号、邮箱或唯一用户名称，登录后签发 `user_type=2` 令牌，仅可访问用户菜单 `menu_class=1` 的接口，后登录自动顶替在线会话）。
  - 退出登录（管理员与普通用户共用）：`POST /web/sysauth/auth/logout`。
- **页面与扩展接口：** `/web/<页面地址>/<act>`，例如部门列表是 `POST /web/sysmgr/sysset/sysdept/list`。默认仅允许 `POST`，仅显式声明 `AllowGet` 的只读接口（如 `getmainmenu`、`getsysconfig`、`schemaget`、`dashboard/overview`、`oidclogin`、`oidccallback`）允许 `GET`。除了登录页，都要先登录，而且这个操作要在菜单表里配了权限且菜单分组与登录身份匹配（取主菜单 `getmainmenu`、取公开系统参数 `getsysconfig`、工作台概览 `dashboard/overview` 登录了就能调；基础设置分组读写 `schemaget`/`schemasave` 复用 `m_sysconfigs:list`/`edit` 权限；菜单路由同步 `syncpreview`/`syncapply` 仅限超级管理员）。有哪些页面、每个页面有哪些 act，启动时会打印出来；当配置 `"Debug": true` 时，`GET /web/` 也返回这一份。
- **响应：** 统一是 `{"code": 0, "message": "", "data": ...}`。`code` 为 0 表示成功，负数是错误码（定义在 `syscore/utils/mgr_define.go`）。业务上的错误 HTTP 状态码仍然是 200；令牌有问题（无效，或者已经退出、被顶替）是 401；地址不存在是 404。
- **健康检查：** `GET /livez`、`GET /readyz`，不用登录。
- **WebSocket：** `/ws`。

## 开发

- 系统整体架构、模块链路导图与 ER 数据模型：[docs/architecture/README.md](docs/architecture/README.md)。
- 怎么写一个页面、数据库的约定、日志和后台任务的用法、不能碰的红线：[AGENTS.md](AGENTS.md)。
- 内核的结构、启动和退出的流程、每个配置项、缓存与迁移引擎：[core/CORE.md](core/CORE.md)。
- 外部业务项目作为 Go 底座二次开发示例：[examples/ext-demo/README.md](examples/ext-demo/README.md)。
- 管理前端（`PnWind Vue Core`）原语与扩展插槽使用说明：[frontend/mgr-vue/README.md](frontend/mgr-vue/README.md)。
- 开发规范和 agent 工作规范（每条规矩和它的理由）：[project-memory/README.md](project-memory/README.md)。

交出一处改动之前：Windows、Linux、macOS 三个系统的 `go build ./...` 都要通过（`GOOS` 分别设成 `windows`、`linux`、`darwin`，加 `CGO_ENABLED=0`），改过的文件 `gofmt` 干净。

## 测试

项目带 25 个单元测试包（含根级 `arch_test.go` 架构分层与 `sync.Map` 红线门禁），运行全量测试：

```sh
go test ./...
```

其中连数据库的测试要设环境变量 `PNWIND_TEST_DSN`（形如 `postgres://账号:口令@地址:端口/库名`），没有设置时自动跳过。

## 参与

欢迎提 issue 和 pull request。动手之前先读 [AGENTS.md](AGENTS.md) 和 [project-memory/README.md](project-memory/README.md)：这个项目对"只改该改的地方""不加用不上的东西"要求比较严，改动越小、越直接越好。在自己的分支上改、提交，发 pull request 时写明改了什么、测了什么、没测什么。

## 致谢

- 后端：[Fiber](https://github.com/gofiber/fiber)、[pgx/v5](https://github.com/jackc/pgx)、[zap](https://github.com/uber-go/zap)、[viper](https://github.com/spf13/viper) 等，完整的依赖见 `go.mod`。
- 前端：[vue-pure-admin](https://github.com/pure-admin/vue-pure-admin)（MIT），`frontend/mgr-vue/` 是在它的 7.0.0 上改的，它的许可证在 `frontend/mgr-vue/LICENSE`。

## 许可证

[MIT](LICENSE)
