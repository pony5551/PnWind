// 文件职责：外部认证中的 OIDC 登录能力，负责启动期加载身份提供方发现文档与 JWKS 校验器、
// 签发和验签无状态 HMAC state cookie、授权码换取并校验 id_token/nonce，以及白名单与管理员判定。
// 并发约定：OidcConf 与 oidcVerifier 在启动期 Setup 初始化后只读，oidcStateKey 进程内恒定，OidcStart/OidcFinish 可安全并发调用。

package authservice

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/coreos/go-oidc/v3/oidc"
)

// OidcConfig 配置文件里的 Oidc 一节。
// 身份提供方那边登记的回调地址（RedirectURL）是 https://<本站>/web/sysauth/auth/oidccallback
type OidcConfig struct {
	Enabled      bool
	Primary      bool   // 登录页上 OIDC 是主入口（账号口令登录收起来）
	Issuer       string // 用它取身份提供方的信息（/.well-known/openid-configuration）和校验 id_token 的公钥
	ClientID     string
	ClientSecret string
	AuthURL      string // 授权地址、换令牌的地址：要单独配，不从 Issuer 的信息里取
	TokenURL     string
	RedirectURL  string
	Scopes       []string // 要带 openid

	// 谁能登录：配了的每一类都要满足（"且"），全空着是身份提供方验过的人都能
	AllowedEmails    []string // 邮箱，不分大小写；写成 @example.com 或 *@example.com 是整个域
	AllowedSubs      []string // sub
	AllowedUsernames []string // preferred_username。用户自己能改用户名的身份提供方上不要靠它，理由同下面的 AdminUsers
	AllowedGroups    []string // id_token 里 groups 的任一个
	// 谁是管理员：preferred_username 或邮箱在 AdminUsers 里，或者 groups 和 AdminGroups 有交集。只在第一次登录建账号时用。
	// 注意：preferred_username 在有的身份提供方上用户自己就能改，改成名单里的名字就成了管理员；
	// AdminUsers 里只该写身份提供方不让用户自己改的标识（例如由管理员分配、用户改不了的用户名，或者验证过的邮箱），
	// 更稳妥的是用 AdminGroups（组由身份提供方的管理员分配）
	AdminUsers  []string
	AdminGroups []string
	AdminRoles  []string // 管理员第一次登录时给的角色编码
	UserRoles   []string // 别的人第一次登录时给的角色编码

	// 安全加固可选开关（默认均为 false，走最严安全基线）：
	//   - AllowInsecureHTTP：默认仅允许 https:// 端点（本机回环 localhost/127.0.0.1/::1 始终允许 http:// 供本地联调），
	//     内网非回环明文 http 端点须显式开启本项；
	//   - AllowUnverifiedEmail：默认仅认显式声明 email_verified=true 的邮箱参与 AllowedEmails / AdminUsers 判定，
	//     未返回 email_verified（nil）的邮箱不予采信（显式 false 无论本项是否开启一律拒绝）。
	AllowInsecureHTTP    bool
	AllowUnverifiedEmail bool
}

const (
	oidcTimeout   = 10 * time.Second // 取身份提供方的信息、公钥、换令牌，都最多等这么久
	OidcStateLife = 5 * time.Minute  // 跳去身份提供方登录到回来，最多这么久：OidcStart 给的 state 过了这么久就不认，登录页种它的 cookie 也按这个时长
)

var (
	// 供发现文档、JWKS 拉取与授权码换令牌共用的超时 HTTP 客户端
	oidcClient = &http.Client{Timeout: oidcTimeout}
	// 由 oidcSetup 初始化的 id_token 校验器，启动后只读
	oidcVerifier *oidc.IDTokenVerifier

	// oidcStateKey 给 oidc_state cookie 签名（HMAC-SHA256）的密钥：进程启动时随机生成，只在内存里，不用配置。
	// 重启之前发起、重启之后才回来的登录验不过签名，回 invalid_state，再点一次就好
	oidcStateKey = []byte(RandToken(32))
)

// isOidcLoopbackHost 判断 URL 主机名是否为本机回环地址（localhost、127.0.0.0/8、::1），用于允许本地联调使用 http://。
func isOidcLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.Trim(host, "[]"))
	if strings.EqualFold(h, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.Unmap().IsLoopback()
}

// checkOidcEndpointURL 校验单个 OIDC 端点地址：默认强制 https://，仅本机回环地址或显式开启 AllowInsecureHTTP 时允许 http://，
// 防止 ClientSecret、授权码及 id_token 在非回环网络上以明文传输。
func checkOidcEndpointURL(field, raw string, allowInsecureHTTP bool) error {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return fmt.Errorf("配置文件里 Oidc.%s %q 不是合法地址", field, raw)
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if allowInsecureHTTP || isOidcLoopbackHost(u.Hostname()) {
			return nil
		}
		return fmt.Errorf("配置文件里 Oidc.%s %q 仅允许 https 地址（非本机回环地址如需明文 http 请显式开启 Oidc.AllowInsecureHTTP）", field, raw)
	default:
		return fmt.Errorf("配置文件里 Oidc.%s %q 不是 http(s) 地址", field, raw)
	}
}

// check 在启用 OIDC 时校验必填身份提供方参数、全部端点安全协议（默认仅 https，本机回环放行 http）及 Scopes 是否包含 openid。
func (c *OidcConfig) check() error {
	if c.Issuer == "" || c.ClientID == "" || c.ClientSecret == "" {
		return errors.New("配置文件里启用了 Oidc，但 Issuer、ClientID、ClientSecret 没有配全")
	}
	for _, kv := range [][2]string{
		{"Issuer", c.Issuer},
		{"AuthURL", c.AuthURL},
		{"TokenURL", c.TokenURL},
		{"RedirectURL", c.RedirectURL},
	} {
		if err := checkOidcEndpointURL(kv[0], kv[1], c.AllowInsecureHTTP); err != nil {
			return err
		}
	}
	if !slices.Contains(c.Scopes, "openid") {
		return errors.New("配置文件里 Oidc.Scopes 要带 openid，不然身份提供方不给 id_token")
	}
	return nil
}

// oidcSetup 取身份提供方的信息，建校验 id_token 的校验器。取不到就不启动：不然登录页上有入口、点了却登录不了。
// 之后取公钥也走 oidcClient（带超时）
func oidcSetup(c OidcConfig) error {
	provider, err := oidc.NewProvider(oidc.ClientContext(context.Background(), oidcClient), c.Issuer)
	if err != nil {
		return fmt.Errorf("取 OIDC 身份提供方 %s 的信息: %w", c.Issuer, err)
	}
	oidcVerifier = provider.Verifier(&oidc.Config{ClientID: c.ClientID}) // 校验签名、iss、aud 含 ClientID、没过期
	return nil
}

// pkceS256Challenge 计算 RFC 7636 PKCE S256 质询值：BASE64URL-NOPAD(SHA256(code_verifier))。
func pkceS256Challenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// OidcStart 发起一次 OIDC 登录：生成 state、nonce 与 PKCE code_verifier（RFC 7636 S256），返回跳去身份提供方的地址，
// 和签了名的无状态 stateCookie（内含 state、nonce、code_verifier 与过期时刻，零服务端状态开销）：
// 登录页把它种在浏览器的 cookie 里（OidcStateLife 之后过期），回调时原样交给 OidcFinish。
// 服务端不存 state：这一步不用登录，存的话一个人不停地刷就能把表占满、让所有人都走不了 OIDC 登录。
// state 放在 cookie 里也就绑在了发起登录的浏览器上：别人把他自己那次登录回来的地址发给你，你的浏览器里没有对得上的 cookie
func OidcStart() (authURL, stateCookie string) {
	c := &OidcConf
	state, nonce, verifier := RandToken(32), RandToken(32), RandToken(32)
	stateCookie = oidcStateSeal(state, nonce, verifier, time.Now().Add(OidcStateLife))
	q := url.Values{
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.RedirectURL},
		"response_type":         {"code"},
		"scope":                 {strings.Join(c.Scopes, " ")},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {pkceS256Challenge(verifier)},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(c.AuthURL, "?") {
		sep = "&"
	}
	return c.AuthURL + sep + q.Encode(), stateCookie
}

// OidcFinish 身份提供方带着 code 回来之后：校验 state，携带 PKCE code_verifier 换令牌，校验 id_token 和 nonce，看白名单，算出这个人。
// stateCookie 是浏览器带回来的 OidcStart 种下的那个值（登录页读完就删：不管后面成不成，这个 state 都作废），
// state、code、idpError、idpErrorDesc 是回调地址上的 state、code、error、error_description。
// 失败时第二个返回值是回给登录页的简短原因（只含小写字母和下划线），具体的原因记日志（不记令牌的内容）
func OidcFinish(stateCookie, state, code, idpError, idpErrorDesc string) (ExtUser, string) {
	c := &OidcConf
	cookieState, nonce, verifier, ok := oidcStateOpen(stateCookie, time.Now())
	if !ok || verifier == "" || subtle.ConstantTimeCompare([]byte(state), []byte(cookieState)) != 1 {
		return ExtUser{}, "invalid_state"
	}
	if idpError != "" {
		log.Println("OIDC 身份提供方回了错误:", Clip(idpError, 100), Clip(idpErrorDesc, 200))
		return ExtUser{}, "idp_error"
	}
	if code == "" {
		return ExtUser{}, "no_code"
	}
	rawIDToken, err := oidcExchange(c, code, verifier)
	if err != nil {
		log.Println("OIDC 换令牌失败:", err)
		return ExtUser{}, "token_exchange_failed"
	}
	ctx := oidc.ClientContext(context.Background(), oidcClient)
	idToken, err := oidcVerifier.Verify(ctx, rawIDToken)
	if err != nil {
		log.Println("OIDC id_token 校验不过:", err)
		return ExtUser{}, "invalid_token"
	}
	if subtle.ConstantTimeCompare([]byte(idToken.Nonce), []byte(nonce)) != 1 {
		return ExtUser{}, "invalid_nonce"
	}
	var claims struct {
		Email             string     `json:"email"`
		EmailVerified     *claimBool `json:"email_verified"` // 没给是 nil
		Name              string     `json:"name"`
		PreferredUsername string     `json:"preferred_username"`
		Groups            any        `json:"groups"` // 一般是字符串数组，也有给一个逗号、空格隔开的字符串的
	}
	if err = idToken.Claims(&claims); err != nil {
		log.Println("OIDC id_token 的内容解析不了:", err)
		return ExtUser{}, "invalid_token"
	}
	u, fail := c.resolveExtUser(idToken.Subject, claims.Email, claims.EmailVerified, claims.Name, claims.PreferredUsername, claimStrings(claims.Groups))
	if fail == "not_allowed" {
		log.Println("OIDC 登录不在白名单里:", idToken.Subject)
	}
	return u, fail
}

// resolveExtUser 依据 id_token 声明、email_verified 边界与白名单/管理员配置映射 ExtUser：
//   - email_verified 显式为 false 时一律丢弃邮箱；
//   - email_verified 未返回（nil）时默认不信任邮箱（不用于 AllowedEmails / AdminUsers 提权判定），除非显式开启 AllowUnverifiedEmail。
func (c *OidcConfig) resolveExtUser(sub, rawEmail string, emailVerified *claimBool, name, preferredUsername string, groups []string) (ExtUser, string) {
	if sub == "" {
		return ExtUser{}, "no_sub"
	}
	email := ""
	if rawEmail != "" {
		switch {
		case emailVerified != nil && bool(*emailVerified):
			email = rawEmail
		case emailVerified == nil && c.AllowUnverifiedEmail:
			email = rawEmail
		default:
			// 显式 false 或未声明验证状态（且未开启 AllowUnverifiedEmail）的邮箱不拿来比白名单、定管理员，也不落库
			email = ""
		}
	}
	if !c.allowed(email, sub, preferredUsername, groups) {
		return ExtUser{}, "not_allowed"
	}
	username := preferredUsername
	if username == "" {
		username = email
	}
	if username == "" {
		return ExtUser{}, "no_username"
	}
	return ExtUser{
		Src:      "oidc",
		ExtId:    sub,
		Username: username,
		RealName: name,
		Email:    email,
		Admin: (preferredUsername != "" && slices.Contains(c.AdminUsers, preferredUsername)) ||
			containsFold(c.AdminUsers, email) || intersects(c.AdminGroups, groups),
	}, ""
}

// oidcExchange 用 code 与 PKCE code_verifier 换令牌（client_secret_post：client_id、client_secret 放在表单里），只要其中的 id_token
func oidcExchange(c *OidcConfig, code, verifier string) (string, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURL},
		"client_id":     {c.ClientID},
		"client_secret": {c.ClientSecret},
		"code_verifier": {verifier},
	}
	req, err := http.NewRequest(http.MethodPost, c.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := oidcClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode) // 不记响应的内容：里面可能有令牌
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err = json.Unmarshal(body, &tok); err != nil {
		return "", errors.New("响应不是 JSON")
	}
	if tok.IDToken == "" {
		return "", errors.New("响应里没有 id_token")
	}
	return tok.IDToken, nil
}

// allowed 白名单：配了的每一类都要满足
func (c *OidcConfig) allowed(email, sub, username string, groups []string) bool {
	if len(c.AllowedEmails) > 0 && !emailAllowed(c.AllowedEmails, email) {
		return false
	}
	if len(c.AllowedSubs) > 0 && !slices.Contains(c.AllowedSubs, sub) {
		return false
	}
	if len(c.AllowedUsernames) > 0 && (username == "" || !slices.Contains(c.AllowedUsernames, username)) {
		return false
	}
	if len(c.AllowedGroups) > 0 && !intersects(c.AllowedGroups, groups) {
		return false
	}
	return true
}

// emailAllowed 邮箱在不在名单里：不分大小写；@example.com、*@example.com 是整个域
func emailAllowed(list []string, email string) bool {
	if email == "" {
		return false
	}
	email = strings.ToLower(email)
	for _, v := range list {
		v = strings.ToLower(strings.TrimSpace(v))
		if domain, ok := strings.CutPrefix(strings.TrimPrefix(v, "*"), "@"); ok {
			if domain != "" && strings.HasSuffix(email, "@"+domain) {
				return true
			}
		} else if v != "" && v == email {
			return true
		}
	}
	return false
}

// intersects 两个列表有没有共同的（区分大小写，空串不算）
func intersects(a, b []string) bool {
	return slices.ContainsFunc(a, func(v string) bool { return v != "" && slices.Contains(b, v) })
}

// claimStrings 把 groups 这类声明转成字符串列表：数组取其中的字符串，字符串按逗号、空白切开
func claimStrings(v any) []string {
	switch t := v.(type) {
	case []any:
		var out []string
		for _, e := range t {
			if s, ok := e.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	case string:
		return strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
	}
	return nil
}

// claimBool 声明里的布尔值，JSON 的 true/false 和字符串 "true"/"false" 都认：
// 有的身份提供方把 email_verified 发成字符串，按 bool 解析会让整个登录失败（写法同 go-oidc 的 stringAsBool）
type claimBool bool

// UnmarshalJSON 兼容 JSON 布尔字面量与字符串形式的 "true"/"false"。
func (b *claimBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "true", `"true"`:
		*b = true
	case "false", `"false"`:
		*b = false
	default:
		return errors.New("不是 true 或 false")
	}
	return nil
}

// oidcStateSeal oidc_state cookie 的值：base64url(state + "." + nonce + "." + verifier + "." + 过期时刻的 Unix 秒) + "." + base64url(签名)，
// 签名是 oidcStateKey 对前一段（编码之后的那个串）算的 HMAC-SHA256。state、nonce、verifier 均为 RandToken 输出，不含 "."。
func oidcStateSeal(state, nonce, verifier string, expires time.Time) string {
	payload := base64.RawURLEncoding.EncodeToString([]byte(state + "." + nonce + "." + verifier + "." + strconv.FormatInt(expires.Unix(), 10)))
	return payload + "." + base64.RawURLEncoding.EncodeToString(oidcStateMAC(payload))
}

// oidcStateOpen 验 oidc_state cookie：签名对、格式完整、没过期，才返回里面的 state、nonce 与 PKCE code_verifier。
func oidcStateOpen(v string, now time.Time) (state, nonce, verifier string, ok bool) {
	payload, sig64, found := strings.Cut(v, ".")
	if !found {
		return "", "", "", false
	}
	sig, err := base64.RawURLEncoding.DecodeString(sig64)
	if err != nil || !hmac.Equal(sig, oidcStateMAC(payload)) { // hmac.Equal 是常量时间比较
		return "", "", "", false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", "", false
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != 4 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	expires, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || now.Unix() >= expires {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}

// oidcStateMAC 用进程内随机密钥 oidcStateKey 计算编码后载荷的 HMAC-SHA256 摘要。
func oidcStateMAC(payload string) []byte {
	m := hmac.New(sha256.New, oidcStateKey)
	m.Write([]byte(payload)) // 写进 hash 不会出错
	return m.Sum(nil)
}
