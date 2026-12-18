// Package pnsql 嵌入 PnWind 底座标准建表与初始数据 SQL，供 core/pnmigrate 按命名空间执行自动迁移或基线登记。
package pnsql

import (
	"embed"

	"github.com/pony5551/PnWind/core/pnmigrate"
)

// BaseFS 嵌入底座标准版本化 SQL（0001 建表与 0002 初始数据）。
//
//go:embed 0001_create_tables.sql 0002_seed_data.sql
var BaseFS embed.FS

// BaseSource 返回命名空间为 "pnwind" 的底座 SQL 迁移源。
func BaseSource() pnmigrate.Source {
	return pnmigrate.Source{
		Namespace: "pnwind",
		FS:        BaseFS,
		Dir:       ".",
	}
}
