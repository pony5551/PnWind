// 文件职责：管理员 TOTP 密钥（db_sys_admin.totp_secret）应用层 AES-256-GCM 信封加解密，
// 支持可选配置 DataEncKey / PNWIND_DATA_ENC_KEY，并与存量明文 base32 密钥完全向下兼容。
//
// 密文格式：
//   - "enc:v1:" + base64.StdEncoding(12字节随机Nonce || AES-256-GCM密文含16字节认证标签)
//   - AAD 强制绑定 "pnwind:totp:v1:" + userID，防止数据库密文被跨账号挪用替换；
//   - 未配置 DataEncKey 时保持零配置明文兼容；配置后新开启的 TOTP 均自动加密落库，读取时按前缀自动识别解密或透传存量明文。
package authservice

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync/atomic"
)

const (
	totpEncPrefix = "enc:v1:"
	totpAADPrefix = "pnwind:totp:v1:"
)

// dataEncKey 全局应用层敏感字段加密主密钥（32 字节 AES-256），未设置时为 nil（兼容存量明文模式）。
var dataEncKey atomic.Pointer[[32]byte]

// SetDataEncKey 设置 TOTP 等应用层敏感字段的 AES-256-GCM 主密钥：
//   - 空串：关闭加密（兼容未配置密钥的轻量单机部署）；
//   - 64 位十六进制串：直接解码为 32 字节密钥；
//   - 标准 Base64 编码的 32 字节密钥：直接解码为 32 字节密钥；
//   - 其余长度 >= 32 字节的高熵字符串：经 SHA-256 派生为确定性 32 字节密钥；
//   - 长度不足 32 字节且非 32 字节 Base64：拒绝并返回错误（防弱密钥）。
func SetDataEncKey(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		dataEncKey.Store(nil)
		return nil
	}
	var key [32]byte
	if len(raw) == 64 {
		if b, err := hex.DecodeString(raw); err == nil && len(b) == 32 {
			copy(key[:], b)
			dataEncKey.Store(&key)
			return nil
		}
	}
	if b, err := base64.StdEncoding.DecodeString(raw); err == nil && len(b) == 32 {
		copy(key[:], b)
		dataEncKey.Store(&key)
		return nil
	}
	if len(raw) < 32 {
		return errors.New("DataEncKey（或环境变量 PNWIND_DATA_ENC_KEY）长度不足 32 字节（支持 64 位 hex、32 字节 Base64 或 >=32 字节密钥串）")
	}
	sum := sha256.Sum256([]byte(raw))
	copy(key[:], sum[:])
	dataEncKey.Store(&key)
	return nil
}

// HasDataEncKey 返回当前是否已启用应用层数据加密主密钥。
func HasDataEncKey() bool {
	return dataEncKey.Load() != nil
}

// EncryptTotpSecret 将明文 base32 TOTP 密钥按当前主密钥加密为 "enc:v1:..." 密文并绑定 userID 作为 AAD。
// 若未配置 DataEncKey，原样返回明文以保持零配置向下兼容；空串或已加密串原样返回。
func EncryptTotpSecret(userID, plain string) (string, error) {
	if plain == "" || strings.HasPrefix(plain, totpEncPrefix) {
		return plain, nil
	}
	key := dataEncKey.Load()
	if key == nil {
		return plain, nil
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("初始化 TOTP AES 密码器失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("初始化 TOTP GCM 失败: %w", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成 TOTP 加密随机 Nonce 失败: %w", err)
	}
	aad := []byte(totpAADPrefix + userID)
	sealed := gcm.Seal(nonce, nonce, []byte(plain), aad)
	return totpEncPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptTotpSecret 解密库中存储的 TOTP 密钥：
//   - 无 "enc:v1:" 前缀：按存量明文 base32 密钥原样返回（零停机向下兼容）；
//   - 带 "enc:v1:" 前缀：使用当前 DataEncKey 与 userID 绑定 AAD 做 AES-256-GCM 认证解密。
func DecryptTotpSecret(userID, stored string) (string, error) {
	if stored == "" || !strings.HasPrefix(stored, totpEncPrefix) {
		return stored, nil
	}
	key := dataEncKey.Load()
	if key == nil {
		return "", errors.New("库中存在加密的 TOTP 密钥，但未配置 DataEncKey（PNWIND_DATA_ENC_KEY）")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(stored, totpEncPrefix))
	if err != nil {
		return "", fmt.Errorf("解析 TOTP 密文 Base64 失败: %w", err)
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", fmt.Errorf("初始化 TOTP AES 密码器失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("初始化 TOTP GCM 失败: %w", err)
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize+gcm.Overhead() {
		return "", errors.New("TOTP 密文长度非法")
	}
	aad := []byte(totpAADPrefix + userID)
	plain, err := gcm.Open(nil, raw[:nonceSize], raw[nonceSize:], aad)
	if err != nil {
		return "", fmt.Errorf("解密或校验 TOTP 密文失败: %w", err)
	}
	return string(plain), nil
}
