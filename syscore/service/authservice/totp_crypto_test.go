package authservice

import (
	"encoding/base64"
	"encoding/hex"
	"strings"
	"testing"
	"time"
)

func TestTotpEnvelopeEncryptionAndCompat(t *testing.T) {
	t.Cleanup(func() { _ = SetDataEncKey("") })

	secret := NewTotpSecret()

	// 1. 未配置主密钥时零配置明文兼容
	if err := SetDataEncKey(""); err != nil {
		t.Fatalf("清空主密钥不应报错: %v", err)
	}
	if HasDataEncKey() {
		t.Fatal("清空主密钥后 HasDataEncKey 应为 false")
	}
	plainOut, err := EncryptTotpSecret("u1", secret)
	if err != nil || plainOut != secret {
		t.Fatalf("未配置主密钥应原样返回明文: got=%q err=%v", plainOut, err)
	}

	// 2. 短密钥拒绝
	if err := SetDataEncKey("too-short-key"); err == nil {
		t.Fatal("短于 32 字节的弱密钥应当被拒绝")
	}

	// 3. 支持 64 位 hex / 32B base64 / >=32B 密钥串
	hexKey := hex.EncodeToString([]byte("0123456789abcdef0123456789abcdef"))
	b64Key := base64.StdEncoding.EncodeToString([]byte("fedcba9876543210fedcba9876543210"))
	for _, k := range []string{hexKey, b64Key, "arbitrary-high-entropy-passphrase-over-32-bytes"} {
		if err := SetDataEncKey(k); err != nil {
			t.Fatalf("合法密钥 %q 配置失败: %v", k, err)
		}
		enc, err := EncryptTotpSecret("u1", secret)
		if err != nil {
			t.Fatalf("加密 TOTP 失败: %v", err)
		}
		if !strings.HasPrefix(enc, totpEncPrefix) || enc == secret {
			t.Fatalf("加密后应带 %s 前缀且不等于明文: %q", totpEncPrefix, enc)
		}
		if len(enc) > 255 {
			t.Fatalf("密文长度 %d 超过 varchar(255) 上限", len(enc))
		}
		dec, err := DecryptTotpSecret("u1", enc)
		if err != nil || dec != secret {
			t.Fatalf("正确账号解密应还原原密钥: dec=%q want=%q err=%v", dec, secret, err)
		}
		// 跨账号 AAD 防挪用校验
		if _, err := DecryptTotpSecret("u2", enc); err == nil {
			t.Fatal("使用不同 userID 解密必须被 AAD 认证拒绝")
		}
		// 存量无前缀明文向下兼容
		legacy, err := DecryptTotpSecret("u1", secret)
		if err != nil || legacy != secret {
			t.Fatalf("存量明文密钥应兼容直出: got=%q err=%v", legacy, err)
		}

		// 端到端通过 TotpCheck 校验密文密钥（AAD 须与目标账号 uid 一致）
		rawKey, _ := totpEncoding.DecodeString(secret)
		curStep := uint64(time.Now().Unix() / totpStep)
		code := totpCode(rawKey, curStep)
		uid := "totp_enc_user_" + k[:6]
		encForUID, err := EncryptTotpSecret(uid, secret)
		if err != nil {
			t.Fatalf("为账号 %s 加密 TOTP 失败: %v", uid, err)
		}
		TotpReset(uid)
		if rc := TotpCheck(uid, encForUID, code); rc != 0 {
			t.Fatalf("TotpCheck 使用加密密钥验码应返回 0，实际 %d", rc)
		}
		// 跨账号密文复用须被拒绝
		if rc := TotpCheck("other_"+uid, encForUID, code); rc == 0 {
			t.Fatal("TotpCheck 使用他人账号密文验码不应成功")
		}
		TotpReset(uid)
		TotpReset("other_" + uid)
	}

	// 4. 有密文但未配置密钥时显式报错
	encOnly, err := EncryptTotpSecret("u1", secret)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	_ = SetDataEncKey("")
	if _, err := DecryptTotpSecret("u1", encOnly); err == nil {
		t.Fatal("未配置主密钥时解密 enc:v1: 密文应返回明确错误")
	}
}
