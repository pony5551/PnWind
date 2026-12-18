package pncontext

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/validation"

	"github.com/gofiber/fiber/v3"
	"github.com/jmoiron/sqlx"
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
	DB        *sqlx.DB
	DB2       *sqlx.DB
	Message   string
	Act       string
	TokenList TokenInfo
	Extend    any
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
	return c.Ctx.RequestCtx()
}

func (c *PnContext) IsMobileDevice() bool {
	uVal := c.Ctx.Get("x-mobile-device")
	if uVal == "1" {
		return true
	}
	return false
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
	if obj, isOk := c.Ctx.Locals(tokenKey{}).(TokenInfo); isOk {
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
	c.Ctx.Locals(respCodeKey{}, 0)
	return c.Status(fiber.StatusOK).JSON(Resp{Code: 0, Message: msg, Data: data})
}

// RespErr 返回标准错误响应
//
//	{"code":code, "message":msg, "data":null}
func (c *PnContext) RespErr(code int, msg string) error {
	c.Message = msg
	c.Ctx.Locals(respCodeKey{}, code)
	return c.Status(fiber.StatusOK).JSON(Resp{Code: code, Message: msg})
}

// UserId 返回当前登录用户的标识；未登录返回空串。
func (c *PnContext) UserId() string {
	if c.TokenList == nil {
		return ""
	}
	return c.TokenList.GetUserId()
}

// DBByName 按库名取主库以外的数据库，例如 pnctx.DBByName("db2")。库名是配置文件里 dbs 下的键。
func (c *PnContext) DBByName(name string) (*sqlx.DB, error) {
	app := c.App
	if app == nil {
		app = core.GConfig
	}
	return app.GetDBByName(name)
}

// DBContext 基于当前请求的 Fiber Context 派生带超时的标准 context.Context，
// 供 sqlx 的 GetContext / SelectContext / ExecContext / NamedQueryContext / NamedExecContext 使用，
// 为单次查询提供超时上限，防止慢 SQL 长期占满数据库连接池。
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
//
//	err := pnctx.Tx(func(tx *sqlx.Tx) error {
//		if _, err := tx.Exec(sql1, ...); err != nil {
//			return err
//		}
//		_, err := tx.Exec(sql2, ...)
//		return err
//	})
func (c *PnContext) Tx(fn func(tx *sqlx.Tx) error, timeout ...time.Duration) error {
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
func (c *PnContext) TxContext(ctx context.Context, fn func(tx *sqlx.Tx) error) error {
	if c == nil || c.DB == nil {
		return errors.New("主数据库连接不可用")
	}
	tx, err := c.DB.BeginTxx(ctx, nil)
	if err != nil {
		return fmt.Errorf("开启事务: %w", err)
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("回滚事务: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("提交事务: %w", err)
	}
	return nil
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
	// 直接从并发安全的分片连接池 DbPool 取主库与可选次库，避免每次请求调用 viper.GetStringMap 产生高分配与并发读写风险
	LDB1, err := app.GetMainDB()
	if err != nil {
		return nil, err
	}
	LDB2, _ := app.GetDBByName("db2") // db2 为可选库，未配置时保持 nil

	pnContext := PnContext{
		Ctx:       ctx,
		App:       app,
		DB:        LDB1,
		DB2:       LDB2,
		Message:   "",
		Act:       strings.Clone(ctx.Params("act")), // 显式拷贝，即使调用方关闭 Fiber.Immutable 也不会悬垂引用请求缓冲
		TokenList: nil,
		Extend:    nil,
	}
	pnContext.GetToken()
	return &pnContext, nil
}
