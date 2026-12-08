package authservice

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

// OidcStart 给的地址和 state、OidcFinish 认不认 state：state 的 cookie 由登录页种、读、删，这里只管值。
// 只测到换令牌之前（code 空着就停在 no_code），不连身份提供方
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
	if state == "" || q.Get("nonce") == "" || q.Get("client_id") != "pn" || q.Get("redirect_uri") != OidcConf.RedirectURL ||
		q.Get("scope") != "openid" || q.Get("response_type") != "code" {
		t.Fatalf("跳去的地址缺参数: %q", to)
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
		{"过期了", oidcStateSeal(state, "n", time.Now().Add(-time.Second)), state, "c", "", "invalid_state"},
	}
	for _, c := range cases {
		if _, got := OidcFinish(c.cookie, c.state, c.code, c.idpErr, ""); got != c.want {
			t.Errorf("%s: 回 %q，应当是 %q", c.name, got, c.want)
		}
	}
}
