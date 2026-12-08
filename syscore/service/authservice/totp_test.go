// 文件职责：测试两步验证（TOTP）签发方配置（TotpIssuer）、扫码地址生成、防重放与失败锁定逻辑。
package authservice

import (
	"testing"
	"time"

	"github.com/pony5551/PnWind/syscore/utils"
)

// TestTotpURLAndCheck 验证 TotpIssuer 默认值与可覆盖行为、验证码通过、同时间步防重放与连错锁定。
func TestTotpURLAndCheck(t *testing.T) {
	savedIssuer := TotpIssuer
	defer func() { TotpIssuer = savedIssuer }()

	secret := NewTotpSecret()
	if len(secret) != 32 {
		t.Fatalf("NewTotpSecret 期望 32 位 base32，实际 %d", len(secret))
	}
	if got := TotpURL("admin", secret); got != "otpauth://totp/PnWind:admin?secret="+secret+"&issuer=PnWind" {
		t.Fatalf("默认 TotpURL 不符: %q", got)
	}
	TotpIssuer = "CustomApp"
	if got := TotpURL("a@b.com", secret); got != "otpauth://totp/CustomApp:a@b.com?secret="+secret+"&issuer=CustomApp" {
		t.Fatalf("自定义 TotpIssuer 后 TotpURL 不符: %q", got)
	}

	key, err := totpEncoding.DecodeString(secret)
	if err != nil {
		t.Fatalf("DecodeString 失败: %v", err)
	}
	uid := "totp-unit-test-user"
	code := totpCode(key, uint64(time.Now().Unix()/totpStep))

	if rc := TotpCheck(uid, secret, code); rc != 0 {
		t.Fatalf("合法验证码应通过，got %d", rc)
	}
	// 同一步码重放必须拒绝
	if rc := TotpCheck(uid, secret, code); rc != utils.Resp_code_loginFail10037 {
		t.Fatalf("重放同一步验证码应返回 %d，got %d", utils.Resp_code_loginFail10037, rc)
	}
	// 累计错满 totpFailMax 次（上面重放已记 1 次）触发锁定
	for i := 0; i < totpFailMax-2; i++ {
		if rc := TotpCheck(uid, secret, "000000"); rc != utils.Resp_code_loginFail10037 {
			t.Fatalf("第 %d 次错误期望 %d，got %d", i+2, utils.Resp_code_loginFail10037, rc)
		}
	}
	if rc := TotpCheck(uid, secret, "000000"); rc != utils.Resp_code_loginFail10039 {
		t.Fatalf("达到错误上限应返回锁定码 %d，got %d", utils.Resp_code_loginFail10039, rc)
	}
}
