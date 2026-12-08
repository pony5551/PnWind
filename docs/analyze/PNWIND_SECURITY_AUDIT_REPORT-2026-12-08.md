# PnWind 通用管理系统底座全量安全审计报告

> **审计日期**：2026-12-08  
> **审计对象**：`github.com/pony5551/PnWind`（Go `1.26.11` · Fiber `v3.7.0` · `sqlx v1.4.0` · PostgreSQL / ClickHouse）  
> **审计范围**：全量后端 Go 源码（`main.go`、`core/`、`syscore/`、`sysauth/`、`sysmgr/` 共 73 个核心 `.go` 文件）、数据库建表与初始脚本（`sql/0001_create_tables.sql`、`sql/0002_seed_data.sql`）、配置模板（`conf/dbconfig.json` 示例）及依赖库真实源码核验；严格排除前端（`web/`）、编译产物（`_bin/`）、第三方副本（`core/validation/govalidator/`）及含真实凭据的运行时配置文件（`conf/dbconfig.json`）。

---

## 一、执行摘要

`PnWind` 在底座安全架构层面已建立若干值得肯定的基础机制：例如业务路由通过 `SysRouter` 默认强制挂载 `IsAuthenticated`（Default Deny）且按钮权限需在 `db_sys_menus` 显式配置否则拒绝（`-30001`）；启动强制校验 `JwtSecret` 长度 ≥32 字节；主 HTTP JWT 校验锁定 `HS256`、校验 `iss` 与 `exp` 且拒绝从 Cookie / Query 传参读取令牌；统一 `ErrorHandler` 拦截内部 SQL/Panic 原文不回显给客户端；`PROXY` 协议默认关闭且启用时强制校验 `ProxyTrusted` 白名单；`pprof` 默认关闭且强制仅监听环回地址。

但从攻防视角逐模块深入审计全部后端代码、SQL 初始脚本与 Web 基础设施后，发现底座存在 **22 项** 真实安全缺陷与架构隐患（**P0 致命 5 项、P1 高危 9 项、P2 中危 6 项、P3 低危 2 项**）。由于所有基于 `PnWind` 构建的业务系统都会直接继承这些底座机制，以下五类高危风险具有全局放大效应：

1. **认证与口令体系存在系统性失守（2 项 P0、3 项 P1）**：密码存储采用**无盐客户端三次 MD5** 且服务端使用非常量时间 `!=` 直接比对（等价明文，库内哈希可直接 Pass-the-Hash 登录），配合默认内置超管弱口令 `admin/admin123` 与可预测新增默认密码 `u<id>888`；登录表单缺少 `required` 校验且 SQL 条件含 `OR phone=$1 OR email=$1`，导致提交**空用户名 `""` 即可命中 `superadmin`**；全链路缺失防爆破限流、验证码为空壳、存在账号与在线状态枚举；改密/撤权/停用角色/用户冻结后旧令牌最长仍存活 **72 小时**；`/ws` 自行验签退化（未锁算法/Issuer/过期时间）且允许任意 Origin 与伪造 `"system"` 发送者。
2. **RBAC 越权与默认种子权限过宽（2 项 P0、2 项 P1）**：管理员管理与角色管理接口缺少对 `superadmin` 与权限子集的边界保护——持有 `m_sysadmin:resetpwd`/`rolesave`/`edit`/`del` 或 `m_sysrole:menusetsave` 的普通管理员（如默认 `r_AdminSystem`）可直接重置/停用/删除 `superadmin`、自我赋权 `r_AdminSuper` 或给任意角色赋予超出自身的权限；**默认种子数据 `sql/0002_seed_data.sql:65` 中名为「用户角色」的 `r_Users` 竟预置了 `m_sysrole:menusetsave` 等核心管理写权限**；权限键仅按路径末段 `path.Base` 拼接，存在跨模块碰撞与免鉴权白名单风险。
3. **无 ORM 下的 SQL 注入危险工具与数据隔离空白（1 项 P0、2 项 P1）**：底座 `syscore/utils` 导出多个未做标识符/字符串转义的 SQL 拼接函数（`IdsSliceToStrV2`、`CodesSliceToStr`、`DbInsert`、`DbUpdate`、`GenerateUpsertSQL`），以及 `core/pnpartmgr` 未校验表名标识符直接拼 DDL，极易被上层业务调用方引入通杀型 SQL 注入；全底座无多租户与服务端数据权限（Data Scope）隔离基础设施，`dept_id` 完全信任前端传参，存在跨部门水平越权。
4. **高危功能模块与传输/日志安全缺口（2 项 P1、3 项 P2）**：`main.go:211` 将 `./uploads` 直接挂为无鉴权静态目录且允许内联渲染（叠加 `PreSetup` 宽泛的 `strings.Contains` 覆写 `Content-Type`），构成同源存储型 XSS 与私有上传文件越权下载风险；PostgreSQL 硬编码 `sslmode=disable`，`core/pnamqp` 将明文 RabbitMQ 凭据写入日志；内置 `httputil` 缺少 SSRF 与响应体大小防护；操作日志脱敏遗漏 `secret`/`token`/`key` 与 `PageQuery`，且登录、登出、赋权、改配置、删日志等核心安全事件存在审计盲区。
5. **Web 基础设施与安全默认值偏弱（1 项 P2、2 项 P3）**：`main.go:63` 硬编码 `Debug = true`；配置模板默认 `OpenDataDelete: true` 且部分删除接口未检查该开关；`GET /web/` 未鉴权暴露全站接口清单；缺少标准安全响应头（`X-Content-Type-Options`/`CSP`/`X-Frame-Options`）、CORS 模板与全局限流防护。

---

## 二、按模块和等级划分的问题统计总表

| 所属安全域 | 路径范围 | P0（致命） | P1（高危） | P2（中危） | P3（低危） | 合计 |
|---|---|---:|---:|---:|---:|---:|
| 无 ORM SQL 注入与数据隔离 | `syscore/utils/`、`core/pnpartmgr/`、`sysmgr/`、`core/pncontext/` | 1 | 2 | 1 | 0 | **4** |
| 认证、口令与会话安全 | `sysauth/`、`syscore/middleware/`、`syscore/PnWebSocket/`、`sysmgr/` | 2 | 3 | 0 | 0 | **5** |
| 授权模型、Fiber 路由与 RBAC | `syscore/routers/`、`syscore/middleware/`、`sysmgr/`、`sql/0002` | 2 | 2 | 1 | 0 | **5** |
| 高危通用模块、加密与审计 | `main.go`、`core/database/`、`core/pnamqp/`、`core/util/`、`syscore/logutils/` | 0 | 2 | 3 | 0 | **5** |
| 代理信任链、安全头与抗 DoS | `main.go`、`core/core.go`、`core/listen.go` | 0 | 0 | 1 | 2 | **3** |
| **合计** | **全量后端 Go 源码与 SQL 脚本** | **5** | **9** | **6** | **2** | **22** |

### 安全漏洞速查索引

| 编号 | 等级 | 安全域 | 漏洞标题 | 关键位置 |
|---|---|---|---|---|
| `SEC-01` | **P0** | SQL 注入 | 底座公共 SQL 拼接助手（`IdsSliceToStrV2`/`CodesSliceToStr`/`DbInsert`/`DbUpdate`/`GenerateUpsertSQL`）存在通杀型注入风险 | `syscore/utils/mgr_funcs.go:373-515`、`generateUpsertSQL.go:15-187` |
| `SEC-05` | **P0** | 认证安全 | 口令采用无盐客户端 3xMD5 等价明文（Pass-the-Hash）、非常量时间比对、默认弱口令与可预测初始密码 | `sysauth/auth_controller.go:81-96`、`sysadmin_service.go:121-126`、`sysusers_service.go:120-197` |
| `SEC-06` | **P0** | 认证绕过 | 登录表单缺 `required` 校验且 `OR phone=$1 OR email=$1` 匹配空串，空用户名可命中 `superadmin` | `sysauth/auth_controller.go:47-67`、`sql/0001_create_tables.sql:16-17` |
| `SEC-10` | **P0** | RBAC 越权 | 普通管理员可重置/禁用/删除 `superadmin`、自我赋权 `r_AdminSuper` 或给角色赋予超出自身范围的任意权限 | `sysmgr/sysadmin_service.go:112-237`、`sysmgr/sysrole_service.go:37-41` |
| `SEC-11` | **P0** | 种子权限 | 默认初始数据 `r_Users`（用户角色）预置角色赋权与系统配置写权限，导致开箱即用提权 | `sql/0002_seed_data.sql:65` |
| `SEC-02` | **P1** | SQL 注入 | 导出 API `PnPartitionManager` 直接将表名拼入 `CREATE TABLE` DDL，缺失标识符白名单与转义 | `core/pnpartmgr/pnpartmgr.go:103-131` |
| `SEC-03` | **P1** | 数据隔离 | 无 ORM 底座缺少多租户与服务端数据权限（Data Scope）基础设施，`dept_id` 信任前端致跨部门越权 | `sysmgr/sysadmin_service.go:50-70`、`core/pncontext/pncontext.go:16-18` |
| `SEC-07` | **P1** | 认证安全 | 登录接口缺失防爆破限流、验证码校验为空壳，且存在账号/状态/在线态枚举预言机 | `sysauth/auth_controller.go:59-96` |
| `SEC-08` | **P1** | 会话管理 | 改密、改角色、改/停用角色权限、冻结/删用户后旧 Token 与 `/ws` 未立即失效（滞留最长 72h）；全角色停用仍可登录 | `sysmgr/sysadmin_service.go:151-237`、`sysrole_service.go:37-111`、`auth_controller.go:71-116` |
| `SEC-09` | **P1** | WebSocket | `/ws` 鉴权退化（未锁算法/Issuer/Exp）、缺 Origin 校验（CSWSH）、响应头回显 Token、消息发送者可伪造 `"system"` | `syscore/PnWebSocket/PnWsChat.go:263-268, 293-358` |
| `SEC-12` | **P1** | 路由鉴权 | 权限键仅取末段 `path.Base` 易致跨模块权限碰撞与免权绕过；业务路由使用 `group.All` 不限 HTTP 方法 | `syscore/middleware/auth_jwt.go:100-105, 131`、`syscore/routers/routers.go:69-71` |
| `SEC-13` | **P1** | 绑定/XSS | 部分高敏接口直绑 `map[string]any` 绕过强类型校验、头像无大小/类型校验、菜单 `FrameSrc` 允许 `javascript:` | `sysmgr/sysadmin_controller.go:71-194`、`sysmgr/models/sysmenus_model.go:54` |
| `SEC-15` | **P1** | 文件/XSS | `./uploads` 无鉴权静态直出允许内联渲染（Stored XSS），配合 `PreSetup` 宽泛 `strings.Contains` 篡改 `Content-Type` | `main.go:161-177, 210-211` |
| `SEC-16` | **P1** | 传输/凭据 | 数据库强制 `sslmode=disable` 明文通信，`core/pnamqp` 将明文 RabbitMQ 凭据直接输出到日志 | `core/database/database.go:134`、`core/pnamqp/pnmqclient.go:17-18, 72-73` |
| `SEC-04` | **P2** | SQL 安全 | `systokenlist` 遗漏 `EscapeLikeParam` 导致 LIKE 通配符注入，7 处批量 `IN` 手写拼接示范风险 | `sysmgr/systokenlist_service.go:58-61`、`sysmgr/*_service.go` |
| `SEC-14` | **P2** | 信息泄露 | `GET /web/` 未鉴权暴露全站路由及免登录标记；`getsysconfig` 对任意登录态开放整张参数表 | `syscore/routers/routers.go:84-88`、`sysmgr/sysconfigs_controller.go:84-90` |
| `SEC-17` | **P2** | SSRF | 内置 `httputil` 缺少协议/内网/云元数据 IP 黑名单（SSRF 防护）及响应体大小限制 | `core/util/httputil.go:55-185` |
| `SEC-18` | **P2** | 审计日志 | 审计脱敏遗漏 `secret`/`token`/`key` 与 `PageQuery`；登录/登出/改权限/改配置/清日志存在审计盲区且不记执行结果 | `syscore/logutils/logutils.go:20, 37-62`、`sql/0002_seed_data.sql` |
| `SEC-19` | **P2** | 安全默认值 | `main.go:63` 硬编码 `Debug=true`；配置模板默认 `OpenDataDelete: true`；部分删除接口跳过开关检查且错误码正负不统一 | `main.go:63`、`dbconfig.json` 模板、`sysmgr/syslogopt_controller.go:30-53` |
| `SEC-20` | **P2** | 代理信任链 | 开启 `ProxyProtocol` 时自动信任整个 `127.0.0.0/8`；缺少 L7 HTTP 反向代理（`TrustProxy`）安全配置封装 | `main.go:78-81`、`core/listen.go:52-82`、`core/core.go:25-32` |
| `SEC-21` | **P3** | 安全响应头 | 缺失 `X-Content-Type-Options`/`X-Frame-Options`/`CSP`/`Referrer-Policy`、无 CORS 白名单模板、暴露 `Server: PnWind` | `main.go:153-182`、`core/core.go:30-31` |
| `SEC-22` | **P3** | 抗 DoS | 缺失全局限流与接口级防刷中间件，依赖上层额外补防 | `main.go`、`core/core.go` |

---

## 三、分阶段安全加固路线图

| 阶段 | 时间目标 | 优先级 | 核心安全交付项 | 对应编号 |
|---|---|---|---|---|
| **阶段 1：阻断致命漏洞** | 第 1 周 | **P0 全部清零** | 立即修复登录空用户名校验与 `phone`/`email` 精确非空匹配；后端口令升级为 `bcrypt`/`argon2id` 慢哈希 + `subtle.ConstantTimeCompare`（提供平滑迁移）；收紧 `sysadmin` / `sysrole` 越权边界（保护 `superadmin`、禁止越级赋权与超范围授权）；清理 `0002_seed_data.sql` 中 `r_Users` 的管理权限；废弃或强校验 `syscore/utils` 中的危险 SQL 拼接函数。 | `SEC-01`, `SEC-05`, `SEC-06`, `SEC-10`, `SEC-11` |
| **阶段 2：收紧认证、鉴权与高危模块** | 第 2~3 周 | **P1 全部清零** | 为登录接入账号/IP 限流锁定、真实图形/行为验证码并统一模糊错误提示；改密/改角色/停用角色/删用户立即同步吊销旧 Token 与 `/ws` 连接；`/ws` 复用 `middleware.ParseJWT`、启用 `Origins` 白名单、强绑定 `sender` 为当前登录用户；`pnpartmgr` 加标识符正则白名单与 `pq.QuoteIdentifier`；全量高敏控制器改强类型表单、校验头像 MIME/大小、收紧 `FrameSrc` 为 `http_url`；移除 `./uploads` 公开内联静态挂载或强制 `Download: true` + `nosniff` + 鉴权代理；数据库支持可配 TLS、清理 `pnamqp` 凭据日志；权限键升级为完整页面路径或强制全局唯一校验并收紧 HTTP 方法。 | `SEC-02`, `SEC-03`, `SEC-07`, `SEC-08`, `SEC-09`, `SEC-12`, `SEC-13`, `SEC-15`, `SEC-16` |
| **阶段 3：底座默认安全与纵深防御** | 第 4~5 周 | **P2/P3 收敛** | 在 `PnContext` 建立多租户/数据权限（Data Scope）标准契约与查询助手；修复 `systokenlist` LIKE 转义并统一批量查询为 `= ANY($1)`；关闭或保护 `GET /web/` 路由清单、`getsysconfig` 仅暴露 `public.*`/`web.*` 白名单组；为 `httputil` 补齐 SSRF 安全 `DialContext`；完善操作日志脱敏规则与登录/高敏事件审计覆盖；修复 `Debug`/`OpenDataDelete` 安全默认值、补齐安全响应头、L7 反代信任配置与全局限流中间件。 | `SEC-04`, `SEC-14`, `SEC-17`, `SEC-18`, `SEC-19`, `SEC-20`, `SEC-21`, `SEC-22` |

---

## 四、底座安全信任边界与安全默认值评估

### 4.1 信任边界模型

```mermaid
flowchart LR
    U["不可信公网客户端 / 浏览器"] -->|TCP / L4 PROXY| L["Listener + Optional proxyproto"]
    L --> F["Fiber v3 入口（BodyLimit=500MB, ReadTimeout=0）"]
    F -->|免鉴权| P1["/livez, /readyz"]
    F -->|免鉴权| P2["GET /web/, /api/（路由清单泄露）"]
    F -->|免鉴权| P3["/web/sysauth/auth/*（登录/登出，无限流）"]
    F -->|免鉴权| P4["Static: / -> ./public, /uploads -> ./uploads"]
    F -->|自建弱验签 + 无 Origin 限制| WS["/ws（PnWsChat）"]
    F -->|IsAuthenticated: HS256 + DB tokenlist + DB 菜单按钮| B["8 大 sysmgr 页面控制器"]
    B -->|无 Data Scope / 无 superadmin 隔离| DB["PostgreSQL (sslmode=disable)"]
```

### 4.2 底座安全默认值（Secure by Default）评估矩阵

| 维度 | 当前状态 | 评估结论 | 依据位置 |
|---|---|---|---|
| 路由默认鉴权（Default Deny） | 业务路由默认挂 `IsAuthenticated`，未在 `db_sys_menus` 建按钮行一律拒返 `-30001` | **良好**（但存在末段路径碰撞与 `getsysconfig` 全表豁免） | `main.go:199`、`syscore/middleware/auth_jwt.go:134-140` |
| JWT 签名密钥管理 | 禁止硬编码，启动强制 `len(JwtSecret) >= 32` | **良好**（模板为占位 `change-me`，启动会拦截） | `main.go:84-89` |
| HTTP JWT 验签策略 | 严格 `WithValidMethods([HS256])` + `WithExpirationRequired` + `WithIssuer`；不读 Cookie/Query | **良好**（但 `/ws` 未复用导致退化） | `syscore/middleware/auth_jwt.go:55-79` |
| 错误信息防泄露 | 统一 `ErrorHandler` 屏蔽内部 SQL 与 panic 原文，仅回 `请求编号` | **良好** | `syscore/utils/00_resp_hyper.go:37-60` |
| 运维面（`pprof` / 健康检查） | `pprof` 默认关闭，开启强制绑定 loopback；`/livez` `/readyz` 无内部信息泄露；无在线 Swagger / 代码生成器 | **良好** | `core/listen.go:118-148`、`core/middleware.go:112-121` |
| 口令存储与防爆破 | 无盐 3xMD5 等价明文、无登录限流、验证码未生效、默认超管弱口令 | **高危失守** | `sysauth/auth_controller.go:59-96`、`sql/0002_seed_data.sql:110` |
| 权限边界与防越权 | 缺失 `superadmin` 保护与权限委派上限、`r_Users` 种子含管理写权、无数据权限隔离 | **高危失守** | `sysmgr/sysadmin_service.go`、`sysrole_service.go`、`sql/0002_seed_data.sql:65` |
| SQL 封装安全默认值 | 核心页面多用参数化，但公共工具导出多组未转义拼接函数、`pnpartmgr` 未校表名 | **存在误用陷阱** | `syscore/utils/mgr_funcs.go`、`core/pnpartmgr/pnpartmgr.go` |
| 文件服务与传输加密 | `./uploads` 公开内联静态直出；PostgreSQL 硬编码 `sslmode=disable` | **高危失守** | `main.go:211`、`core/database/database.go:134` |
| 生产开关默认值 | `main.go:63` 写死 `Debug = true`；配置模板默认 `OpenDataDelete: true` | **不安全默认值** | `main.go:63`、`overlay/conf/dbconfig.json:7` |

---

## 五、任务二详细安全漏洞与加固清单

### 第一部分：无 ORM 场景下的 SQL 注入与数据隔离专项

---

#### `[SEC-01]` `[P0]` 底座公共 SQL 拼接助手存在通杀型 SQL 注入风险

- **精确位置**：
  - `syscore/utils/mgr_funcs.go:373-383`（`IdsSliceToStrV2`）
  - `syscore/utils/mgr_funcs.go:394-404`（`CodesSliceToStr`）
  - `syscore/utils/mgr_funcs.go:468-515`（`DbInsert`、`DbInsertReturnID`、`DbUpdate`）
  - `syscore/utils/generateUpsertSQL.go:15-187`（`GenerateUpsertSQL`、`GenerateUpsertSQLEx`）
- **关键代码**：
  ```go
  // syscore/utils/mgr_funcs.go:373-383
  func IdsSliceToStrV2[T int64 | string](ids []T) string {
      s := ""
      for _, v := range ids {
          s += "'"
          s += fmt.Sprintf("%v", v) // 对 string 零转义！直接包裹单引号
          s += "'"
          s += ","
      }
      s1 := s[:len(s)-1]
      return s1
  }

  // syscore/utils/mgr_funcs.go:394-404
  func CodesSliceToStr(ids any) string {
      ...
      return "'" + strings.Join(idArr, "','") + "'" // 对字符串零转义！
  }

  // syscore/utils/mgr_funcs.go:468-515
  func DbUpdate(db *sqlx.DB, tableName string, data map[string]any, condition map[string]any) (sql.Result, error) {
      ...
      for k, v := range data {
          keyStr += fmt.Sprintf("%s%s=$%d", split, k, p) // 列名直接拼接
      }
      for k, v := range condition {
          conditionStr += fmt.Sprintf("%s%s$%d", split, k, p) // 条件表达式键直接拼接，无空条件守卫
      }
      strSQL := fmt.Sprintf("update %s SET %s WHERE %s", tableName, keyStr, conditionStr)
      return db.Exec(strSQL, binding...)
  }
  ```
- **触发条件与影响路径**：
  - 虽然 `PnWind` 自身现有的 8 个页面已改为参数化查询（`sysmenus`/`sysrole` 调用 `GenerateUpsertSQL` 时 `fields` 为代码常量），但上述 7 个函数均为**公共导出函数**，归属业务公共工具包 `syscore/utils`。
  - 任何基于 `PnWind` 的业务开发者只要调用 `IdsSliceToStrV2[string]` / `CodesSliceToStr` 构造 `WHERE code IN (...)`，或将反序列化自请求体的 `map[string]any` 传给 `DbInsert` / `DbUpdate` / `GenerateUpsertSQL`，攻击者即可通过单引号或畸形键名闭合 SQL 语法，造成**通杀型任意 SQL 注入（拖库、篡改权限、删表）**。
  - 此外 `GenerateUpsertSQL` 在所有字段被跳过时还会产出非法 SQL（`INSERT INTO tbl () VALUES () ... DO UPDATE SET ;`）。
- **代码级修复方案**：
  1. 彻底移除或废弃 `IdsSliceToStrV2`、`CodesSliceToStr`（全部改用 PostgreSQL 原生 `= ANY($1)` + `pq.Array(slice)` 或 `sqlx.In` + `db.Rebind`，并在调用前检查空切片）。
  2. 为 `DbInsert`、`DbInsertReturnID`、`DbUpdate`、`GenerateUpsertSQL` 强制增加 SQL 标识符白名单正则校验 + `pq.QuoteIdentifier` 引用，并对空 `data`/`condition`/`updateFields` 返回明确错误：
  ```go
  var safeIdentRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

  func quoteIdent(name string) (string, error) {
      if !safeIdentRe.MatchString(name) {
          return "", fmt.Errorf("非法 SQL 标识符: %q", name)
      }
      return pq.QuoteIdentifier(name), nil
  }

  // 安全 IN 查询范式（替代 CodesSliceToStr / IdsSliceToStrV2）
  // PostgreSQL 推荐：
  //   db.SelectContext(ctx, &list, "SELECT ... FROM tbl WHERE code = ANY($1)", pq.Array(codes))
  // 跨驱动通用（需先判断 len(codes) == 0）：
  //   q, args, err := sqlx.In("SELECT ... FROM tbl WHERE code IN (?)", codes)
  //   q = db.Rebind(q)
  ```
- **验证方式**：
  为 `syscore/utils` 编写安全单元测试：向 `DbInsert`/`DbUpdate`/`GenerateUpsertSQL` 传入含单引号、空格、分号、注释符的表名或字段名，断言全部返回错误且不执行 SQL；验证空切片传入批量查询封装时安全返回空结果而不报 SQL 语法错或 Panic。

---

#### `[SEC-02]` `[P1]` 导出 API `PnPartitionManager` 拼接表名执行 DDL 未做标识符校验与转义

- **精确位置**：`core/pnpartmgr/pnpartmgr.go:90-131`（`checkPartitionExists`、`createPartition`）、`core/pnpartmgr/pnpartmgr.go:170-219`（`CheckAndCreatePartitions`）、`core/pnpartmgr/pnpartmgr.go:643-684`（`CheckPartitions`、`CheckPartitionsAll`）
- **关键代码**：
  ```go
  // core/pnpartmgr/pnpartmgr.go:103-128
  partitionName := fmt.Sprintf("%s_%s", tableName, partitionDate.Format("200601"))
  ...
  createSQL := fmt.Sprintf(`
      CREATE TABLE %s PARTITION OF %s
      FOR VALUES FROM ('%s') TO ('%s')
  `, partitionName, tableName, startDate.Format("2006-01-02"), endDate.Format("2006-01-02"))
  ```
- **触发条件与影响路径**：
  - 当前 `main.go:124` 传入的是写死数组 `[]string{"db_demo_partition"}`，文档第 7 行亦提醒「不要把请求里的值当表名」。
  - 然而 `PnPartitionManager` 是底座导出的通用组件，若下游业务开发「分区表管理页面」或从数据库配置读取分区表清单时直接将 `tableName` 传入 `CheckPartitions`，攻击者即可注入任意 DDL/DML 语句（PostgreSQL 单 `Exec` 若无参数可走简单查询协议执行多语句！）。
  - 另：`GetPartitions`（`pnpartmgr.go:336, 406-415`）虽仅拼接 `int`/`int64` 类型安全数字，但仍建议统一改为 `$n` 参数化并限制 `MaxLevel` 上界（如 `<= 10`）。
- **代码级修复方案**：
  在 `pnpartmgr` 入口严格校验 `tableName` 格式（仅允许 `table` 或 `schema.table`，每段匹配 `^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`）并使用 `pq.QuoteIdentifier` 分段转义：
  ```go
  func quoteQualifiedTable(tableName string) (quotedTable, quotedPart string, suffix string, err error) {
      parts := strings.Split(tableName, ".")
      if len(parts) > 2 {
          return "", "", "", fmt.Errorf("非法表名: %q", tableName)
      }
      for _, p := range parts {
          if !safeIdentRe.MatchString(p) {
              return "", "", "", fmt.Errorf("非法 SQL 标识符: %q", p)
          }
      }
      if len(parts) == 2 {
          return pq.QuoteIdentifier(parts[0]) + "." + pq.QuoteIdentifier(parts[1]),
              pq.QuoteIdentifier(parts[0]) + ".", parts[1], nil
      }
      return pq.QuoteIdentifier(parts[0]), "", parts[0], nil
  }
  ```
- **验证方式**：
  编写单测向 `CheckAndCreatePartitions` 传入含分号、引号、空格、3 段点号的表名，断言在发往数据库之前即被拒绝返回错误。

---

#### `[SEC-03]` `[P1]` 无 ORM 底座缺失多租户与服务端数据权限（Data Scope）隔离基础设施，存在跨部门水平越权风险

- **精确位置**：
  - `core/pncontext/pncontext.go:16-28`（`TokenInfo` 仅暴露 `GetUserId()`）
  - `sql/0001_create_tables.sql`（系统表无 `tenant_id`，`db_sys_admin` 虽有 `dept_id` 但 `db_sys_tokenlist` 未存 `dept_id` / `data_scope`）
  - `sysmgr/sysadmin_service.go:50-70, 151-237`（列表、修改、删除、重置密码、改角色均无部门/范围校验）
  - `sysmgr/sysdept_service.go`、`sysmgr/sysusers_service.go`
- **关键代码**：
  ```go
  // sysmgr/sysadmin_service.go:67-70
  if params.DeptId > 0 {
      dbParams["dept_id"] = params.DeptId // 完全信任前端提交的 dept_id；传 0 即可看全公司所有部门管理员！
      strWhere += " AND dept_id=:dept_id"
  }

  // sysmgr/sysadmin_service.go:159-169（Update / Delete / SwitchState / ResetPwd / RoleSave 同理）
  _, err = pnctx.DB.Exec(`UPDATE db_sys_admin SET ... WHERE id=$10`, ..., form.Id)
  // 仅按前端提交的 id 定位，无任何 tenant_id / dept_id / 数据权限条件！
  ```
- **触发条件与影响路径**：
  - 在无 ORM 全局 Scope / Hook 的手写 `sqlx` 底座下，数据隔离完全依赖底座契约与查询助手兜底。
  - 现状中：`TokenInfo` 未携带 `DeptId`、`TenantId`、`DataScope`；所有 `sysmgr` 的 `SELECT`/`UPDATE`/`DELETE` 仅按菜单按钮做**功能权限（RBAC）**校验，完全不做**行级数据归属（IDOR / BOLA）**校验。
  - 当多部门或多租户业务基于 `PnWind` 落地时，任何持有列表/编辑/删除按钮权限的部门管理员，只需修改请求体中的 `dept_id` 或目标记录 `id`，即可**水平越权读写、篡改、删除其他部门乃至跨租户的数据**。
  - 同时提示：未来扩展动态 `WHERE` 拼接时，必须规范用括号包裹业务 `OR` 条件（如 `WHERE tenant_id = :tenant_id AND (username LIKE :q OR real_name LIKE :q)`），避免因缺括号导致 `AND ... OR ...` 短路绕过租户隔离（注：当前 `sysadmin_service.go:57` 与 `syslogopt_service.go:65` 已有括号包裹 `OR` 条件，是良好写法，应沉淀为底座强制规范）。
- **代码级修复方案**：
  1. 在 `core/pncontext` 扩展认证上下文接口与数据范围枚举（全部 / 本部门及子部门 / 仅本部门 / 仅本人），所有租户与部门标识严格从服务端可信 `db_sys_tokenlist` / `db_sys_admin` 载入 `c.Locals`，绝不信任前端入参覆盖。
  2. 为无 ORM 手写 SQL 封装底座级作用域构造器 `ScopeWhere(pnctx, alias)`，强制在 `SELECT`/`UPDATE`/`DELETE` 拼接带括号的隔离条件：
  ```go
  // 推荐底座 DataScope 助手形态（强制来自服务端可信上下文）
  type DataScope struct {
      TenantID int64   // 多租户模式下必选
      DeptIDs  []int64 // 服务端递归展开的可见部门集合
      UserID   string
      IsSuper  bool
  }

  // AppendScope 为主表别名 alias 强制附加隔离条件（外层自带括号，防止 OR 短路）
  func AppendScope(where string, args map[string]any, alias string, scope DataScope) string {
      if scope.IsSuper {
          return where
      }
      prefix := ""
      if alias != "" {
          prefix = alias + "."
      }
      args["_scope_dept_ids"] = pq.Array(scope.DeptIDs)
      return where + fmt.Sprintf(" AND (%sdept_id = ANY(:_scope_dept_ids))", prefix)
  }
  ```
- **验证方式**：
  构建两部门/两租户集成测试：部门 A 管理员调用 `sysadmin/list`（传 `dept_id=部门B` 或 `0`）与 `sysadmin/edit`（传部门 B 管理员 `id`），断言列表不返回部门 B 记录、编辑/删除返回无权限或 0 行受影响。

---

#### `[SEC-04]` `[P2]` `systokenlist` 遗漏 `EscapeLikeParam` 导致 LIKE 通配符注入及批量 `IN` 手写拼接示范风险

- **精确位置**：
  - `sysmgr/systokenlist_service.go:58-61`（`ReadList`）
  - `sysmgr/sysadmin_service.go:182-188`、`sysconfigs_service.go:113-120`、`sysdept_service.go:83-88`、`syslogopt_service.go:121-126`、`sysmenus_service.go:234-239`、`sysrole_service.go:118-123`、`systokenlist_service.go:114-119`、`sysusers_service.go:204-209`
- **关键代码**：
  ```go
  // sysmgr/systokenlist_service.go:58-61
  if params.Ip != "" {
      dbParams["ip"] = "%" + params.Ip + "%" // 遗漏 utils.EscapeLikeParam！
      strWhere += " AND ip LIKE :ip"         // 遗漏 ESCAPE '\'！
  }
  ```
- **触发条件与影响路径**：
  1. `SysTokenListService.ReadList` 是全仓唯一漏掉 `utils.EscapeLikeParam` 的模糊搜索，传入 `%` / `_` 将按通配符解释，可绕过精确前缀检索或制造高代价匹配。
  2. 8 个业务服务的 `Delete` 均示范了 `fmt.Sprintf("... WHERE id IN (%s)", strings.Join(idStrs, ","))` 写法。虽然此处 `ids` 为强类型 `[]int64` 不构成当前注入，但作为底座范本（`AGENTS.md` 要求新页面照 `sysdept` 写）极易被业务开发者套用到 `[]string` 编码列表上，酿成严重 SQL 注入。
- **代码级修复方案**：
  1. `systokenlist_service.go:59-60` 改为：
     ```go
     dbParams["ip"] = utils.EscapeLikeParam(params.Ip)
     strWhere += ` AND ip LIKE :ip ESCAPE '\'`
     ```
  2. 将全部 8 处 `Delete` 范本统一改为参数化 `WHERE id = ANY($1)` + `pq.Array(ids)`，从底座范例根除 `IN (%s)` 拼接习惯。
- **验证方式**：
  向 `systokenlist/list` 传入 `ip: "%"` 与 `ip: "127_0"`，断言仅匹配字面量含 `%` 或 `_` 的记录而不匹配所有在线会话。

---

### 第二部分：认证、口令与会话管理安全专项

---

#### `[SEC-05]` `[P0]` 口令采用无盐客户端三次 MD5（Pass-the-Hash）、非常量时间比对、默认弱口令与可预测初始密码

- **精确位置**：
  - `sysauth/auth_controller.go:80-96`（`Page_Login` 密码与二次密码校验）
  - `sysmgr/sysadmin_service.go:121-126`（`Insert` 3xMD5 + 默认密码 `userId+"888"`）
  - `sysmgr/sysadmin_service.go:215-222`（`ResetPwd` 直接将客户端值入库，无强度/格式校验）
  - `sysmgr/sysusers_service.go:120-135, 180-197`（`Insert` / `ResetPassword` 未哈希直接入库 `password` 与 `pay_password`）
  - `sql/0002_seed_data.sql:109-110`（内置 `superadmin`/`admin`/`admin123`）
- **关键代码**：
  ```go
  // sysauth/auth_controller.go:81, 93
  if uLogindata.Password != user.Password { ... }    // 1) 无盐 3xMD5 直接比对（Pass-the-Hash）；2) 非常量时间 !=
  ...
  if uLogindata.Password2 != password2 { ... }       // 同上

  // sysmgr/sysadmin_service.go:122-126
  pass := form.Password
  if pass == "" {
      pass = userId + "888" // 可预测默认密码（如 u2888、u3888）！
  }
  hashed := util.Md5(util.Md5(util.Md5(pass)))
  ```
- **触发条件与影响路径**：
  1. **Pass-the-Hash（哈希直通登录）**：数据库 `db_sys_admin.password` 存的就是登录接口直接接收的字符串。一旦数据库备份、只读账号或日志泄露该列，攻击者**无需破解即可原样提交该 32 位串直接登录任意管理员（含 `superadmin`）**。
  2. **极速离线爆破**：MD5 无随机盐且计算极快（3 次迭代仍可在普通 GPU 上达十亿级/秒），相同密码对应相同密文，彩虹表可瞬间还原。
  3. **可预测初始密码与默认弱超管**：新增管理员不填密码即自动生成 `u2888`/`u3888`；初始库内置 `admin/admin123` 且无首次登录强制改密机制；`SysUsersService` 甚至直接将表单 `Password`/`PayPassword` 原样写入数据库（其中 `pay_password` 为资金密码！）。
  4. **时序侧信道**：使用普通 `!=` 而非 `crypto/subtle.ConstantTimeCompare`。
  5. **数据库列宽隐患**：`db_sys_admin.password` 为 `varchar(50)`（`0001_create_tables.sql:11-12`），无法直接容纳 60 字节的 bcrypt 哈希或 ~97 字节的 Argon2id 哈希，升级时须同步放宽至 `varchar(255)`。
- **代码级修复方案**：
  1. 扩展 `db_sys_admin.password` 与 `password2` 列为 `varchar(255)`（附升级脚本）。
  2. 服务端使用 `golang.org/x/crypto/bcrypt`（`go.mod:77` 已引入 `golang.org/x/crypto v0.59.0`！）或 `argon2id` 对提交凭证再做**加随机盐的慢哈希**（兼容平滑过渡：若库内为 `$2a$`/`$2b$` 则走 `bcrypt.CompareHashAndPassword`；若为历史 32 位 hex 则用 `subtle.ConstantTimeCompare` 校验通过后**立即自动原地升级为 bcrypt 哈希**）：
  ```go
  import (
      "crypto/subtle"
      "strings"
      "golang.org/x/crypto/bcrypt"
  )

  func hashPassword(raw string) (string, error) {
      b, err := bcrypt.GenerateFromPassword([]byte(raw), 12)
      return string(b), err
  }

  func verifyPassword(stored, submitted string) (ok bool, needUpgrade bool) {
      if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") {
          return bcrypt.CompareHashAndPassword([]byte(stored), []byte(submitted)) == nil, false
      }
      // 兼容过渡期：常量时间比对后标记升级
      if len(stored) == len(submitted) && subtle.ConstantTimeCompare([]byte(stored), []byte(submitted)) == 1 {
          return true, true
      }
      return false, false
  }
  ```
  3. 禁止 `userId + "888"` 这类可预测默认密码：新增管理员强制填写高强度密码，或使用 `crypto/rand` 生成 16 位随机初始口令仅在创建响应展示一次并标记首次登录强制改密；同步在 `SysUsersService.Insert` 与 `ResetPassword` 中对 `password`、`pay_password` 统一执行服务端 `bcrypt` 哈希。
- **验证方式**：
  单元测试验证：（1）同一明文两次哈希密文不同且长度合规；（2）原库哈希无法作为登录输入再次通过 `verifyPassword`；（3）新增管理员不填密码被拒绝或返回高熵随机密码；（4）`admin123` 首次登录受强制改密标记约束。

---

#### `[SEC-06]` `[P0]` 登录表单缺 `required` 校验且 `OR phone=$1 OR email=$1` 匹配空串，空用户名可直接命中 `superadmin`

- **精确位置**：`sysauth/auth_controller.go:47-67`（`Page_Login`）、`sql/0001_create_tables.sql:16-17, 27-28`、`sql/0002_seed_data.sql:109-110`
- **关键代码**：
  ```go
  // sysauth/auth_controller.go:47-67
  type UserLogindata struct {
      Username  string `json:"username" xml:"username" form:"username"` // 无 validate:"required"！
      Password  string `json:"password" xml:"password" form:"password"` // 无 validate:"required"！
      Password2 string `json:"password2"`
      Code      string `json:"code" xml:"code" form:"code"`
  }
  ...
  err = db.Get(&user,
      "select user_id, username, password, password2, avatar, roles, status from db_sys_admin "+
      "where ((user_id=$1) or (username=$1) or (phone=$1) or (email=$1)) and deleted_at is null",
      uLogindata.Username)
  ```
  同时核对建表与初始数据：
  - `sql/0001_create_tables.sql:16-17`：`phone varchar(50) NOT NULL DEFAULT ''`，`email varchar(100) NOT NULL DEFAULT ''`，**均无 `UNIQUE` 约束**！
  - `sql/0002_seed_data.sql:109-110`：`superadmin` 记录未填 `phone` 与 `email`，数据库中两列均为 `''`！
- **触发条件与影响路径**：
  1. **空用户名命中 `superadmin`**：客户端提交 `{"username": "", "password": "..."}` 时，`pnctx.Bind` 校验直接放行，SQL 执行 `WHERE (phone = '' OR email = '') AND deleted_at IS NULL`。因为 `superadmin` 的 `phone` 和 `email` 默认皆为空串且为表内首条记录，`db.Get` 直接返回 `superadmin` 记录！攻击者**无需知晓超管登录名**（即便运维已将 `admin` 改为隐蔽用户名），传空串即可对 `superadmin` 执行密码撞库或状态探测。
  2. **非唯一 `phone`/`email` 身份错配与账号混淆**：`db_sys_admin` 的 `phone`/`email` 没有唯一约束（`sysadmin_service.go` 也不校验重复）。若存在两位管理员共享同一部门联系电话/公共邮箱，或某管理员的 `phone`/`email` 恰好设为另一管理员的 `username`，登录时 `db.Get`（无 `ORDER BY` / `LIMIT`）返回不确定行，造成无法登录或错登他人状态校验链路。
- **代码级修复方案**：
  1. 为 `UserLogindata` 增加严格校验标签：
     ```go
     type UserLogindata struct {
         Username  string `json:"username"  validate:"required,min=1,max=100" label:"用户名" trim:"true"`
         Password  string `json:"password"  validate:"required,min=1,max=128" label:"密码"`
         Password2 string `json:"password2" validate:"omitempty,max=128"`
         Code      string `json:"code"      validate:"omitempty,max=16"`
     }
     ```
  2. SQL 禁止用空串匹配 `phone`/`email`（且若允许多字段登录，应使用部分唯一索引 `CREATE UNIQUE INDEX ... ON db_sys_admin (phone) WHERE phone <> '' AND deleted_at IS NULL`，或仅按 `username` 精确匹配登录）：
     ```sql
     SELECT user_id, username, password, password2, avatar, roles, status
     FROM db_sys_admin
     WHERE deleted_at IS NULL
       AND (
         user_id = $1
         OR username = $1
         OR (phone <> '' AND phone = $1)
         OR (email <> '' AND email = $1)
       )
     LIMIT 2
     ```
     若查出 `len(users) != 1` 则统一拒返登录失败，彻底杜绝多行不确定命中。
- **验证方式**：
  编写 `httptest` 安全单测：提交 `{"username": "", "password": "..."}` 与 `{"username": "   ", "password": "..."}`，断言直接返回参数校验失败 `-20002`（不查询数据库）；模拟两名管理员共用同一手机号时拒绝歧义登录。

---

#### `[SEC-07]` `[P1]` 登录接口缺失防爆破限流、验证码为空壳，且存在账号/状态/在线态枚举预言机

- **精确位置**：`sysauth/auth_controller.go:59-96, 145-148`（`Page_Login`）
- **关键代码**：
  ```go
  // sysauth/auth_controller.go:59-83
  //验证码检测  <--- 仅有注释，零校验逻辑！
  var err error
  var user SysAdmin
  err = db.Get(&user, ...)
  if err != nil {
      return pnctx.RespErr(utils.Resp_code_loginFail10002, ...) // 暴露：用户不存在
  }
  if user.Status == -1 { return ...10031 } // 密码校验前暴露：被禁用
  else if user.Status == -2 { return ...10032 } // 暴露：被冻结
  else if user.Status == 0 { return ...10033 }  // 暴露：已停用
  if uLogindata.Password != user.Password {
      return pnctx.RespErr(utils.Resp_code_loginFail10030, ...) // 暴露：密码错误（反向确认账号存在且启用）
  }
  ```
- **触发条件与影响路径**：
  1. **无限速暴力破解**：攻击者可每秒发起数千次并发登录请求对所有管理员账号进行口令爆破，既无 IP 速率限制、无账号级失败计数锁定，也没有一次性验证码阻断。
  2. **多维度枚举预言机**：未登录攻击者可通过返回码精确分辨（a）用户名/手机号/邮箱是否注册，（b）账号处于禁用/冻结/停用还是正常状态，（c）在线状态（返回 `-10034` 表明目标管理员此刻在线）。
  3. **二次密码默认退化**：绝大多数账号 `password2 == ""`，`auth_controller.go:90-92` 将空二次密码等同登录密码，导致单点顶号二次验证形同虚设。
- **代码级修复方案**：
  1. 实现并发安全的登录防爆破守卫（按 `ip` 与 `username` 双维度滑动窗口计数，例如单账号连续失败 5 次锁定 15 分钟、单 IP 每分钟上限 20 次；注意**带容量上限与定期淘汰机制**，防止攻击者随机用户名打爆内存 map！）。
  2. 统一将「用户不存在 / 密码错误 / 账号停用」收敛为同一模糊错误提示（如「账号或密码错误，或账号不可用」），即使账号不存在也执行一次等耗时的虚拟 `bcrypt` 计算消除耗时差异。
  3. 若前端启用验证码，必须使用 `crypto/rand` 生成一次性验证码并绑定服务端存储（校验一次即删、有效期 ≤2 分钟，防重放）。
- **验证方式**：
  安全回归测试：连续 6 次错误密码尝试后第 7 次（即使传正确密码）被拒绝锁定；不存在账号与错误密码返回完全一致的错误码和文案。

---

#### `[SEC-08]` `[P1]` 改密、改角色、撤权、用户冻结/删除后旧会话未立即失效（最长滞留 72h），且状态/角色校验存在边界漏洞

- **精确位置**：
  - `syscore/middleware/auth_jwt.go:26, 118-128, 163`（`TokenLife = 72h`，直接信任 `db_sys_tokenlist.menuset` 登录时快照）
  - `sysmgr/sysadmin_service.go:151-175`（`Update` 改 `roles` 时不删令牌）、`215-222`（`ResetPwd` 不删令牌）、`231-237`（`RoleSave` 不删令牌）
  - `sysmgr/sysrole_service.go:37-41`（`MenuSetSave` 修改角色权限后不刷新/吊销相关在线令牌）、`95-111`（`Update` 停用角色或改 `code` 后不吊销在线令牌）
  - `sysmgr/sysusers_service.go:138-155, 180-211`（修改状态为冻结/注销、重置密码、软删除均未清理 `db_sys_tokenlist` 中 `user_type=2` 的记录）
  - `sysauth/auth_controller.go:71-78, 106-116`（状态黑名单 + 所有角色被停用时仍可登录）
  - `syscore/PnWebSocket/PnWsChat.go`（管理员在在线用户页踢人或封禁账号时，已建立的 `/ws` 连接永不断开）
- **关键代码**：
  ```go
  // sysauth/auth_controller.go:71-78
  if user.Status == -1 { ... } else if user.Status == -2 { ... } else if user.Status == 0 { ... }
  // 黑名单！任何非 -1/-2/0 的异常状态（如 2、99）均直接放行！

  // sysauth/auth_controller.go:106-116
  err = db.Select(&roleMenuSets, "select menuset from db_sys_role where code = any($1) and status = 1 order by id", user.Roles)
  // 若该管理员所有角色都已停用（status=0）或已被删除，len(roleMenuSets)==0 但 err==nil，照常签发 Token！
  ```
- **触发条件与影响路径**：
  1. 管理员账号疑似被盗后，运维执行「重置密码」或「收回高危角色/回收角色菜单权限」，但窃取了旧 JWT 的攻击者在未来长达 **72 小时** 内仍可持原令牌继续行使已被收回的全部高危权限！
  2. 员工离职或被管理员强制踢下线后，其已建立的 WebSocket `/ws` 连接仍可继续接收全员上线/下线系统通知并向全员发送广播消息。
  3. 仅拥有停用角色的管理员仍可登录（甚至 `superadmin` 即使其 `r_AdminSuper` 角色被停用，因硬编码跳过权限检查仍保有最高权限）；`refreshToken` 复用同一 72h 长效 `accessToken`（`auth_controller.go:177-178`），放大了令牌泄露窗口。
- **代码级修复方案**：
  1. **统一会话吊销**：在 `SysAdminService.ResetPwd`、`RoleSave`、`Update`（当 `roles` 变更或 `status != 1`）、`SysRoleService.MenuSetSave`、`Update`（按 `roles @> ARRAY[code]` 匹配受影响令牌）以及 `SysUsersService` 停用/重置密码/删除时，**在同一事务内删除对应 `db_sys_tokenlist` 记录**，并回调 `PnChatCenter` 强制断开对应 `UserId` 的活跃 `/ws` 连接。
  2. **收紧登录准入白名单**：`auth_controller.go:71` 改为白名单 `if user.Status != 1 { return ... }`；第 110 行后检查 `if len(roleMenuSets) == 0 { return ...Resp_code_loginFail10005 }`。
  3. 缩短 `TokenLife`（如访问令牌 2~8 小时，配套独立一次性可轮换 RefreshToken），或对敏感操作要求实时查库/短期缓存校验角色权限而非永久依赖 72 小时静态快照。
- **验证方式**：
  集成安全测试：（1）登录获取 Token 后调用 `resetpwd` / `rolesave` / `menusetsave`，立刻用旧 Token 访问接口，断言返回 HTTP 401；（2）停用角色后登录，断言返回 `-10005` 拒绝登录。

---

#### `[SEC-09]` `[P1]` WebSocket `/ws` 鉴权退化、缺失 Origin 校验（CSWSH）、响应头回显 JWT 及消息发送者可任意伪造

- **精确位置**：`syscore/PnWebSocket/PnWsChat.go:263-268, 293-359, 363`
- **关键代码**：
  ```go
  // syscore/PnWebSocket/PnWsChat.go:301-303
  token, err := jwt.ParseWithClaims(AccessToken, &authmodels.LoginClaims{}, func(token *jwt.Token) (interface{}, error) {
      return []byte(authmodels.SecretKey), nil
  }) // 未传 WithValidMethods([HS256])、WithExpirationRequired()、WithIssuer()！

  // syscore/PnWebSocket/PnWsChat.go:351 & 363
  ctx.Response().Header.Set(SecWebsocketProtocol, AccessToken) // 将完整 JWT 回显到响应头（容易进反向代理访问日志）
  ...
  app.Get("/ws", websocket.New(func(con *websocket.Conn) { ... })) // 未传 Config.Origins -> 默认放行任意 Origin（websocket.go:146）！

  // syscore/PnWebSocket/PnWsChat.go:265-268
  sender := MsgInfo["sender"].(string) // 完全信任客户端传来的 sender！
  c.WsSendMsg(msgtype, msgevent, sender, target, msgdata)
  ```
- **触发条件与影响路径**：
  1. **JWT 验签退化**：未使用统一的 `middleware.ParseJWT`，导致缺失算法白名单锁定（允许 `HS384`/`HS512`）、缺失 `exp` 必需校验和 `iss` 校验。
  2. **跨站 WebSocket 劫持（CSWSH）风险**：`websocket.New` 默认 `allowAllOrigins = true`（已核验 `gofiber/contrib/v3/websocket@v1.2.14/websocket.go:146`）。尽管当前通过 `Sec-Websocket-Protocol` 传 Token 缓解了纯 Cookie 自动附带风险，但缺失 Origin 白名单仍是明显的防线缺口；且在响应头回显完整 JWT 易导致凭据落入 Nginx/CDN 日志。
  3. **身份冒充与伪造系统通知**：任意普通登录用户连接 `/ws` 后，可构造 `{"msgtype":"sysnotice","msgevent":"logout","sender":"system","target":"all","msgdata":"..."}`，以 `"system"` 或任意高管名义向全员广播虚假系统通告或私信钓鱼内容。
  4. **前缀误拦截**：`app.Use("/ws", ...)`（第 293 行）会对 `/ws/foo` 等任意子路径执行 DB 查询和更新。
- **代码级修复方案**：
  1. `/ws` 鉴权直接复用 `middleware.ParseJWT(AccessToken, false)` 与单条 `UPDATE ... RETURNING`，并将路由改为精确匹配（挂载到同一 `app.Get("/ws", wsAuth, websocket.New(..., websocket.Config{Origins: allowedOrigins}))`）。
  2. 改用短期一次性 WS 握手票据（通过已鉴权 HTTP 接口换取 30s 一次性 ticket）替代把长效 JWT 放在 `Sec-Websocket-Protocol` 中传输与回显。
  3. 在 `con.ReadMessage()` 读协程中强制由服务端注入 `sender = currentClient.Key`，彻底忽略客户端提交的 `sender` 字段，且禁止客户端发送 `msgtype == "sysnotice"` 系统消息类型。
- **验证方式**：
  测试使用非白名单 `Origin` 头发起 `/ws` 握手返回 `403`；使用无 `exp` 或非 `HS256` 令牌握手返回 `401`；发送伪造 `sender: "system"` 的消息，验证广播出的 `sender` 被服务端强制覆写为真实登录用户标识或被拒绝。

---

### 第三部分：授权模型、Fiber 路由与 RBAC / Mass Assignment 越权专项

---

#### `[SEC-10]` `[P0]` 高危 RBAC 垂直越权：普通管理员可接管 `superadmin`、自我赋权 `r_AdminSuper` 或超范围给角色授权

- **精确位置**：
  - `sysmgr/sysadmin_service.go:112-143`（`Insert` 允许指定任意 `roles`）
  - `sysmgr/sysadmin_service.go:151-175`（`Update` 允许修改 `superadmin` 及赋予任意 `roles`）
  - `sysmgr/sysadmin_service.go:178-202`（`Delete`/`SwitchState` 允许删除/停用 `superadmin`）
  - `sysmgr/sysadmin_service.go:215-222`（`ResetPwd` 允许任意持有 `m_sysadmin:resetpwd` 者重置 `superadmin` 的 `password` 和 `password2`！）
  - `sysmgr/sysadmin_service.go:231-237`（`RoleSave` 允许给自己或他人分配 `r_AdminSuper` 或任意角色）
  - `sysmgr/sysrole_service.go:37-41`（`MenuSetSave` 允许持有 `m_sysrole:menusetsave` 者给任意角色写入任意权限键）
- **关键代码**：
  ```go
  // sysmgr/sysadmin_service.go:215-222
  func (c *SysAdminService) ResetPwd(pnctx *pncontext.PnContext, id int64, newPwd, newPwd2 string) (err error) {
      ...
      _, err = pnctx.DB.Exec(`UPDATE db_sys_admin SET password=COALESCE(NULLIF($1,''),password),
          password2=COALESCE(NULLIF($2,''),password2) WHERE id=$3`, newPwd, newPwd2, id)
      return
  }

  // sysmgr/sysrole_service.go:37-41
  func (c *SysRoleService) MenuSetSave(pnctx *pncontext.PnContext, dataForm *models.SysRole_MenuSetSaveForm) (err error) {
      dbParams := util.StructToMap(*dataForm, "db")
      _, err = pnctx.DB.NamedExec("UPDATE db_sys_role set menuset=:menuset where id=:id;", dbParams)
      return err
  }
  ```
- **触发条件与影响路径**：
  - 以默认预置的次级管理角色 `r_AdminSystem`（`sql/0002_seed_data.sql:67`）为例：它故意未被授予 `m_sysusers:*`、`m_systokenlist:*`、`m_syslogopt:*` 权限，却拥有 `m_sysadmin:resetpwd`、`m_sysadmin:rolesave`、`m_sysadmin:edit`、`m_sysrole:menusetsave`。
  - **路径 A（直接接管超管）**：持有 `m_sysadmin:resetpwd` 的普通管理员只需对 `id=1`（`superadmin`）调用 `POST /web/sysmgr/sysset/sysadmin/resetpwd` 重置 `new_pwd` 与 `new_pwd2`，随后即可以 `superadmin` 身份顶号登录，获得全站无限制超级权限（包括清空审计日志）。
  - **路径 B（自我角色提权）**：持有 `m_sysadmin:rolesave` 或 `m_sysadmin:edit` 的管理员直接把自己的 `roles` 改为 `["r_AdminSuper"]`，重新登录后即拥有全部菜单权限。
  - **路径 C（角色权限膨胀）**：持有 `m_sysrole:menusetsave` 的管理员可直接向自己所属角色写入全量 `db_sys_menus` 权限键（甚至修改 `r_AdminSuper` 的权限）。
  - **路径 D（破坏超管导致锁死）**：普通管理员可经 `del` / `switch` 软删除或停用 `superadmin`。
- **代码级修复方案**：
  1. **保护 `superadmin` 铁律**：在 `SysAdminService` 的 `Update`/`Delete`/`SwitchState`/`ResetPwd`/`RoleSave` 中，先查目标行 `user_id`，若目标为 `"superadmin"` 且操作者不是 `"superadmin"`（且禁止删除/停用 `superadmin` 自身），一律返回 `pncontext.NewError(utils.Resp_code_authFail30002, "无权操作超级管理员")`。
  2. **权限委派子集约束（No Privilege Escalation）**：
     - 非 `superadmin` 调用 `MenuSetSave` 时：禁止修改 `r_AdminSuper` 等内置高权角色，且**提交的 `dataForm.MenuSet` 必须是操作者当前自身权限集合的子集**（不能授予自己都没有的权限，且不得修改自己正在使用的角色权限）。
     - 非 `superadmin` 调用 `Insert`/`Update`/`RoleSave` 分配 `roles` 时：校验所选角色均存在且启用、排除 `r_AdminSuper`，且目标角色集合对应的权限并集必须是操作者自身权限的子集；禁止管理员通过接口自行修改自己的角色。
  ```go
  // 权限子集校验示例（非 superadmin 强制执行）
  func ensurePermSubset(pnctx *pncontext.PnContext, requested []string) error {
      if pnctx.UserId() == "superadmin" {
          return nil
      }
      tok, _ := pnctx.TokenList.(*models.SysTokenList)
      if tok == nil {
          return pncontext.NewError(utils.Resp_code_authFail30002, "无权授权")
      }
      owned := make(map[string]struct{}, len(tok.UserMenuSet))
      for _, p := range tok.UserMenuSet {
          owned[p] = struct{}{}
      }
      for _, req := range requested {
          if _, ok := owned[req]; !ok {
              return pncontext.NewError(utils.Resp_code_authFail30002, "不能授予超出自身范围的权限")
          }
      }
      return nil
  }
  ```
- **验证方式**：
  使用 `r_AdminSystem` 测试账号分别调用：（1）`sysadmin/resetpwd` 目标为 `superadmin`；（2）`sysadmin/rolesave` 给自己赋 `r_AdminSuper`；（3）`sysrole/menusetsave` 给自己角色加 `m_syslogopt:clear`，断言全部返回 `-30002` 无权限。

---

#### `[SEC-11]` `[P0]` 默认初始数据 `r_Users`（用户角色）预置角色赋权与系统配置写权限

- **精确位置**：`sql/0002_seed_data.sql:65`
- **关键代码**：
  ```sql
  -- sql/0002_seed_data.sql:65
  INSERT INTO db_sys_role (id, parent_id, name, code, sort, status, remark, menuset, created_at)
  VALUES ('2', '0', '用户角色', 'r_Users', '2', '1', '用户角色',
  '{/* 若干无对应页面的历史残留权限键 */,m_sysuser,m_syslog,m_sysadmin,
    m_sysrole,m_sysrole:list,m_sysrole:add,m_sysrole:edit,m_sysrole:del,m_sysrole:menusetsave,m_sysrole:menusetget,
    m_sysdept,m_sysdept:list,m_sysdept:add,m_sysdept:edit,m_sysdept:del,
    m_sysconfigs:list,m_sysconfigs:edit,m_sysconfigs:loadsysconfig}', ...);
  ```
- **触发条件与影响路径**：
  - 初始种子 SQL 将名为「用户角色」的 `r_Users`（`id=2`）默认配置了完整的**角色管理权限（含 `m_sysrole:menusetsave`）**、**部门增删改查**以及**基础设置修改与重载**权限（并且还残留大量无对应页面的历史权限键名）。
  - 一旦运维或下游业务将普通后台成员绑定到 `r_Users` 角色，该成员立即拥有修改角色权限和篡改系统全局配置的能力，结合 `SEC-10` 可一步跃升至全站最高权限。
- **代码级修复方案**：
  1. 清理 `sql/0002_seed_data.sql:64-67`：遵循最小权限原则，将 `r_Users`（及非超管分组根角色 `r_Admin`）的默认 `menuset` 置为空 `'{}'`，并清理所有不存在的残留权限键；为已有库补充对应 `sql/upgrade_<日期>_db_sys_role.sql` 升级脚本。
  2. 同步核对 `sql/0002_seed_data.sql:21, 45` 中已入库但控制器未实现的按钮（`m_sysrole:del`、`m_sysrole:switch`），保持菜单按钮与真实接口一致。
- **验证方式**：
  在空库执行 `0001` + `0002` 后查询 `SELECT code, menuset FROM db_sys_role`，断言除 `r_AdminSuper` 与明确规划的 `r_AdminSystem` 外，其余角色不含敏感写权限键。

---

#### `[SEC-12]` `[P1]` 权限键仅取末段 `path.Base` 易致跨模块碰撞与免权豁免，且全量业务路由 `group.All` 不限 HTTP 方法

- **精确位置**：
  - `syscore/middleware/auth_jwt.go:100-105, 130-133`（`IsAuthenticated`）
  - `syscore/routers/routers.go:68-72`（`SysRouter.Setup`）
  - `core/core.go:28-29`（`CaseSensitive: false`、`StrictRouting: false`、`UnescapePath: false`）
- **关键代码**：
  ```go
  // syscore/middleware/auth_jwt.go:102-104, 131
  pagePath := strings.ToLower(path.Dir(ctx.Route().Path))
  act := ctx.Params("act")
  pageAct := "m_" + path.Base(pagePath) + ":" + act
  ...
  if pageAct == mainMenuAct || pageAct == sysConfigAct { // 仅按末段比对！
      return ctx.Next()
  }

  // syscore/routers/routers.go:68-72
  if r.Auth != nil && !page.Public {
      group.All(key+"/:act?", r.Auth, handler) // 接受 GET/HEAD/POST/PUT/DELETE/PATCH/OPTIONS！
  }
  ```
- **Fiber 路由配置与匹配一致性核查结论**：
  - 已核验 `CaseSensitive: false` + `StrictRouting: false` + `UnescapePath: false` 与 `IsAuthenticated` 的联动：`ctx.Route().Path` 取自 Fiber 注册时的模板路径（而非客户端原始 URL 大小写或 `//`、`..`），且 `page.acts` 键为小写、`db_sys_menus.name` 在 PostgreSQL 中精确匹配，因此通过大小写变化、多斜杠 `//` 或尾斜杠**无法绕过**已挂载的 `IsAuthenticated` 中间件（`Page_<act>` 也会因 `act` 大小写不匹配返回 `unknown act`）。
  - **但存在两项真实授权与路由设计隐患**：
    1. **路径末段碰撞与免鉴权白名单扩散**：`pageAct` 仅取 `path.Base(pagePath)`，丢弃了路由组前缀（`/web` vs `/api`）和中间目录路径。只要下游业务在不同分组下注册了同名末段控制器（例如 `/api/v1/sysconfigs`、`/web/tenant/sysdept`），就会与系统页面的权限键完全碰撞——若恰好含 `getsysconfig` 或 `getmainmenu` 方法甚至直接绕过权限检查！且 `routers.go:33` 查重只按完整 `pagePath` 查重，无法拦截末段重名碰撞。
    2. **`group.All` 允许任意 HTTP 方法调用写接口**：删除、修改、重置密码等状态变更接口同时暴露在 `GET`、`HEAD`、`PUT`、`DELETE` 等所有 HTTP 方法上。虽然当前大多数接口走 JSON Body 绑定，但像 `SysLogOptCont.Page_clear`（`syslogopt_controller.go:45-53`，**无需任何请求体直接执行 `TRUNCATE TABLE db_sys_logopt`**！）与 `SysConfigsCont.Page_loadsysconfig` 只需一个 `GET` 请求即可触发破坏性写操作，显著违背 HTTP 安全语义并增加被缓存/预取/代理误触发风险。
- **代码级修复方案**：
  1. 在 `RegisterController`（`syscore/routers/routers.go:27-36`）中检测末段 `path.Base` 是否跨路径重复（或在底座升级权限键命名规则为完整规范路径，同时对 `mainMenuAct`/`sysConfigAct` 改用**完整路径白名单** `pagePath == "/web/sysmgr/sysset/sysmenus" && act == "getmainmenu"`）。
  2. 将 `SysRouter.Setup` 的路由方法从 `group.All` 收紧为 `POST`（与前端 `web/` 全部业务接口一致；对少数需要 `GET` 的只读接口显式声明，严禁 `clear`/`del`/`add`/`edit` 等写操作响应 `GET`/`HEAD`）。
- **验证方式**：
  测试向 `/web/sysmgr/syslog/syslogopt/clear` 发送 `GET` 请求返回 `405 Method Not Allowed`；在测试中注册 `/api/biz/sysconfigs` 并请求 `getsysconfig`，验证不再命中系统白名单豁免。

---

#### `[SEC-13]` `[P1]` 高敏控制器绕过强类型表单直绑 `map[string]any`、头像无约束与菜单 `FrameSrc` 允许 `javascript:`（及 Mass Assignment 全量核查）

- **精确位置**：
  - `sysmgr/sysadmin_controller.go:71-194`（`Page_switch`、`Page_resetpwd`、`Page_setavatar`、`Page_rolelist`、`Page_rolesave` 均绑定 `map[string]interface{}`）
  - `sysmgr/sysusers_controller.go:91-108`（`Page_rolelist` 绑定 `map[string]interface{}` 且忽略 `Bind` 错误）
  - `sysmgr/models/sysadmin_model.go:27-39`（`SysAdminForm` 新增与修改复用同一结构体，含 `Roles`/`Status`/`Password`）
  - `sysmgr/models/sysmenus_model.go:54`（`MenusForm.FrameSrc` 仅写 `validate:"omitempty,url"`）
  - `sysmgr/sysmenus_controller.go:108-119`（`fixAuths` 未校验 JSON 类型直接剔除引号）
- **关键代码**：
  ```go
  // sysmgr/sysadmin_controller.go:129-144
  func (c *SysAdminCont) Page_setavatar(pnctx *pncontext.PnContext) error {
      params := make(map[string]interface{})
      if err := pnctx.Bind(&params); err != nil { return err } // 绕过 validation.check（仅对 struct 校验）！
      ...
      id, _ := strconv.ParseInt(idStr, 10, 64) // 忽略错误，非法 id 静默变 0 并返成功！
      avatar, _ := params["avatar"].(string)   // 无长度上限（可达 500MB）、无 MIME/SVG/javascript 协议校验！
      if err := c.SVC.SetAvatar(pnctx, id, avatar); err != nil { return err }
      return pnctx.RespOK(nil, "头像保存成功.")
  }

  // sysmgr/models/sysmenus_model.go:54
  FrameSrc string `db:"frame_src" json:"frameSrc" validate:"omitempty,url" label:"链接地址"`
  // validator/v10 的 `url` 允许 javascript: / data: / file:// 协议！应为 http_url
  ```
- **Mass Assignment（过度绑定）全仓核查结论**：
  - 正面评价：`sysconfigs`（拆分为 `SysConfigAddForm`/`SysConfigEditForm`）、`sysusers`（拆分为 `SysUsersAddForm`/`SysUsersEditForm`，显式排除密码、余额、实名字段）、`sysdept`（独立 `SysDeptForm`）均未直接绑定数据库实体结构体，**余额/实名字段不存在过度绑定篡改风险**。
  - **存在过度绑定与缺失校验缺口处**：
    1. `SysAdminCont.Page_edit` 使用与新增共用的 `SysAdminForm`（同时包含 `Roles` 和 `Status`），且 `SysAdminService.Update` 直接把 `form.Roles` 和 `form.Status` 写入数据库——拥有「修改基本信息」权限（`m_sysadmin:edit`）而没有「修改角色」（`m_sysadmin:rolesave`）或「状态切换」（`m_sysadmin:switch`）权限的管理员，可通过向 `edit` 接口额外传入 `roles`/`status` **绕过独立按钮权限直接篡改角色与账号状态**！
    2. `Page_setavatar` 绕过 `SysAdminForm` 的 `max=204800` 校验，可写入数 MB 甚至上百 MB 恶意内容，或注入 `data:image/svg+xml;base64,...` / `javascript:...` 造成存储型 XSS 或拖慢所有管理员列表加载。
    3. `MenusForm.FrameSrc` 允许 `javascript:`/`data:` 等非 HTTP(S) 协议，若前端以 iframe 渲染即触发存储型 XSS。
- **代码级修复方案**：
  1. 将 `SysAdminCont` 的 `Page_switch`/`Page_resetpwd`/`Page_setavatar`/`Page_rolesave` 全部改为强类型表单结构体，并使用 `pnctx.Bind(&form)` 校验（`id` 强制 `required,gt=0`）。
  2. 拆分 `SysAdminAddForm` 与 `SysAdminEditForm`（从 `SysAdminEditForm` 中移除 `Roles` 与 `Status` 字段，强制角色变更走 `rolesave`、状态变更走 `switch`）。
  3. 头像字段严格限制最大长度（如 ≤ 200KB）并仅允许 `^data:image/(png|jpeg|jpg|webp|gif);base64,[A-Za-z0-9+/=]+$`（严禁 `svg+xml`）或安全的白名单图片路径；`MenusForm.FrameSrc` 改为 `validate:"omitempty,http_url,max=1000"`。
- **验证方式**：
  测试：（1）对 `sysadmin/edit` 附加 `roles: ["r_AdminSuper"]` 后确认数据库 `roles` 列未被改动；（2）向 `sysadmin/setavatar` 提交 `data:image/svg+xml;base64,...` 或超 200KB 字符串返回 `-20002`；（3）向 `sysmenus/add` 提交 `frameSrc: "javascript:alert(1)"` 返回 `-20002`。

---

#### `[SEC-14]` `[P2]` 未鉴权 `GET /web/` 暴露全站路由及免登录标记，且 `getsysconfig` 对全登录态开放整张参数表

- **精确位置**：
  - `syscore/routers/routers.go:84-88`（`SysRouter.Setup`）
  - `sysmgr/sysconfigs_controller.go:82-90`（`Page_getsysconfig`）
  - `syscore/middleware/auth_jwt.go:30, 131`
- **关键代码**：
  ```go
  // syscore/routers/routers.go:84-88
  if r.Item.Prefix != "" {
      group.Get("/", func(c fiber.Ctx) error {
          return c.JSON(pages) // 无需登录即可拉取全站所有后台路由、act 名称及"（不用登录）"标记
      })
  }

  // sysmgr/sysconfigs_controller.go:84-90
  func (c *SysConfigsCont) Page_getsysconfig(pnctx *pncontext.PnContext) error {
      confs := map[string]string{}
      if err := utils.GetSysConfig(pnctx.DB, confs); err != nil { // 直接查整张 db_sys_config 表（所有 sort 分组）
          return err
      }
      return pnctx.RespOK(confs, "获取成功.")
  }
  ```
- **触发条件与影响路径**：
  1. 攻击者无需任何凭据访问 `GET /web/` 或 `GET /api/`，即可获得系统全部后台模块路径、每一个 `act` 名称以及哪些页面未挂鉴权，大幅降低攻击面测绘成本。
  2. `getsysconfig` 对任意已登录用户豁免权限检查，且返回整张 `db_sys_config`（不仅限于 `web` 站点展示组）。虽然 `AGENTS.md` 口头提醒不要在参数表放密钥，但作为通用底座，业务开发者极易把第三方短信/支付/邮件/Webhook 参数存入 `db_sys_config`（例如 `sort='sms'` / `sort='pay'`），导致任意最低权限用户一键 dump 全表配置。
  3. 另：`SysConfigsService.Insert`（`sysconfigs_service.go:84-96`）注释写 `sort != 'sys'` 却未在代码中拦截，允许普通配置管理员写入不可删除的 `sys` 组配置。
- **代码级修复方案**：
  1. `GET <Prefix>/` 仅在显式调试开关开启时注册，或挂载 `r.Auth` 并限制为 `superadmin` 访问。
  2. `Page_getsysconfig` 仅返回白名单分组（例如 `WHERE sort IN ('sys', 'web')` 或显式 `is_public = true` 列），并优先读取内存 `SysConfigCache` 减少 DB 压力；在 `SysConfigsService.Insert` 中显式拒绝 `strings.EqualFold(form.Sort, "sys")`。
- **验证方式**：
  匿名请求 `GET /web/` 断言返回 `404` 或 `401`；向 `db_sys_config` 插入 `sort='internal'` 测试行后调用 `getsysconfig`，断言响应中不包含 `internal.*` 键。

---

### 第四部分：通用高危功能模块、传输加密与审计日志安全专项

---

#### `[SEC-15]` `[P1]` `./uploads` 无鉴权静态直出允许内联渲染（Stored XSS），配合 `PreSetup` 宽泛 `Content-Type` 覆写扩大风险

- **精确位置**：`main.go:159-177`（`PreSetup` Content-Type 中间件）、`main.go:209-212`（`Setup` 静态文件挂载）
- **关键代码**：
  ```go
  // main.go:161-177
  app.Use(func(ctx fiber.Ctx) error {
      ...
      pagePath := strings.ToLower(ctx.Path())
      if strings.Contains(pagePath, ".js") { // 误伤 .json 及任意含 .js 子串的路径！
          ctx.Response().Header.Set("Content-Type", "application/javascript; charset=utf-8")
      } else if strings.Contains(pagePath, ".css") {
          ctx.Response().Header.Set("Content-Type", "text/css; charset=utf-8")
      } else if strings.Contains(pagePath, ".htm") { // 误伤 .htm.txt 等复合后缀，且令下方 .html 分支成死代码！
          ctx.Response().Header.Set("Content-Type", "text/html; charset=utf-8")
      } else if strings.Contains(pagePath, ".html") {
          ctx.Response().Header.Set("Content-Type", "text/html; charset=utf-8")
      }
      return ctx.Next()
  })

  // main.go:209-212
  core.GConfig.Setup = func(app *fiber.App) {
      app.Use("/", static.New("./public"))
      app.Use("/uploads", static.New("./uploads")) // 无鉴权 + 默认 Download: false + 无 nosniff/CSP！
  }
  ```
- **触发条件与影响路径**：
  - 注：经核验 `fiber/v3@v3.7.0/middleware/static/static.go:140, 408-447`，Fiber v3 静态中间件自身已通过 `fspath.Valid` 防范了 `../` 路径穿越；且对 `./public` 未命中的 `/uploads/*` 请求会自动 `c.Next()` 落入第 211 行。
  - **真实漏洞在于**：
    1. **同源存储型 XSS**：`static.New("./uploads")` 默认允许浏览器内联打开文件（`Download: false`），且不附带 `X-Content-Type-Options: nosniff` 或沙箱 `Content-Security-Policy`。一旦基于 `PnWind` 的业务系统实现文件上传（将文件落盘到 `./uploads/`）且校验不严允许上传 `.html` / `.htm` / `.svg` / `.xml` / `.js`，访问 `/uploads/<filename>` 将在**管理后台完全相同的源（Origin）下直接执行恶意脚本**，窃取 `localStorage` 中的管理员 JWT！
    2. **上传文件越权未授权访问**：`/uploads` 不经过 `IsAuthenticated` 中间件，业务存入 `./uploads/` 的身份证件、合同、财务导出报表等私有文件只需猜解或枚举文件名即可匿名下载。
    3. **宽泛 `strings.Contains` 篡改响应头**：`PreSetup` 在所有路由之前运行，对 `/anything.json` 误设 `application/javascript`、对 `/uploads/readme.htm.txt` 预置 `text/html`。
- **代码级修复方案**：
  1. 针对 `/uploads`：若确需静态提供，强制配置 `Download: true` 并通过 `ModifyResponse` 下发 `X-Content-Type-Options: nosniff` 与 `Content-Security-Policy: default-src 'none'; sandbox`；更推荐底座**默认移除公开 `/uploads` 静态挂载**，改由鉴权控制器校验文件归属、防路径穿越（`filepath.Clean` + `os.OpenRoot` Go 1.24+ 原生目录沙箱！）后以附件流输出。
  2. 删除 `PreSetup` 中基于 `strings.Contains` 的粗糙 MIME 覆写（Fiber `static` 已按精确后缀自动设置标准 MIME），如需 UTF-8 仅在精确 `strings.HasSuffix` 且匹配前端静态资源时处理。
  ```go
  // 若必须保留 /uploads 静态访问的安全加固示例：
  app.Use("/uploads", static.New("./uploads", static.Config{
      Download: true, // 强制 Content-Disposition: attachment，禁止浏览器内联渲染 HTML/SVG
      ModifyResponse: func(c fiber.Ctx) error {
          c.Set("X-Content-Type-Options", "nosniff")
          c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
          return nil
      },
  }))
  ```
- **验证方式**：
  在测试目录放置测试 `.html`/`.svg` 文件后访问 `/uploads/test.html`，断言响应包含 `Content-Disposition: attachment`、`X-Content-Type-Options: nosniff` 及 `Content-Security-Policy: default-src 'none'; sandbox`（或返回 401/404）。

---

#### `[SEC-16]` `[P1]` 数据库强制禁用 TLS（`sslmode=disable`）明文通信，且 `core/pnamqp` 将明文凭据写入日志

- **精确位置**：
  - `core/database/database.go:134`（`postgresDSN` 硬编码 `{"sslmode", "disable"}`）
  - `core/database/database.go:115-123`（`clickhouseDSN` 无 `secure=true` / TLS 选项）
  - `core/pnamqp/pnmqclient.go:17-18, 72-73`（`publish` / `consume` 打印带明文密码的 AMQP 连接串，且硬编码明文 `amqp://`）
- **关键代码**：
  ```go
  // core/database/database.go:128-135
  items := [][2]string{
      {"host", c.DBHost}, {"port", c.DBPort}, {"user", c.DBUser},
      {"password", c.DBPass}, {"dbname", c.DBName},
      {"sslmode", "disable"}, // 硬编码强制关闭 TLS！无法在配置中开启
  }

  // core/pnamqp/pnmqclient.go:17-18 (line 72-73 相同)
  mqServer := fmt.Sprintf("amqp://%s:%s@%s/%s", mqConfig.User, mqConfig.Pass, mqConfig.Server, mqConfig.Vhost)
  log.Infof("Publisher connecting to: %s", mqServer) // 直接将 RabbitMQ 明文口令写进日志文件与控制台！
  ```
- **触发条件与影响路径**：
  1. 在跨主机/云数据库/多可用区部署中，数据库账号密码、所有用户口令哈希、有效会话 `token_id` 及核心业务数据均在网络中明文传输，面临内网嗅探与中间人篡改风险，且不满足等保 2.0 / SOC2 传输加密合规要求。
  2. `core/pnamqp` 直接把含 `mqConfig.Pass` 的完整 URI 写入日志，且未对用户名/密码做 URL 转义。
- **代码级修复方案**：
  1. 在 `database.DBConfig` 与 `dbconfig.json` 增加 `DBSSLMode`（PostgreSQL 支持 `disable`/`require`/`verify-ca`/`verify-full`，建议非本机默认 `require` 或显式配置；ClickHouse 支持 `DBTLS` 布尔开关开启 `secure=true`）以及可选证书路径，不再硬编码 `sslmode=disable`。
  2. 在 `core/pnamqp/pnmqclient.go` 中使用 `url.URL` 构造并转义 AMQP URI（支持 `amqps://`），日志仅输出脱敏地址 `u.Redacted()` 或只记录 `mqConfig.Server`/`mqConfig.Vhost`。
- **验证方式**：
  单元测试验证 `DBSSLMode: "verify-full"` 生成正确 DSN 且不包含 `sslmode='disable'`；检查 `pnamqp` 日志输出中绝不出现密码原文。

---

#### `[SEC-17]` `[P2]` 内置 HTTP 客户端 `core/util/httputil.go` 缺失 SSRF 防护与响应体大小限制

- **精确位置**：`core/util/httputil.go:31-46, 55-185`（`PnHttpPost`、`PnHttpGet`、`HttpPost`、`HttpPostEx`）
- **关键代码**：
  ```go
  // core/util/httputil.go:68, 86, 115, 129
  req.SetRequestURI(Url) // 未校验协议（仅限 http/https）与目标 IP，无重定向控制
  if err = httpclientobject.DoTimeout(req, resp, time.Second*30); err != nil { ... }
  ```
- **触发条件与影响路径**：
  - 当前 `PnWind` 内置 8 页面暂未调用 `httputil`，但它是底座 `core/util` 导出的标准 HTTP 客户端。一旦下游业务用于 Webhook 回调、告警推送、远程图片/文件拉取或 OAuth 集成并传入用户可控 URL，攻击者即可通过 SSRF 探测内网端口、访问本机 `127.0.0.1:6060/debug/pprof/`、攻击内网 Redis/DB，或窃取云主机元数据服务 `http://169.254.169.254/latest/meta-data/`（且 `fasthttp` 默认不阻止私有地址解析）。
  - 同时（关联稳定性 `STB-15`）缺少 `MaxResponseBodySize`，上游返回超大响应流可直接打爆内存。
- **代码级修复方案**：
  在 `core/util` 提供带 SSRF 防护的安全出站客户端（在 `Dial` 层解析 DNS 后校验真实目标 IP，防御 DNS Rebinding，拒绝环回、私有网段 `RFC1918`、链路本地 `169.254.0.0/16`、`fc00::/7`、`::1` 等地址，并限定仅允许 `http`/`https` 协议及 `MaxResponseBodySize`）：
  ```go
  func isBlockedIP(ip net.IP) bool {
      return ip == nil || ip.IsLoopback() || ip.IsPrivate() ||
          ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
          ip.IsMulticast() || ip.IsUnspecified()
  }
  ```
- **验证方式**：
  单元测试验证安全客户端对 `http://127.0.0.1:6060/debug/pprof/`、`http://169.254.169.254/`、`http://[::1]/`、`http://10.0.0.1/` 均在建立 TCP 连接前返回拒绝错误。

---

#### `[SEC-18]` `[P2]` 审计日志脱敏不完整且高危安全事件存在显著审计盲区

- **精确位置**：
  - `syscore/logutils/logutils.go:20, 37-62`（`secretField`、`Body`、`DbInsertLogOpt`）
  - `syscore/middleware/auth_jwt.go:147-160`（`IsAuthenticated`）
  - `sysauth/auth_controller.go:41-197`（登录/失败/踢下线/登出均无操作日志）
  - `sql/0002_seed_data.sql:12-60`（菜单按钮 `loged` 字段配置）
- **关键代码**：
  ```go
  // syscore/logutils/logutils.go:20
  var secretField = regexp.MustCompile(`(?i)("[^"]*(?:pass|pwd)[^"]*"\s*:\s*)"(?:[^"\\]|\\.)*(?:"|\\?$)`)
  // 1) 遗漏 secret / token / key / authorization / credential 等常见敏感字段名；
  // 2) 未对 LogItem.PageQuery 做任何敏感参数脱敏！
  ```
- **触发条件与影响路径**：
  1. **敏感信息漏脱敏进入审计库**：若业务接口 JSON 包含 `secret`、`apiKey`、`accessToken`、`private_key` 等字段，或客户端通过 Query 参数传递敏感值（`PageQuery` 原样落库），均会明文存入 `db_sys_logopt`，使审计日志本身沦为凭据泄露源。
  2. **关键安全事件审计覆盖不足**：
     - 登录成功、登录密码错误（暴力破解溯源）、二次密码踢下线、主动登出因处于 `RegisterPublicController` 均**完全不记入 `db_sys_logopt`**。
     - 核查 `sql/0002_seed_data.sql:12-60`：**修改角色权限（`m_sysrole:menusetsave`）、增删改角色、增删改菜单、修改系统配置（`m_sysconfigs:add/edit/del/loadsysconfig`）、强制踢下线（`m_systokenlist:del`）、删除/清空审计日志（`m_syslogopt:del/clear`）** 的 `loged` 全为 `false`！唯独 `m_sysadmin:list`（只读列表）反而被设成了 `loged = true`（徒增日志噪音）。
  3. **缺少执行结果记录**：`auth_jwt.go:159` 在 `ctx.Next()` 之前即组装完 `logItem`，未记录本次请求最终是成功、参数错、业务失败还是被第 5 步权限拒绝（`-30002`），事后溯源无法判断越权尝试是否得手。
- **代码级修复方案**：
  1. 扩展 `secretField` 关键词覆盖 `(?:pass|pwd|secret|token|apikey|api_key|private_key|credential|auth)`，并增加对 `PageQuery` 的同类键脱敏函数。
  2. 在 `sysauth` 登录（成功/失败/顶号）与登出中显式写入 `db_sys_logopt`（`Type: "认证安全"`）；更新 `sql/0002_seed_data.sql` 将所有角色/权限/配置/菜单/会话/日志的写操作按钮默认设为 `loged = true`（同时将 `m_sysadmin:list` 改为 `false`）。
  3. 在 `db_sys_logopt` 增加 `status`/`err_msg` 字段（或在 `details` 中回填结果），在 `defer` 时记录最终 HTTP 状态码与业务成功/拒绝状态。
- **验证方式**：
  单元测试验证含 `api_secret`、`accessToken` 的 Body 与 `?token=abc&pwd=123` 的 Query 均被脱敏为 `***`；集成测试验证登录失败、赋权、改配置均生成带结果的审计记录。

---

#### `[SEC-19]` `[P2]` 生产安全默认值缺陷与删除安全开关执行不一致

- **精确位置**：
  - `main.go:63`（`core.GConfig.Debug = true` 硬编码）
  - 配置模板 `conf/dbconfig.json` 示例（默认 `"OpenDataDelete": true`）
  - `sysmgr/sysadmin_controller.go:58-67`（`Page_del` 未检查 `OpenDataDelete`）
  - `sysmgr/syslogopt_controller.go:30-53`（`Page_del`、`Page_clear` 未检查 `OpenDataDelete`，且返回正错误码 `403`）
  - `sysmgr/sysusers_controller.go:75-87`（`Page_del` 未检查 `OpenDataDelete`，且返回正错误码 `403`）
- **关键代码**：
  ```go
  // main.go:63
  core.GConfig.Debug = true // 硬编码开启调试与模板热重载！无法通过配置文件关闭

  // sysmgr/syslogopt_controller.go:30-33, 45-48（sysusers_controller.go:76-78 相同）
  if pnctx.TokenList == nil || pnctx.TokenList.GetUserId() != "superadmin" {
      return pnctx.RespErr(403, "无权操作，仅限超级管理员") // 正数错误码 403，违背底座"负数为错误码"契约，且跳过 OpenDataDelete
  }
  ```
- **触发条件与影响路径**：
  1. `main.go:63` 硬编码 `Debug = true` 导致生产环境每次渲染模板都触发磁盘热重载（`core/CORE.md:436` 亦明确指出生产应为 `false`）。
  2. 开源配置模板默认 `"OpenDataDelete": true`，违背 `core/CORE.md:437`「生产环境应保持 `false`」的声明；且即便生产运维把 `OpenDataDelete` 设为 `false`，`syslogopt/clear`（物理 `TRUNCATE` 清空全站审计日志！）仍可执行不受该开关保护。
  3. 正数错误码 `403` 与底座约定（`code == 0` 成功、`code < 0` 失败）冲突，若前端只判断 `res.code < 0` 会误判越权失败为成功。
- **代码级修复方案**：
  1. `main.go:63` 改为 `core.GConfig.Debug = config.GetBool("Debug")`（默认 `false`）。
  2. 配置模板默认 `"OpenDataDelete": false`；明确区分软删除与物理删除策略，至少在 `syslogopt/del` 与 `syslogopt/clear` 强制检查 `OpenDataDelete`；将 `RespErr(403, ...)` 统一改为 `RespErr(utils.Resp_code_authFail30002, "无权操作，仅限超级管理员")`。
- **验证方式**：
  在不配置 `Debug` 与 `OpenDataDelete` 时启动验证二者默认为 `false`；验证非超管调 `syslogopt/clear` 返回 `code == -30002`，`OpenDataDelete == false` 时超管调 `syslogopt/clear` 返回 `-90001`。

---

### 第五部分：Web 基础设施、代理信任链与底座安全默认值审查

---

#### `[SEC-20]` `[P2]` 代理信任链边界：`ProxyProtocol` 自动信任整个 `127.0.0.0/8` 及缺少 L7 HTTP 反代安全封装

- **精确位置**：`main.go:58-59, 78-81`、`core/listen.go:28-82`（`listen`、`trustedPolicy`）、`core/core.go:25-32`
- **关键代码**：
  ```go
  // main.go:78-81
  if core.GConfig.ProxyProtocol {
      // 本机也算可信代理（IPv4 和 IPv6）
      core.GConfig.ProxyTrusted = append(core.GConfig.ProxyTrusted, "127.0.0.0/8", "::1")
  }
  ```
- **审查结论与风险分析**：
  - **正面肯定**：在默认配置（`ProxyProtocol: false`，且未设置 `Fiber.ProxyHeader`）下，Fiber v3 的 `ctx.IP()` 仅读取 TCP `RemoteAddr`，**不会信任客户端伪造的 `X-Forwarded-For` / `X-Real-IP` 请求头**；开启 `ProxyProtocol: true` 时也通过 `trustedPolicy` 仅采纳可信网段发来的 PROXY 头，避免了对公网直接信任 PROXY 头。
  - **两处需要加固的边界**：
    1. `main.go:80` 在开启 `ProxyProtocol` 时无条件追加整个 `127.0.0.0/8` 和 `::1` 到 `ProxyTrusted`。若部署机器同时运行了其他低权限服务或存在本机 SSRF 跳板，攻击者经本机回环直连服务端口即可发送伪造的 PROXY v1/v2 头任意伪造源 IP（欺骗审计日志与未来 IP 限流/白名单）；仅在确需本机 Nginx stream 代理时才应由运维在 `ProxyTrusted` 中显式写 `127.0.0.1`（单 IP 而非 `/8`）。
    2. 绝大多数企业部署使用 **Nginx HTTP 七层反向代理**（`proxy_pass http://127.0.0.1:9001`），而非 L4 `stream` PROXY 协议。目前底座未在 `dbconfig.json` 与 `core` 中提供安全的 L7 代理配置封装（Fiber v3 的 `TrustProxy: true` + `TrustProxyConfig.Proxies` + `ProxyHeader` + `EnableIPValidation: true`）。业务开发者若自行仅配 `Fiber.ProxyHeader = "X-Forwarded-For"` 而漏配 `TrustProxy: true` 与 `TrustProxyConfig`，将**立即放开全网 IP 伪造**。
- **代码级修复方案**：
  1. 移除 `main.go:78-81` 自动追加 `127.0.0.0/8` 的逻辑（改为仅当配置显式写入时才信任，或在文档说明本机代理写 `127.0.0.1/32`）。
  2. 在 `core` 增加标准 L7 反代配置项（`TrustProxyHeader` + `TrustedProxies`），并实施与 `ProxyProtocol` 相同的「强依赖白名单」校验——若配置了 `TrustProxyHeader` 但未配置合法 `TrustedProxies`，**拒绝启动**，并强制开启 `EnableIPValidation: true`：
  ```go
  // Fiber v3 安全七层反代配置模板
  c.Fiber.TrustProxy = true
  c.Fiber.ProxyHeader = fiber.HeaderXForwardedFor // 或 "X-Real-IP"
  c.Fiber.EnableIPValidation = true
  c.Fiber.TrustProxyConfig = fiber.TrustProxyConfig{
      Proxies: trustedCIDRs, // 必填白名单，空则拒绝启动
  }
  ```
- **验证方式**：
  从非可信来源发送携带伪造 `X-Forwarded-For: 1.2.3.4` 或伪造 PROXY 头的请求，断言 `ctx.IP()` 与 `db_sys_logopt.ip` 记录的是真实连接地址而非伪造值。

---

#### `[SEC-21]` `[P3]` 缺失标准安全响应头、缺少 CORS 白名单封装且默认暴露 `Server: PnWind`

- **精确位置**：`core/core.go:30-31`、`main.go:153-182`
- **关键代码**：
  ```go
  // core/core.go:30-31
  ServerHeader: "PnWind",
  AppName:      "PnWind v1.0.0",
  ```
- **风险与影响**：
  1. 全站未下发基础防御性 HTTP 响应头：`X-Content-Type-Options: nosniff`、`X-Frame-Options: SAMEORIGIN`（防点击劫持）、`Referrer-Policy: strict-origin-when-cross-origin`、`Permissions-Policy`，HTTPS 场景缺少 HSTS 指南。
  2. `ServerHeader: "PnWind"` 在每个响应中暴露框架指纹。
  3. 底座未内置标准 CORS 配置封装（当前同源部署暂未挂载 `cors` 中间件，避免出现 `AllowOrigins: "*"` + `AllowCredentials: true` 的高危错误，但业务前后端分离部署时极易误配）。
- **代码级修复方案**：
  1. 将 `core/core.go:30` 的 `ServerHeader` 默认置空 `""`。
  2. 在 `core/middleware.go` 增加轻量安全头中间件（默认挂载，可按需覆盖）：
     ```go
     func securityHeaders(ctx fiber.Ctx) error {
         ctx.Set("X-Content-Type-Options", "nosniff")
         ctx.Set("X-Frame-Options", "SAMEORIGIN")
         ctx.Set("Referrer-Policy", "strict-origin-when-cross-origin")
         return ctx.Next()
     }
     ```
  3. 若业务需跨域，提供安全 CORS 包装函数：启动期显式校验禁止同时配置 `AllowOrigins: ["*"]` 与 `AllowCredentials: true`。
- **验证方式**：
  请求任意接口检查 HTTP 响应头不含 `Server: PnWind` 且包含上述安全响应头。

---

#### `[SEC-22]` `[P3]` 缺失全局限流与防刷中间件，及动态能力/运维面核查结论

- **精确位置**：`main.go:153-182`、`core/core.go:108-116`
- **高危动态能力与运维面全量核查结论（无高危暴露，记录确认）**：
  - **动态脚本/表达式/代码生成 RCE**：全仓无 `os/exec`、无脚本引擎、无在线代码生成执行路由（`0002_seed_data.sql` 中的历史代码生成相关键名仅是残留权限字符串，后端无对应控制器）；`core/pntask` 的任务函数仅在 Go 代码中编译期注册，无外部 API 可动态下发任务。
  - **模板注入（SSTI）**：`core/core.go:97` 初始化了 `html/v2`（Go `html/template` 自动 HTML 转义），且当前无任何路由渲染用户可控模板字符串。
  - **运维端点暴露**：`/livez`、`/readyz` 仅回 `"ok"`/`"stopping"`；`pprof` 默认关闭且 `core/listen.go:126` 强制仅允许 `localhost` / loopback 地址；无 Swagger/Prometheus 未授权暴露。
- **仍存在的抗 DoS 缺口**：
  - 除稳定性报告 `STB-01`（无超时）、`STB-02`（500MB BodyLimit）、`STB-06`（无分页上限）外，底座整体未内置全局/按 IP/按路由的限流中间件（如 Fiber v3 官方 `middleware/limiter`），对高频接口扫描、匿名登录接口洪泛、高频全表查询（`getmainmenu`/`sysdept/list`）缺乏底座级保护。
- **代码级修复方案**：
  在 `core/middleware.go` 或 `PreSetup` 引入可配置的 Fiber v3 `limiter.New(...)`（注意使用带 TTL 的有界存储，且必须基于可信 `ctx.IP()`，配合 `SEC-20` 防止伪造 IP 绕过）：
  - 全站兜底限流（例如单 IP 每分钟 300 次）；
  - 认证路由 `/web/sysauth/auth/login` 叠加严格限流（例如单 IP 每分钟 15~20 次 + 账号级退避锁定）。
- **验证方式**：
  使用并发测试脚本在 1 秒内向登录接口发送超阈值请求，断言超出部分返回 HTTP `429 Too Many Requests` 或统一限流错误码。

---

## 六、PnWind 底座整体安全加固检查清单（交付上线前必检）

- [ ] **P0 清零**：修复 `SEC-01`（清除/转义公共 SQL 拼接助手）、`SEC-05`（口令迁移至 `bcrypt`/`argon2id` + 常量时间比对 + 废除可预测初始口令）、`SEC-06`（登录必填校验与非空匹配）、`SEC-10`（保护 `superadmin` 与权限委派子集边界）、`SEC-11`（清理 `r_Users` 种子管理权限）。
- [ ] **P1 清零**：修复 `SEC-02`（`pnpartmgr` 标识符白名单与转义）、`SEC-03`（设计并落地 `DataScope` / 多租户上下文与查询封装）、`SEC-07`（登录防爆破与验证码生效、统一模糊提示）、`SEC-08`（改密/撤权/停用角色/删用户同步吊销 Token 与 `/ws`）、`SEC-09`（`/ws` 复用 `ParseJWT` + Origin 白名单 + 绑定真实 `sender`）、`SEC-12`（完整路径权限键与 HTTP 方法收紧）、`SEC-13`（消除 `map[string]any` 绑定、拆分管理员编辑表单、限制头像与 `FrameSrc`）、`SEC-15`（加固或移除公开 `./uploads` 与宽泛 MIME 覆写）、`SEC-16`（数据库支持 TLS + 消除 `pnamqp` 日志凭据泄露）。
- [ ] **P2/P3 收敛**：补齐 `systokenlist` LIKE 转义与统一 `= ANY($1)`；保护 `GET /web/` 并收敛 `getsysconfig` 仅返回公开分组；`httputil` 接入 SSRF 防护；补齐登录/赋权/改配置/清日志审计覆盖与脱敏；修复 `Debug`/`OpenDataDelete` 安全默认值、L7 反代信任白名单、安全响应头与限流基线。
- [ ] **部署核对**：生产 `dbconfig.json` 更换高强度随机 `JwtSecret`（≥32 字节）、修改默认超管 `admin` 密码与二次密码、关闭 `Debug` 与 `OpenDataDelete`、开启数据库 TLS 并确保不将真实 `conf/dbconfig.json` 提交到任何公开仓库。
