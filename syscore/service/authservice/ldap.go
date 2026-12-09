// 文件职责：外部认证中的 LDAP 登录能力，涵盖配置校验、LDAPS/StartTLS 建连、
// 服务账号检索用户 DN、用户口令绑定核验、白名单与管理员组判定。
// 并发约定：全局配置 LdapConf 在启动阶段 Setup 写入后只读；每次 LdapAuth 均建立短连接并在返回前关闭，无共享可变状态。

package authservice

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/go-ldap/ldap/v3"
)

// LdapConfig 配置文件里的 Ldap 一节
type LdapConfig struct {
	Enabled    bool
	Server     string // LDAP 服务器的主机名，开了 TLS 时也用它校验证书
	Port       int    // 389；开了 TLS 时 636 走 LDAPS，别的端口先连明文再 StartTLS
	UseTLS     bool
	SkipVerify bool   // 不校验服务器证书：只在内网、自签证书又装不进系统时打开
	BindDN     string // 服务账号：用它查用户、查组。必须配，不支持匿名查
	BindPass   string
	BaseDN     string // 在它下面查用户和组
	UserFilter string // 查用户的过滤器，%s 换成（转义过的）登录名，例如 (uid=%s)、(sAMAccountName=%s)

	// 谁能登录：两个都空着是 LDAP 里验过口令的人都能；配了的话，在 AllowedUsers 里或者在 AllowedGroups 任一个组里的才能（"或"）
	AllowedUsers  []string // 登录名，不分大小写
	AllowedGroups []string // 组的 cn
	// 谁是管理员：登录名在 AdminUsers 里，或者在 AdminGroup 这个组里（组的 cn）。只在第一次登录建账号时用
	AdminUsers []string
	AdminGroup string
	AdminRoles []string // 管理员第一次登录时给的角色编码
	UserRoles  []string // 别的人第一次登录时给的角色编码
}

// ldapTimeout 连 LDAP、每个请求最多等这么久
const ldapTimeout = 10 * time.Second

// check 在启用 LDAP 时校验必填连接参数、服务账号凭据及含 %s 占位符的用户过滤器，启动阶段不通过则拒绝启动。
func (c *LdapConfig) check() error {
	switch {
	case c.Server == "" || c.Port <= 0 || c.Port > 65535:
		return errors.New("配置文件里启用了 Ldap，但 Server、Port 没有配好")
	case c.BindDN == "" || c.BindPass == "":
		return errors.New("配置文件里启用了 Ldap，但没有配服务账号 BindDN、BindPass")
	case c.BaseDN == "":
		return errors.New("配置文件里启用了 Ldap，但没有配 BaseDN")
	case !strings.Contains(c.UserFilter, "%s"):
		return errors.New("配置文件里 Ldap.UserFilter 要带 %s（换成登录名），例如 (uid=%s)")
	}
	if _, err := ldap.ParseDN(c.BaseDN); err != nil {
		return fmt.Errorf("配置文件里 Ldap.BaseDN %q 不是合法的 DN: %w", c.BaseDN, err)
	}
	return nil
}

// LdapAuth 用 LDAP 验登录名和口令，通过了而且被允许登录，返回这个人。
// 流程：服务账号绑定 → 按过滤器找到这个人的 DN（必须正好一个）→ 用他的 DN 和口令绑定（验口令）
// → 换回服务账号 → 看他能不能登录 → 看他是不是管理员。
// 返回的错误只给日志看（里面没有口令），回给前端的统一是"外部认证失败"
func LdapAuth(username, password string) (ExtUser, error) {
	c := &LdapConf
	if username == "" || password == "" {
		// 口令是空的在很多 LDAP 上是"匿名绑定"，会直接成功：先挡掉
		return ExtUser{}, errors.New("登录名或口令是空的")
	}
	conn, err := ldapDial(c)
	if err != nil {
		return ExtUser{}, fmt.Errorf("连接 LDAP: %w", err)
	}
	defer conn.Close()

	if err = conn.Bind(c.BindDN, c.BindPass); err != nil {
		return ExtUser{}, fmt.Errorf("服务账号绑定: %w", err)
	}
	entry, err := ldapFindUser(conn, c, username)
	if err != nil {
		return ExtUser{}, err
	}
	if err = conn.Bind(entry.DN, password); err != nil {
		return ExtUser{}, fmt.Errorf("验口令: %w", err)
	}
	// 普通用户 DN 可能没有检索目录组的权限，验完口令后切回服务账号再查白名单组与管理员组
	if err = conn.Bind(c.BindDN, c.BindPass); err != nil {
		return ExtUser{}, fmt.Errorf("换回服务账号: %w", err)
	}

	allowed := (len(c.AllowedUsers) == 0 && len(c.AllowedGroups) == 0) || containsFold(c.AllowedUsers, username)
	for i := 0; !allowed && i < len(c.AllowedGroups); i++ {
		if allowed, err = ldapInGroup(conn, c, entry, username, c.AllowedGroups[i]); err != nil {
			return ExtUser{}, fmt.Errorf("查组 %s: %w", c.AllowedGroups[i], err) // 查不了就不放行
		}
	}
	if !allowed {
		return ExtUser{}, errors.New("不在允许登录的用户、组里")
	}

	admin := containsFold(c.AdminUsers, username)
	if !admin && c.AdminGroup != "" {
		// 查不了只当他不是管理员：给少了角色，管理员可以在管理员管理页里补
		if admin, err = ldapInGroup(conn, c, entry, username, c.AdminGroup); err != nil {
			log.Warnf("LDAP 查管理员组 %s 出错，%s 按普通用户建账号: %v", c.AdminGroup, username, err)
		}
	}

	realName := entry.GetAttributeValue("displayName")
	if realName == "" {
		realName = entry.GetAttributeValue("cn")
	}
	return ExtUser{
		Src:      "ldap",
		ExtId:    entry.DN,
		Username: username,
		RealName: realName,
		Email:    entry.GetAttributeValue("mail"),
		Admin:    admin,
	}, nil
}

// ldapDial 连上 LDAP。证书默认要校验（SkipVerify 为真才跳过）
func ldapDial(c *LdapConfig) (*ldap.Conn, error) {
	addr := net.JoinHostPort(c.Server, strconv.Itoa(c.Port))
	dialer := ldap.DialWithDialer(&net.Dialer{Timeout: ldapTimeout})
	tlsConf := &tls.Config{ServerName: c.Server, InsecureSkipVerify: c.SkipVerify, MinVersion: tls.VersionTLS12} //nolint:gosec // 跳不跳过校验由配置定，默认校验
	var conn *ldap.Conn
	var err error
	if c.UseTLS && c.Port == 636 {
		conn, err = ldap.DialURL("ldaps://"+addr, dialer, ldap.DialWithTLSConfig(tlsConf))
	} else {
		conn, err = ldap.DialURL("ldap://"+addr, dialer)
	}
	if err != nil {
		return nil, err
	}
	conn.SetTimeout(ldapTimeout)
	if c.UseTLS && c.Port != 636 {
		if err = conn.StartTLS(tlsConf); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("StartTLS: %w", err)
		}
	}
	return conn, nil
}

// ldapFindUser 按过滤器找这个登录名的条目，必须正好一个。登录名转义过再放进过滤器，带 * ( ) 之类的改不了过滤器的意思
func ldapFindUser(conn *ldap.Conn, c *LdapConfig, username string) (*ldap.Entry, error) {
	filter := strings.ReplaceAll(c.UserFilter, "%s", ldap.EscapeFilter(username))
	req := ldap.NewSearchRequest(c.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases, 2, int(ldapTimeout/time.Second), false,
		filter, []string{"cn", "displayName", "mail", "memberOf"}, nil)
	res, err := conn.Search(req) // 找到两个以上时 SizeLimit 2 会让它报错，同样算失败
	if err != nil {
		return nil, fmt.Errorf("查用户: %w", err)
	}
	if len(res.Entries) != 1 {
		return nil, fmt.Errorf("查用户: 找到 %d 个", len(res.Entries))
	}
	return res.Entries[0], nil
}

// ldapMatchMemberOf 核对用户条目的 memberOf 列表是否命中目标组（支持普通 cn 名称或完整组 DN），
// 并严格校验命中组的 DN 必须位于 baseDN 之下（AncestorOfFold），杜绝多 OU 目录中跨 OU 同名组误匹配或提权。
func ldapMatchMemberOf(memberOf []string, baseDNStr, group string) bool {
	if len(memberOf) == 0 || strings.TrimSpace(baseDNStr) == "" || strings.TrimSpace(group) == "" {
		return false
	}
	baseDN, err := ldap.ParseDN(baseDNStr)
	if err != nil || len(baseDN.RDNs) == 0 {
		return false
	}

	var targetFullDN *ldap.DN
	if strings.Contains(group, "=") {
		if parsed, perr := ldap.ParseDN(group); perr == nil && len(parsed.RDNs) > 0 {
			// 完整组 DN 配置同样必须位于 BaseDN 之下
			if !baseDN.AncestorOfFold(parsed) {
				return false
			}
			targetFullDN = parsed
		}
	}

	for _, v := range memberOf {
		dn, perr := ldap.ParseDN(v)
		if perr != nil || len(dn.RDNs) == 0 {
			continue
		}
		// 严格限制组 DN 必须位于 c.BaseDN 子树之下，阻断跨 OU 同名组匹配
		if !baseDN.AncestorOfFold(dn) {
			continue
		}
		if targetFullDN != nil {
			if dn.EqualFold(targetFullDN) {
				return true
			}
			continue
		}
		for _, a := range dn.RDNs[0].Attributes {
			if strings.EqualFold(a.Type, "cn") && strings.EqualFold(a.Value, group) {
				return true
			}
		}
	}
	return false
}

// ldapInGroup 这个人在不在 group（组 cn 或完整组 DN）的组里，且该组必须归属 c.BaseDN 之下。两种目录的写法都认，都是整值比较、不按子串：
//
//	用户条目的 memberOf（AD、开了 memberof 的 OpenLDAP）：先校验组 DN 位于 c.BaseDN 之下，再比对完整 DN 或首段 cn=<group>
//	组条目的 member、uniqueMember（存用户 DN）或 memberUid（存登录名）：交给 LDAP 服务器在 c.BaseDN 子树内比对
func ldapInGroup(conn *ldap.Conn, c *LdapConfig, entry *ldap.Entry, username, group string) (bool, error) {
	if ldapMatchMemberOf(entry.GetAttributeValues("memberOf"), c.BaseDN, group) {
		return true, nil
	}
	baseDN, err := ldap.ParseDN(c.BaseDN)
	if err != nil || len(baseDN.RDNs) == 0 {
		return false, fmt.Errorf("无效的 BaseDN %q", c.BaseDN)
	}
	userDN := ldap.EscapeFilter(entry.DN)
	searchBase := c.BaseDN
	scope := ldap.ScopeWholeSubtree
	filter := fmt.Sprintf("(&(cn=%s)(|(member=%s)(uniqueMember=%s)(memberUid=%s)))",
		ldap.EscapeFilter(group), userDN, userDN, ldap.EscapeFilter(username))

	if strings.Contains(group, "=") {
		if targetDN, perr := ldap.ParseDN(group); perr == nil && len(targetDN.RDNs) > 0 {
			if !baseDN.AncestorOfFold(targetDN) {
				return false, nil
			}
			searchBase = group
			scope = ldap.ScopeBaseObject
			filter = fmt.Sprintf("(|(member=%s)(uniqueMember=%s)(memberUid=%s))",
				userDN, userDN, ldap.EscapeFilter(username))
		}
	}

	req := ldap.NewSearchRequest(searchBase, scope, ldap.NeverDerefAliases, 1, int(ldapTimeout/time.Second), false,
		filter, []string{"dn"}, nil)
	res, err := conn.Search(req)
	// SizeLimit 设为 1 时若目录里存在多个同名组条目，服务端会返回 SizeLimitExceeded 并附带首条结果，仍属命中
	if err != nil && !ldap.IsErrorWithCode(err, ldap.LDAPResultSizeLimitExceeded) {
		return false, err
	}
	return res != nil && len(res.Entries) > 0, nil
}
