// Package logutils 写操作日志（db_sys_logopt 表），并提供请求体与查询串敏感凭据脱敏、有界异步批量落库能力。
// 并发与生命周期约定：
//   - DbInsertLogOpt 始终同步落库，供认证安全等高优关键审计日志使用；
//   - EnqueueLogOpt 在异步批量写入协程运行期间以非阻塞方式投递至有界通道（4096 槽），按批（最多 64 条或每 200ms）合并写入，
//     通道满时立即丢弃并限频告警，绝不阻塞 HTTP 请求或无限增长内存；
//   - StartAsyncWriter 将消费协程注册至 pntask.Manager，进程优雅退出收到 Quit 信号后先置停止标记并关闭通道、
//     排空通道内全部剩余缓冲日志再返回；停机收尾期间仍在途的 HTTP 请求调用 EnqueueLogOpt 会自动回退为同步落库。
package logutils

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"

	"github.com/jmoiron/sqlx"
)

const (
	// maxBody 操作日志里请求体最多记这么多字节（64KB），再长就截断
	maxBody = 64 << 10
	// optLogWriteTimeout 操作日志单次或单批入库超时，避免数据库异常时拖死请求返回或后台协程
	optLogWriteTimeout = 5 * time.Second

	asyncLogBufSize          = 4096                   // 有界异步日志通道容量
	asyncLogBatchSize        = 64                     // 单批最大合并写入行数
	asyncLogFlushInterval    = 200 * time.Millisecond // 批量刷新时间窗口
	asyncLogDropWarnInterval = 30 * time.Second       // 队列满丢弃日志告警的最小间隔
)

// sensitiveCompactSubstrings 去除下划线与连字符并转小写后的敏感键名子串白名单：
// 覆盖口令、密钥、令牌、自持主密钥、私钥、加密密钥、TOTP、助记词、Cookie 与会话标识，
// 同时避免误伤普通业务字段（如 key、keyword、page_key、sort_key、user_id、act）。
var sensitiveCompactSubstrings = []string{
	"pass",
	"pwd",
	"secret",
	"token",
	"credential",
	"authorization",
	"totp",
	"mnemonic",
	"cookie",
	"apikey",
	"privatekey",
	"privkey",
	"selfheldkey",
	"masterkey",
	"accesskey",
	"enckey",
	"encryptkey",
	"encryptionkey",
	"signingkey",
	"sessionid",
}

// jsonKVFallback 用于截断（>64KB）或畸形 JSON 回退路径的键值对匹配：
// 同时覆盖带转义的字符串值（含截断未闭合引号）与数字字面量值（如数值型 totp），
// 键名经 json.Unmarshal 解码后再交由 isSensitiveKey 判断，彻底封堵截断场景下的 Unicode 转义键绕过。
var jsonKVFallback = regexp.MustCompile(`("(?:[^"\\]|\\.)*")(\s*:\s*)(?:"(?:[^"\\]|\\.)*(?:"|\\?$)|-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?)`)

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

// isSensitiveKey 统一判断字段名或查询参数名是否为敏感凭据字段（大小写不敏感）。
// 规则：
//  1. 去除 '_' 与 '-' 并转小写后命中 sensitiveCompactSubstrings 任一子串；
//  2. 按驼峰与非字母数字分隔切词后，存在独立单词 "otp" 或 "seed"（避免误伤 hotpot 等普通词）。
func isSensitiveKey(key string) bool {
	if key == "" {
		return false
	}
	var compact strings.Builder
	compact.Grow(len(key))
	for _, r := range key {
		if r == '_' || r == '-' || unicode.IsSpace(r) {
			continue
		}
		compact.WriteRune(unicode.ToLower(r))
	}
	c := compact.String()
	for _, sub := range sensitiveCompactSubstrings {
		if strings.Contains(c, sub) {
			return true
		}
	}
	for _, tok := range splitKeyTokens(key) {
		if tok == "otp" || tok == "seed" {
			return true
		}
	}
	return false
}

// splitKeyTokens 将驼峰或分隔符命名的键拆分为小写词元（如 otpCode -> ["otp","code"]，wallet_seed -> ["wallet","seed"]）。
func splitKeyTokens(s string) []string {
	var tokens []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, string(cur))
			cur = cur[:0]
		}
	}
	runes := []rune(s)
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if unicode.IsUpper(r) && len(cur) > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || nextLower {
				flush()
			}
		}
		cur = append(cur, unicode.ToLower(r))
	}
	flush()
	return tokens
}

// redactJSONValue 递归脱敏 JSON 树：
//   - underSensitive 为 true 时将子树内全部非 nil 标量值（字符串/数字/布尔）统一替换为 "***"；
//   - map 键命中 isSensitiveKey 时以 underSensitive=true 递归处理对应值，一步根治 Unicode 键名转义、嵌套对象/数组及数值型验证码。
func redactJSONValue(v any, underSensitive bool) (any, bool) {
	switch tv := v.(type) {
	case map[string]any:
		changed := false
		for k, val := range tv {
			nextSensitive := underSensitive || isSensitiveKey(k)
			nv, ch := redactJSONValue(val, nextSensitive)
			if ch {
				tv[k] = nv
				changed = true
			}
		}
		return tv, changed
	case []any:
		changed := false
		for i, elem := range tv {
			nv, ch := redactJSONValue(elem, underSensitive)
			if ch {
				tv[i] = nv
				changed = true
			}
		}
		return tv, changed
	case nil:
		return nil, false
	default:
		if underSensitive {
			return "***", true
		}
		return v, false
	}
}

// redactValidJSON 若入参是完整合法 JSON，则经 encoding/json 解析并递归脱敏敏感字段后重新编码；
// 若内容中不包含任何敏感键则原样保留；解析失败（如截断或非 JSON）返回 ok=false 交由后续路径处理。
func redactValidJSON(raw []byte) (string, bool) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return "", false
	}
	// 确认尾部无残留非空白数据，避免把多段拼接文本截断丢失
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return "", false
	}
	redacted, changed := redactJSONValue(root, false)
	if !changed {
		return string(raw), true
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(redacted); err != nil {
		return "", false
	}
	return strings.TrimSuffix(buf.String(), "\n"), true
}

// redactTruncatedJSON 用于 >64KB 截断或语法畸形 JSON 的增强正则回退脱敏。
// 对匹配到的键先做 JSON 字符串解码，确保即使在截断 JSON 中使用 "\u0070assword" 等 Unicode 转义也无法绕过。
func redactTruncatedJSON(s string) string {
	return jsonKVFallback.ReplaceAllStringFunc(s, func(match string) string {
		sub := jsonKVFallback.FindStringSubmatch(match)
		if len(sub) < 3 {
			return match
		}
		keyTok, sep := sub[1], sub[2]
		var decodedKey string
		if err := json.Unmarshal([]byte(keyTok), &decodedKey); err != nil {
			decodedKey = strings.Trim(keyTok, `"`)
		}
		if isSensitiveKey(decodedKey) {
			return keyTok + sep + `"***"`
		}
		return match
	})
}

// redactFormOrQuery 按 & 切分并脱敏 URL 查询串或 application/x-www-form-urlencoded 表单负载中的敏感键值。
// 同时检查原始键名与 URL 解码后的键名（防 %70assword 编码绕过）；若未命中任何敏感键则原样返回，避免误改普通文本。
func redactFormOrQuery(raw string) string {
	if raw == "" || !strings.Contains(raw, "=") {
		return raw
	}
	parts := strings.Split(raw, "&")
	changed := false
	for i, p := range parts {
		rawKey, _, hasEq := strings.Cut(p, "=")
		if !hasEq {
			continue
		}
		decodedKey, err := url.QueryUnescape(rawKey)
		if err != nil {
			decodedKey = rawKey
		}
		if isSensitiveKey(decodedKey) || isSensitiveKey(rawKey) {
			parts[i] = rawKey + "=***"
			changed = true
		}
	}
	if !changed {
		return raw
	}
	return strings.Join(parts, "&")
}

// Body 整理要记进操作日志的请求体：只记前 maxBody 个字节，密码、密钥、令牌、TOTP 等敏感字段的值换成 ***。
// 解析策略：
//  1. 未截断且以 '{' / '[' 开头时优先走 encoding/json 树递归脱敏（彻底封堵 Unicode 转义键名、嵌套与数值型字段）；
//  2. 非 JSON 且形如 k1=v1&k2=v2 的表单提交复用表单键值脱敏逻辑；
//  3. 截断或畸形 JSON 回退至带键名 Unicode 解码的增强正则脱敏。
func Body(body []byte) string {
	total := len(body)
	if total == 0 {
		return ""
	}
	truncated := total > maxBody
	if truncated {
		body = body[:maxBody]
	}

	trimmed := bytes.TrimSpace(body)
	var s string
	switch {
	case len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '['):
		if !truncated {
			if out, ok := redactValidJSON(trimmed); ok {
				s = out
				break
			}
		}
		s = redactTruncatedJSON(string(body))
	case bytes.IndexByte(body, '=') >= 0:
		s = redactFormOrQuery(string(body))
	default:
		s = redactTruncatedJSON(string(body))
	}

	if truncated {
		s += fmt.Sprintf("…（请求体共 %d 字节，只记了前 %d 字节）", total, maxBody)
	}
	return s
}

// Query 脱敏 URL 查询串中的敏感键值（token、secret、password、privateKey、totp 等替换为 ***），防止凭据落入审计表。
func Query(raw string) string {
	if raw == "" {
		return ""
	}
	if len(raw) > maxBody {
		raw = raw[:maxBody]
	}
	return redactFormOrQuery(raw)
}

// DbInsertLogOpt 同步写一条操作日志，记录时间由表上的默认值填。写失败时在这里记一条错误日志。
// 认证安全类关键审计（登录/失败/锁定/顶号/退出）直接调用本函数确保同步落库。
func DbInsertLogOpt(db *sqlx.DB, LogItem *SysOptLogItem) error {
	if db == nil || LogItem == nil {
		return fmt.Errorf("写操作日志参数为空")
	}
	prepareLogItem(LogItem)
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

func prepareLogItem(item *SysOptLogItem) {
	item.DeviceId = core.GConfig.DeviceId
	// 请求里带来的内容进库之前，先把数据库的文本列存不了的字节换掉：
	// 不然请求里塞一个这样的字节，操作照常成功，日志却写不进去
	item.PageQuery, item.PageForm = cleanText(item.PageQuery), cleanText(item.PageForm)
}

// cleanText 把数据库的文本列存不了的字节换掉：不是合法 UTF-8 的换成 ?，空字符去掉。
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "?"), "\x00", "")
}

// -------------------------------------------------------------------------
// 有界异步批量操作日志写入器（供高频业务请求热路径调用，带 pntask 优雅停机排空）
// -------------------------------------------------------------------------

type asyncLogEntry struct {
	db   *sqlx.DB
	item SysOptLogItem
}

type asyncLogWriter struct {
	mu           sync.RWMutex
	running      bool
	ch           chan asyncLogEntry
	dropped      atomic.Int64
	lastDropWarn atomic.Int64 // UnixNano，控制队列满丢弃告警频率
}

var (
	defaultAsyncWriter asyncLogWriter
	// batchInsertFn 批量写库底层函数，默认执行多行参数化 INSERT；单测可临时替换以无库验证批量与优雅排空。
	batchInsertFn = dbInsertLogOptBatch
)

// StartAsyncWriter 将有界异步操作日志批量消费协程登记到任务管理器（tasks.Go）。
// 进程优雅退出时，Tasks.Stop() 关闭 Quit 通道后，本协程先关闭入队开关并排空通道内全部剩余缓冲日志再返回；
// 重复调用幂等生效。
func StartAsyncWriter(tasks *pntask.Manager) error {
	if tasks == nil {
		return nil
	}
	w := &defaultAsyncWriter
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.running {
		return nil
	}
	ch := make(chan asyncLogEntry, asyncLogBufSize)
	if err := tasks.Go("optlog-async-writer", func(_ context.Context) error {
		w.run(ch, tasks.Quit())
		return nil
	}); err != nil {
		return err
	}
	w.ch = ch
	w.running = true
	return nil
}

// EnqueueLogOpt 将一条常规业务操作日志以非阻塞方式投递至有界异步批量队列：
//   - 若异步写入器尚未启动或已进入优雅停机收尾阶段，自动回退为同步 DbInsertLogOpt 写库（保障停机在途尾部请求不丢日志）；
//   - 若有界队列（4096）已满，立即降级丢弃并限频输出警告日志，严禁阻塞请求或导致内存无限堆积。
func EnqueueLogOpt(db *sqlx.DB, logItem *SysOptLogItem) {
	if db == nil || logItem == nil {
		return
	}
	copied := *logItem
	prepareLogItem(&copied)

	w := &defaultAsyncWriter
	w.mu.RLock()
	if !w.running || w.ch == nil {
		w.mu.RUnlock()
		_ = DbInsertLogOpt(db, &copied)
		return
	}
	select {
	case w.ch <- asyncLogEntry{db: db, item: copied}:
		w.mu.RUnlock()
	default:
		w.mu.RUnlock()
		totalDropped := w.dropped.Add(1)
		nowNS := time.Now().UnixNano()
		last := w.lastDropWarn.Load()
		if nowNS-last >= int64(asyncLogDropWarnInterval) && w.lastDropWarn.CompareAndSwap(last, nowNS) {
			log.Warnf("异步操作日志队列已满（容量 %d），已降级丢弃部分操作日志，累计丢弃 %d 条", asyncLogBufSize, totalDropped)
		}
	}
}

func (w *asyncLogWriter) run(ch chan asyncLogEntry, quit <-chan struct{}) {
	ticker := time.NewTicker(asyncLogFlushInterval)
	defer ticker.Stop()

	batch := make([]asyncLogEntry, 0, asyncLogBatchSize)
	flush := func() {
		if len(batch) == 0 {
			return
		}
		flushLogEntries(batch)
		batch = batch[:0]
	}

	for {
		select {
		case <-quit:
			// 优雅停机：先持写锁关闭入队开关并关闭通道（此时所有 EnqueueLogOpt 读锁已退出且后续自动走同步回退），
			// 再无超时排空通道内全部剩余缓冲日志后返回。
			w.mu.Lock()
			if w.ch == ch {
				w.running = false
				w.ch = nil
			}
			close(ch)
			w.mu.Unlock()

			for entry := range ch {
				batch = append(batch, entry)
				if len(batch) >= asyncLogBatchSize {
					flush()
				}
			}
			flush()
			return

		case entry := <-ch:
			batch = append(batch, entry)
			if len(batch) >= asyncLogBatchSize {
				flush()
			}

		case <-ticker.C:
			flush()
		}
	}
}

// flushLogEntries 按 *sqlx.DB 分组后执行多行批量入库（生产中绝大多数场景全批共享同一主库，仅 1 次往返）。
func flushLogEntries(entries []asyncLogEntry) {
	if len(entries) == 0 {
		return
	}
	// 快速路径：整批指向同一数据库连接（99.9% 场景零额外 map 分配）
	firstDB := entries[0].db
	sameDB := true
	for i := 1; i < len(entries); i++ {
		if entries[i].db != firstDB {
			sameDB = false
			break
		}
	}
	if sameDB {
		items := make([]SysOptLogItem, len(entries))
		for i := range entries {
			items[i] = entries[i].item
		}
		if err := batchInsertFn(firstDB, items); err != nil {
			log.Errorf("批量写操作日志失败（%d 条）: %v", len(items), err)
		}
		return
	}

	byDB := make(map[*sqlx.DB][]SysOptLogItem)
	for _, e := range entries {
		byDB[e.db] = append(byDB[e.db], e.item)
	}
	for db, items := range byDB {
		if err := batchInsertFn(db, items); err != nil {
			log.Errorf("批量写操作日志失败（%d 条）: %v", len(items), err)
		}
	}
}

// dbInsertLogOptBatch 以单条多值参数化 INSERT 批量写入操作日志，大幅降低高频请求对 PostgreSQL 的 IOPS 压力。
func dbInsertLogOptBatch(db *sqlx.DB, items []SysOptLogItem) error {
	if db == nil || len(items) == 0 {
		return nil
	}
	var sb strings.Builder
	sb.WriteString(`INSERT INTO db_sys_logopt (device_id, user_type, user_id, type, events, details, page_path, page_query, page_form, ip) VALUES `)
	args := make([]any, 0, len(items)*10)
	for i, it := range items {
		if i > 0 {
			sb.WriteByte(',')
		}
		base := i * 10
		fmt.Fprintf(&sb, "($%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d,$%d)",
			base+1, base+2, base+3, base+4, base+5, base+6, base+7, base+8, base+9, base+10)
		args = append(args,
			it.DeviceId, it.UserType, it.UserId, it.Type, it.Events,
			it.Details, it.PagePath, it.PageQuery, it.PageForm, it.Ip,
		)
	}
	ctx, cancel := context.WithTimeout(context.Background(), optLogWriteTimeout)
	defer cancel()
	_, err := db.ExecContext(ctx, sb.String(), args...)
	return err
}
