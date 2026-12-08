package utils

import "sync"

type RespCodeEnum int

var (
	extRespCodeMu   sync.RWMutex
	extRespCodeMsgs = map[int]string{}
)

// RegisterRespCode 供上层应用在独立扩展文件（如 mgr_define_ext.go 的 init()）登记业务响应码及默认文案，
// 避免直接修改底座 mgr_define.go。并发安全（读多写少场景由 sync.RWMutex 保护）。
func RegisterRespCode(code int, msg string) {
	extRespCodeMu.Lock()
	extRespCodeMsgs[code] = msg
	extRespCodeMu.Unlock()
}

const (
	Resp_code_loginFail10001 = -10001 //验证码未通过
	Resp_code_loginFail10002 = -10002 //用户不存在
	Resp_code_loginFail10030 = -10030 //用户密码错误
	Resp_code_loginFail10031 = -10031 //用户被禁用
	Resp_code_loginFail10032 = -10032 //用户被冻结
	Resp_code_loginFail10033 = -10033 //用户已停用
	Resp_code_loginFail10034 = -10034 //该账号已在别处登录，要带二次密码再登录
	Resp_code_loginFail10035 = -10035 //二次密码错误
	Resp_code_loginFail10036 = -10036 //这个账号开了两步验证，要带两步验证码再登录
	Resp_code_loginFail10037 = -10037 //两步验证码错误
	Resp_code_loginFail10038 = -10038 //外部认证(LDAP、OIDC)失败，或者这个账号没有被允许登录
	Resp_code_loginFail10039 = -10039 //两步验证码错的次数太多，这个账号的两步验证暂时锁着
	Resp_code_loginFail10040 = -10040 //用户登录：账号或密码不正确（没有这个账号、密码不对、还没设过密码，回的是同一个）
	Resp_code_loginFail10041 = -10041 //用户登录：失败的次数太多，这个账号或者这个来源地址暂时锁着
	Resp_code_loginFail10042 = -10042 //用户登录：账号还在审核
	Resp_code_loginFail10043 = -10043 //用户登录：账号已注销
	Resp_code_loginFail10044 = -10044 //用户登录：这个账号的角色里没有用户菜单的权限
	Resp_code_loginFail10004 = -10004 //生成token错误
	Resp_code_loginFail10005 = -10005 //角色不存在
	Resp_code_loginFail10006 = -10006 //数据库未连接
	Resp_code_loginFail10007 = -10007 //数据库读取出错
	Resp_code_loginFail10008 = -10008 //数据库查询错误

	Resp_code_loginFail10009 = -10009 //未找到令牌
	Resp_code_loginFail10010 = -10010 //令牌无效

	Resp_code_paramParsel20001 = -20001 //参数解析错误
	Resp_code_paramParsel20002 = -20002 //参数验证错误

	Resp_code_authFail30001 = -30001 //未配置权限
	Resp_code_authFail30002 = -30002 //没有权限

	Resp_code_OptFail90001 = -90001 //系统未开放删除数据
	Resp_code_OptFail90002 = -90002 //操作失败
	Resp_code_OptFail99999 = -99999 //未知的请求
)

func (c RespCodeEnum) CodeParse() (msg string) {
	switch c {
	case Resp_code_loginFail10001:
		return "验证码未通过"
	case Resp_code_loginFail10002:
		return "用户不存在"
	case Resp_code_loginFail10030:
		return "用户密码错误"
	case Resp_code_loginFail10031:
		return "用户被禁用"
	case Resp_code_loginFail10032:
		return "用户被冻结"
	case Resp_code_loginFail10033:
		return "用户已停用"
	case Resp_code_loginFail10034:
		return "该账号已在别处登录，请输入二次密码"
	case Resp_code_loginFail10035:
		return "二次密码错误"
	case Resp_code_loginFail10036:
		return "请输入两步验证码"
	case Resp_code_loginFail10037:
		return "两步验证码错误"
	case Resp_code_loginFail10038:
		return "外部认证失败，或者这个账号没有被允许登录"
	case Resp_code_loginFail10039:
		return "验证码错误次数过多，请 15 分钟后再试"
	case Resp_code_loginFail10040:
		return "账号或密码不正确"
	case Resp_code_loginFail10041:
		return "失败次数过多，请 15 分钟后再试"
	case Resp_code_loginFail10042:
		return "账号还在审核中，暂时不能登录"
	case Resp_code_loginFail10043:
		return "账号已注销"
	case Resp_code_loginFail10044:
		return "这个账号还没有开通权限，请联系管理员"
	case Resp_code_loginFail10004:
		return "生成token错误"
	case Resp_code_loginFail10005:
		return "角色不存在"
	case Resp_code_loginFail10006:
		return "数据库未连接"
	case Resp_code_loginFail10007:
		return "数据库读取出错"
	case Resp_code_loginFail10008:
		return "数据库查询错误"
	case Resp_code_loginFail10009:
		return "未找到令牌"
	case Resp_code_loginFail10010:
		return "令牌无效"

	case Resp_code_paramParsel20001:
		return "参数解析错误"
	case Resp_code_paramParsel20002:
		return "参数验证错误"

	case Resp_code_authFail30001:
		return "未配置权限"
	case Resp_code_authFail30002:
		return "没有权限"

	case Resp_code_OptFail90001:
		return "系统未开放删除数据"
	case Resp_code_OptFail90002:
		return "操作失败"
	case Resp_code_OptFail99999:
		return "未知的请求"

	default:
		extRespCodeMu.RLock()
		extMsg, ok := extRespCodeMsgs[int(c)]
		extRespCodeMu.RUnlock()
		if ok {
			return extMsg
		}
		return "UnKnow"
	}
}
