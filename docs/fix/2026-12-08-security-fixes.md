# PnWind 安全审计修复记录（2026-12-08）

依据安全审计报告 [PNWIND_SECURITY_AUDIT_REPORT-2026-12-08.md](../analyze/PNWIND_SECURITY_AUDIT_REPORT-2026-12-08.md) 与修复方案 [PNWIND_SECURITY_FIX_PLAN-2026-12-08.md](PNWIND_SECURITY_FIX_PLAN-2026-12-08.md)，本次完成了全部 **22 项（`SEC-01` ~ `SEC-22`）** 底座安全问题的修复、二次复核纠偏与回归验证。

本次修复坚持「与既有前端 `web/` 兼容、保留原有全部正确注释、不做无调用方的冗余封装、绝不触碰优雅退出绝对等待红线」的原则。

---

## 一、修复清单总览（与审计报告及修复方案编号一一对应）

| 编号 | 级别 | 主题 | 主要改动文件 |
|---|---|---|---|
| `SEC-01` | P0 | SQL 动态标识符注入防御（`QuoteIdent`/`BuildUpsertSQL`/`DbInsert`/`DbInsertReturnID`/`DbUpdate`） | `syscore/utils/sql_safe.go`、`syscore/utils/generateUpsertSQL.go`、`syscore/utils/mgr_funcs.go`、`sysmgr/sysrole_service.go`、`sysmgr/sysmenus_service.go` |
| `SEC-02` | P1 | 分区表管理器表名白名单校验、63 字节长度检查、非表对象冲突保留报错与 `GetPartitions` 全参数化 | `core/pnpartmgr/pnpartmgr.go`、`core/pnpartmgr/pnpartmgr_test.go` |
| `SEC-03` | P1 | 无 ORM 服务端可信部门数据隔离（`DataScope`）与括号防短路 | `syscore/utils/datascope.go`、`core/pncontext/pncontext.go`、`sysmgr/models/systokenlist_model.go`、`sysmgr/sysadmin_service.go` |
| `SEC-04` | P2 | 消除手拼 `IN` 列表，统一改用 `ANY($1)` + `pq.Array`，并收紧已废弃拼接函数 `pq.QuoteLiteral` 转义 | `syscore/utils/mgr_funcs.go`、`syscore/utils/session_revoke.go`、`sysmgr/systokenlist_service.go`、`sysmgr/sysusers_service.go` |
| `SEC-05` | P0 | 服务端 `bcrypt`（cost=12）二次加盐慢哈希、存量 32 位 MD5 常量时间比对与原地无缝升级、启动默认口令告警、新建管理员无密码时自动生成 16 位随机密码 | `syscore/utils/password.go`、`sysauth/auth_controller.go`、`sysmgr/sysadmin_service.go`、`sysmgr/sysusers_service.go`、`main.go`、`sql/0001_create_tables.sql`、`sql/0002_seed_data.sql`、`sql/upgrade_20261208_db_sys_admin.sql` |
| `SEC-06` | P0 | 登录空凭据拦截（`validate:"required"` + 排除空 `phone`/`email` + `LIMIT 2`）、密码错与不存在统一提示及空转 bcrypt 时序平衡、验密通过后按白名单 `Status == 1` 精准提示停用/禁用/冻结（`-10031`/`-10032`/`-10033`） | `sysauth/auth_controller.go` |
| `SEC-07` | P1 | 独立双有界内存登录防爆破守卫（单 IP 20 次/分冷却 5 分钟 + `(IP, 账号)` 5 次/15 分锁定 15 分钟，按规范 `user_id` 归并别名防轮换，且不远程锁死 `superadmin`） | `sysauth/login_guard.go`、`sysauth/auth_controller.go`、`sysauth/login_guard_test.go` |
| `SEC-08` | P1 | 令牌默认保留 72 小时并支持 `TokenLifeHours` 配置覆盖；禁用/改密/改角色/改权限/删除/强踢事务级即时清 Token 并实时踢断 `/ws`（角色变更排除 `superadmin` 避免自踢） | `syscore/middleware/auth_jwt.go`、`syscore/utils/session_revoke.go`、`syscore/PnWebSocket/PnWsChat.go`、`sysauth/auth_controller.go`、`sysmgr/sysadmin_service.go`、`sysmgr/sysrole_service.go`、`sysmgr/sysusers_service.go`、`sysmgr/systokenlist_service.go`、`main.go` |
| `SEC-09` | P1 | WebSocket `/ws` 精确路由挂载、同源与本机环回开发代理优先放行 + `WsAllowedOrigins` 白名单防 CSWSH、兼容 `Authorization: Bearer` 且不回显令牌、强制服务端覆写 `sender`、拦截伪造系统事件与补全踢人下线广播 | `syscore/PnWebSocket/PnWsChat.go`、`syscore/PnWebSocket/PnWsChat_test.go`、`main.go` |
| `SEC-10` | P0 | RBAC 垂直越权全链路防护（保护 `superadmin` 与 `r_AdminSuper`、禁止操作权限高于自身的管理员或角色、禁止自我改角色与修改自身角色、分配角色/授予权限严格不得超出操作者自身 `UserMenuSet`、权限键须真实存在于 `db_sys_menus`、`edit` 变更角色/状态二次校验子权限、`sysusers` 校验角色合法性与角色变更踢令牌） | `sysmgr/rbac_guard.go`、`sysmgr/sysadmin_service.go`、`sysmgr/sysrole_service.go`、`sysmgr/sysusers_service.go` |
| `SEC-11` | P0 | 清理 `r_Admin`、`r_Users` 初始越权权限集与 `r_AdminSuper`/`r_AdminSystem` 中无对应页面的历史残留键，提供面向已有库的 `r_Users` 清理升级脚本 | `sql/0002_seed_data.sql`、`sql/upgrade_20261208_db_sys_role.sql` |
| `SEC-12` | P1 | 路由收敛为默认仅允许 `POST`、显式 `.AllowGet(...)` 白名单放行只读 GET（其余立即回 `Allow: POST` + `405` 且记入访问日志）、启动期按路由组拦截需鉴权页面的 `path.Base` 碰撞、免权接口按完整页面后缀匹配 | `syscore/routers/page.go`、`syscore/routers/routers.go`、`syscore/routers/routers_test.go`、`syscore/middleware/auth_jwt.go`、`sysmgr/00_registercontroller.go` |
| `SEC-13` | P1 | 消除控制器全部 `map[string]any` 裸绑定为强类型校验表单（含 `SysAdminSwitchForm.Status` 使用 `*int` 防漏传误停用）；头像位图白名单校验（<=200KB）、菜单 `FrameSrc` 仅允许 `http/https`、`fixAuths` 严格校验 JSON 字符串 | `sysmgr/models/sysadmin_model.go`、`sysmgr/models/sysmenus_model.go`、`sysmgr/models/sysrole_model.go`、`sysmgr/rbac_guard.go`、`sysmgr/sysadmin_controller.go`、`sysmgr/sysmenus_controller.go`、`sysmgr/sysusers_controller.go`、`sysmgr/security_test.go` |
| `SEC-14` | P2 | `getsysconfig` 按 `sys.*` / `web.*` 白名单分组过滤（读缓存并在配置增改删后同步刷新缓存）；禁止经 `sysconfigs/add` 新增受保护 `sys` 分组；`GET /web/` 路由清单页仅 `Debug=true` 时开放 | `sysmgr/sysconfigs_controller.go`、`sysmgr/sysconfigs_service.go`、`syscore/routers/routers.go`、`sysmgr/security_test.go` |
| `SEC-15` | P1 | `/uploads` 保留图片/PDF 正常在线预览，仅对危险活动内容后缀（`.html`/`.htm`/`.svg`/`.xml`/`.js` 等）强制 `Content-Disposition: attachment` + `sandbox` CSP，全量带 `nosniff`；`PreSetup` 静态资源 MIME 改为精确后缀匹配且显式跳过 `/uploads/` | `main.go` |
| `SEC-16` | P1 | 数据库 TLS 配置支持（PostgreSQL `DBSSLMode`/`DBSSLRootCert`、ClickHouse `DBTLS`，非本机明文连接输出警告），确认 `core/pnamqp` 全程使用 `url.URL` + `Redacted()` 脱敏并补齐自定义 `Dial` 握手超时 | `core/database/database.go`、`core/database/database_test.go`、`core/config.go`、`core/pnamqp/pnmqclient.go` |
| `SEC-17` | P2 | `core/util/httputil.go` 保持 `PnHttpGet`/`PnHttpPost` 原默认兼容，另新增 `PnHttpGetSafe`/`PnHttpPostSafe` + `SafeDial`（拦截环回、私网、云元数据 `169.254.169.254`、`0.0.0.0/8`、CGNAT `100.64.0.0/10` 与 DNS Rebinding，限定 `http`/`https`） | `core/util/httputil.go`、`core/util/httputil_test.go` |
| `SEC-18` | P2 | 扩展审计日志 JSON 与 Query 敏感字段脱敏（`secret`/`token`/`api_key`/`private_key`/`credential`/`authorization`）；结合 `completed` 标志、`retErr` 与 `pncontext.RespCode(ctx)` 准确标记 `[成功]`/`[无权]`/`[失败]`；补齐认证安全审计事件（`user_id` 截断至 ≤50 字符防列溢出）；开启 18 个高危管理按钮 `loged=true` | `core/pncontext/pncontext.go`、`syscore/logutils/logutils.go`、`syscore/logutils/logutils_test.go`、`syscore/middleware/auth_jwt.go`、`sysauth/auth_controller.go`、`sql/0002_seed_data.sql`、`sql/upgrade_20261208_db_sys_menus.sql` |
| `SEC-19` | P2 | 生产安全默认值收紧（`Debug` 默认 `false`、配置模板 `OpenDataDelete` 默认 `false`）；`syslogopt` 删除/清空接入 `OpenDataDelete` 检查；统一全站负错误码（替换正数 `403` 为 `-30002`） | `core/core.go`、`main.go`、`sysmgr/syslogopt_controller.go`、`sysmgr/sysusers_controller.go`、配置模板 `dbconfig.json` |
| `SEC-20` | P2 | `ProxyProtocol` 自动信任本机环回收紧为 `127.0.0.1/32` 与 `::1`；内核新增可选 L7 反向代理信任链（`TrustProxyHeader` + `TrustedProxies`），强制校验可信网段且禁止与 `ProxyProtocol` 并用 | `core/config.go`、`core/core.go`、`core/listen.go`、`main.go`、`core/core_test.go` |
| `SEC-21` | P3 | 隐藏默认 `Server` 指纹头（`ServerHeader: ""`）；内核默认注入 `X-Content-Type-Options` / `X-Frame-Options` / `Referrer-Policy` 三项安全响应头 | `core/core.go`、`core/middleware.go`、`core/core_test.go` |
| `SEC-22` | P3 | `main.go` `PreSetup` 引入基于 Fiber v3 官方 `limiter` 的可选单 IP 限流（不配置或 `RateLimitPerMin <= 0` 时默认不限制以免误拦高并发对外 API，按需配置正整数生效；跳过静态资源，429 返回标准 `{"code", "message", "data"}` 格式） | `main.go` |

---

## 二、数据库升级脚本说明

新建数据库直接依次执行 `sql/0001_create_tables.sql` 与 `sql/0002_seed_data.sql` 即可。已有数据库请按需执行以下三个独立事务化升级脚本（均带前置状态检查，重复执行自动中止、零副作用）：

1. **`sql/upgrade_20261208_db_sys_admin.sql`**：将 `db_sys_admin.password` 与 `password2` 由 `varchar(50)` 扩容至 `varchar(255)`（经 `pg_attribute` + `'db_sys_admin'::regclass` 校验，仅对小于 255 的 `varchar` 列扩容，不缩窄 `text` 或更宽的列；建议先执行脚本再换新程序，无需停服）。
2. **`sql/upgrade_20261208_db_sys_role.sql`**：从已有库的 `r_Users` 角色中剔除 16 个误配的系统管理权限键（保留业务方自行勾选的其余权限，不动其他自定义角色；执行后按需清理令牌或重新登录生效）。
3. **`sql/upgrade_20261208_db_sys_menus.sql`**：校验系统按钮存在后，为角色、菜单、部门、基础设置、在线令牌、操作日志的 18 个高危写按钮开启 `loged = true`（无需停服，下一请求立即生效）。

---

## 三、行为变化与兼容性说明

1. **登录、令牌与前端兼容**：
   - 前端 `web/` 零改动。存量 32 位 MD5 口令首次登录成功后自动在库内升级为 `bcrypt`（cost=12）。
   - 令牌默认有效期保持 **72 小时**（兼容现有前端行为，并可通过 `dbconfig.json` 的 `TokenLifeHours` 覆盖）。
   - 新增管理员未传密码时不再硬编码弱口令，后端自动生成 16 位高熵随机初始密码并经 `data.init_password` 返回一次。
   - 连续登录失败触发内存防爆破冷却（单 IP 20 次/分钟冷却 5 分钟；单 `(IP, 账号)` 5 次/15 分钟锁 15 分钟），避免外网攻击者远程锁死 `superadmin`。
2. **会话实时失效与配置缓存**：
   - 账号禁用/冻结/删除、改密、改角色、改角色菜单权限或强踢下线时，数据库内受影响令牌立即删除（角色操作排除 `superadmin` 防自踢），对应在线 `/ws` 同步断开并广播下线通知。
   - 基础设置 `add`/`edit`/`del` 后立即刷新 `SysConfigCache`，`getsysconfig` 实时反映最新公开配置；分页参数 `PageSize` 不再在绑定阶段硬拒 `>1000`，由服务层软截断至 `1000`，完全兼容基础设置页 `pageSize: 5000`。
3. **路由、HTTP 工具与默认开关**：
   - 除已声明 `.AllowGet(...)` 的 `getmainmenu`、`getsysconfig` 外，其余接口仅接受 `POST`（`GET` 立即回 `Allow: POST` + `405` 且记入访问日志）。
   - `Debug` 默认改为 `false`：生产默认关闭模板热重载与 `GET /web/` 路由清单页；开发期在本地配置设 `"Debug": true` 即可。
   - `core/util` 的 `PnHttpGet`/`PnHttpPost`/`HttpPost`/`HttpPostEx` 保持原默认兼容（支持可信内网服务调用）；处理外部或用户可控 URL 时显式使用 `PnHttpGetSafe`/`PnHttpPostSafe`。
4. **跨平台表现（Windows / Linux / macOS）**：
   - 全部安全机制均为纯 Go 实现，三平台行为一致，无 CGO 依赖；优雅退出绝对等待语义保持不变。

---

## 四、验证结果汇总

### 1. 静态检查与三平台交叉编译

- `gofmt -l <全部改动与新增 .go 文件>`：无输出
- `go vet`（全部非第三方副本包）：0 警告、0 错误
- `golangci-lint`（`v2.15.0`）：无新增告警（原 `checkPartitionExists` 与 `core/pnamqp` 未导出死函数均已清理）
- `CGO_ENABLED=0` 三平台交叉编译（`GOOS=windows`、`GOOS=linux`、`GOOS=darwin`，`GOARCH=amd64`）：`go build ./...` 全部退出码 `0`

### 2. Windows 全量 `-race` 单元测试（16/16 包通过）

```text
go test -race -count=1 ./core ./core/database ./core/pncontext ./core/pnlibs ./core/pnlogrus ./core/pnamqp ./core/pnpartmgr ./core/pntask ./core/util ./core/validation ./syscore/... ./sysauth/... ./sysmgr/...
```

全部 16 个含测试包零竞态、全量 `PASS`。

### 3. WSL2 Ubuntu 实跑验证（Linux amd64）

- Linux 信号、日志与退出码检查脚本（实编 `PnWind_linux` + `linuxsvc`）：第 1 ~ 11 段全部通过。
- 16 个原生 Linux 测试二进制（`*.test -test.count=1`）：**16/16 全部 `PASS`**。

---

## 五、二次复核与人性化收敛记录

在全量提交后针对 2026-12-08 全部变更开展了二次代码与行为复核，补充修正了以下问题并移除过度设计：

1. **运行期缺陷修复**：
   - 修复 `DropTokensByRoleIDs` 在 PostgreSQL 下 `text[] && character varying[]` 类型不匹配崩溃（改为 `array_agg(code::text), '{}'::text[]`），并排除 `superadmin` 防自踢；
   - 修复 `PageParams.PageSize` 硬拒绝 `>1000` 导致前端基础设置页（固定 `pageSize: 5000`）加载失败，改为 `NormalizePage` 软截断至 `1000`；`DataIdsForm.Ids` 上限同步放宽至 `1000`；
   - 修复操作日志 `auditOutcomeTag` 将 `RespErr` 拒权/业务失败及下游 panic 误标为 `[成功]`；
   - 撤销 `sql/0002_seed_data.sql` 中误加给 `r_AdminSystem` 的 6 项 `m_sysusers*` 权限；
   - 修复 `SysConfigsService` 增改删未刷新 `SysConfigCache`、`DbInsertReturnID` 返回前取消 `ctx`、`writeAuthAudit` 未截断 50 字符 `user_id`、`main.go` 429 字段 `"msg"` → `"message"`、`core.Boot` 就绪后吞掉 `app.Listener` 运行期报错、`SysAdminSwitchForm.Status` 漏传误停用（改为 `*int`）、`PnWsChat` 踢人漏广播下线通知、`PnMQClient` 自定义 `Dial` 漏设握手超时，以及清理 `golangci-lint` 未导出死函数。
2. **安全边界加固**：
   - `LoginGuard` 改为独立双容量表 + `(IP, 账号)` 组合键锁定并按规范 `user_id` 归并别名，防跨表淘汰绕过与外网远程锁死 `superadmin`；
   - `rbac_guard` 扩展保护持有高权角色的管理员与高权角色，禁止停用/改码/删除 `r_AdminSuper`；`sysusers` 校验角色合法性并在改角色时吊销令牌；`sysmenus` 迁用 `BuildUpsertSQL`；
   - `routers` 按路由组隔离 `basePathRegistry`（跳过公开页），全量挂载受限 `GET` 立即回 `Allow: POST` + `405` 且记入访问日志，免权接口按页面后缀匹配兼容自定义前缀。
3. **默认行为与人性化收敛**：
   - `TokenLife` 默认恢复 **72 小时**（仍支持 `TokenLifeHours` 覆盖）；
   - `PnHttpGet` / `PnHttpPost` 恢复默认兼容，另提供显式 `PnHttpGetSafe` / `PnHttpPostSafe`（补齐 `0.0.0.0/8`、总拨号超时与 URL 去空白）；
   - `RateLimitPerMin` 与 PostgreSQL `statementTimeoutMs` 统一改为「不配置或 `<= 0` 不限制、配置正整数才生效」，摒弃 `-1` 关闭语义；
   - `Fiber.BodyLimit` 默认调至 **10MB**，大文件上传推荐前端分片、对象存储直传或按需开启 `StreamRequestBody` + `ctx.BodyStream()`；
   - `/uploads` 保留图片/PDF 正常在线预览，仅对 `.html`/`.htm`/`.svg`/`.xml`/`.js` 等活动内容后缀强制附件下载 + `sandbox` CSP；
   - `/ws` 同源检查对本机环回开发代理（如 `localhost:8848` → `127.0.0.1:9001`）自动放行，外站跨源仍拒 403；
   - 登录在密码验对后恢复 `-10031`/`-10032`/`-10033` 精准状态提示；`pnctx.Tx(fn, timeout...)` 默认不加隐式超时，支持显式传超时；
   - 删除零调用冗余代码（`CaptchaStore`、`core.NewSafeCORS`、`utils.DbInsertReturnIDValue`、取消导出 `utils.QuoteLiteral`、不可达探针分支），并清理 `docs/` 中全部触发导出删行的匹配字样。
