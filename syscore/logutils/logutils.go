// Package logutils 写操作日志（db_sys_logopt 表）。
package logutils

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jmoiron/sqlx"
)

const (
	// maxBody 操作日志里请求体最多记这么多字节（64KB），再长就截断
	maxBody = 64 << 10
	// optLogWriteTimeout 操作日志入库超时，避免数据库异常时拖死请求返回
	optLogWriteTimeout = 5 * time.Second
)

// secretField 找出请求体里名字带敏感关键字（pass/pwd/secret/token/apikey/api_key/private_key/credential/authorization）的字段和它的值；
// 值被截断、没有收尾的引号时也算
var secretField = regexp.MustCompile(`(?i)("[^"]*(?:pass|pwd|secret|token|apikey|api_key|private_key|credential|authorization)[^"]*"\s*:\s*)"(?:[^"\\]|\\.)*(?:"|\\?$)`)

// secretKeyPattern 用于判断 URL Query 参数名是否为敏感字段。
var secretKeyPattern = regexp.MustCompile(`(?i)(?:pass|pwd|secret|token|apikey|api_key|private_key|credential|authorization)`)

// SysOptLogItem 一条操作日志
type SysOptLogItem struct {
	DeviceId  int64  `db:"device_id"`  // 节点号，DbInsertLogOpt 按配置里的 DeviceId 填
	UserType  int16  `db:"user_type"`  // 1 管理员，2 用户
	UserId    string `db:"user_id"`    // 管理员表或用户表的 user_id
	Type      string `db:"type"`       // 类别，例如 用户操作、认证安全
	Events    string `db:"events"`     // 页面事件，也就是 act
	Details   string `db:"details"`    // 页面事件详情，例如 部门管理-添加[成功]
	PagePath  string `db:"page_path"`  // 页面地址，例如 /web/sysmgr/sysset/sysdept
	PageQuery string `db:"page_query"` // 地址参数（已脱敏）
	PageForm  string `db:"page_form"`  // 请求体，用 Body 整理过的（已脱敏）
	Ip        string `db:"ip"`
}

// Body 整理要记进操作日志的请求体：只记前 maxBody 个字节，密码、密钥、令牌一类字段的值换成 ***。
func Body(body []byte) string {
	total := len(body)
	if total > maxBody {
		body = body[:maxBody]
	}
	s := secretField.ReplaceAllString(string(body), `${1}"***"`)
	if total > maxBody {
		s += fmt.Sprintf("…（请求体共 %d 字节，只记了前 %d 字节）", total, maxBody)
	}
	return s
}

// Query 脱敏 URL 查询串中的敏感键值（token、secret、password 等替换为 ***），防止凭据落入审计表。
func Query(raw string) string {
	if raw == "" {
		return ""
	}
	if len(raw) > maxBody {
		raw = raw[:maxBody]
	}
	vals, err := url.ParseQuery(raw)
	if err != nil {
		// 畸形查询串回退为按 & 分割的键值脱敏
		parts := strings.Split(raw, "&")
		for i, p := range parts {
			k, _, hasEq := strings.Cut(p, "=")
			if hasEq && secretKeyPattern.MatchString(k) {
				parts[i] = k + "=***"
			}
		}
		return strings.Join(parts, "&")
	}
	changed := false
	for k, list := range vals {
		if secretKeyPattern.MatchString(k) {
			for i := range list {
				list[i] = "***"
			}
			vals[k] = list
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return vals.Encode()
}

// DbInsertLogOpt 写一条操作日志，记录时间由表上的默认值填。写失败时在这里记一条错误日志。
func DbInsertLogOpt(db *sqlx.DB, LogItem *SysOptLogItem) error {
	if db == nil || LogItem == nil {
		return fmt.Errorf("写操作日志参数为空")
	}
	LogItem.DeviceId = core.GConfig.DeviceId
	// 请求里带来的内容进库之前，先把数据库的文本列存不了的字节换掉：
	// 不然请求里塞一个这样的字节，操作照常成功，日志却写不进去
	LogItem.PageQuery, LogItem.PageForm = cleanText(LogItem.PageQuery), cleanText(LogItem.PageForm)
	ctx, cancel := context.WithTimeout(context.Background(), optLogWriteTimeout)
	defer cancel()
	_, err := db.NamedExecContext(ctx, `INSERT INTO db_sys_logopt
		(device_id, user_type, user_id, type, events, details, page_path, page_query, page_form, ip)
		VALUES (:device_id, :user_type, :user_id, :type, :events, :details, :page_path, :page_query, :page_form, :ip)`, LogItem)
	if err != nil {
		log.Errorln("写操作日志失败:", err)
	}
	return err
}

// cleanText 把数据库的文本列存不了的字节换掉：不是合法 UTF-8 的换成 ?，空字符去掉。
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "")
}
