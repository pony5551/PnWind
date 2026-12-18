package utils

import (
	"fmt"
	"regexp"

	"github.com/pony5551/PnWind/core/database"
)

// sqlIdentPattern 限制动态 SQL 标识符（表名/列名）仅允许标准下划线命名，最长 63 字节（PostgreSQL 标识符上限）。
var sqlIdentPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// QuoteIdent 校验并转义单个 SQL 表名或列名，防止动态标识符拼接引发 SQL 注入。
func QuoteIdent(ident string) (string, error) {
	if !sqlIdentPattern.MatchString(ident) {
		return "", fmt.Errorf("非法 SQL 标识符: %q", ident)
	}
	return database.QuoteIdentifier(ident), nil
}
