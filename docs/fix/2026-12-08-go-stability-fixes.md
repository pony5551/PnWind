# PnWind Go 后端稳定性、内存安全、并发安全与句柄安全修复记录

> **修复日期**：2026-12-08  
> **依据方案**：[PNWIND_GO_STABILITY_FIX_PLAN-2026-12-08.md](./PNWIND_GO_STABILITY_FIX_PLAN-2026-12-08.md)（全覆盖 `STB-01` ~ `STB-20`，共 20 项）  
> **对应报告**：[PNWIND_GO_STABILITY_REPORT-2026-12-08.md](../analyze/PNWIND_GO_STABILITY_REPORT-2026-12-08.md)  
> **合规说明**：严格保留「优雅退出绝对等待（不设停机强制超时、二次信号不打断）」核心约束；保留全部既有功能与导出接口兼容；管理前端（`web/`）零改动；不触碰任何运行时敏感配置与凭据。

---

## 一、修复总览（`STB-01` ~ `STB-20`）

| 编号 | 级别 | 涉及模块 / 文件 | 核心修复内容 | 验证状态 |
|---|---|---|---|---|
| `STB-01` | P0 | `core/core.go`、`main.go` | 为 `NewSysConfig()` 配置 Fiber 连接级默认超时（`ReadTimeout: 30s`、`WriteTimeout: 60s`、`IdleTimeout: 60s`、`Concurrency: 65536`），支持 `dbconfig.json` 可选覆盖（`ReadTimeoutSec`/`WriteTimeoutSec`/`IdleTimeoutSec`），消除慢速/空闲 Keep-Alive 连接拖死无超时 `app.Shutdown()` 的隐患 | 单测 `TestFiberShutdownWithSlowAndIdleConns`（`-race`）通过 |
| `STB-02` | P0 | `core/core.go`、`main.go` | 将默认 `BodyLimit` 由 `Boot()` 硬编码 `500MB` 调整为 `10MB`，删除 `Boot()` 强行覆写调用方配置的行为（仅 `<=0` 时补默认值），支持 `BodyLimitMB` 可选覆盖，防止未鉴权大 Body 请求导致 OOM | 单测 `TestFiberBodyLimit10MB`（`-race`）通过 |
| `STB-03` | P0 | `core/util/httputil.go` | `copyFastHTTPResp` 对 `resp.Header.Header()` 与 `resp.Body()` 做 `bytes.Clone` 独立深拷贝并校验 `respData != nil`，彻底根除 `fasthttp.ReleaseResponse` 后响应头缓冲复用引发的 Use-After-Release 与跨请求数据污染 | 16 协程并发压力单测 `TestPnHttpConcurrentRespHeadIsolation`（`-race -count=5`）通过 |
| `STB-04` | P1 | `core/core.go`、`core/pncontext/pncontext.go`、`syscore/PnWebSocket/PnWsChat.go`、`syscore/middleware/auth_jwt.go` | 默认开启 `Fiber.Immutable = true`，并对 `PnContext.Act`、鉴权中间件 `act`/`ip` 与 WebSocket 握手 `tokenList.Ip`、`accessToken` 显式执行 `strings.Clone` 防御性拷贝 | 单测 + `-race` 通过 |
| `STB-05` | P1 | `core/pncontext/pncontext.go`、`core/database/database.go`、`core/config.go`、`core/pnpartmgr/pnpartmgr.go`、`syscore/middleware/auth_jwt.go`、`syscore/logutils/logutils.go`、`syscore/utils/*`、`sysauth/*`、`sysmgr/*` | `PnContext` 新增 `DBContext(timeout...)`（默认 15s）与 `TxContext`，`Tx(fn, timeout...)` 改用 `BeginTxx`（默认无隐式超时、支持显式传超时）并补 `c.DB == nil` 校验；PostgreSQL 支持可选 `statementTimeoutMs`（不配或 `<=0` 不限制，正整数写入 `statement_timeout`）；全仓业务查询、鉴权、操作日志及分区管理全面迁移至 `*Context` 方法 | 全仓静态核查零残留非 Context 业务查询；`TestPostgresDSNStatementTimeout` 通过 |
| `STB-06` | P1 | `sysmgr/models/{base,syslogopt,systokenlist,sysusers,sysmenus}_model.go`、`sysmgr/*_service.go`、`syscore/utils/mgr_funcs.go` | 将 `PageParams` 及 4 个独立搜索模型改为 `int64` 并约束 `pageSize <= 1000`、`currentPage <= 100000`，统一经 `Normalize` / `NormalizePage` 计算 `LIMIT`/`OFFSET` 杜绝 `uint64` 偏移量溢出与大页拉爆内存；全量树/下拉查询统一补 `LIMIT 10000` 兜底 | 单测 `TestPageParamsNormalize` 通过 |
| `STB-07` | P1 | `syscore/utils/mgr_funcs.go`、`sysauth/auth_service.go`、`sysmgr/{sysadmin,sysconfigs,sysdept,syslogopt,sysrole,systokenlist,sysusers}_{controller,service}.go` | 新增 `utils.NamedCount`；补齐全部 8 处 `rows.Err()` 检查；将 4 个吞错 `ReadList`（`sysadmin`、`syslogopt`、`systokenlist`、`sysusers`）改为接收强类型结果结构并返回 `error`，控制器直接向上返回给 `ErrorHandler`；`sysconfigs_service` 扫描失败立即返回不再静默丢行 | `golangci-lint` `rowserrcheck`、`sqlclosecheck` 零告警 |
| `STB-08` | P2 | `sysmgr/sysadmin_service.go`、`sysmgr/sysmenus_service.go`、`sysmgr/sysrole_service.go`、`core/pnpartmgr/pnpartmgr.go` | `SysAdminService.Insert` 改为在事务内用 `nextval('db_sys_admin_id_seq')` 原子分配 `id` 与 `user_id` 并补 `db_sys_admin_user_id_key` 冲突提示；`Update`/`Delete`/`SwitchState` 与 `dropTokensTx` 纳入同一 `pnctx.Tx` 事务；`SysMenusService.Update` 与 `SysRoleService.Update` 在事务内以 `SELECT ... FOR UPDATE` 锁定行后执行更新；分区建表改为 `CREATE TABLE IF NOT EXISTS` 防多节点 TOCTOU | 编译、静态检查与回归通过（并发插库待有库环境联测） |
| `STB-09` | P2 | `syscore/middleware/auth_jwt.go`、`sysmgr/models/base_model.go`、`sysmgr/*_service.go`、`core/config.go` | `IsAuthenticated` 改为先 `SELECT` 校验令牌，仅当 IP 变化或距上次刷新满 1 分钟才 `UPDATE db_sys_tokenlist`，显著缓解并发请求同行写锁与 WAL 放大；`DataIdsForm.Ids` 限制 `max=1000` 且全部批量删除改为 `= ANY($1)` 参数化数组；`InitDbPool` 部分失败时关闭回滚本次已打开的连接池 | 静态检查与三平台编译通过 |
| `STB-10` | P0 | `syscore/PnWebSocket/PnWsChat.go` | 引入强类型上行消息 `wsInboundMsg` 彻底消除 `map[string]any` 裸类型断言 panic；拒绝客户端伪造 `sysnotice` 通知；内部 `login`/`logout` 通知使用独立结构体且与外部帧隔离，杜绝单帧远程打崩服务端进程 | 单测 `TestPnChatCenterMalformedAndSpoofedFramesNoPanic`（`-race`）通过 |
| `STB-11` | P0 | `sysmgr/tree_helper.go`、`sysmgr/sysmenus_service.go`、`sysmgr/sysdept_service.go`、`sysmgr/sysrole_service.go` | 新增白名单表名 `checkNoTreeCycle`（PostgreSQL `WITH RECURSIVE` CTE 写时防环，最大回溯 32 步），接入菜单/部门/角色 `Update` 事务；重写 `ReadLevelMenuMem` 与 `ReadLevelMenuMemForMain` 为 `O(N)` 父子索引 + `visited` 环路防护 + `maxTreeDepth=16` 深度截断 | 单测 `TestReadLevelMenuMemCycleAndDepthSafety` 覆盖自环、二元环、25 层深树通过 |
| `STB-12` | P1 | `core/pnlibs/pnatomicqueue.go` | 节点 `data` 改为 `atomic.Pointer[T]`，仅由赢得 `head.CAS` 的唯一消费者原子 `Swap(nil)` 取出，根除 MPMC `Pop` 数据竞争；`PopWait` 成功消费且队列非空时接力投递 `sema` 信号，修复多消费者唤醒丢失 | `TestPnAtomicQueueMPMCRace`、`TestPnAtomicQueuePopWaitMultiConsumerWakeup`（`-race -count=5`）通过 |
| `STB-13` | P1 | `syscore/PnWebSocket/PnWsChat.go` | 重构 WebSocket 为单一 Hub（非阻塞内存分发、无网络 I/O）+ 每连接独立 `readPump`/`writePump` + 有界写队列（64 帧满踢慢消费者）+ `SetReadLimit(64KB)` + Ping/Pong 心跳超时 + 同 Key 重连指针级安全注销；Hub 接入 `pntask.Manager.Go` 随 `Tasks.Stop()` 完整关闭所有连接并等待协程归零；`WsSendMsg` 改为通道投递实现并发安全，新增 `KickByUserID` | 4 项并发/慢消费者/重连/停机单测（`-race -count=5`）通过，`golangci-lint` 零告警 |
| `STB-14` | P1 | `core/pnamqp/pnmqclient.go` | 补齐 `closeOnce`、`ctx/cancel`（穿透 `amqp.Config.Dial` 立即中断阻塞拨号）、`wg`（等待重连协程退出，含 `defer recover()`）、`pushMu` + `PublishWithDeferredConfirmWithContext` + `WaitContext`、锁快照读取通知通道、可回收 `time.NewTimer` 替代循环 `time.After`、`Close()` 支持断连态幂等关闭，以及 `buildAMQPURL` 密码转义、脱敏日志与可选 `amqps://` TLS | 单测 `TestPnMQClientConcurrentCloseUnreachable`、`TestBuildAMQPURLRedacted`（`-race`）通过 |
| `STB-15` | P1 | `core/util/util.go`、`core/util/httputil.go`、`core/pnlibs/pncaller.go` | `UnGZipBytes` 改为返回 `([]byte, error)` 并检查 `NewReader` 错误、`defer Close` 及 32MB `io.LimitReader` 防 gzip 炸弹；`httputil` 移除每请求 `CloseIdleConnections()` 恢复连接池复用、收紧 `DialTimeout=10s`/`WriteTimeout=30s`/`MaxResponseBodySize=10MB` 并移除重复 Header 写入；修复 `ParseParamSquareBrackets` 末尾 `'['` 越界、`UnsafeString` 升级为 `unsafe.String`、`StructToMap`/`MapToStruct` 判空与非导出字段跳过、`pncaller` 使用 `runtime.Callers` 返回长度并判 `fn != nil` | `util_test.go`、`httputil_test.go`（`-race -count=5`）通过 |
| `STB-16` | P2 | `core/core.go`、`core/pnlibs/pnrelease.go`、`core/pnlibs/pnrelease_unix.go`、`core/pnlibs/pnrelease_windows.go` | `Boot()` 增加 `listenErr` 通道与 `select` 打破 `app.Listener` 早期失败致 `<-ln.Ready()` 死锁；退出清理由全局 `GConfig` 改为参数 `c.PagePool`/`c.DbPool`；按构建标签拆分非 Windows 平台忽略 `SIGHUP` + `SIGPIPE`、Windows 保持忽略 `SIGHUP`，并补 `defer signal.Stop(quitChannel)` | 三平台交叉编译与单测通过 |
| `STB-17` | P2 | `core/pnlibs/pnidgenerator.go`、`core/pnlibs/pnobjects.go`、`syscore/utils/utils_db.go`、`syscore/utils/mgr_funcs.go` | `PnIDGenerator.GetStats()` 全部改为 `atomic.LoadInt64` 并加 `epochMu` 保护全局 `sf.Epoch`；`PnObjects.Clear()` 在锁内收集值并精准扣减 `size` 后**释放分片锁再执行回调**（错误改用 `log.Errorln`）；`utils_db.Mapper.cache` 改为指针彻底消除 `sync.RWMutex` 值拷贝与 nil map 防御；`LoadSysConfig` 改为无锁查库 + 单调递增序号保护下加锁刷新缓存 | `go vet` 零告警；`pnidgenerator_test.go`、`pnobjects_test.go`（`-race -count=5`）通过 |
| `STB-18` | P2 | `core/pncontext/pncontext.go`、`core/pnlogrus/pnlogrus.go`、`core/pnlogrus/pnlogrus_test.go`、`core/core.go` | `WithPnContext` 改为直接查并发安全的 `DbPool`（`GetMainDB`/`GetDBByName("db2")`），消除每请求读取 `viper` map；`pnlogrus` 将 `sugar` 改为 `atomic.Pointer[zap.SugaredLogger]`，新增 `Close() error` 并在 `Boot()` 收尾关闭日志文件句柄，`removeExpired` 加 `atomic.Bool` 防重入与 `defer recover()` | `core/pnlogrus` 全套单测（`-race`）通过 |
| `STB-19` | P3 | `core/pntask/manager.go`、`core/pnpartmgr/pnpartmgr.go`、`core/pnlibs/pnobjectsEx.go`、`core/validation/validation.go`、`syscore/utils/mgr_funcs.go`、`syscore/utils/mgr_snowflake.go` | `pntask.fireDue()` 加 `!t.next.IsZero()` 守卫；`pnpartmgr` 校验 `db != nil` 与 `interval <= 0`；`PnObjectsEx` 改用安全逗号断言；`validation.ValidateStruct` 复用 `std.validate` 并用 `errors.As` 替代裸断言；修复 `GMin`（原误写为 `x + y`）、`mgr_funcs` 全部边界判空、`GoValidatorMap` 自定义规则移入 `init()` 一次性注册、`GenerateSnowFlakeId` 判空与校验 `rand.Int` 错误且包含上界 `999999` | `core/pntask`、`core/validation`、`syscore/utils` 单测（`-race`）通过 |
| `STB-20` | P3 | `.golangci.yml`、10 个新增 `*_test.go`、`core/CORE.md` | 补齐内核、并发容器、HTTP 工具、AMQP、WebSocket、菜单树与工具库 10 组 `-race` 单元测试；将 `syscore/PnWebSocket/` 与 `core/pnamqp/` 从 `.golangci.yml` 排除清单中解封；同步更新 `core/CORE.md` | 全部测试包 `-race` 100% 通过 |

---

## 二、行为变化与兼容性说明

1. **HTTP 请求体大小与连接超时（`STB-01`、`STB-02`）**：
   - Fiber 默认请求体上限从 500MB 收敛至 10MB，读/写/空闲超时默认为 `30s` / `60s` / `60s`，且默认启用 `Immutable: true`。
   - 现有 8 个系统管理页面与前端（`web/`）最大提交为 200KB base64 头像，完全在默认上限内，前端零改动。
   - 若衍生业务存在超大上传或 >60s 长响应接口，可在 `dbconfig.json` 中配置 `BodyLimitMB`、`ReadTimeoutSec`、`WriteTimeoutSec`、`IdleTimeoutSec` 覆盖，或调整 `core.GConfig.Fiber`。
2. **数据库超时与事务边界（`STB-05`、`STB-08`、`STB-09`）**：
   - `dbconfig.json` 中 PostgreSQL 连接支持可选的 `statementTimeoutMs`（不配置或 `<= 0` 时不限制，配置为正整数按毫秒写入 `statement_timeout`）。
   - 鉴权中间件对 `db_sys_tokenlist.updated_at` 的刷新改为按 1 分钟节流（来源 IP 变化仍立即更新），大幅减少并发请求时的同行写锁竞争。
   - 批量删除 `DataIdsForm.Ids` 单次上限 1000 条（与最大分页 `MaxPageSize = 1000` 对齐）；`pageSize > 1000` 在服务层统一软截断至 `1000`（兼容基础设置页传 `pageSize: 5000`），`currentPage > 100000` 返回参数校验错误 `-20002`。
   - 管理员/操作日志/在线令牌/用户 4 个分页列表接口不再吞掉数据库错误，遇到查库或扫描失败时返回统一错误响应（`-90002`）并记日志。
3. **WebSocket 协议约束（`STB-10`、`STB-13`）**：
   - 单帧读取上限为 64KB，单连接发送缓冲上限为 64 帧（慢消费者积压满队列会被服务端主动断开，不影响其他客户端）。
   - 客户端上行 JSON 必须为合法字符串字段，且禁止客户端伪造 `msgtype == "sysnotice"` 系统通知。
4. **工具函数签名变更（`STB-15`）**：
   - `core/util.UnGZipBytes` 签名由 `([]byte) []byte` 调整为 `([]byte) ([]byte, error)`，全仓仅 `core/util/httputil.go` 内部 2 处调用已同步更新。
   - 4 个业务服务内部 `ReadList` 方法新增 `error` 返回值（`sysadmin`、`syslogopt`、`systokenlist`、`sysusers`），对应控制器已同步处理；对外 HTTP 接口路径与 JSON 响应格式完全不变。

---

## 三、Windows / Linux / macOS 三平台表现

| 维度 | Windows | Linux | macOS |
|---|---|---|---|
| **静态交叉编译**（`CGO_ENABLED=0`） | `GOOS=windows go build ./...` 通过 | `GOOS=linux go build ./...` 通过 | `GOOS=darwin go build ./...` 通过 |
| **信号与优雅退出**（`core/pnlibs/pnrelease_*.go`） | 编译 `pnrelease_windows.go`：忽略 `SIGHUP`，支持 Ctrl+C / Ctrl+Break / 控制台关闭事件，退后 `signal.Stop`，绝对等待任务与在途请求完成 | 编译 `pnrelease_unix.go`：忽略 `SIGHUP` 与 `SIGPIPE`（管道对端退出不再触发退出码 141 强杀），监听 `SIGINT`/`SIGTERM`/`SIGQUIT`，退后 `signal.Stop`，绝对等待完成 | 同 Linux（走 `pnrelease_unix.go`） |
| **Fiber 超时与 WebSocket 心跳** | 基于标准 Go `net.Conn` Deadline，行为一致 | 行为一致 | 行为一致 |
| **数据库 Context 取消与 `statement_timeout`** | 基于标准 `database/sql` 与 PostgreSQL 协议，行为一致 | 行为一致 | 行为一致 |

---

## 四、实际验证结果

1. **格式检查（`gofmt`）**：全部改动与新增 `.go` 文件执行 `gofmt -l` 输出为空（`GOFMT OK`）。
2. **静态分析（`go vet`）**：对全仓非第三方包（含 `core/pnlibs`、`core/pnamqp`、`core/util`、`syscore/PnWebSocket`、`syscore/utils`）执行 `go vet` 零告警。
3. **三平台交叉编译**：`CGO_ENABLED=0` 下 `GOOS=windows`、`GOOS=linux`、`GOOS=darwin` 各自 `go build ./...` 全部通过。
4. **竞态检测与单元测试（`go test -race`）**：
   - 全包运行 `go test -race -count=1 ./core ./core/database ./core/pncontext ./core/pnlibs ./core/pnlogrus ./core/pnamqp ./core/pnpartmgr ./core/pntask ./core/util ./core/validation ./syscore/... ./sysauth/... ./sysmgr/...`：**全部 12 个含测试包 100% PASS，零 Data Race**。
   - 高并发核心包 5 轮压力复测 `go test -race -count=5 ./core/pnlibs ./core/util ./syscore/PnWebSocket`：**100% PASS，零 Data Race**。
5. **`golangci-lint` 验证**：
   - `.golangci.yml config verify` 通过；
   - 全仓 `rowserrcheck`、`sqlclosecheck`、`govet` 均清零；
   - 新解封的 `syscore/PnWebSocket/...` 与 `syscore/middleware/...`、`syscore/logutils/...`、`syscore/routers/...` 全部零告警（`core/pnamqp` 仅余 3 条按保留功能约定未删的示例函数 `unused` 提示）。
6. **WSL2 Ubuntu Linux 实机验证**：
   - Linux 信号、日志与退出码检查脚本全部 11 段通过（含终端/非终端颜色码、`0640` 日志权限、`LogKeepDays` 符号链接保护、无 `/usr/share/zoneinfo` 内置 `TZ=Asia/Shanghai`、多进程日志、只读目录报错退出码 `1`、`LogFileOnly`、`SIGHUP` 忽略、端口占用等待 2 秒收尾退出码 `1`、`SIGTERM` 优雅退出码 `0`）；
   - `SIGPIPE` 管道断开专项验证通过：命名管道读端终止后连续 5 次 HTTP 请求触发日志写入，进程持续存活（未触发 141 强杀）、日志文件完整落盘，随后 `SIGTERM` 等待常驻协程收尾 2 秒并以退出码 `0` 正常退出；
   - Linux 原生单元测试 10/10 全部通过（含 Windows 跳过、Linux 实际跑过的 `core/pnlogrus` `TestRemoveExpired` 符号链接用例）。
7. **待真实数据库联调项**（需在配置 `PNWIND_TEST_DSN` 的测试库环境下按维护者安排补充执行）：
   - 真实 PostgreSQL 并发新增管理员（`nextval`）、树表写时环路 CTE 拦截（菜单/部门/角色）、事务内禁用账号+清令牌与 `ANY($1)` 批量删除接口回归（接口回归、分区检查、信号退出检查）。
