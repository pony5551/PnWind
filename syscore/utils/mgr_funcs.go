package utils

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pnlibs"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/models"

	"github.com/go-playground/validator/v10"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 预编译常用格式校验正则，避免高频调用场景重复解析编译正则表达式。
var (
	decPattern1   = regexp.MustCompile(`^[\+-]?\d*\.\d+$`)
	decPattern2   = regexp.MustCompile(`^[\+-]?\d+\.\d*$`)
	intPattern    = regexp.MustCompile(`^[\+-]?\d+$`)
	emailPattern  = regexp.MustCompile(`^[0-9a-z][_.0-9a-z-]{0,31}@([0-9a-z][0-9a-z-]{0,30}[0-9a-z]\.){1,4}[a-z]{2,4}$`)
	mobilePattern = regexp.MustCompile(`^1[3456789]\d{9}$`)
	telPattern    = regexp.MustCompile(`^(0[0-9]{2,3}\-)?([2-9][0-9]{6,7})$`)
)

const (
	Color_Red       = uint8(iota + 91)
	Color_Green     //	绿
	Color_Yellow    //	黄
	Color_Blue      // 	蓝
	Color_Magenta   //	洋红
	Color_LightBlue //浅蓝
	Color_Grey      //灰色
	Color_Black     //黑色
	Color_11
	Color_Black_BG_Grey
	Color_Black_BG_Red
	Color_Black_BG_Green
	Color_Black_BG_Yellow
	Color_Black_BG_Blue
	Color_Black_BG_Magenta
	Color_Black_BG_LightBlue
)

func ColorLog(s string, color uint8) string {
	return fmt.Sprintf("\x1b[%dm%s\x1b[0m", color, s)
}

func IsNumber(s string) bool {
	// 去除首尾空格
	s = strings.TrimSpace(s)
	for i := 0; i < len(s); i++ {
		// 存在 e 或 E, 判断是否为科学计数法
		if s[i] == 'e' || s[i] == 'E' {
			return IsSciNum(s[:i], s[i+1:])
		}
	}
	// 否则判断是否为整数或小数
	return IsInt(s) || IsDec(s)
}

// 是否为科学计数法
func IsSciNum(num1, num2 string) bool {
	// e 前后字符串长度为0 是错误的
	if len(num1) == 0 || len(num2) == 0 {
		return false
	}
	// e 后面必须是整数，前面可以是整数或小数  4  +
	return (IsInt(num1) || IsDec(num1)) && IsInt(num2)
}

// 判断是否为小数
func IsDec(s string) bool {
	// eg: 11.15, -0.15, +10.15, 3., .15,
	// err: +. 0..
	return decPattern1.MatchString(s) || decPattern2.MatchString(s)
}

// 判断是否为整数
func IsInt(s string) bool {
	return intPattern.MatchString(s)
}

func IsPositiveNumber(v any, _ any) bool {
	if v == nil {
		return false
	}

	switch val := v.(type) {
	case []uint:
		for _, vv := range val {
			if !IsPositiveNumber(vv, nil) {
				return false
			}
		}
		return true
	case []int:
		for _, vv := range val {
			if !IsPositiveNumber(vv, nil) {
				return false
			}
		}
		return true
	case int:
		return val > 0
	case int16:
		return val > 0
	case int32:
		return val > 0
	case int64:
		return val > 0
	case uint:
		return val > 0
	case uint16:
		return val > 0
	case uint32:
		return val > 0
	case uint64:
		return val > 0
	case float32:
		return val > 0
	case float64:
		return val > 0
	default:
		return false
	}
}

func IsSlice(v any) bool {
	if v == nil {
		return false
	}
	return reflect.TypeOf(v).Kind() == reflect.Slice
}

func GetInterfaceToString(value any) string {
	// interface 转 string
	if value == nil {
		return ""
	}

	switch v := value.(type) {
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(v), 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case uint:
		return strconv.Itoa(int(v))
	case int8:
		return strconv.Itoa(int(v))
	case uint8:
		return strconv.Itoa(int(v))
	case int16:
		return strconv.Itoa(int(v))
	case uint16:
		return strconv.Itoa(int(v))
	case int32:
		return strconv.Itoa(int(v))
	case uint32:
		return strconv.Itoa(int(v))
	case int64:
		return strconv.FormatInt(v, 10)
	case uint64:
		return strconv.FormatUint(v, 10)
	case string:
		return v
	case []byte:
		return string(v)
	default:
		newValue, _ := json.Marshal(v)
		return string(newValue)
	}
}

// GMin 返回两个可排序值中的较小者（等价于内置 min，保留函数名以兼容旧调用方）。
func GMin[T cmp.Ordered](x, y T) T {
	return min(x, y)
}

// email verify
func VerifyEmailFormat(email string) bool {
	return emailPattern.MatchString(email)
}

// mobile verify
func VerifyMobileFormat(mobileNum string) bool {
	return mobilePattern.MatchString(mobileNum)
}

// telcom verify
func VerifyTelFormat(telNum string) bool {
	return telPattern.MatchString(telNum)
}

func IArrToString(arr any, tag string) string {
	if arr == nil {
		return ""
	}
	LArr, ok := arr.([]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(LArr))
	for _, i := range LArr { // 遍历数组中所有字符串元素拼成 string
		s, ok := i.(string)
		if !ok {
			continue
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, tag)
}

func IArrToSArr(arr []any) []string {
	result := make([]string, 0, len(arr))
	for _, i := range arr { // 遍历数组中所有字符串元素追加成 []string
		s, ok := i.(string)
		if !ok {
			continue
		}
		result = append(result, s)
	}
	return result
}

func CheckIsNumberArray(params map[string]any, tag string) bool {
	if params == nil {
		return false
	}
	v, ok := params[tag]
	if !ok || v == nil {
		return false
	}
	ids, ok := v.([]any)
	if !ok || len(ids) < 1 || ids[0] == nil {
		return false
	}
	idKind := reflect.TypeOf(ids[0]).Kind()
	switch idKind {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return true
	}
	return false
}

func CheckIsStringArray(params map[string]any, tag string) bool {
	if params == nil {
		return false
	}
	v, ok := params[tag]
	if !ok || v == nil {
		return false
	}
	ids, ok := v.([]any)
	if !ok || len(ids) < 1 || ids[0] == nil {
		return false
	}
	return reflect.TypeOf(ids[0]).Kind() == reflect.String
}

func CheckIsMapArray(params any) bool {
	if params == nil {
		return false
	}
	ids, ok := params.([]any)
	if !ok || len(ids) < 1 || ids[0] == nil {
		return false
	}
	return reflect.TypeOf(ids[0]).Kind() == reflect.Map
}

func IdsSliceToStr(ids any) string {
	LIds, ok := ids.([]any)
	if !ok || len(LIds) == 0 {
		return ""
	}
	idArr := make([]string, 0, len(LIds))
	for _, v := range LIds {
		if f, ok := v.(float64); ok {
			idArr = append(idArr, strconv.FormatInt(int64(f), 10))
		}
	}
	return strings.Join(idArr, ",")
}

// IdsSliceToStrV2 将切片拼成逗号分隔的单引号字符串列表。
// Deprecated: 请改用参数化数组 WHERE col = ANY($1) 配合 database.Array(ids)，避免手拼 IN 子句。
// 为防误用引发注入，所有元素均已使用 PostgreSQL database.QuoteLiteral 转义。
func IdsSliceToStrV2[T int64 | string](ids []T) string {
	if len(ids) == 0 {
		return ""
	}
	parts := make([]string, 0, len(ids))
	for _, v := range ids {
		parts = append(parts, database.QuoteLiteral(fmt.Sprintf("%v", v)))
	}
	return strings.Join(parts, ",")
}

func IdsSliceToStrV3(ids any) []string {
	LIds, ok := ids.([]any)
	if !ok || len(LIds) == 0 {
		return []string{}
	}
	idArr := make([]string, 0, len(LIds))
	for _, v := range LIds {
		if f, ok := v.(float64); ok {
			idArr = append(idArr, strconv.FormatInt(int64(f), 10))
		}
	}
	return idArr
}

// CodesSliceToStr 将字符串切片拼成逗号分隔的 PostgreSQL 安全字面量列表。
// Deprecated: 请改用参数化数组 WHERE code = ANY($1) 配合 database.Array(codes)。
func CodesSliceToStr(ids any) string {
	LIds, ok := ids.([]any)
	if !ok || len(LIds) == 0 {
		return ""
	}
	idArr := make([]string, 0, len(LIds))
	for _, v := range LIds {
		if s, ok := v.(string); ok {
			idArr = append(idArr, database.QuoteLiteral(s))
		}
	}
	if len(idArr) < 1 {
		return ""
	}
	return strings.Join(idArr, ",")
}

// sysConfigLoad 仅在更新内存缓存 objs 时加锁（不持锁执行数据库 I/O），配合单调递增序号避免旧快照覆盖新快照。
var (
	sysConfigLoad       sync.Mutex
	sysConfigLoadSeq    atomic.Uint64
	sysConfigAppliedSeq uint64
)

const sysConfigQueryTimeout = 15 * time.Second

// LoadSysConfig 把参数表 db_sys_config 读进 objs（系统参数缓存）：键是 "分组.参数名"，值是参数值。
// 先在无锁状态下把整张表读完再加锁刷新 objs：中途出错时 objs 保持原样；避免慢查询拖住所有并发调用方。
func LoadSysConfig(db database.Querier, objs *pnlibs.PnObjects[string, string]) error {
	if db == nil || objs == nil {
		return errors.New("加载系统参数失败: 参数为空")
	}
	seq := sysConfigLoadSeq.Add(1)
	confs := map[string]string{}
	if err := GetSysConfig(db, confs); err != nil {
		return err
	}

	sysConfigLoad.Lock()
	// 已有更新的加载快照落盘，丢弃本次较旧的结果
	if seq < sysConfigAppliedSeq {
		sysConfigLoad.Unlock()
		return nil
	}
	for k, v := range confs {
		objs.Store(k, v)
	}
	// 表里已经没有的键：先收集再删，Range 里面不能调 Delete（它们要拿同一个分片的锁）
	var gone []string
	objs.Range(func(k string, _ string) bool {
		if _, isOk := confs[k]; !isOk {
			gone = append(gone, k)
		}
		return true
	})
	for _, k := range gone {
		objs.Delete(k)
	}
	sysConfigAppliedSeq = seq
	sysConfigLoad.Unlock()
	hooks.Default.EmitConfigReloaded(hooks.ConfigReloadEvent{Count: len(confs)})
	return nil
}

// GetSysConfig 把参数表 db_sys_config 读进 confmaps：键是 "分组.参数名"，值是参数值。
// 使用显式列名查询（杜绝 SELECT *）、带超时保护并加 LIMIT 10000 上限，避免慢查询或异常大表拖垮内存。
func GetSysConfig(db database.Querier, confmaps map[string]string) error {
	if db == nil {
		return errors.New("数据库连接未初始化")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()

	rows, err := database.Select[models.SysConfig](ctx, db,
		"SELECT config_id, sort, key, value, remark, patrn, expansion FROM db_sys_config ORDER BY sort, config_id ASC LIMIT 10000")
	if err != nil {
		return err
	}
	for _, v := range rows {
		sKey := fmt.Sprintf("%s.%s", v.Sort, v.Key)
		confmaps[sKey] = v.Value.String
	}
	return nil
}

// localSysConfigReloadSeq 标记本节点刚发起的集群配置重载广播，供订阅回调跳过自身回环，避免重复查库。
var localSysConfigReloadSeq atomic.Uint64

// BroadcastSysConfigReload 通知集群内其他节点重新加载系统参数表 db_sys_config（本节点已在调用前同步 LoadSysConfig）。
func BroadcastSysConfigReload(ctx context.Context) {
	tag := strconv.FormatUint(localSysConfigReloadSeq.Add(1), 10)
	_ = clustersync.PublishDefault(ctx, clustersync.Event{
		Topic: clustersync.TopicConfigReload,
		Keys:  []string{tag},
	})
}

// SubscribeSysConfigReload 将指定应用容器的 SysConfigCache 接入集群同步总线：
// 收到远端节点的配置变更广播或传输通道重连事件时，自动从主库重载最新参数到内存。
func SubscribeSysConfigReload(app *core.App) func() {
	if app == nil {
		app = core.GConfig
	}
	return clustersync.SubscribeDefault(func(ev clustersync.Event) {
		if ev.Topic != clustersync.TopicConfigReload && ev.Topic != clustersync.TopicReconnect {
			return
		}
		if ev.Topic == clustersync.TopicConfigReload && len(ev.Keys) == 1 {
			if ev.Keys[0] == strconv.FormatUint(localSysConfigReloadSeq.Load(), 10) {
				return
			}
		}
		db := app.MainPool()
		if db == nil || app.SysConfigCache == nil {
			return
		}
		if err := LoadSysConfig(db, app.SysConfigCache); err != nil {
			log.Warnf("响应集群配置变更广播重载 SysConfigCache 失败: %v", err)
		}
	})
}

// NamedCount 执行命名参数（@name，配合 pgx.NamedArgs）的 COUNT(*) 查询并返回总行数。
func NamedCount(ctx context.Context, db database.Querier, query string, params map[string]any) (int64, error) {
	if db == nil {
		return 0, errors.New("数据库连接未初始化")
	}
	if len(params) == 0 {
		return database.GetScalar[int64](ctx, db, query)
	}
	return database.GetScalar[int64](ctx, db, query, pgx.NamedArgs(params))
}

// JsonbParam 把一段 JSON 变成可以传给 jsonb 列的 SQL 参数：空的发 NULL，其余转成 string。
// pgx/v5 原生支持 []byte/json.RawMessage 写入 jsonb，保留本助手用于统一将空切片归一化为 SQL NULL。
func JsonbParam(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// buildSafeInsertSQL 校验表名与全部列名标识符，构造确定列顺序的原生 pgx 命名参数（@col）INSERT 语句。
func buildSafeInsertSQL(tableName string, idField string, params map[string]any) (string, error) {
	if len(params) == 0 {
		return "", errors.New("插入参数不能为空")
	}
	quotedTable, err := QuoteIdent(tableName)
	if err != nil {
		return "", err
	}
	keys := slices.Sorted(maps.Keys(params))
	cols := make([]string, 0, len(keys))
	vals := make([]string, 0, len(keys))
	for _, k := range keys {
		qk, err := QuoteIdent(k)
		if err != nil {
			return "", err
		}
		cols = append(cols, qk)
		vals = append(vals, "@"+k)
	}
	sqlStr := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", quotedTable, strings.Join(cols, ", "), strings.Join(vals, ", "))
	if idField != "" {
		qID, err := QuoteIdent(idField)
		if err != nil {
			return "", err
		}
		sqlStr += " RETURNING " + qID
	}
	return sqlStr, nil
}

// DbInsert 安全执行通用 INSERT：所有表名与列名均经过 QuoteIdent 校验，拒绝非法标识符与空参数。
func DbInsert(db database.Querier, tableName string, params map[string]any) (pgconn.CommandTag, error) {
	if db == nil {
		return pgconn.CommandTag{}, errors.New("数据库连接未初始化")
	}
	strSQL, err := buildSafeInsertSQL(tableName, "", params)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()
	return db.Exec(ctx, strSQL, pgx.NamedArgs(params))
}

// DbInsertReturnID 插入记录并返回结果集；调用方必须 defer rows.Close() 并检查 rows.Err()。
func DbInsertReturnID(db database.Querier, tableName string, idField string, params map[string]any) (pgx.Rows, error) {
	if db == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	if idField == "" {
		return nil, errors.New("返回主键列名不能为空")
	}
	strSQL, err := buildSafeInsertSQL(tableName, idField, params)
	if err != nil {
		return nil, err
	}
	return db.Query(context.Background(), strSQL, pgx.NamedArgs(params))
}

// DbUpdate 安全执行通用等值条件 UPDATE：
//   - 表名、data 键与 condition 键均为纯列名，强制经 QuoteIdent 校验，拒绝空 data 或空 condition（防全表误更新）；
//   - 所有值走 $1..$n 位置参数，杜绝 SQL 注入。
func DbUpdate(db database.Querier, tableName string, data map[string]any, condition map[string]any) (pgconn.CommandTag, error) {
	if db == nil {
		return pgconn.CommandTag{}, errors.New("数据库连接未初始化")
	}
	if len(data) == 0 {
		return pgconn.CommandTag{}, errors.New("更新字段不能为空")
	}
	if len(condition) == 0 {
		return pgconn.CommandTag{}, errors.New("更新条件不能为空，禁止无条件全表更新")
	}
	quotedTable, err := QuoteIdent(tableName)
	if err != nil {
		return pgconn.CommandTag{}, err
	}
	binding := make([]any, 0, len(data)+len(condition))
	p := 1

	dataKeys := slices.Sorted(maps.Keys(data))
	setParts := make([]string, 0, len(dataKeys))
	for _, k := range dataKeys {
		qk, err := QuoteIdent(k)
		if err != nil {
			return pgconn.CommandTag{}, err
		}
		setParts = append(setParts, fmt.Sprintf("%s=$%d", qk, p))
		binding = append(binding, data[k])
		p++
	}

	condKeys := slices.Sorted(maps.Keys(condition))
	condParts := make([]string, 0, len(condKeys))
	for _, k := range condKeys {
		qk, err := QuoteIdent(k)
		if err != nil {
			return pgconn.CommandTag{}, err
		}
		condParts = append(condParts, fmt.Sprintf("%s=$%d", qk, p))
		binding = append(binding, condition[k])
		p++
	}

	strSQL := fmt.Sprintf("UPDATE %s SET %s WHERE %s", quotedTable, strings.Join(setParts, ", "), strings.Join(condParts, " AND "))
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()
	return db.Exec(ctx, strSQL, binding...)
}

var ValidatorInstance = validator.New()

// ValidatorConvertErr 自定义validator包的错误信息
func ValidatorConvertErr(err error, msgMapping map[string]string) error {
	var validationErrs validator.ValidationErrors
	if ok := errors.As(err, &validationErrs); ok {
		for _, firstErr := range validationErrs {
			fieldName := firstErr.StructField()
			msgKey := fmt.Sprintf("%s.%s", fieldName, firstErr.Tag())
			if msg, ok := msgMapping[msgKey]; ok {
				return errors.New(msg)
			} else if msg, ok := msgMapping[fieldName]; ok {
				return errors.New(msg)
			}
		}
	}
	return err
}
