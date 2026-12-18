// 文件职责：内核通用轻量化工具函数（字符串切片去重、JSON/结构体映射、GZIP 安全解压与零拷贝字节转串）。
package util

import (
	"bytes"
	"compress/gzip"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"strings"
	"unsafe"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// RemoveRepeatElement 对字符串切片去重并剔除纯空白元素，保持首次出现顺序。
func RemoveRepeatElement(list []string) []string {
	temp := make(map[string]struct{}, len(list))
	newList := make([]string, 0, len(list))
	for _, v := range list {
		if strings.TrimSpace(v) == "" {
			continue
		}
		if _, ok := temp[v]; !ok {
			temp[v] = struct{}{}
			newList = append(newList, v)
		}
	}
	return newList
}

// ToJSON 将任意对象序列化为 JSON 字符串；序列化失败时返回空串与原始错误。
func ToJSON(obj any) (string, error) {
	res, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(res), nil
}

// JsonToMap 将 JSON 字符串反序列化为 map[string]any。
func JsonToMap(str string) (map[string]any, error) {
	var tempMap map[string]any
	if err := json.Unmarshal([]byte(str), &tempMap); err != nil {
		log.Errorln("JsonToMap json.Unmarshal err:", err)
		return nil, err
	}
	return tempMap, nil
}

// StructToMap 将结构体按指定 tag 提取为 map[string]any；遇 nil、非结构体或未导出字段时安全跳过，不触发 panic。
func StructToMap(obj any, tagName string) map[string]any {
	data := make(map[string]any)
	if obj == nil {
		return data
	}
	v := reflect.ValueOf(obj)
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			return data
		}
		v = v.Elem()
	}
	if v.Kind() != reflect.Struct {
		return data
	}
	t := v.Type()
	for i := range t.NumField() {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		value := v.Field(i)
		sTag := field.Tag.Get(tagName)
		data[sTag] = value.Interface()
	}
	return data
}

// MapToStruct 将 map[string]any 按 json 标签映射写入目标结构体指针。
func MapToStruct(m map[string]any, s any) error {
	if s == nil {
		return fmt.Errorf("MapToStruct requires a pointer to a struct")
	}
	structValue := reflect.ValueOf(s)
	if structValue.Kind() != reflect.Pointer || structValue.IsNil() {
		return fmt.Errorf("MapToStruct requires a pointer to a struct")
	}

	structValue = structValue.Elem()
	if structValue.Kind() != reflect.Struct {
		return fmt.Errorf("MapToStruct requires a pointer to a struct")
	}

	structType := structValue.Type()
	for i := range structValue.NumField() {
		structField := structType.Field(i)
		structFieldValue := structValue.Field(i)
		if !structFieldValue.CanSet() {
			continue
		}

		jsonTag := structField.Tag.Get("json")
		if jsonTag == "" {
			jsonTag = strings.ToLower(structField.Name)
		}

		// 忽略 nil 值，避免 reflect.ValueOf(nil).Type() panic
		if value, ok := m[jsonTag]; ok && value != nil {
			mapVal := reflect.ValueOf(value)
			if mapVal.Type().ConvertibleTo(structFieldValue.Type()) {
				structFieldValue.Set(mapVal.Convert(structFieldValue.Type()))
			}
		}
	}
	return nil
}

// maxGunzipBytes GZ 解压允许的最大输出字节数（32MB），防止恶意高压缩比数据导致 OOM。
const maxGunzipBytes = 32 << 20

// UnGZipBytes 安全解压 GZIP 字节流：校验头错误、延迟关闭 Reader，并限制最大解压体积防止内存耗尽。
func UnGZipBytes(data []byte) ([]byte, error) {
	r, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer r.Close()

	limited := io.LimitReader(r, maxGunzipBytes+1)
	out, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(out)) > maxGunzipBytes {
		return nil, fmt.Errorf("gzip 解压数据超过大小限制（%d 字节）", maxGunzipBytes)
	}
	return out, nil
}

// Md5 返回字符串的 32 位小写十六进制 MD5 摘要（仅用于兼容既有非安全哈希与存量口令协议核验，切勿用于新安全场景）。
func Md5(str string) string {
	sum := md5.Sum([]byte(str))
	return hex.EncodeToString(sum[:])
}

// UnsafeString 返回字节切片的零拷贝字符串视图（Go 1.20+ 标准安全写法）。
// 调用方须确保底层 b 在返回字符串存活期内不再被修改。
func UnsafeString(b []byte) string {
	return unsafe.String(unsafe.SliceData(b), len(b))
}
