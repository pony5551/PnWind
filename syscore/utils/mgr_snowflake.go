package utils

import (
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"

	"github.com/pony5551/PnWind/core"
)

// GenerateSnowFlakeId 生成雪花 ID + 6 位密码学随机数字后缀。
func GenerateSnowFlakeId() (string, error) {
	if core.GConfig == nil || core.GConfig.IdGen == nil {
		return "", errors.New("雪花 ID 生成器尚未初始化")
	}
	var nMin int64 = 100000
	var nMax int64 = 999999
	nRandInt, err := rand.Int(rand.Reader, big.NewInt(nMax-nMin+1))
	if err != nil {
		return "", fmt.Errorf("生成随机数失败: %w", err)
	}
	nRandInt64 := nRandInt.Int64() + nMin
	sRandNum := fmt.Sprintf("%d", nRandInt64)

	// Generate a snowflake ID.
	id, err := core.GConfig.IdGen.Generate()
	if err != nil {
		return "", err
	}
	idStr := fmt.Sprintf("%d%s", id, sRandNum)
	return idStr, nil
}
