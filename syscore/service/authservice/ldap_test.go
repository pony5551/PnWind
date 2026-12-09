// 文件职责：验证 LDAP 组匹配（memberOf）严格校验 BaseDN 子树归属，防止多 OU 目录下跨 OU 同名组越权匹配（REQ-08）。
package authservice

import "testing"

// TestLdapMatchMemberOfBaseDNScope 验证 REQ-08 验收条件：
// memberOf 仅当组 DN 确实归属 BaseDN 之下时才匹配 cn 或完整 DN，跨 OU 同名组必须被拒绝。
func TestLdapMatchMemberOfBaseDNScope(t *testing.T) {
	const baseDN = "ou=prod,dc=example,dc=com"

	cases := []struct {
		name     string
		memberOf []string
		baseDN   string
		group    string
		want     bool
	}{
		{
			name:     "same_cn_under_base_dn",
			memberOf: []string{"cn=admins,ou=groups,ou=prod,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "admins",
			want:     true,
		},
		{
			name:     "same_cn_case_insensitive_under_base_dn",
			memberOf: []string{"CN=Admins,OU=Groups,OU=PROD,DC=EXAMPLE,DC=COM"},
			baseDN:   baseDN,
			group:    "admins",
			want:     true,
		},
		{
			name:     "cross_ou_same_cn_rejected",
			memberOf: []string{"cn=admins,ou=sandbox,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "admins",
			want:     false,
		},
		{
			name:     "sibling_ou_prefix_trick_rejected",
			memberOf: []string{"cn=admins,ou=prod2,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "admins",
			want:     false,
		},
		{
			name:     "full_dn_match_under_base_dn",
			memberOf: []string{"cn=admins,ou=teamA,ou=prod,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "cn=admins,ou=teamA,ou=prod,dc=example,dc=com",
			want:     true,
		},
		{
			name:     "full_dn_different_sub_ou_rejected",
			memberOf: []string{"cn=admins,ou=teamB,ou=prod,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "cn=admins,ou=teamA,ou=prod,dc=example,dc=com",
			want:     false,
		},
		{
			name:     "full_dn_outside_base_dn_rejected",
			memberOf: []string{"cn=admins,ou=sandbox,dc=example,dc=com"},
			baseDN:   baseDN,
			group:    "cn=admins,ou=sandbox,dc=example,dc=com",
			want:     false,
		},
		{
			name:     "invalid_base_dn_rejected",
			memberOf: []string{"cn=admins,ou=prod,dc=example,dc=com"},
			baseDN:   "not-a-valid-dn",
			group:    "admins",
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ldapMatchMemberOf(tc.memberOf, tc.baseDN, tc.group); got != tc.want {
				t.Fatalf("ldapMatchMemberOf(%v, %q, %q) = %v，期望 %v", tc.memberOf, tc.baseDN, tc.group, got, tc.want)
			}
		})
	}
}

// TestLdapConfigCheckBaseDNValidation 验证 LdapConfig.check 校验 BaseDN 语法合法性。
func TestLdapConfigCheckBaseDNValidation(t *testing.T) {
	valid := LdapConfig{
		Enabled:    true,
		Server:     "ldap.example.com",
		Port:       636,
		UseTLS:     true,
		BindDN:     "cn=svc,dc=example,dc=com",
		BindPass:   "pass",
		BaseDN:     "ou=prod,dc=example,dc=com",
		UserFilter: "(uid=%s)",
	}
	if err := valid.check(); err != nil {
		t.Fatalf("合法 LDAP 配置不应报错: %v", err)
	}
	invalid := valid
	invalid.BaseDN = "invalid-dn-without-equals"
	if err := invalid.check(); err == nil {
		t.Fatal("非法 BaseDN 应当被 check() 拒绝")
	}
}
