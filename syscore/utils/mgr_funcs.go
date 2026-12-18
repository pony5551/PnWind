package utils

import (
	"context"
	"database/sql"
	"encoding/json"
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

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pnlibs"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/asaskevich/govalidator"
	"github.com/go-playground/validator/v10"
	"github.com/jmoiron/sqlx"
	"github.com/pkg/errors"
	"golang.org/x/exp/constraints"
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

	switch v.(type) {
	case []uint:
		for _, vv := range v.([]uint) {
			if !IsPositiveNumber(vv, nil) {
				return false
			}
		}
		return true
	case []int:
		for _, vv := range v.([]int) {
			if !IsPositiveNumber(vv, nil) {
				return false
			}
		}
		return true
	case int:
		break
	case int16:
		break
	case int32:
		break
	case int64:
		break
	case uint:
		break
	case uint16:
		break
	case uint32:
		break
	case uint64:
		break
	case float32:
		break
	case float64:
		break
	default:
		//logrus.Warnf("field is not type numeric: '%s'", v)
		return false
	}

	if i, ok := v.(uint); ok {
		return i > 0
	}

	if i, ok := v.(int); ok {
		return i > 0
	}

	if i, ok := v.(int64); ok {
		return i > 0
	}

	if i, ok := v.(int32); ok {
		return i > 0
	}

	if i, ok := v.(uint32); ok {
		return i > 0
	}

	if i, ok := v.(uint64); ok {
		return i > 0
	}

	if i, ok := v.(float64); ok {
		return i > 0
	}

	if i, ok := v.(float32); ok {
		return i > 0
	}

	//logrus.Errorf("unsupported type for positive check: %+v (%s)", v, reflect.TypeOf(v).Kind().String())
	return false
}

func IsSlice(v any) bool {
	if v == nil {
		return false
	}
	return reflect.TypeOf(v).Kind() == reflect.Slice
}

func GetInterfaceToString(value any) string {
	// interface 转 string
	var key string
	if value == nil {
		return key
	}

	switch value.(type) {
	case float64:
		ft := value.(float64)
		key = strconv.FormatFloat(ft, 'f', -1, 64)
	case float32:
		ft := value.(float32)
		key = strconv.FormatFloat(float64(ft), 'f', -1, 64)
	case int:
		it := value.(int)
		key = strconv.Itoa(it)
	case uint:
		it := value.(uint)
		key = strconv.Itoa(int(it))
	case int8:
		it := value.(int8)
		key = strconv.Itoa(int(it))
	case uint8:
		it := value.(uint8)
		key = strconv.Itoa(int(it))
	case int16:
		it := value.(int16)
		key = strconv.Itoa(int(it))
	case uint16:
		it := value.(uint16)
		key = strconv.Itoa(int(it))
	case int32:
		it := value.(int32)
		key = strconv.Itoa(int(it))
	case uint32:
		it := value.(uint32)
		key = strconv.Itoa(int(it))
	case int64:
		it := value.(int64)
		key = strconv.FormatInt(it, 10)
	case uint64:
		it := value.(uint64)
		key = strconv.FormatUint(it, 10)
	case string:
		key = value.(string)
	case []byte:
		key = string(value.([]byte))
	default:
		newValue, _ := json.Marshal(value)
		key = string(newValue)
	}

	return key
}

func GMin[T constraints.Ordered](x, y T) T {
	if x < y {
		return x
	}
	return y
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

// GoValidatorMap 使用 govalidator 校验 map；自定义规则已在包 init() 中一次性注册，避免并发写全局表。
func GoValidatorMap(params map[string]any, validRulesMap map[string]any) (bool, error) {
	result, err := govalidator.ValidateMap(params, validRulesMap)
	if err != nil {
		return false, err
	}
	return result, nil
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
func LoadSysConfig(db *sqlx.DB, objs *pnlibs.PnObjects[string, string]) error {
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
// 使用带超时的 QueryxContext 并加 LIMIT 10000 保护，避免慢查询或异常大表拖垮内存。
func GetSysConfig(db *sqlx.DB, confmaps map[string]string) error {
	if db == nil {
		return errors.New("数据库连接未初始化")
	}
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()

	strSQL := "select * from db_sys_config order by sort, config_id asc limit 10000"
	dbRows, err := db.QueryxContext(ctx, strSQL)
	if err != nil {
		return err
	}
	defer dbRows.Close()
	for dbRows.Next() {
		v := models.SysConfig{}
		err = dbRows.StructScan(&v) // dbRows.MapScan(mn),直接扫描到map值不受控制
		if err != nil {
			log.Errorln(err)
			return err
		}
		sKey := fmt.Sprintf("%s.%s", v.Sort, v.Key)
		confmaps[sKey] = v.Value.String
	}
	return dbRows.Err() // 读到一半断开时 Next 只是返回 false，错误在这里；不查的话半张表会被当成整张表
}

// NamedCount 执行命名参数的 COUNT(*) 查询并返回总行数，内部完成绑定、扫描与连接释放，
// 替代重复手写 NamedQuery + SliceScan + 裸类型断言的脆弱写法。
func NamedCount(ctx context.Context, db *sqlx.DB, query string, params any) (int64, error) {
	if db == nil {
		return 0, errors.New("数据库连接未初始化")
	}
	boundSQL, args, err := sqlx.Named(query, params)
	if err != nil {
		return 0, err
	}
	boundSQL = db.Rebind(boundSQL)
	var total int64
	if err := db.GetContext(ctx, &total, boundSQL, args...); err != nil {
		return 0, err
	}
	return total, nil
}

// JsonbParam 把一段 JSON 变成可以传给 jsonb 列的 SQL 参数：空的发 NULL，其余转成 string。
// pgx/v5 已原生支持 []byte/json.RawMessage 写入 jsonb，保留本助手用于统一将空切片归一化为 SQL NULL 并保持与各类 sql 驱动一致。
func JsonbParam(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}
	return string(raw)
}

// buildSafeInsertSQL 校验表名与全部列名标识符，构造确定列顺序的参数化 INSERT 语句。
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
		vals = append(vals, ":"+k)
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
func DbInsert(db *sqlx.DB, tableName string, params map[string]any) (sql.Result, error) {
	if db == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	strSQL, err := buildSafeInsertSQL(tableName, "", params)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()
	return db.NamedExecContext(ctx, strSQL, params)
}

// DbInsertReturnID 插入记录并返回原始结果集；调用方必须 defer rows.Close() 并检查 rows.Err()。
// 注意：返回的 *sqlx.Rows 需由调用方在函数返回后继续迭代，因此此处不提前取消上下文，避免结果集被异步关闭。
func DbInsertReturnID(db *sqlx.DB, tableName string, idField string, params map[string]any) (*sqlx.Rows, error) {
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
	return db.NamedQuery(strSQL, params)
}

// DbUpdate 安全执行通用等值条件 UPDATE：
//   - 表名、data 键与 condition 键均为纯列名，强制经 QuoteIdent 校验，拒绝空 data 或空 condition（防全表误更新）；
//   - 所有值走 $1..$n 位置参数，杜绝 SQL 注入。
func DbUpdate(db *sqlx.DB, tableName string, data map[string]any, condition map[string]any) (sql.Result, error) {
	if db == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	if len(data) == 0 {
		return nil, errors.New("更新字段不能为空")
	}
	if len(condition) == 0 {
		return nil, errors.New("更新条件不能为空，禁止无条件全表更新")
	}
	quotedTable, err := QuoteIdent(tableName)
	if err != nil {
		return nil, err
	}
	binding := make([]any, 0, len(data)+len(condition))
	p := 1

	dataKeys := slices.Sorted(maps.Keys(data))
	setParts := make([]string, 0, len(dataKeys))
	for _, k := range dataKeys {
		qk, err := QuoteIdent(k)
		if err != nil {
			return nil, err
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
			return nil, err
		}
		condParts = append(condParts, fmt.Sprintf("%s=$%d", qk, p))
		binding = append(binding, condition[k])
		p++
	}

	strSQL := fmt.Sprintf("UPDATE %s SET %s WHERE %s", quotedTable, strings.Join(setParts, ", "), strings.Join(condParts, " AND "))
	ctx, cancel := context.WithTimeout(context.Background(), sysConfigQueryTimeout)
	defer cancel()
	return db.ExecContext(ctx, strSQL, binding...)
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

func init() {
	govalidator.SetNilPtrAllowedByRequired(true)
	govalidator.TagMap["cnmobile"] = VerifyMobileFormat
	govalidator.CustomTypeTagMap.Set("numeric64", func(i any, _ any) bool {
		if i == nil {
			return false
		}
		return reflect.TypeOf(i).Kind() == reflect.Float64
	})
	govalidator.CustomTypeTagMap.Set("IsSlice", func(i any, _ any) bool {
		if i == nil {
			return false
		}
		return reflect.TypeOf(i).Kind() == reflect.Slice
	})
}
