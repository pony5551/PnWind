# PnWind 通用管理系统底座安全漏洞修正与加固方案

> **编制日期**：2026-12-08  
> **对应报告**：[PNWIND_SECURITY_AUDIT_REPORT-2026-12-08.md](../analyze/PNWIND_SECURITY_AUDIT_REPORT-2026-12-08.md)（全覆盖 `SEC-01` ~ `SEC-22`，共 22 项）  
> **协同方案**：[PNWIND_GO_STABILITY_FIX_PLAN-2026-12-08.md](./PNWIND_GO_STABILITY_FIX_PLAN-2026-12-08.md)（共用文件的改动已编排进统一联合批次）  
> **遵循原则**：严格遵守 `AGENTS.md` 与 `project-memory/` 规矩——**不擅自删减已有功能**（0 调用危险函数先报调用数再由维护者决定原位加固或移除）；**不外泄 `conf/dbconfig.json` 凭据**；**改库表结构与种子数据时同步维护 `sql/0001` / `sql/0002` 与事务化前置检查的 `sql/upgrade_20261208_*.sql`**；所有接口修正均已对照 `web/src/api/` 核验前端兼容性并给出零破坏或平滑过渡方案。

---

## 一、施工前待维护者拍板清单

以下 8 项涉及数据结构演进、接口契约、存量库迁移或安全默认策略切换，开工前请维护者逐项确认：

| 决策项 | 关联编号 | 现在 | 建议方案 | 代价与前端/存量影响 |
|---|---|---|---|---|
| **SD1：危险 SQL 拼接工具的去留（0 外部调用）** | `SEC-01` | `IdsSliceToStrV2`、`CodesSliceToStr`、`DbInsert`、`DbInsertReturnID`、`DbUpdate` 在全仓均 **0 外部调用**；`GenerateUpsertSQL` 仅在 `sysmenus`/`sysrole` 2 处调用 | **方案 A（推荐）**：移除 `IdsSliceToStrV2`/`CodesSliceToStr`（无安全语义可留），对 `DbInsert`/`DbInsertReturnID`/`DbUpdate`/`GenerateUpsertSQL` 原位加上标识符正则白名单 + `pq.QuoteIdentifier` + 空条件拦截；**方案 B**：全部保留但 `IdsSliceToStrV2`/`CodesSliceToStr` 内部改做安全转义或返回错误 | 遵照红线 4 先数清调用方（均为 0）再请拍板；方案 A 兼顾安全与保留 `GenerateUpsertSQL` 习惯 |
| **SD2：口令升级至 `bcrypt` 的过渡策略** | `SEC-05` | 库内存客户端无盐 3xMD5（`varchar(50)`），服务端 `!=` 直接比对；前端登录页仍提交 3xMD5 串 | **无缝平滑迁移（前端零改动）**：1）`db_sys_admin.password`/`password2` 扩列为 `varchar(255)`；2）后端把前端送来的凭证（3xMD5 串或明文）**再做一次 `bcrypt(cost=12)`** 入库；3）登录时识别 `$2a$`/`$2b$` 走 `bcrypt`，识别存量 32 位 hex 走 `subtle.ConstantTimeCompare` 并在验证通过后**自动原地升级为 `bcrypt`**；4）`SysUsersService` 同样对入库 `password`/`pay_password` 做服务端 `bcrypt` | **前端登录页一行不改即可立即消除 Pass-the-Hash 与离线彩虹表风险**！仅需先执行扩列 SQL 再换程序（`SysAdminService.Insert` 仍保留兼容前端输入后统一走 `bcrypt`） |
| **SD3：登录账号匹配范围与防枚举提示** | `SEC-06`, `SEC-07` | `db_sys_admin` 支持 `user_id`/`username`/`phone`/`email` 四选一登录且 `phone`/`email` 可空可重复；返回 5 种细分错误码暴露账号与状态 | 1）强制 `username`/`password` 非空且 SQL 仅在 `phone <> ''` / `email <> ''` 时匹配，查询 `LIMIT 2` 拒绝歧义命中；2）收敛登录失败提示为统一错误（如「账号或密码错误，或账号不可用」），仅在密码通过后再提示 `-10034` 二次密码 | 统一失败提示可能轻微影响运维排查（后端日志仍精确记录真实原因）；请确认是否需要给 `db_sys_admin.phone`/`email` 加部分唯一索引 |
| **SD4：是否在本底座引入部门/租户 `DataScope`** | `SEC-03` | 全底座无 `tenant_id`，`db_sys_admin.dept_id` 仅作前端筛选参数，无行级数据权限 | **分两步**：第一步先在 `core/pncontext.TokenInfo` 扩展只读契约（`GetUserType()`/`GetRoles()`/`GetDeptId()`）并提供轻量 `syscore/utils.ScopeClause` 范式，不在核心 8 表硬塞 `tenant_id`（避免背离"轻量、不加用不上的东西"原则）；第二步仅对 `sysadmin` 增加部门可见范围可选控制 | 严格遵守 `AGENTS.md`「不顺手添用不上的列/开关」；若维护者计划直接支持多租户，再单独立项加 `tenant_id` |
| **SD5：`SysAdminCont.Page_edit` 是否拆分角色/状态字段** | `SEC-13` | 前端修改管理员弹窗与新增共用表单（需确认前端编辑表单是否会同时改 `status`/`roles`） | 若前端编辑弹窗不改 `roles`（角色走独立「分配角色」按钮），则从 `SysAdminEditForm` 移除 `Roles` 并检查修改 `Status` 时需有 `m_sysadmin:switch` 权限（或同样移除走独立开关接口），**完全不改表结构** | 改之前需核对 `web/src/views/sysmgr/sysset/sysadmin/form.vue` 字段，避免误断前端编辑表单的合理交互 |
| **SD6：公开路由清单 `GET /web/` 与 `getsysconfig` 收敛** | `SEC-14` | `GET /web/` 无鉴权返回全站路由列表；`getsysconfig` 返回整张 `db_sys_config` | 1）`GET <Prefix>/` 仅在 `core.GConfig.Debug == true` 时挂载（生产默认关闭，开发照常可见）；2）`Page_getsysconfig` 仅返回 `sort IN ('sys', 'web')` 白名单组，并支持从 `SysConfigCache` 读取 | 现有前端 `web/` 启动仅读取 `sys.*`/`web.*` 分组，零破坏；若业务有其他公开参数组，可通过配置项追加公开分组白名单 |
| **SD7：`./uploads` 静态目录处置方式** | `SEC-15` | `main.go:211` 将 `./uploads` 挂为无鉴权、允许内联渲染的公开静态目录 | **方案 A（最小改动）**：保留挂载但强制 `Download: true` + `ModifyResponse` 注入 `X-Content-Type-Options: nosniff` 与 `Content-Security-Policy: default-src 'none'; sandbox`；**方案 B（最安全）**：默认移除公开 `/uploads`，改由鉴权下载接口 + Go `os.OpenRoot("./uploads")` 沙箱输出 | 方案 A 保持外链路径不变且彻底堵死同源 Stored XSS；若 `./uploads` 会存私有敏感文件则选方案 B。请拍板 |
| **SD8：`ProxyProtocol` 本机信任网段与 L7 反代配置** | `SEC-20` | 开启 `ProxyProtocol` 时 `main.go:80` 自动追加 `127.0.0.0/8` 与 `::1`；无 L7 HTTP 反代配置项 | 1）将自动追加缩小为 `127.0.0.1/32`、`::1`（或完全改由配置 `ProxyTrusted` 显式声明）；2）新增可选 `TrustProxyHeader` + `TrustedProxies` 配置支持 Nginx HTTP 反向代理（无白名单时拒绝启动） | 现有不用 PROXY 协议的环境零变化；本机 Nginx stream 代理用 `127.0.0.1` 照常可用 |

---

## 二、总体分批施工规划与两方案联合施工矩阵

将 `SEC-01`~`SEC-22` 编排为 **4 个安全落地批次**，并与稳定性修正方案精确对齐：

| 批次 | 目标 | 安全编号 | 关联稳定性编号（同文件联改） | 涉及数据库升级脚本 | 前端 `web/` 影响 |
|---|---|---|---|---|---|
| **Batch A1（阻断 P0 致命漏洞）** | 清零全部 5 个 P0：登录空用户绕过、口令哈希升级、RBAC 越权接管超管、`r_Users` 种子提权、SQL 拼接工具 | `SEC-01`, `SEC-05`, `SEC-06`, `SEC-10`, `SEC-11` | `STB-08`（事务与序列 ID）, `STB-19`（`IdsSliceToStrV2` 空切片） | 1. `upgrade_20261208_db_sys_admin.sql`（扩口令列至 `varchar(255)`）<br>2. `upgrade_20261208_db_sys_role.sql`（清理 `r_Users` 越权键） | **零改动**（口令平滑兼容前端 3xMD5 提交） |
| **Batch A2（认证、会话与 WebSocket 加固）** | 落地登录限流/防枚举、权限/改密/封禁即时吊销旧会话、`/ws` 安全重构 | `SEC-07`, `SEC-08`, `SEC-09` | `STB-10`, `STB-13`, `STB-04` | 无 | **零改动**（`/ws` 前端未用；登录接口错误码保持兼容） |
| **Batch A3（路由方法、绑定校验、高危模块与传输加密）** | 权限键防碰撞与方法收紧、表单强类型化、`pnpartmgr` 表名白名单、`./uploads` 与 MIME 加固、DB TLS & AMQP 脱敏 | `SEC-02`, `SEC-04`, `SEC-12`, `SEC-13`, `SEC-15`, `SEC-16` | `STB-06`, `STB-07`, `STB-09`, `STB-14` | 无（`dbconfig.json` 可选新增 `DBSSLMode`/`DBTLS`） | **极小/零改动**（`getmainmenu`/`getsysconfig` 保留 `GET`；`sysadmin` 表单兼容现有 JSON 字段） |
| **Batch A4（数据隔离契约、SSRF、审计与基线默认值）** | 扩展 `TokenInfo`/`DataScope` 助手、`GET /web/` 与 `getsysconfig` 收敛、`httputil` SSRF 防护、审计脱敏与补齐、默认安全头与限流 | `SEC-03`, `SEC-14`, `SEC-17`, `SEC-18`, `SEC-19`, `SEC-20`, `SEC-21`, `SEC-22` | `STB-01`, `STB-02`, `STB-03`, `STB-15`, `STB-18` | 3. `upgrade_20261208_db_sys_menus.sql`（高敏写按钮开启 `loged=true`） | **零改动**（仅 `403` 正码统一为 `-30002` 与全局一致） |

---

## 三、逐项详细修正方案（全覆盖 `SEC-01` ~ `SEC-22`）

### 第一组：无 ORM SQL 注入与数据隔离（`SEC-01` ~ `SEC-04`）

---

#### 1. `SEC-01`（P0）：彻底治理 `syscore/utils` 公共 SQL 拼接工具

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`syscore/utils/mgr_funcs.go` 导出 `IdsSliceToStrV2`（0 调用）、`CodesSliceToStr`（0 调用）、`DbInsert`（0 调用）、`DbInsertReturnID`（0 调用）、`DbUpdate`（0 调用），以及 `generateUpsertSQL.go` 导出 `GenerateUpsertSQL`（2 处调用）与 `GenerateUpsertSQLEx`（0 调用），全部存在未转义字符串/标识符直拼 SQL 风险。
  - **建议**：
    1. 在 `syscore/utils` 新增内部标识符校验器 `QuoteIdent(name string) (string, error)`（正则 `^[a-zA-Z_][a-zA-Z0-9_]{0,62}$` + `pq.QuoteIdentifier`）；
    2. `GenerateUpsertSQL` / `GenerateUpsertSQLEx`：增加 `tableName`、每个 `field` 与 `primaryKeys` 的合法标识符校验，不合法时返回空串并记 `log.Errorf`（或新增返回 `(string, error)` 的 `BuildUpsertSQL` 供内部与新业务使用）；若 `len(orderedFields) == 0` 或 `len(updateFields) == 0` 明确返回错误/空串而非产出非法 SQL；
    3. `DbInsert` / `DbInsertReturnID` / `DbUpdate`：对 `tableName`、`idField` 及所有 map 键强制执行 `QuoteIdent`（`DbUpdate` 改为 `condition` 键仅为纯列名，不再让调用方在键中拼 `=` 运算符），并校验 `len(params) > 0`、`len(data) > 0`、`len(condition) > 0`；
    4. 按 **SD1** 拍板处理 `IdsSliceToStrV2` 与 `CodesSliceToStr`（首选移除；若需保留兼容，则标注 `// Deprecated` 并对 PostgreSQL 字符串做严格单引号转义 `pq.QuoteLiteral`，同时在包内提供推荐替代函数 `BuildInClause` / 直接推荐 `= ANY($1)` + `pq.Array`）。
  - **理由**：作为底座工具包，消除任何上层业务误用即可触发的通杀 SQL 注入入口。
  - **代价**：`DbUpdate` 改用纯列名条件键（当前 0 调用，无存量破坏）；`sysmenus`/`sysrole` 2 处 `GenerateUpsertSQL` 调用字段均为合规下划线列名，零影响。
- **代码补丁设计（`syscore/utils/sql_safe.go` 新建 + 更新 `generateUpsertSQL.go` / `mgr_funcs.go`）**：
  ```go
  package utils

  import (
      "fmt"
      "regexp"

      "github.com/lib/pq"
  )

  var sqlIdentPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

  // QuoteIdent 校验并转义单个 SQL 表名或列名，防止动态标识符注入。
  func QuoteIdent(ident string) (string, error) {
      if !sqlIdentPattern.MatchString(ident) {
          return "", fmt.Errorf("非法 SQL 标识符: %q", ident)
      }
      return pq.QuoteIdentifier(ident), nil
  }
  ```
- **三平台表现**：纯 Go 字符串与正则处理，三平台完全一致。
- **验收测试**：单元测试传入含 `' OR 1=1--`、分号、空格的 `tableName`/`field`/`condition` key，验证全部被 `QuoteIdent` 拒绝；验证空 `data`/`condition` 拒绝生成 SQL。

---

#### 2. `SEC-02`（P1）：`core/pnpartmgr` 补齐表名白名单校验与标识符转义

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/pnpartmgr/pnpartmgr.go:104, 124-127` 直接 `fmt.Sprintf("CREATE TABLE %s PARTITION OF %s ...", partitionName, tableName, ...)`；`GetPartitions:336, 406-415` 用 `fmt.Sprintf` 拼接整数过滤条件且无 `MaxLevel` 上限。
  - **建议**：
    1. 新增 `parseAndQuoteTable(tableName string) (quotedBase, quotedPart string, err error)`：拆分最多两段（`table` 或 `schema.table`），每段过 `^[a-zA-Z_][a-zA-Z0-9_]{0,62}$` 校验，并用 `pq.QuoteIdentifier` 分别包裹 `schema`、`table` 及 `table_YYYYMM`；同时要求 `len(table)+7 <= 63`（遵守 PostgreSQL 标识符 63 字节截断上限）；
    2. 在 `createPartition`、`checkPartitionExists`、`CheckAndCreatePartitions` 入口统一校验；与 `STB-08` 合并将建表语句改为 `CREATE TABLE IF NOT EXISTS %s PARTITION OF %s ...`；
    3. `GetPartitions` 中 `MaxLevel` 钳制在 `[1, 10]`，且 `MinSizeBytes`/`MaxSizeBytes`/`MinRows`/`MaxRows` 改走 `$n` 位置参数。
  - **理由**：即使上层业务将分区表名配置化或接入运维界面，也可在内核层杜绝 DDL 注入与 PostgreSQL 超长表名静默截断。
  - **代价**：表名仅支持标准字母/数字/下划线标识符（完全符合 `AGENTS.md` 列名/表名规范），对现有 `db_demo_partition` 及所有业务表零影响。
- **改动文件**：`core/pnpartmgr/pnpartmgr.go`。
- **验收测试**：单测向 `CheckAndCreatePartitions` 传 `db_demo; DROP TABLE db_sys_admin;--`、`a.b.c`、60 字符超长表名，验证发库前全部拦截报错。

---

#### 3. `SEC-03`（P1）：建立无 ORM 场景下的服务端数据权限（Data Scope）基础契约与范式

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/pncontext/pncontext.go:16-18` 的 `TokenInfo` 仅有 `GetUserId() string`；`db_sys_tokenlist` 不含 `dept_id`；`SysAdminService` 的列表、修改、删除、重置密码、角色保存全部仅按前端传入的 `dept_id`/`id` 操作，无服务端部门范围控制。
  - **建议**（按 **SD4** 兼顾「轻量底座不过度设计」与「业务可扩展」）：
    1. 扩展 `pncontext.TokenInfo`（保持 `GetUserId()` 不变，增加 `GetUserType() int16`、`GetRoles() []string`），避免业务层到处手写 `pnctx.TokenList.(*models.SysTokenList)` 断言；
    2. 在 `syscore/utils` 新增轻量 `DataScope` 结构体与 `AppendScopeCondition` / `CheckRowInScope` 助手，严格从服务端可信 `pnctx.TokenList`（或服务端查询 `db_sys_admin.dept_id` + 递归部门子树）构造可见部门集合，绝不信任前端传入的 `dept_id`/`tenant_id`；
    3. 在 `SysAdminService` 的 `ReadList`/`Update`/`Delete`/`SwitchState`/`ResetPwd`/`RoleSave` 中提供清晰的部门范围约束钩子（至少对非 `superadmin` 校验目标管理员是否可见；若启用本部门及下级隔离，通过递归 CTE 取当前管理员所属部门子树并写入 `WHERE dept_id = ANY(:_scope_dept_ids)`）；
    4. 在 `AGENTS.md` 数据库规范中明文补充「手写动态 `WHERE` 出现 `OR` 时必须加外层括号，防止短路租户/数据权限隔离条件」。
  - **理由**：给所有基于 `PnWind` 构建的业务系统提供开箱即用的无 ORM 数据隔离样板，消灭水平越权（IDOR/BOLA）。
  - **代价**：非超管跨部门管理管理员需由 `superadmin` 或上级部门管理员操作（按需通过角色/部门层级赋予）。
- **改动文件**：`core/pncontext/pncontext.go`、`sysmgr/models/systokenlist_model.go`、`syscore/utils/datascope.go`（新建）、`sysmgr/sysadmin_service.go`、`AGENTS.md`。

---

#### 4. `SEC-04`（P2）：补齐 `systokenlist` LIKE 转义与全仓批量查询参数化

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`sysmgr/systokenlist_service.go:59-60` 漏用 `utils.EscapeLikeParam` 与 `ESCAPE '\'`；8 处 `Delete` 均用 `fmt.Sprintf("... IN (%s)", strings.Join(idStrs, ","))`。
  - **建议**：`systokenlist_service.go:59-60` 改为 `dbParams["ip"] = utils.EscapeLikeParam(params.Ip)` 与 ``strWhere += ` AND ip LIKE :ip ESCAPE '\'` ``；全部 8 处 `Delete` 与 `STB-09` 合并改为 `WHERE id = ANY($1)` + `pg.Array(ids)`。
  - **理由**：消除通配符注入并树立「零字符串拼接 SQL」的干净样板。
  - **代价**：零兼容性代价。

---

### 第二组：认证、口令与会话管理安全（`SEC-05` ~ `SEC-09`）

---

#### 5. `SEC-05`（P0）：口令体系升级至 `bcrypt` 加盐慢哈希、常量时间比对与高熵初始密码

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`db_sys_admin.password`/`password2` 为 `varchar(50)` 存无盐 3xMD5，`auth_controller.go:81, 93` 用 `!=` 直接比对客户端发来的 3xMD5；`SysAdminService.Insert:124` 空密码默认 `userId + "888"`；`SysUsersService` 直接把表单 `password`/`pay_password` 原样入库；`0002_seed_data.sql` 内置弱超管 `admin/admin123`。
  - **建议**（零前端改动、支持存量库无痛迁移）：
    1. **新建公共密码工具 `syscore/utils/password.go`**（复用 `go.mod` 已有的 `golang.org/x/crypto/bcrypt` 与标准库 `crypto/subtle`、`crypto/rand`）：
       ```go
       package utils

       import (
           "crypto/rand"
           "crypto/subtle"
           "errors"
           "math/big"
           "strings"

           "golang.org/x/crypto/bcrypt"
       )

       const bcryptCost = 12

       // HashPassword 对入库口令加随机盐做 bcrypt 哈希。
       // 注：前端登录/重置密码提交的 3xMD5 串经本函数二次加盐哈希后入库，库内哈希无法再用于 Pass-the-Hash。
       func HashPassword(submitted string) (string, error) {
           if len(submitted) == 0 || len(submitted) > 72 {
               return "", errors.New("口令长度不合法（1~72 字节）")
           }
           b, err := bcrypt.GenerateFromPassword([]byte(submitted), bcryptCost)
           if err != nil {
               return "", err
           }
           return string(b), nil
       }

       // VerifyPassword 校验口令；若数据库仍是升级前的 32 位 MD5 串，校验通过后返回 needUpgrade=true 供调用方原地升级。
       func VerifyPassword(stored, submitted string) (ok bool, needUpgrade bool) {
           if strings.HasPrefix(stored, "$2a$") || strings.HasPrefix(stored, "$2b$") || strings.HasPrefix(stored, "$2y$") {
               return bcrypt.CompareHashAndPassword([]byte(stored), []byte(submitted)) == nil, false
           }
           // 兼容历史 3xMD5 存储：常量时间比对，避免时序侧信道
           if len(stored) == 32 && len(submitted) == 32 &&
               subtle.ConstantTimeCompare([]byte(stored), []byte(submitted)) == 1 {
               return true, true
           }
           return false, false
       }

       // RandomPassword 使用 crypto/rand 生成指定长度的强随机口令。
       func RandomPassword(length int) (string, error) {
           const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*"
           buf := make([]byte, length)
           maxIdx := big.NewInt(int64(len(alphabet)))
           for i := range buf {
               n, err := rand.Int(rand.Reader, maxIdx)
               if err != nil {
                   return "", err
               }
               buf[i] = alphabet[n.Int64()]
           }
           return string(buf), nil
       }
       ```
    2. **改造登录校验（`sysauth/auth_controller.go:80-96`）**：
       - 登录密码与二次密码均调用 `utils.VerifyPassword`；
       - 若 `needUpgrade == true`，立即异步/同步执行 `UPDATE db_sys_admin SET password=$1 WHERE user_id=$2` 将历史 MD5 原地升级为 `bcrypt`（`password2` 同理）。
    3. **改造入库路径**：
       - `SysAdminService.Insert`（`sysadmin_service.go:121-126`）：不再使用 `userId + "888"`——要求新增表单密码**必填**（或若留空则通过 `utils.RandomPassword(16)` 生成并仅在本次响应返回提示管理员抄录），然后先按既有约定转为 3xMD5（保持与前端登录算法一致）再过 `utils.HashPassword` 入库；
       - `SysAdminService.ResetPwd`（`sysadmin_service.go:215-222`）：对前端提交的 `newPwd`/`newPwd2` 校验为合法 32 位小写 hex（或非空 ≤72 字节）后，全部过 `utils.HashPassword` 再入库；
       - `SysUsersService.Insert` 与 `ResetPassword`（`sysusers_service.go:120-135, 180-197`）：凡非空 `password`、`pay_password` 一律过 `utils.HashPassword` 入库。
    4. **数据库表结构同步升级（`sql/0001_create_tables.sql:11-12` + `sql/upgrade_20261208_db_sys_admin.sql`）**：
       - 将 `db_sys_admin.password` 与 `password2` 从 `varchar(50)` 扩展为 `varchar(255)`；
       - 在 `sql/0002_seed_data.sql` 中将默认超管密码存为 `bcrypt(105dad91250a07b716d6a714a3e676b8)` 并在 README 与启动日志中当检测到默认口令或弱口令时打印醒目 `log.Warnln`。
- **完整数据库升级脚本设计（`sql/upgrade_20261208_db_sys_admin.sql`）**：
  ```sql
  -- 管理员表 db_sys_admin 的 password、password2 列从 varchar(50) 扩展到 varchar(255)，
  -- 用来存放服务端加盐后的 bcrypt 哈希（60 字节），兼容升级前已有的 32 位哈希（登录时自动原地升级）。
  -- 新建的库直接用 0001、0002，不用执行本脚本。和别的升级脚本没有先后关系。
  --
  -- 执行之前：
  --   1. 不用停服务，先执行本脚本、再换新程序（新程序写 60 字节哈希，扩列之前写不进去）
  --   2. 用表的所有者账号执行；等锁最多 5 秒，等不到就报错、什么都不改
  --
  -- 做的事在一个事务里，中途出错什么都不改。
  SET client_encoding TO 'UTF8';

  BEGIN;
  SET LOCAL lock_timeout = '5s';
  LOCK TABLE db_sys_admin IN ACCESS EXCLUSIVE MODE;

  DO $$
  DECLARE
      len1 int;
      len2 int;
  BEGIN
      SELECT character_maximum_length INTO len1
      FROM information_schema.columns
      WHERE table_schema = current_schema() AND table_name = 'db_sys_admin' AND column_name = 'password';
      SELECT character_maximum_length INTO len2
      FROM information_schema.columns
      WHERE table_schema = current_schema() AND table_name = 'db_sys_admin' AND column_name = 'password2';

      IF len1 IS NULL OR len2 IS NULL THEN
          RAISE EXCEPTION '找不到 db_sys_admin.password 或 password2 列。升级中止，什么都没有改';
      END IF;
      IF len1 >= 255 AND len2 >= 255 THEN
          RAISE EXCEPTION 'db_sys_admin 的 password、password2 已经是 255 以上：这个库已经升级过。升级中止，什么都没有改';
      END IF;
  END $$;

  ALTER TABLE db_sys_admin
      ALTER COLUMN password TYPE varchar(255),
      ALTER COLUMN password2 TYPE varchar(255);

  COMMIT;
  ```
- **三平台表现**：纯 Go `bcrypt` 与 `crypto/rand`，三平台完全一致（单次 `cost=12` 约 100~200ms，天然减缓在线爆破）。
- **验收测试**：单测验证（1）相同输入两次 `HashPassword` 密文不同；（2）把数据库 bcrypt 哈希原样提交登录失败；（3）存量 3xMD5 首次登录成功且库内值自动变为 `$2a$12$...`。

---

#### 6. `SEC-06`（P0）：修复空用户名命中 `superadmin` 与非唯一 `phone`/`email` 登录歧义

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`sysauth/auth_controller.go:47-67` 的 `UserLogindata` 无任何 `validate` 标签，SQL `WHERE ((user_id=$1) OR (username=$1) OR (phone=$1) OR (email=$1)) AND deleted_at IS NULL` 在 `username=""` 时命中 `phone=''` 的 `superadmin`。
  - **建议**：
    1. 为 `UserLogindata` 补齐 `validate:"required,min=1,max=100" trim:"true"` 与 `Password` `validate:"required,min=1,max=128"`；
    2. 登录 SQL 改为 `db.SelectContext` 查 `LIMIT 2`，并在 SQL 层强制排除空串匹配 `phone`/`email`：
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
       仅当 `len(users) == 1` 时继续校验，查出 `0` 条或 `>=2` 条（多账号共用同一手机号/邮箱）均拒绝登录并记录告警日志。
  - **理由**：彻底封堵空用户名命中超管及重复手机号/邮箱身份错配。
  - **代价**：零前端影响；若库里有两个管理员填了完全一样的手机号，他们不能用该手机号登录（仍可用各自唯一的 `username` 登录）。
- **改动文件**：`sysauth/auth_controller.go`。
- **验收测试**：向 `/web/sysauth/auth/login` 提交 `{"username":"","password":"x"}`、`{"username":"  ","password":"x"}`，断言返回 `-20002` 且不查库。

---

#### 7. `SEC-07`（P1）：落地登录防爆破限流守卫、防账号枚举与一次性验证码接口

- **现在 → 建议 → 理由 → 代价**
  - **现在**：登录接口零限流、零失败锁定、`//验证码检测` 为空壳、密码校验前即返回 4 种不同账号/状态错误码。
  - **建议**：
    1. 新建 `sysauth/login_guard.go`（内存有界失败计数器，使用分片锁或 `sync.Mutex` + 最大条目上限如 50,000 + 定时/惰性过期淘汰，**绝不无界增长**）：
       - 按 `ip` 维度：1 分钟超过 20 次失败触发 5 分钟冷却；
       - 按 `username`（小写归一）维度：15 分钟内连续失败 5 次锁定 15 分钟；登录成功后清除该账号失败计数。
    2. **消除账号/状态枚举预言机**：
       - 用户不存在时，仍执行一次 `bcrypt.CompareHashAndPassword(dummyHash, ...)` 平衡耗时，与「密码错误 / 停用 / 禁用 / 冻结」合并返回统一错误码与提示「账号或密码错误，或账号不可用」（具体原因写入服务端错误日志与审计日志）；
       - 仅在登录密码完全正确后才检查在线顶替并返回 `-10034`（保留单点登录体验）。
    3. 如启用图形验证码，提供基于 `crypto/rand` 的服务端一次性验证码签发/校验封装（TTL 2 分钟、校验一次即删除防重放、错误后作废旧码）。
  - **理由**：在不引入 Redis 等重依赖前提下，用不足 120 行简洁 Go 代码把爆破与枚举风险压到最低。
  - **代价**：单机内存限流在多节点部署下为单节点独立计数（多节点可在网关/Nginx 层叠加全局限流）；密码错误与用户不存在提示合并后前端弹窗更简洁安全。
- **改动文件**：`sysauth/login_guard.go`（新建）、`sysauth/auth_controller.go`。
- **验收测试**：单测验证连续 5 次错密后第 6 次（即使密码正确）被锁定拒绝；10 万个随机不存在用户名灌入时内存条目严格不超过上限 50,000。

---

#### 8. `SEC-08`（P1）：改密、改角色、撤权、封禁与用户状态变更即时吊销旧会话与 `/ws`

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`ResetPwd`、`RoleSave`、`SysAdminService.Update`（改 `roles`）、`SysRoleService.MenuSetSave`、`SysRoleService.Update`（停用或改 `code`）、`SysUsersService.Update/ResetPassword/Delete` 均未清理关联 `db_sys_tokenlist` 记录；踢下线也不关闭 `/ws` 连接；`auth_controller.go:71-78` 用黑名单校验状态且允许所有角色均停用的管理员登录。
  - **建议**：
    1. **统一封装会话吊销函数**（置于 `syscore/utils` 或 `sysmgr` 共享内部文件，支持传入 `*sqlx.Tx` 在同一事务内原子执行）：
       - `DropAdminTokensByIDs(ctx, tx, ids)`：删 `user_type=1` 对应管理员令牌并返回受影响的 `user_id` 列表；
       - `DropTokensByRoleCode(ctx, tx, roleCode)`：`DELETE FROM db_sys_tokenlist WHERE $1 = ANY(roles) RETURNING user_id`（修改角色权限 `MenuSetSave`、停用角色、改角色 `code` 时调用）；
       - `DropUserTokensByIDs(ctx, tx, ids)`：删 `user_type=2` 对应用户令牌（`SysUsersService` 停用/冻结/注销、重置密码、软删除时调用）；
       - 事务提交成功后，若 `PnChatCenter` 已启用，调用 `KickByUserID(uid)` 立即断开对应 `/ws` 连接。
    2. **收紧登录状态与有效角色白名单**（`sysauth/auth_controller.go:71-116`）：
       - 仅允许 `user.Status == 1` 登录（取代黑名单 `-1/-2/0`）；
       - 查启用角色权限后新增检查 `if len(roleMenuSets) == 0 { return ...Resp_code_loginFail10005 }`，所有角色已停用或不存在时拒绝登录。
    3. 缩短 `middleware.TokenLife`（可配置，默认建议 `24 * time.Hour` 替代 `72 * time.Hour`；如保持 72h 则以上实时吊销逻辑更为关键）。
  - **理由**：权限收紧、账号封禁、改密、踢下线均**秒级生效**，消除最长 72 小时的权限滞留窗口。
  - **代价**：修改某个角色的权限后，当前持有该角色在线的管理员需重新登录一次（这恰好是安全审计要求的行为）。
- **改动文件**：`sysauth/auth_controller.go`、`sysmgr/sysadmin_service.go`、`sysmgr/sysrole_service.go`、`sysmgr/sysusers_service.go`、`sysmgr/systokenlist_service.go`、`syscore/PnWebSocket/PnWsChat.go`。
- **验收测试**：集成测试覆盖 5 条链路（重置密码、改角色、保存角色权限、停用角色、踢在线用户），每条执行后原 JWT 立即调接口返回 `401` 且原 `/ws` 连接被服务端关闭。

---

#### 9. `SEC-09`（P1）：修复 WebSocket `/ws` 鉴权退化、Origin 校验与伪造 `sender`（与 `STB-10`/`STB-13` 合并落地）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`/ws` 自行调 `jwt.ParseWithClaims` 未锁 `HS256`/`iss`/`exp`；`websocket.New` 未配 `Origins` 放行任意 Origin；响应头原样回显 JWT；`app.Use("/ws", ...)` 误拦截 `/ws/*`；`runHub` 直接采用客户端提交的 `sender` 允许伪造 `"system"`。
  - **建议**：
    1. 鉴权直接复用 `middleware.ParseJWT(accessToken, false)`（与主 HTTP 接口完全同源，强制 `HS256` + `iss` + `exp`）及单条 `UPDATE ... RETURNING`；
    2. 改为精确 `app.Get("/ws", wsAuthHandler, websocket.New(..., websocket.Config{Origins: allowedOrigins}))`（从配置读取 `WsAllowedOrigins`，为空时默认同源比对 `Origin` Host == `Host` Header，绝不默认 `*`）；
    3. 仅在必要时兼容 `Sec-Websocket-Protocol` 子协议并规划过渡至「短时一次性 WS Ticket 接口」，消除 JWT 回显到响应头日志的风险；
    4. 服务端读协程强制将每条客户端入站消息的 `sender` 覆写为认证上下文的 `cli.Key`，且明确拒绝 `msgtype == "sysnotice"` 或 `msgevent` 为 `login`/`logout`/`onlinelist` 的客户端伪造帧。
  - **理由**：将 `/ws` 安全基线拉齐至主 HTTP 鉴权标准，堵死 CSWSH 与系统广播伪造。
  - **代价**：`web/src/` 当前无 `/ws` 调用，零存量影响；后续接入前端 WS 时需按规范设置同源或白名单 `WsAllowedOrigins`。
- **改动文件**：`syscore/PnWebSocket/PnWsChat.go`、`main.go`。

---

### 第三组：授权模型、Fiber 路由与 RBAC / Mass Assignment（`SEC-10` ~ `SEC-14`）

---

#### 10. `SEC-10`（P0）：封堵 RBAC 垂直越权（保护 `superadmin` + 禁止越级赋权与超范围授权）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：持有 `m_sysadmin:resetpwd`/`rolesave`/`edit`/`del`/`switch` 或 `m_sysrole:menusetsave` 的非超管（包括默认 `r_AdminSystem`）可直接重置/停用/删除 `superadmin`、自我赋权 `r_AdminSuper`、给角色授予超出自身拥有的任意权限。
  - **建议**：
    1. **抽取统一保护常量与助手 `sysmgr/rbac_guard.go`**：
       - `superAdminUserID = "superadmin"`、`superAdminRoleCode = "r_AdminSuper"`；
       - `ensureNotProtectedAdmin(ctx, q, callerUID, targetIDs)`：若 `targetIDs` 中任一行 `user_id == "superadmin"`，禁止一切删除/停用/改角色；对修改信息与重置密码，**仅允许 `superadmin` 本人操作**；
       - `ensureRolesAssignable(ctx, q, pnctx, targetAdminID, roleCodes)`：
         1. 非 `superadmin` 不得修改自己的角色（防自提权）；
         2. 非 `superadmin` 不得分配 `r_AdminSuper`；
         3. 校验所传 `roleCodes` 全部在 `db_sys_role` 存在且 `status = 1`；
         4. 查出所传 `roleCodes` 合并后的权限集合，**必须全部包含在操作者自身 `UserMenuSet` 内**（权限子集约束）；
       - `ensureRoleMenuAssignable(ctx, q, pnctx, roleID, requestedMenus)`：
         1. 非 `superadmin` 禁止修改 `r_AdminSuper` 的权限与基本信息，且禁止修改操作者当前自己所属角色的权限；
         2. `requestedMenus` 必须是操作者自身 `UserMenuSet` 的子集，且全部存在于 `db_sys_menus.name` 中（禁止写入虚假脏键）。
    2. 将上述守卫接入 `SysAdminService`（`Insert`/`Update`/`Delete`/`SwitchState`/`ResetPwd`/`RoleSave`）与 `SysRoleService`（`Update`/`MenuSetSave`/`Delete`），且与 `SEC-08` 的事务内吊销令牌一并执行。
  - **理由**：从根本上切断 RBAC 垂直越权与超管接管链条。
  - **代价**：次级管理员只能管理权限不高于自己的下级角色与账号，这是标准最小权限 RBAC 模型；`superadmin` 本人不受限。
- **改动文件**：`sysmgr/rbac_guard.go`（新建）、`sysmgr/sysadmin_service.go`、`sysmgr/sysrole_service.go`。
- **验收测试**：用 `r_AdminSystem` 账号跑全套越权回归测试——尝试重置/停用/删除 `superadmin`、给自己赋 `r_AdminSuper`、给角色加 `m_syslogopt:clear`、修改 `r_AdminSuper` 权限，断言全部返回 `-30002`。

---

#### 11. `SEC-11`（P0）：清理 `sql/0002_seed_data.sql` 中 `r_Users` 越权种子权限并提供存量库升级脚本

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`sql/0002_seed_data.sql:65` 中「用户角色」`r_Users` 预置了 `m_sysrole:add/edit/del/menusetsave`、`m_sysdept:*`、`m_sysconfigs:list/edit/loadsysconfig` 及大量无对应页面的残留键；`r_Admin`、`r_AdminSuper`、`r_AdminSystem` 也残留多条无对应页面的历史权限键。
  - **建议**：
    1. 修改 `sql/0002_seed_data.sql:64-67`：
       - `r_Admin`（id=1，分组父节点）、`r_Users`（id=2，用户角色）的 `menuset` 清空为 `'{}'`；
       - `r_AdminSuper`（id=5）仅保留 `sql/0002_seed_data.sql` 中实际存在的全部菜单与按钮键；
       - `r_AdminSystem`（id=6）按次级管理员定位清理无对应页面的残留键，并审慎核对是否应包含 `m_sysrole:menusetsave`（配合 `SEC-10` 权限子集保护，即使保留也无法越权）。
    2. 编写符合 PnWind 规范的事务化升级脚本 `sql/upgrade_20261208_db_sys_role.sql`（含前置检查，仅在 `r_Users` 仍含 `m_sysrole:menusetsave` 等敏感管理键时精准剔除，保留业务方后续可能手动添加的业务权限键）：
       ```sql
       -- 清理用户角色 r_Users 里误配的系统管理权限键（角色管理、部门管理、基础设置等）：
       -- 初始种子数据曾把 m_sysrole:menusetsave、m_sysconfigs:edit 等放进 r_Users，分配该角色的账号可以修改角色权限。
       -- 只剔除这批系统管理残留键，业务方自己给 r_Users 勾上的其他权限原样保留。
       -- 给还没清理过 r_Users 的库执行一次；新建的库直接用 0001、0002，不用执行。和别的升级脚本没有先后关系。
       --
       -- 执行之前：不用停服务。执行完之后，带着 r_Users 在线着的账号按需清理令牌或重新登录生效。
       SET client_encoding TO 'UTF8';

       BEGIN;

       DO $$
       DECLARE
           bad_keys text[] := ARRAY[
               'm_sysadmin', 'm_sysrole', 'm_sysrole:list', 'm_sysrole:add', 'm_sysrole:edit',
               'm_sysrole:del', 'm_sysrole:menusetsave', 'm_sysrole:menusetget',
               'm_sysdept', 'm_sysdept:list', 'm_sysdept:add', 'm_sysdept:edit', 'm_sysdept:del',
               'm_sysconfigs:list', 'm_sysconfigs:edit', 'm_sysconfigs:loadsysconfig'
           ];
           cur text[];
       BEGIN
           SELECT menuset INTO cur FROM db_sys_role WHERE code = 'r_Users' FOR UPDATE;
           IF NOT FOUND THEN
               RAISE EXCEPTION '角色表里没有 r_Users。升级中止，什么都没有改';
           END IF;
           IF NOT (cur && bad_keys) THEN
               RAISE EXCEPTION 'r_Users 已经不含这些系统管理权限键：这个库已经升级过。升级中止，什么都没有改';
           END IF;
           UPDATE db_sys_role
           SET menuset = COALESCE(ARRAY(SELECT k FROM unnest(cur) WITH ORDINALITY AS t(k, n) WHERE k <> ALL (bad_keys) ORDER BY n), '{}')
           WHERE code = 'r_Users';
       END $$;

       COMMIT;
       ```
- **验收测试**：在临时 schema 执行 `0001`+`0002` 及模拟老数据执行 `upgrade_20261208_db_sys_role.sql`，验证 `r_Users` 不再含任何系统管理键且重复执行被前置检查拦截。

---

#### 12. `SEC-12`（P1）：消除权限键路径末段碰撞并收紧业务路由 HTTP 方法（零前端破坏）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`auth_jwt.go:104, 131` 仅按 `path.Base(pagePath)` 生成 `pageAct` 及判定 `mainMenuAct`/`sysConfigAct` 免权豁免；`syscore/routers/routers.go:69-71` 用 `group.All` 暴露全部 HTTP 方法（含 `GET /web/sysmgr/syslog/syslogopt/clear` 可直接 `TRUNCATE`）。
  - **前端兼容性核验事实**（已全量核查 `web/src/api/`）：
    - 前端全部业务接口中，**仅 2 个接口使用 `GET`**：`GET /web/sysmgr/sysset/sysmenus/getmainmenu`（`web/src/api/routes.ts:14`）与 `GET /web/sysmgr/sysset/sysconfigs/getsysconfig`（`web/src/api/sysmgr/sysset/sysconfigs.ts:34`）；
    - **其余全部业务接口（登录、退出、全部 8 个页面的 list/add/edit/del/switch/resetpwd/clear 等）100% 使用 `POST`**！
  - **建议**：
    1. **路由注册期强制防末段碰撞**：在 `syscore/routers/routers.go` 维护已注册的 `baseName -> fullPagePath` 索引，若两个不同路径使用了相同的 `path.Base(pagePath)`（跨组或同组），启动阶段直接 `log.Panicf` 报错终止，彻底杜绝权限键碰撞（同时保持现有 `m_<页面名>:<act>` 菜单表命名 100% 不变、不改库！）；
    2. **免权白名单改用完整规范路径**：`auth_jwt.go:131` 仅当 `pagePath == "/web/sysmgr/sysset/sysmenus" && act == "getmainmenu"` 或 `pagePath == "/web/sysmgr/sysset/sysconfigs" && act == "getsysconfig"` 时豁免（不再仅比 `pageAct`）；
    3. **收紧 HTTP 方法**：`SysRouter.Setup` 将 `group.All(key+"/:act?", ...)` 改为 `group.Post(key+"/:act?", ...)`，同时为显式声明允许 `GET` 的只读操作（默认仅 `getmainmenu`、`getsysconfig`，后续可通过 `RegisterController` 或 `Page` 的只读白名单扩展）注册 `group.Get`；`clear`/`del`/`add`/`edit`/`resetpwd` 等写操作彻底不再响应 `GET`/`HEAD`/`PUT`/`DELETE`。
  - **理由**：零数据库修改、零前端改动，同时彻底消除跨模块权限键碰撞与 `GET` 触发写操作风险。
  - **代价**：若外部脚本曾用 `GET` 调 `list` 等接口，需改为标准 `POST`（与 `README.md` 文档及前端一致）。
- **改动文件**：`syscore/routers/routers.go`、`syscore/routers/page.go`、`syscore/middleware/auth_jwt.go`。
- **验收测试**：断言 `GET /web/sysmgr/syslog/syslogopt/clear` 返回 `405`；`GET /web/sysmgr/sysset/sysmenus/getmainmenu` 与 `GET /web/sysmgr/sysset/sysconfigs/getsysconfig` 返回 `200`；单元测试注册两个不同路径但同末段 `/sysconfigs` 验证触发启动拦截。

---

#### 13. `SEC-13`（P1）：消除高敏接口 `map[string]any` 绑定、拆分管理员编辑表单并加固头像与 `FrameSrc`

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`SysAdminCont` 5 个接口（`switch`/`resetpwd`/`setavatar`/`rolelist`/`rolesave`）与 `SysUsersCont.Page_rolelist` 直绑 `map[string]interface{}`，跳过 struct 校验且忽略 `ParseInt` 错误；`Page_setavatar` 无大小和类型限制；`SysAdminCont.Page_edit` 复用含 `Roles`/`Status` 的 `SysAdminForm` 绕过独立按钮权限；`MenusForm.FrameSrc` 仅用 `url` 允许 `javascript:` 协议。
  - **建议**：
    1. 在 `sysmgr/models/sysadmin_model.go` 为 5 个动作补齐强类型表单结构体（与前端现有 JSON 键名 100% 一致，零前端改动）：
       ```go
       type SysAdminSwitchForm struct {
           Id     int64 `json:"id"     validate:"required,gt=0"  label:"管理员ID"`
           Status int   `json:"status" validate:"oneof=0 1"      label:"状态"`
       }
       type SysAdminResetPwdForm struct {
           Id      int64  `json:"id"       validate:"required,gt=0"           label:"管理员ID"`
           NewPwd  string `json:"new_pwd"  validate:"omitempty,min=6,max=128" label:"新密码"`
           NewPwd2 string `json:"new_pwd2" validate:"omitempty,min=6,max=128" label:"二次密码"`
       }
       type SysAdminAvatarForm struct {
           Id     int64  `json:"id"     validate:"required,gt=0"      label:"管理员ID"`
           Avatar string `json:"avatar" validate:"omitempty,max=204800" label:"头像"`
       }
       type SysAdminRoleSaveForm struct {
           Id    int64    `json:"id"    validate:"required,gt=0" label:"管理员ID"`
           Roles []string `json:"roles"`
       }
       ```
       注：为兼容前端可能把 `id` / `status` 传为字符串数字或整数，可先核对 `web/src/views/sysmgr/sysset/sysadmin/` 确认前端传的是 `number`（若偶发 string 可用 `json.Number` 轻包装）。
    2. 拆分 `SysAdminEditForm`（详见 **SD5**：移除 `Roles`，`Update` SQL 不再覆盖 `roles` 列；若前端编辑弹窗仍允许改 `status`，则在修改 `status` 变化时在后端校验或统一保留状态联动 `dropTokens`）；
    3. `SysAdminService.SetAvatar`（及 `Insert`/`Update`）使用正则白名单校验 `Avatar`：非空时仅允许 `^data:image/(png|jpeg|jpg|webp|gif);base64,[A-Za-z0-9+/=]+$`（严禁 `image/svg+xml` 与 `javascript:`）或合法站内静态路径；
    4. `sysmgr/models/sysmenus_model.go:54` 将 `FrameSrc` 标签改为 `validate:"omitempty,http_url,max=1000"`；`sysmenus_controller.go:113` `fixAuths` 先按 `json.Unmarshal` 解析为 `string` 再 `strings.TrimSpace` 赋给 `Name`，拒绝数组/对象乱入。
  - **理由**：消灭 `map` 弱校验与忽略 `id` 解析错误假成功，阻断 SVG/javascript 存储型 XSS 与 `edit` 越权改角色。
  - **代价**：向 `setavatar` 传非白名单图片格式或 >200KB、向 `FrameSrc` 传非 `http(s)://` 链接将返回 `-20002`。
- **改动文件**：`sysmgr/models/sysadmin_model.go`、`sysmgr/models/sysmenus_model.go`、`sysmgr/sysadmin_{controller,service}.go`、`sysmgr/sysmenus_controller.go`、`sysmgr/sysusers_controller.go`。

---

#### 14. `SEC-14`（P2）：收敛未鉴权 `GET /web/` 路由清单与 `getsysconfig` 公开白名单分组

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`syscore/routers/routers.go:84-88` 匿名暴露所有路由与免登录标记；`sysmgr/sysconfigs_controller.go:84-90` 对任意已登录用户返回整张 `db_sys_config`（全分组）。
  - **建议**（按 **SD6**）：
    1. `syscore/routers/routers.go:84-88`：仅在 `core.GConfig.Debug` 为 `true` 时挂载无鉴权 `GET /` 路由目录（生产环境默认不暴露）；
    2. `sysmgr/sysconfigs_controller.go:84-90`：`Page_getsysconfig` 仅返回白名单分组（`sort IN ('sys', 'web')`），且从 `core.GConfig.SysConfigCache` 读取过滤（缓存为空时回源 DB），既杜绝未来业务往其他 `sort` 组写私有配置被普通用户 dump，又省去登录后的额外全表查询；
    3. `sysmgr/sysconfigs_service.go:84-96`（`Insert`）：兑现函数注释，显式拦截 `strings.EqualFold(form.Sort, "sys")` 返回 `-20002`「不允许新增 sys 系统分组配置」。
  - **理由**：最小暴露原则，防止接口侦察与系统配置表越权泄密。
  - **代价**：`Debug=false` 时访问 `GET /web/` 返回 404（启动日志仍会完整打印路由表供运维查看）；现有前端仅消费 `sys.*`/`web.*` 参数，零影响。

---

### 第四组：高危模块、传输加密、SSRF 与审计日志（`SEC-15` ~ `SEC-19`）

---

#### 15. `SEC-15`（P1）：加固 `./uploads` 静态暴露与修正 `PreSetup` 宽泛 `Content-Type` 覆写

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`main.go:211` 将 `./uploads` 挂为无鉴权、允许内联渲染的公开静态目录；`main.go:161-177` 对所有路径用 `strings.Contains(pagePath, ".js")`/`.htm` 覆写 `Content-Type`（误伤 `.json`、`.htm.txt`，且 `.html` 分支为死代码）。
  - **建议**（按 **SD7**）：
    1. 若选 **SD7 方案 A**（保留 `/uploads` 路径）：
       ```go
       app.Use("/uploads", static.New("./uploads", static.Config{
           Download: true, // 强制附件下载，阻断 HTML/SVG/JS 同源执行
           ModifyResponse: func(c fiber.Ctx) error {
               c.Set("X-Content-Type-Options", "nosniff")
               c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
               return nil
           },
       }))
       ```
       若选 **SD7 方案 B**（推荐高安全部署）：默认移除公开 `app.Use("/uploads", ...)`，提供鉴权文件下载示例控制器，采用 Go 1.24+ 标准库 `os.OpenRoot("./uploads")` 防路径穿越与符号链接逃逸，并校验文件归属权限后再设 `Content-Disposition: attachment` + `nosniff` 输出。
    2. 清理 `main.go:166-175`：移除宽泛 `strings.Contains` 覆写，改为仅对精确后缀（`strings.HasSuffix`）处理，或直接交由 Fiber v3 `static` 内置标准 MIME 表处理（仅保留 `/` 与 `/index.html` 的 `Cache-Control: no-cache`）。
  - **理由**：彻底封堵 `./uploads` 同源 Stored XSS 与 MIME 混淆，消除 `.json` 被错标 `application/javascript` 的 bug。
  - **代价**：方案 A 下浏览器访问 `/uploads/*` 将弹出下载而非直接预览（纯静态图片预览建议单独使用鉴权图片流接口或独立隔离域名/对象存储）。
- **三平台表现**：`os.OpenRoot` 与 Fiber `static.Config` 在 Windows / Linux / macOS 均原生支持（Go 1.26）。

---

#### 16. `SEC-16`（P1）：支持数据库 TLS 配置并清除 `core/pnamqp` 明文凭据日志

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/database/database.go:134` 硬编码 `sslmode=disable`，ClickHouse 无 TLS 配置；`core/pnamqp/pnmqclient.go:17-18, 72-73` 将含 `mqConfig.Pass` 的连接串写入日志且硬编码 `amqp://`。
  - **建议**：
    1. `core/database/database.go` 的 `DBConfig` 新增 `DBSSLMode string`（PostgreSQL 支持 `disable`/`require`/`verify-ca`/`verify-full`，未填时保留兼容默认 `disable` 并在非环回主机时打印 `log.Warnf("数据库 [%s] 连接非本机地址且未开启 TLS，生产环境建议配置 DBSSLMode=require", ...)`，避免一刀切破坏本机开发库）与 `DBSSLRootCert string`（可选 CA 证书路径）；ClickHouse 新增 `DBTLS bool`（开启后 query 附带 `secure=true`）；
    2. `core/config.go` 的 `dbsParser` 补充读取 `DBSSLMode`、`DBSSLRootCert`、`DBTLS`；
    3. `core/pnamqp/pnmqclient.go`（与 `STB-14` 合并）：使用 `url.URL` 构造 `amqp://` 或 `amqps://` 连接串并对用户名密码做 URL 转义，日志改用 `u.Redacted()`，绝不输出口令。
  - **理由**：既不破坏本地无 TLS 开发环境，又让生产与跨机房部署具备合规的传输加密能力，彻底根除日志泄密。
  - **代价**：现有本地 `dbconfig.json` 零改动可照常启动；生产环境只需加一行 `"DBSSLMode": "require"`（或 `verify-full`）即生效。
- **改动文件**：`core/database/database.go`、`core/database/database_test.go`、`core/config.go`、`core/pnamqp/pnmqclient.go`、`core/CORE.md`、配置模板 `dbconfig.json`。

---

#### 17. `SEC-17`（P2）：为 `core/util/httputil.go` 补齐 SSRF 安全拨号器（与 `STB-03`/`STB-15` 合并）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`core/util/httputil.go` 对外暴露的 `PnHttpGet`/`PnHttpPost`/`HttpPost`/`HttpPostEx` 不限制 URL 协议、不阻止内网/环回/云元数据 IP、无 DNS Rebinding 防护。
  - **建议**：
    1. 新增 `SafeDial(addr string) (net.Conn, error)`：解析主机名得到全部 IP，逐一校验禁止 `IsLoopback()`、`IsPrivate()`、`IsLinkLocalUnicast()`（含 `169.254.169.254` 云元数据）、`IsLinkLocalMulticast()`、`IsMulticast()`、`IsUnspecified()`，通过后**直接拨号校验过的具体 IP**（彻底防 DNS Rebinding）；
    2. 请求入口解析 `url.Parse(Url)` 强制 `Scheme == "http" || Scheme == "https"`；
    3. 默认客户端启用 `SafeDial`（若确有可信内网服务间调用，另提供显式命名的 `InternalClient` 或 `AllowPrivateIP` 选项，做到「默认防 SSRF，放开需显式声明」）。
  - **理由**：底座 HTTP 工具安全默认化，防止上层 Webhook / 回调 / 拉取功能沦为 SSRF 跳板。
  - **代价**：若业务需调内网地址，显式使用内网专用客户端即可。
- **改动文件**：`core/util/httputil.go`；新增 `core/util/httputil_test.go`。

---

#### 18. `SEC-18`（P2）：补全审计日志脱敏规则、登录审计与高危按钮审计覆盖

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`syscore/logutils/logutils.go:20` 只脱敏 `pass`/`pwd`，遗漏 `secret`/`token`/`key`/`auth`/`credential`，且 `PageQuery` 原样入库；登录/失败/踢下线/登出均无审计；`sql/0002_seed_data.sql` 中角色赋权、改配置、改菜单、踢在线用户、删/清审计日志全部 `loged=false`；日志未记录操作是否成功或被越权拒绝。
  - **建议**：
    1. 扩展 `syscore/logutils/logutils.go`：
       - `secretField` 扩充为 `(?i)("[^"]*(?:pass|pwd|secret|token|apikey|api_key|private_key|credential|authorization)[^"]*"\s*:\s*)"(?:[^"\\]|\\.)*(?:"|\\?$)`；
       - 新增 `Query(raw string) string` 按 `url.ParseQuery` 脱敏同组敏感 Query 键，调用点 `auth_jwt.go:155` 改用 `logutils.Query(...)`；
    2. 在 `auth_jwt.go:147-166` 中将 `defer` 写审计日志改造为闭包，捕获取代执行结果（成功 / 越权拒绝 `-30002` / 业务失败 / 系统错误）拼入 `Details` 后缀（例如 `部门管理-添加[成功]` / `部门管理-添加[无权]`），**无需改表结构即可清晰分辨成败**；
    3. 在 `sysauth/auth_controller.go` 的登录成功、密码错误、账号锁定、二次密码顶号与退出登录路径显式调用 `logutils.DbInsertLogOpt`（`Type: "认证安全"`，不记录密码）；
    4. 更新 `sql/0002_seed_data.sql` 并提供事务化升级脚本 `sql/upgrade_20261208_db_sys_menus.sql`：将以下高敏写按钮开启 `loged = true`（并将只读列表 `m_sysadmin:list` 改为 `false` 降噪）：
       - `m_sysrole:add`、`edit`、`del`、`menusetsave`、`switch`
       - `m_sysmenus:add`、`edit`、`del`
       - `m_sysdept:add`、`edit`、`del`
       - `m_sysconfigs:add`、`edit`、`del`、`loadsysconfig`
       - `m_systokenlist:del`
       - `m_syslogopt:del`、`clear`
- **完整数据库升级脚本设计（`sql/upgrade_20261208_db_sys_menus.sql`）**：
  ```sql
  -- 为高危管理操作按钮开启操作日志（loged = true），并关闭只读列表 m_sysadmin:list 的日志开关以减少无效日志噪音。
  -- 给菜单表还没调整过日志开关的库执行一次；新建的库直接用 0001、0002，不用执行。和别的升级脚本没有先后关系。
  -- 执行之前：不用停服务，执行后下一次请求立即生效。
  SET client_encoding TO 'UTF8';

  BEGIN;

  DO $$
  DECLARE
      high_risk text[] := ARRAY[
          'm_sysrole:add', 'm_sysrole:edit', 'm_sysrole:del', 'm_sysrole:menusetsave', 'm_sysrole:switch',
          'm_sysmenus:add', 'm_sysmenus:edit', 'm_sysmenus:del',
          'm_sysdept:add', 'm_sysdept:edit', 'm_sysdept:del',
          'm_sysconfigs:add', 'm_sysconfigs:edit', 'm_sysconfigs:del', 'm_sysconfigs:loadsysconfig',
          'm_systokenlist:del', 'm_syslogopt:del', 'm_syslogopt:clear'
      ];
      pending int;
  BEGIN
      SELECT count(*) INTO pending FROM db_sys_menus
      WHERE menu_type = 3 AND name = ANY(high_risk) AND loged = false;
      IF pending = 0 THEN
          RAISE EXCEPTION '高危按钮均已开启操作日志：这个库已经升级过。升级中止，什么都没有改';
      END IF;
      UPDATE db_sys_menus SET loged = true, updated_at = CURRENT_TIMESTAMP
      WHERE menu_type = 3 AND name = ANY(high_risk) AND loged = false;
      UPDATE db_sys_menus SET loged = false, updated_at = CURRENT_TIMESTAMP
      WHERE menu_type = 3 AND name = 'm_sysadmin:list' AND loged = true;
  END $$;

  COMMIT;
  ```
- **验收测试**：单测覆盖 JSON `secret`/`accessToken` 与 Query `?token=123` 脱敏；集成测试验证登录失败、赋权、被 `-30002` 拦截均落库且 `details` 带状态标记。

---

#### 19. `SEC-19`（P2）：修正生产安全默认值与删除开关/错误码一致性

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`main.go:63` 硬编码 `core.GConfig.Debug = true`；配置模板默认 `"OpenDataDelete": true`；`syslogopt` 的 `Page_del`/`Page_clear` 未检查 `OpenDataDelete` 且与 `sysusers` 均返回正错误码 `403`。
  - **建议**：
    1. `main.go:63` 改为 `core.GConfig.Debug = config.GetBool("Debug")`（配置不写即 `false`，同步修改 `core/core.go:24` `NewSysConfig()` 默认 `Debug: false`）；
    2. 配置模板默认改为 `"OpenDataDelete": false`，并补充 `"Debug": false`；
    3. `syslogopt_controller.go:30-53` 在 `Page_del` 与 `Page_clear` 增加 `if !core.GConfig.OpenDataDelete { return utils.RespDeleteDisabled(pnctx) }`；并将 `syslogopt_controller.go:32, 47`、`sysusers_controller.go:77` 的 `pnctx.RespErr(403, ...)` 统一改为 `pnctx.RespErr(utils.Resp_code_authFail30002, "无权操作，仅限超级管理员")`；
    4. 对于软删除接口（`sysadmin/del`、`sysusers/del`），在 `AGENTS.md` 明确区分「物理删除受 `OpenDataDelete` 约束，软删除是否受约束由业务定」或一并统一校验（请维护者确认）。
  - **理由**：默认即生产安全态，并统一全站「负数为错误码」协议。
  - **代价**：开发期若需模板热重载或物理删数据，在本地 `_bin/conf/dbconfig.json` 显式设 `true` 即可。

---

### 第五组：代理信任链、安全响应头与抗 DoS（`SEC-20` ~ `SEC-22`）

---

#### 20. `SEC-20`（P2）：收紧 `ProxyProtocol` 环回信任范围并补齐 L7 HTTP 反代安全封装（结合 SD8）

- **现在 → 建议 → 理由 → 代价**
  - **现在**：`main.go:78-81` 开启 `ProxyProtocol` 时自动把整个 `127.0.0.0/8` 加入可信代理；底座无标准 L7 HTTP 反向代理配置，易致业务误配 `ProxyHeader` 而漏配 `TrustProxy`。
  - **建议**：
    1. `main.go:80` 将 `"127.0.0.0/8"` 缩小为 `"127.0.0.1/32"`（或按 SD8 改为完全由 `ProxyTrusted` 显式配置）；
    2. 在 `core/config.go` / `core/core.go` 增加可选 L7 代理配置字段 `TrustProxyHeader string`（如 `X-Forwarded-For`、`X-Real-IP`）与 `TrustedProxies []string`：
       - 若配置了 `TrustProxyHeader` 但 `len(TrustedProxies) == 0` 或任意网段格式非法，**启动直接返回错误拒绝启动**；
       - 合法时自动配置 Fiber v3 `c.Fiber.TrustProxy = true`、`c.Fiber.ProxyHeader = c.TrustProxyHeader`、`c.Fiber.EnableIPValidation = true`、`c.Fiber.TrustProxyConfig = fiber.TrustProxyConfig{Proxies: c.TrustedProxies}`；
       - 同时校验 `ProxyProtocol` 与 `TrustProxyHeader` 不同时误配冲突（或明确优先级说明）。
  - **理由**：让 Nginx HTTP 反代这一最主流部署方式也达到与 `ProxyProtocol` 同等严格的防 IP 伪造水平。
  - **代价**：仅当配置启用 `TrustProxyHeader` 时生效，不配置保持原样零影响。
- **改动文件**：`main.go`、`core/core.go`、`core/config.go`、`core/listen.go`、`core/CORE.md`。

---

#### 21. `SEC-21` & `SEC-22`（P3）：标准安全响应头、安全 CORS 模板与可配置全局限流中间件

- **现在 → 建议 → 理由 → 代价**
  - **现在**：全站缺少 `X-Content-Type-Options`/`X-Frame-Options`/`Referrer-Policy`；默认下发 `Server: PnWind`；无安全 CORS 模板；无全局/接口限流中间件。
  - **建议**：
    1. `core/core.go:30` 将 `ServerHeader` 改为 `""`；
    2. `core/middleware.go` 新增轻量 `securityHeaders` 中间件并挂入内核基础中间件链（下发 `X-Content-Type-Options: nosniff`、`X-Frame-Options: SAMEORIGIN`、`Referrer-Policy: strict-origin-when-cross-origin`）；
    3. 如需支持前后端分离跨域，在 `core/middleware.go` 提供 `NewSafeCORS(origins []string, allowCredentials bool) (fiber.Handler, error)`：若 `allowCredentials == true` 且 `origins` 含 `"*"` 直接返回配置错误拒绝启动；
    4. 在 `main.go` `PreSetup` 引入基于 Fiber v3 官方 `github.com/gofiber/fiber/v3/middleware/limiter` 的轻量限流（默认参数宽松不误伤正常后台操作，例如全站单 IP `300 req/min`、登录路由叠加 `SEC-07` 严格限流，并支持 `dbconfig.json` 调优或关闭；键取自经 `SEC-20` 加固后的可信 `ctx.IP()`）。
  - **理由**：补齐通用中后台底座的最后一层 Web 纵深防御。
  - **代价**：增加微秒级中间件开销；同源管理后台 300 次/分钟单 IP 限流不会影响正常使用（静态资源可在 `Next` 回调中跳过限流以免影响 SPA 首次并发加载数十个 JS/CSS chunk！）。
- **改动文件**：`core/core.go`、`core/middleware.go`、`main.go`、`core/CORE.md`。
- **验收测试**：校验响应头不含 `Server: PnWind` 且含 3 个安全头；验证 `NewSafeCORS([]string{"*"}, true)` 返回错误；压测单 IP 超过阈值返回 `429` 且前端静态资源不被误限流。

---

## 四、总安全回归验收清单

每批落地后执行（遵循 `AGENTS.md`，测试与实库脚本执行前先请维护者确认）：

1. **编译与静态检查**：
   - `CGO_ENABLED=0` 下 `GOOS=windows`、`linux`、`darwin` 三平台 `go build ./...` 全部通过；
   - `gofmt -l <改动文件>` 无输出，`go vet` 零告警，`golangci-lint` 目标包零新增告警。
2. **数据库升级脚本演练**（在临时 schema 中实测，不动 `public`）：
   - 全新空库依次执行 `0001` + `0002` 验证表结构、默认口令、权限与按钮日志状态；
   - 模拟升级前数据分别执行 `upgrade_20261208_db_sys_admin.sql`、`upgrade_20261208_db_sys_role.sql`、`upgrade_20261208_db_sys_menus.sql`，验证首次成功、二次重跑被前置检查安全中止且零副作用。
3. **自动化安全回归用例**（`go test -race` + `httptest`）：
   - **SQL 注入防御**：`QuoteIdent`、`pnpartmgr` 表名、`systokenlist` LIKE 转义、批量 `ANY($1)`；
   - **认证与会话**：空用户名被拒、`bcrypt` 存量自动升级、Pass-the-Hash 失败、5 次错密锁定、改密/改角色/撤权/踢人后旧 Token 与 `/ws` 即刻失效；
   - **RBAC 与越权**：`r_AdminSystem` 无法操作 `superadmin` / 自赋 `r_AdminSuper` / 超范围授权；`r_Users` 无管理写权限；`GET` 调写接口返回 `405`；
   - **模块与基础安全**：`setavatar` 拒收 SVG/超长、`FrameSrc` 拒收 `javascript:`、`/uploads` 带 `attachment` + `nosniff` + `sandbox`、`httputil` 拦截 `127.0.0.1`/`169.254.169.254`、审计日志脱敏 `secret`/`token`/Query、响应头合规。
4. **文档与开源同步检查**：
   - 同步更新 `core/CORE.md`、`AGENTS.md`、`README.md` 与配置模板 `dbconfig.json`；
   - 核对无任何真实凭据、内网地址或禁用词混入代码、注释与文档。
