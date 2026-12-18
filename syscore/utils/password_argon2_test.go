package utils

import (
	"sync"
	"testing"
)

func TestArgon2idHashAndDualTrackUpgrade(t *testing.T) {
	raw := "MyStrongPass2026!"
	digest := MD5x3(raw)

	// 1. 直接生成 Argon2id 并验证
	a2, err := HashPasswordArgon2id(raw)
	if err != nil {
		t.Fatalf("HashPasswordArgon2id 失败: %v", err)
	}
	if !IsArgon2idHash(a2) || !IsModernHash(a2) {
		t.Fatalf("生成的哈希格式不对: %s", a2)
	}
	ok, needUp, rejected := VerifyPasswordForMode(a2, raw, PwdModePlain)
	if !ok || needUp || rejected {
		t.Fatalf("Argon2id plain 校验失败: ok=%v needUp=%v rejected=%v", ok, needUp, rejected)
	}
	if okWrong, _, _ := VerifyPasswordForMode(a2, "WrongPass123!", PwdModePlain); okWrong {
		t.Fatal("错误明文不应通过 Argon2id 校验")
	}

	// 2. 已升级为 Argon2id 的账号必须拒绝 md5x3 降级登录
	okDowngrade, _, rejectedDowngrade := VerifyPasswordForMode(a2, digest, PwdModeLegacyMD5)
	if okDowngrade || !rejectedDowngrade {
		t.Fatalf("已升级账号应拒绝 md5x3 降级登录: ok=%v rejected=%v", okDowngrade, rejectedDowngrade)
	}

	// 3. 存量 bcrypt(md5³) 遇到 plain 模式应验证通过并要求原地升级为 Argon2id
	legacyBcrypt, err := HashPassword(digest)
	if err != nil {
		t.Fatalf("HashPassword 失败: %v", err)
	}
	okUp, needUpgrade, rejectedUp := VerifyPasswordForMode(legacyBcrypt, raw, PwdModePlain)
	if !okUp || !needUpgrade || rejectedUp {
		t.Fatalf("存量 bcrypt 遇到 plain 模式期望 ok=true needUpgrade=true，实际 ok=%v needUp=%v rejected=%v", okUp, needUpgrade, rejectedUp)
	}

	// 4. 存量 32 位 MD5 遇到 plain 模式应验证通过并要求原地升级
	okMD5, needUpMD5, rejMD5 := VerifyPasswordForMode(digest, raw, PwdModePlain)
	if !okMD5 || !needUpMD5 || rejMD5 {
		t.Fatalf("存量 32 位 MD5 遇到 plain 模式期望 ok=true needUpgrade=true，实际 ok=%v needUp=%v rejected=%v", okMD5, needUpMD5, rejMD5)
	}

	// 5. 关闭 AllowLegacyMD5 后，存量 bcrypt 拒绝 md5x3 模式但仍允许 plain 模式升级
	SetAllowLegacyMD5(false)
	t.Cleanup(func() { SetAllowLegacyMD5(true) })
	okOff, _, rejOff := VerifyPasswordForMode(legacyBcrypt, digest, PwdModeLegacyMD5)
	if okOff || !rejOff {
		t.Fatalf("关闭 AllowLegacyMD5 后应拒绝 md5x3 登录: ok=%v rejected=%v", okOff, rejOff)
	}
	okPlainStill, needUpStill, rejStill := VerifyPasswordForMode(legacyBcrypt, raw, PwdModePlain)
	if !okPlainStill || !needUpStill || rejStill {
		t.Fatalf("关闭 AllowLegacyMD5 后 plain 模式仍应允许平滑升级: ok=%v needUp=%v rejected=%v", okPlainStill, needUpStill, rejStill)
	}
}

func TestValidatePasswordInput(t *testing.T) {
	if err := ValidatePasswordInput("Abcd1234", PwdModePlain); err != nil {
		t.Fatalf("合法明文口令不应报错: %v", err)
	}
	if err := ValidatePasswordInput("short1", PwdModePlain); err == nil {
		t.Fatal("不足 8 位明文口令应被拒绝")
	}
	if err := ValidatePasswordInput("12345678", PwdModePlain); err == nil {
		t.Fatal("纯数字弱口令应被拒绝")
	}
	if err := ValidatePasswordInput("105dad91250a07b716d6a714a3e676b8", PwdModeLegacyMD5); err != nil {
		t.Fatalf("合法 32 位十六进制 MD5 不应报错: %v", err)
	}
	if err := ValidatePasswordInput("not-a-32-char-md5", PwdModeLegacyMD5); err == nil {
		t.Fatal("非 32 位十六进制串在 md5x3 模式下应被拒绝")
	}
}

func TestArgon2ConcurrencyGuard(t *testing.T) {
	orig := Argon2MaxConcurrent()
	t.Cleanup(func() { SetArgon2MaxConcurrent(orig) })

	if orig < argon2MinConcurrent || orig > argon2MaxConcurrent {
		t.Fatalf("默认 Argon2id 并发护栏应位于 [%d, %d]，实际 %d", argon2MinConcurrent, argon2MaxConcurrent, orig)
	}
	SetArgon2MaxConcurrent(2)
	if got := Argon2MaxConcurrent(); got != 2 {
		t.Fatalf("SetArgon2MaxConcurrent(2) 未生效，实际 %d", got)
	}

	hash, err := HashPasswordArgon2id("GuardTest!2026")
	if err != nil {
		t.Fatalf("HashPasswordArgon2id 失败: %v", err)
	}
	// 并发校验并穿插动态调整并发上限，配合 -race 验证无死锁、无竞态且结果恒正确
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		idx := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			if idx == 3 {
				SetArgon2MaxConcurrent(3)
			}
			ok, _, rej := VerifyPasswordForMode(hash, "GuardTest!2026", PwdModePlain)
			if !ok || rej {
				t.Errorf("并发 Argon2id 校验应通过，实际 ok=%v rej=%v", ok, rej)
			}
		}()
	}
	wg.Wait()

	SetArgon2MaxConcurrent(0)
	if got := Argon2MaxConcurrent(); got != defaultArgon2MaxConcurrent() {
		t.Fatalf("SetArgon2MaxConcurrent(0) 未恢复默认并发上限，实际 %d", got)
	}
}
