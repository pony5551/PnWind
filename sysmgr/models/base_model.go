package models

const (
	DefaultPageSize int64 = 20
	MaxPageSize     int64 = 1000   // 与种子数据 web.pageSizeOptions 最大档 1000 一致，防止单请求拉取全表导致 OOM
	MaxCurrentPage  int64 = 100000 // 页码上限，杜绝偏移量乘法溢出
)

// DataIdForm 通用单 ID 参数（用于需要单条记录 ID 的操作，如查询详情）
type DataIdForm struct {
	Id int64 `db:"id" json:"id" validate:"required,gt=0" label:"id"`
}

// DataIdsForm 通用批量 ID 参数（用于批量删除等操作，单次最多 1000 条，与最大分页 MaxPageSize 对齐）
type DataIdsForm struct {
	Ids []int64 `db:"ids" json:"ids" validate:"required,min=1,max=1000,dive,gt=0" label:"ids"`
}

// PageParams 分页请求基础参数，可嵌入到各功能的 SearchParams 中
//
//	type XxxSearchParams struct {
//	    Name string `json:"name" default:""`
//	    models.PageParams
//	}
type PageParams struct {
	// PageSize 允许客户端传入较大值（如基础设置页传 5000），统一在服务层经 NormalizePage 软截断至 MaxPageSize=1000 防 OOM
	PageSize    int64 `json:"pageSize"    default:"20" validate:"gte=0"            label:"每页条数"`
	CurrentPage int64 `json:"currentPage" default:"1"  validate:"gte=0,lte=100000" label:"当前页码"`
}

// Normalize 规范化分页参数并返回安全的 LIMIT 与 OFFSET。
// 同时回写规范化后的 PageSize 与 CurrentPage，供响应体原样返回。
func (p *PageParams) Normalize(defSize int64) (limit, offset int64) {
	limit, offset, p.PageSize, p.CurrentPage = NormalizePage(p.PageSize, p.CurrentPage, defSize)
	return limit, offset
}

// NormalizePage 统一分页边界收口：保证 pageSize 在 [1, MaxPageSize]、currentPage 在 [1, MaxCurrentPage]，
// 返回安全不会溢出的 (limit, offset, normPageSize, normCurrentPage)。
func NormalizePage(pageSize, currentPage, defSize int64) (limit, offset, normSize, normPage int64) {
	if defSize <= 0 {
		defSize = DefaultPageSize
	}
	if pageSize <= 0 {
		pageSize = defSize
	}
	if pageSize > MaxPageSize {
		pageSize = MaxPageSize
	}
	if currentPage <= 0 {
		currentPage = 1
	}
	if currentPage > MaxCurrentPage {
		currentPage = MaxCurrentPage
	}
	return pageSize, (currentPage - 1) * pageSize, pageSize, currentPage
}

// PageData 分页响应基础结构，可嵌入到各功能的 ListData 中
//
//	type XxxListData struct {
//	    List []XxxListItem `json:"list"`
//	    models.PageData
//	}
type PageData struct {
	Total       int64 `json:"total"`
	PageSize    int64 `json:"pageSize"`
	CurrentPage int64 `json:"currentPage"`
}
