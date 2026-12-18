package pncontext

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/validation"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/valyala/fasthttp"
)

const (
	defaultDBTimeout = 15 * time.Second // 普通单条数据库查询默认超时
)

// TokenInfo 认证上下文接口，由具体的 Token 结构体实现。
// 提供最小必要只读身份契约（用户编号、类型与角色集合），供业务与 DataScope 使用，避免四处做具体类型断言。
type TokenInfo interface {
	GetUserId() string
	GetUserType() int16
	GetRoles() []string
}

type PnContext struct {
	fiber.Ctx // Fiber v3：Ctx 由结构体指针改为接口，嵌入不带 *
	App       *core.App
	DB        database.DB // 生产环境恒为 *pgxpool.Pool（原生满足 database.DB）；单测可直接注入内存桩
	DB2       database.DB // 可选次库（db2），未配置时为 nil
	Message   string
	Act       string
	TokenList TokenInfo
	Extend    any
}

// Pool 返回底层具体 *pgxpool.Pool（供需要调用 Stat / Acquire 等连接池专有方法的高并发路径使用）。
func (c *PnContext) Pool() *pgxpool.Pool {
	if c == nil {
		return nil
	}
	p, _ := c.DB.(*pgxpool.Pool)
	return p
}

// BodyParser 兼容垫片：Fiber v3 移除了 Ctx.BodyParser，统一改走 Bind().Body()。
// 保留此方法名：写成 pnctx.BodyParser(&x) 的代码不用改。
func (c *PnContext) BodyParser(out any) error {
	return c.Ctx.Bind().Body(out)
}

// Context 兼容垫片：Fiber v3 的 Ctx.Context() 改为返回 context.Context，
// 而现有代码把 pnctx.Context() 当 *fasthttp.RequestCtx 使用
// （例如登录时取 RemoteAddr）。这里遮蔽为返回底层 RequestCtx，
// 保持原有的调用语义不变。注意：PnContext 仅用于业务层，从不作为 fiber.Ctx 传回框架，
// 因此遮蔽接口的 Context() 不会影响 Fiber 自身。
func (c *PnContext) Context() *fasthttp.RequestCtx {
	return c.RequestCtx()
}

func (c *PnContext) IsMobileDevice() bool {
	return c.Get("x-mobile-device") == "1"
}

// tokenKey 是鉴权中间件把登录信息存进 fiber.Ctx 时用的键
type tokenKey struct{}

// respCodeKey 记录本次请求经 RespOK / RespErr 写入的业务响应码，供审计中间件准确判断请求成功与否。
type respCodeKey struct{}

// RespCode 读取本次请求通过 RespOK / RespErr 记录的业务响应码。
func RespCode(ctx fiber.Ctx) (int, bool) {
	if ctx == nil {
		return 0, false
	}
	code, ok := ctx.Locals(respCodeKey{}).(int)
	return code, ok
}

// SetToken 由鉴权中间件调用：把当前登录信息记在这次请求上，之后创建的 PnContext 会带上它
func SetToken(ctx fiber.Ctx, token TokenInfo) {
	ctx.Locals(tokenKey{}, token)
}

func (c *PnContext) GetToken() {
	if obj, isOk := c.Locals(tokenKey{}).(TokenInfo); isOk {
		c.TokenList = obj
	}
}

// Bind 把 JSON 请求体解析进 out，一步完成四件事：
// 填 default 标签的默认值、解析、去掉 trim 标签字段的首尾空白、按 validate 标签校验。
// 出错直接 return err，统一的错误出口会回对应的错误响应（解析失败 -20001，校验失败 -20002）。
//
//	var dataForm models.SysDeptForm
//	if err := pnctx.Bind(&dataForm); err != nil {
//		return err
//	}
func (c *PnContext) Bind(out any) error {
	return validation.Bind(c.BodyRaw(), out)
}

// Resp 统一的响应格式 {"code":0, "message":"", "data":null}。code 为 0 表示成功。
type Resp struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data"`
}

// RespOK 返回标准成功响应
//
//	{"code":0, "message":msg, "data":data}
func (c *PnContext) RespOK(data any, msg string) error {
	c.Locals(respCodeKey{}, 0)
	return c.Status(fiber.StatusOK).JSON(Resp{Code: 0, Message: msg, Data: data})
}

// RespErr 返回标准错误响应
//
//	{"code":code, "message":msg, "data":null}
func (c *PnContext) RespErr(code int, msg string) error {
	c.Message = msg
	c.Locals(respCodeKey{}, code)
	return c.Status(fiber.StatusOK).JSON(Resp{Code: code, Message: msg})
}

// UserId 返回当前登录用户的标识；未登录返回空串。
func (c *PnContext) UserId() string {
	if c.TokenList == nil {
		return ""
	}
	return c.TokenList.GetUserId()
}

// DBByName 按库名取主库以外的 PostgreSQL 连接池，例如 pnctx.DBByName("db2")。库名是配置文件里 dbs 下的键。
func (c *PnContext) DBByName(name string) (*pgxpool.Pool, error) {
	app := c.App
	if app == nil {
		app = core.GConfig
	}
	return app.GetDBByName(name)
}

// ClickHouseByName 按库名取 ClickHouse 连接池，例如 pnctx.ClickHouseByName("ch1")。
func (c *PnContext) ClickHouseByName(name string) (*sql.DB, error) {
	app := c.App
	if app == nil {
		app = core.GConfig
	}
	return app.GetClickHouseByName(name)
}

// DBContext 基于当前请求的 Fiber Context 派生带超时的标准 context.Context，
// 供 pgxpool / database.Select / database.Get / Exec 使用，为单次查询提供超时上限，防止慢 SQL 长期占满连接池。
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

// Tx 在主库的一个事务里执行 fn：fn 返回错误或 panic 时回滚，否则提交；提交失败作为错误返回。
// 默认不附加隐式超时（兼容批量导入、对账等长事务）；需要超时控制时显式传入 timeout（例如 pnctx.Tx(fn, 30*time.Second)）或使用 TxContext。
func (c *PnContext) Tx(fn func(tx pgx.Tx) error, timeout ...time.Duration) error {
	parent := context.Background()
	if c != nil && c.Ctx != nil {
		parent = c.Ctx.Context()
	}
	if len(timeout) > 0 && timeout[0] > 0 {
		ctx, cancel := context.WithTimeout(parent, timeout[0])
		defer cancel()
		return c.TxContext(ctx, fn)
	}
	return c.TxContext(parent, fn)
}

// TxContext 使用指定的 context.Context 在主库事务中执行 fn，错误返回或 panic 时保证回滚。
func (c *PnContext) TxContext(ctx context.Context, fn func(tx pgx.Tx) error) error {
	if c == nil || c.DB == nil {
		return errors.New("主数据库连接不可用")
	}
	return database.Tx(ctx, c.DB, fn)
}

// TxOptions 使用自定义 pgx.TxOptions（如 RepeatableRead / ReadOnly）在主库事务中执行 fn。
func (c *PnContext) TxOptions(ctx context.Context, opts pgx.TxOptions, fn func(tx pgx.Tx) error) error {
	if c == nil || c.DB == nil {
		return errors.New("主数据库连接不可用")
	}
	return database.TxOptions(ctx, c.DB, opts, fn)
}

// Error 业务错误：错误码加提示。处理函数或服务 return 它，统一的错误出口原样回给前端，不记日志。
//
//	return pncontext.NewError(utils.Resp_code_loginFail10002, "用户不存在")
type Error struct {
	Code int
	Msg  string
}

// NewError 创建业务错误
func NewError(code int, msg string) *Error {
	return &Error{Code: code, Msg: msg}
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s（%d）", e.Msg, e.Code)
}

func WithPnContext(ctx fiber.Ctx) (*PnContext, error) {
	return WithPnContextForApp(ctx, core.GConfig)
}

// WithPnContextForApp 基于指定应用容器构造请求上下文，支持多实例隔离与测试场景。
func WithPnContextForApp(ctx fiber.Ctx, app *core.App) (*PnContext, error) {
	if app == nil {
		app = core.GConfig
	}
	// 直接从数据库管理器原子快照无锁零分配取得主库与可选次库，消除每请求锁竞争与未配置 db2 时的 error 堆分配
	LDB1 := app.MainPool()
	if LDB1 == nil {
		return nil, errors.New("主数据库连接[db1]未连接或已释放")
	}
	LDB2, _ := app.LookupDB("db2") // db2 为可选库，未配置时零分配返回 nil

	pnContext := PnContext{
		Ctx:       ctx,
		App:       app,
		Message:   "",
		Act:       strings.Clone(ctx.Params("act")), // 显式拷贝，即使调用方关闭 Fiber.Immutable 也不会悬垂引用请求缓冲
		TokenList: nil,
		Extend:    nil,
	}
	// 仅非 nil 时赋给接口字段，避免带类型 nil 指针（(*pgxpool.Pool)(nil)）导致 pnctx.DB != nil 误判
	pnContext.DB = LDB1
	if LDB2 != nil {
		pnContext.DB2 = LDB2
	}
	pnContext.GetToken()
	return &pnContext, nil
}
