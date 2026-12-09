// 文件职责：验证 OIDC 无状态 state/nonce/PKCE 验签、换令牌表单 code_verifier 透传、
// email_verified 权限边界以及端点 HTTPS 强制策略（REQ-08）。
package authservice

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// OidcStart 给的地址和 state、PKCE 质询与 OidcFinish 验签：state 的 cookie 由登录页种、读、删，这里只管值。
// 只测到换令牌之前（code 空着就停在 no_code），不连身份提供方。
func TestOidcState(t *testing.T) {
	saved := OidcConf
	defer func() { OidcConf = saved }()
	OidcConf = OidcConfig{AuthURL: "https://idp.example/auth", ClientID: "pn", RedirectURL: "https://pn.example/web/sysauth/auth/oidccallback", Scopes: []string{"openid"}}

	to, cookie := OidcStart()
	u, err := url.Parse(to)
	if err != nil || u.Host != "idp.example" {
		t.Fatalf("跳去的地址不对: %q", to)
	}
	q := u.Query()
	state := q.Get("state")
	challenge := q.Get("code_challenge")
	if state == "" || q.Get("nonce") == "" || q.Get("client_id") != "pn" || q.Get("redirect_uri") != OidcConf.RedirectURL ||
		q.Get("scope") != "openid" || q.Get("response_type") != "code" ||
		q.Get("code_challenge_method") != "S256" || challenge == "" {
		t.Fatalf("跳去的地址缺参数或 PKCE 参数异常: %q", to)
	}

	// 验证 stateCookie 解封后的 PKCE code_verifier 与授权地址里的 S256 code_challenge 严格对应
	gotState, gotNonce, gotVerifier, ok := oidcStateOpen(cookie, time.Now())
	if !ok || gotState != state || gotNonce != q.Get("nonce") || len(gotVerifier) < 43 {
		t.Fatalf("oidcStateOpen 解封异常: ok=%v state=%q nonce=%q verifierLen=%d", ok, gotState, gotNonce, len(gotVerifier))
	}
	if pkceS256Challenge(gotVerifier) != challenge {
		t.Fatalf("PKCE S256 challenge 与 cookie 内 code_verifier 不匹配")
	}

	// 改掉签名的第一个字符。不改最后一个：签名 32 字节编成 43 个字符，最后一个字符有两位解码时用不上，
	// 原来是 A 的话改成 B 等于没改（这样写的时候大约每 16 次误报一次）
	tampered := []byte(cookie)
	i := strings.LastIndexByte(cookie, '.') + 1
	if tampered[i] == 'A' {
		tampered[i] = 'B'
	} else {
		tampered[i] = 'A'
	}
	cases := []struct {
		name, cookie, state, code, idpErr, want string
	}{
		{"对得上，没有 code", cookie, state, "", "", "no_code"},
		{"身份提供方回了错误", cookie, state, "c", "access_denied", "idp_error"},
		{"state 对不上", cookie, state + "x", "c", "", "invalid_state"},
		{"浏览器没带 cookie", "", state, "c", "", "invalid_state"},
		{"cookie 被改过", string(tampered), state, "c", "", "invalid_state"},
		{"过期了", oidcStateSeal(state, "n", "v", time.Now().Add(-time.Second)), state, "c", "", "invalid_state"},
	}
	for _, c := range cases {
		if _, got := OidcFinish(c.cookie, c.state, c.code, c.idpErr, ""); got != c.want {
			t.Errorf("%s: 回 %q，应当是 %q", c.name, got, c.want)
		}
	}
}

// TestOidcExchangeSendsPKCECodeVerifier 验证换令牌请求在表单中正确携带 code_verifier（RFC 7636）。
func TestOidcExchangeSendsPKCECodeVerifier(t *testing.T) {
	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		gotForm = r.PostForm
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": "mock.id.token"})
	}))
	defer srv.Close()

	cfg := &OidcConfig{
		ClientID:     "client-1",
		ClientSecret: "secret-1",
		RedirectURL:  "https://pn.example/web/sysauth/auth/oidccallback",
		TokenURL:     srv.URL,
	}
	tok, err := oidcExchange(cfg, "auth-code-99", "verifier-xyz-123")
	if err != nil || tok != "mock.id.token" {
		t.Fatalf("oidcExchange 失败: tok=%q err=%v", tok, err)
	}
	if gotForm.Get("code_verifier") != "verifier-xyz-123" || gotForm.Get("code") != "auth-code-99" || gotForm.Get("grant_type") != "authorization_code" {
		t.Fatalf("换令牌表单参数不符: %v", gotForm)
	}
}

// TestOidcEmailVerifiedBoundary 验证 email_verified 缺失（nil）、false 与 true 三种状态下的白名单与提权边界。
func TestOidcEmailVerifiedBoundary(t *testing.T) {
	bTrue := claimBool(true)
	bFalse := claimBool(false)

	// 1. 默认配置（AllowUnverifiedEmail=false）：email_verified==nil 不用于 AllowedEmails 与 AdminUsers 提权
	cfgStrict := OidcConfig{
		AllowedEmails: []string{"@corp.example"},
		AdminUsers:    []string{"boss@corp.example"},
	}
	if _, fail := cfgStrict.resolveExtUser("sub-1", "boss@corp.example", nil, "Boss", "boss", nil); fail != "not_allowed" {
		t.Fatalf("未声明 email_verified 时默认不应通过 AllowedEmails，got fail=%q", fail)
	}
	// 无 AllowedEmails 限制但配置了 AdminUsers：未验证邮箱不得提权为管理员，且不落库邮箱
	cfgAdminOnly := OidcConfig{AdminUsers: []string{"boss@corp.example"}}
	u, fail := cfgAdminOnly.resolveExtUser("sub-1", "boss@corp.example", nil, "Boss", "boss", nil)
	if fail != "" || u.Admin || u.Email != "" {
		t.Fatalf("email_verified=nil 时不应借邮箱提权或落库邮箱: u=%+v fail=%q", u, fail)
	}

	// 2. 显式 email_verified=true：允许通过 AllowedEmails 并正常判定 AdminUsers
	u, fail = cfgStrict.resolveExtUser("sub-1", "boss@corp.example", &bTrue, "Boss", "boss", nil)
	if fail != "" || !u.Admin || u.Email != "boss@corp.example" {
		t.Fatalf("email_verified=true 应通过白名单并识别为管理员: u=%+v fail=%q", u, fail)
	}

	// 3. 显式开启 AllowUnverifiedEmail=true：容忍 email_verified=nil，但显式 email_verified=false 仍必须拒绝
	cfgAllowNil := OidcConfig{
		AllowedEmails:        []string{"@corp.example"},
		AdminUsers:           []string{"boss@corp.example"},
		AllowUnverifiedEmail: true,
	}
	u, fail = cfgAllowNil.resolveExtUser("sub-2", "boss@corp.example", nil, "Boss", "boss", nil)
	if fail != "" || !u.Admin || u.Email != "boss@corp.example" {
		t.Fatalf("开启 AllowUnverifiedEmail 后 email_verified=nil 应放行: u=%+v fail=%q", u, fail)
	}
	if _, fail := cfgAllowNil.resolveExtUser("sub-2", "boss@corp.example", &bFalse, "Boss", "boss", nil); fail != "not_allowed" {
		t.Fatalf("即使开启 AllowUnverifiedEmail，显式 email_verified=false 仍必须拒绝，got fail=%q", fail)
	}
}

// TestOidcConfigCheckHTTPSPolicy 验证 OIDC 端点默认强制 https（本机回环允许 http，非回环明文 http 须显式开关）。
func TestOidcConfigCheckHTTPSPolicy(t *testing.T) {
	base := OidcConfig{
		Enabled:      true,
		Issuer:       "https://idp.example.com",
		ClientID:     "cid",
		ClientSecret: "csec",
		AuthURL:      "https://idp.example.com/auth",
		TokenURL:     "https://idp.example.com/token",
		RedirectURL:  "https://app.example.com/web/sysauth/auth/oidccallback",
		Scopes:       []string{"openid", "email"},
	}
	if err := base.check(); err != nil {
		t.Fatalf("标准 https 配置不应报错: %v", err)
	}

	// 非回环明文 http 默认必须拒绝
	remoteHTTP := base
	remoteHTTP.TokenURL = "http://idp.internal.corp/token"
	if err := remoteHTTP.check(); err == nil {
		t.Fatal("非回环地址使用明文 http 默认应当拒绝")
	}

	// 显式开启 AllowInsecureHTTP 后放行非回环 http
	remoteHTTP.AllowInsecureHTTP = true
	if err := remoteHTTP.check(); err != nil {
		t.Fatalf("开启 AllowInsecureHTTP 后应允许明文 http: %v", err)
	}

	// 本机回环（localhost / 127.0.0.1 / ::1）无需开关即可使用 http 本地联调
	localHTTP := base
	localHTTP.Issuer = "http://localhost:8080/realms/dev"
	localHTTP.AuthURL = "http://127.0.0.1:8080/auth"
	localHTTP.TokenURL = "http://[::1]:8080/token"
	localHTTP.RedirectURL = "http://127.0.0.1:9001/web/sysauth/auth/oidccallback"
	if err := localHTTP.check(); err != nil {
		t.Fatalf("本机回环地址应允许 http 本地联调: %v", err)
	}
}
