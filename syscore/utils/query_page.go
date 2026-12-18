package utils

import (
	"context"
	"errors"
	"maps"

	"github.com/jmoiron/sqlx"
)

const (
	defaultPageSize int64 = 20
	maxPageSize     int64 = 1000
)

// PageParams 是通用分页入参（与前端 currentPage / pageSize 约定对齐）。
type PageParams struct {
	CurrentPage int64 `json:"currentPage"`
	PageSize    int64 `json:"pageSize"`
}

// Normalize 规范化页码与每页条数，并返回对应的 SQL LIMIT 与 OFFSET。
func (p PageParams) Normalize() (page, size, offset int64) {
	page = p.CurrentPage
	if page < 1 {
		page = 1
	}
	size = p.PageSize
	if size <= 0 {
		size = defaultPageSize
	} else if size > maxPageSize {
		size = maxPageSize
	}
	offset = (page - 1) * size
	return page, size, offset
}

// PageResult 是泛型标准分页返回结构：List 始终为非 nil 切片，JSON 序列化不会出现 null。
type PageResult[T any] struct {
	List        []T   `json:"list"`
	Total       int64 `json:"total"`
	CurrentPage int64 `json:"currentPage"`
	PageSize    int64 `json:"pageSize"`
}

// QueryPage 执行标准两段式命名参数分页查询（先 COUNT，非零时再按 :limit / :offset 查页数据）：
//   - countSQL 示例："SELECT COUNT(*) FROM db_demo WHERE status = :status"
//   - listSQL  示例："SELECT id, name FROM db_demo WHERE status = :status ORDER BY id DESC LIMIT :limit OFFSET :offset"
//   - 内部复制 params 后注入 limit / offset，不修改调用方传入的 map；
//   - total == 0 时跳过列表查询直接返回空切片 []T{}，减少一次数据库往返。
func QueryPage[T any](
	ctx context.Context,
	db *sqlx.DB,
	countSQL string,
	listSQL string,
	params map[string]any,
	page PageParams,
) (*PageResult[T], error) {
	if db == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	curPage, pageSize, offset := page.Normalize()
	res := &PageResult[T]{
		List:        make([]T, 0),
		Total:       0,
		CurrentPage: curPage,
		PageSize:    pageSize,
	}

	argsMap := make(map[string]any, len(params)+2)
	maps.Copy(argsMap, params)

	total, err := NamedCount(ctx, db, countSQL, argsMap)
	if err != nil {
		return nil, err
	}
	res.Total = total
	if total == 0 {
		return res, nil
	}

	argsMap["limit"] = pageSize
	argsMap["offset"] = offset
	rows, err := db.NamedQueryContext(ctx, listSQL, argsMap)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var item T
		if err := rows.StructScan(&item); err != nil {
			return nil, err
		}
		res.List = append(res.List, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return res, nil
}
