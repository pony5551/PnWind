// 文件职责：测试两步验证（TOTP）签发方配置（TotpIssuer）、扫码地址生成、防重放、失败锁定与状态重置（TotpReset）逻辑。
package authservice

import (
	"sync"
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
	TotpReset(uid)
	t.Cleanup(func() { TotpReset(uid) })
	code := totpCode(key, uint64(time.Now().Unix()/totpStep))

	if rc := TotpCheck(uid, secret, code); rc != 0 {
		t.Fatalf("合法验证码应通过，got %d", rc)
	}
	// 同一步码重放必须拒绝
	if rc := TotpCheck(uid, secret, code); rc != utils.Resp_code_loginFail10037 {
		t.Fatalf("重放同一步验证码应返回 %d，got %d", utils.Resp_code_loginFail10037, rc)
	}
	// 构造确定性错误码，避免极小概率与当前时间窗合法码碰撞
	wrongCode := "000000"
	if _, matched := totpMatch(secret, wrongCode, time.Now()); matched {
		wrongCode = "999999"
	}
	// 累计错满 totpFailMax 次（上面重放已记 1 次）触发锁定
	for i := 0; i < totpFailMax-2; i++ {
		if rc := TotpCheck(uid, secret, wrongCode); rc != utils.Resp_code_loginFail10037 {
			t.Fatalf("第 %d 次错误期望 %d，got %d", i+2, utils.Resp_code_loginFail10037, rc)
		}
	}
	if rc := TotpCheck(uid, secret, wrongCode); rc != utils.Resp_code_loginFail10039 {
		t.Fatalf("达到错误上限应返回锁定码 %d，got %d", utils.Resp_code_loginFail10039, rc)
	}
}

// TestTotpReset 验证 TotpReset 可立即解除连错 5 次后的锁定态与同时间步防重放记录，空账号调用安全无副作用，且并发安全。
func TestTotpReset(t *testing.T) {
	oldSecret := NewTotpSecret()
	oldKey, err := totpEncoding.DecodeString(oldSecret)
	if err != nil {
		t.Fatalf("DecodeString 失败: %v", err)
	}

	uid := "totp-reset-unit-test-user"
	t.Cleanup(func() { TotpReset(uid) })

	// 构造确定性错误码，避免极小概率与当前时间窗内合法验证码撞值导致偶发抖动
	wrongCode := "000000"
	if _, matched := totpMatch(oldSecret, wrongCode, time.Now()); matched {
		wrongCode = "999999"
	}

	// 1. 连续输错 5 次触发 -10039 锁定
	for i := 0; i < totpFailMax-1; i++ {
		if rc := TotpCheck(uid, oldSecret, wrongCode); rc != utils.Resp_code_loginFail10037 {
			t.Fatalf("第 %d 次错误期望 %d，got %d", i+1, utils.Resp_code_loginFail10037, rc)
		}
	}
	if rc := TotpCheck(uid, oldSecret, wrongCode); rc != utils.Resp_code_loginFail10039 {
		t.Fatalf("第 %d 次错误应触发锁定 %d，got %d", totpFailMax, utils.Resp_code_loginFail10039, rc)
	}

	// 锁定期间即使输入正确验证码也不放行
	oldCode := totpCode(oldKey, uint64(time.Now().Unix()/totpStep))
	if rc := TotpCheck(uid, oldSecret, oldCode); rc != utils.Resp_code_loginFail10039 {
		t.Fatalf("锁定期间即使码正确也应返回 %d，got %d", utils.Resp_code_loginFail10039, rc)
	}

	// 2. 空字符串调用不得 panic，也不应误解锁其他账号
	TotpReset("")
	if rc := TotpCheck(uid, oldSecret, oldCode); rc != utils.Resp_code_loginFail10039 {
		t.Fatalf("TotpReset(\"\") 不应影响已有账号锁定态，期望 %d，got %d", utils.Resp_code_loginFail10039, rc)
	}

	// 3. 调用 TotpReset(uid) 后立即解除锁定，新密钥当前有效验证码可通过
	TotpReset(uid)
	newSecret := NewTotpSecret()
	newKey, err := totpEncoding.DecodeString(newSecret)
	if err != nil {
		t.Fatalf("DecodeString 新密钥失败: %v", err)
	}
	newCode := totpCode(newKey, uint64(time.Now().Unix()/totpStep))
	if rc := TotpCheck(uid, newSecret, newCode); rc != 0 {
		t.Fatalf("TotpReset 后使用新密钥合法验证码应通过，got %d", rc)
	}

	// 4. 刚通过的同一步已被记录防重放；再次 TotpReset 后连同 lastStep 一并清除，可立即重新绑定并验证
	if rc := TotpCheck(uid, newSecret, newCode); rc != utils.Resp_code_loginFail10037 {
		t.Fatalf("未重置时同一步重放应返回 %d，got %d", utils.Resp_code_loginFail10037, rc)
	}
	TotpReset(uid)
	if rc := TotpCheck(uid, newSecret, newCode); rc != 0 {
		t.Fatalf("TotpReset 清除 lastStep 后同时间步应可重新验证，got %d", rc)
	}

	// 5. 并发竞态检查（配合 go test -race）
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if (idx+j)%2 == 0 {
					TotpCheck(uid, newSecret, "000000")
				} else {
					TotpReset(uid)
				}
			}
		}(i)
	}
	wg.Wait()
}
