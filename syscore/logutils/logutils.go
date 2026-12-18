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
	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"

	"github.com/jackc/pgx/v5"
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

// redactTruncatedJSON 用于 >64KB 截断或语法畸形 JSON 的单遍扫描增强正则回退脱敏。
// 通过 FindAllStringSubmatchIndex 一次定位全部匹配与子组起止位置（避免 ReplaceAllStringFunc 回调内二次跑正则的 CPU 放大），
// 对匹配到的键先做 JSON 字符串解码，确保即使在截断 JSON 中使用 "\u0070assword" 等 Unicode 转义也无法绕过。
func redactTruncatedJSON(s string) string {
	locs := jsonKVFallback.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var (
		b       strings.Builder
		lastEnd int
		changed bool
	)
	for _, m := range locs {
		if len(m) < 6 || m[2] < 0 || m[4] < 0 {
			continue
		}
		keyTok := s[m[2]:m[3]]
		var decodedKey string
		if err := json.Unmarshal([]byte(keyTok), &decodedKey); err != nil {
			decodedKey = strings.Trim(keyTok, `"`)
		}
		if !isSensitiveKey(decodedKey) {
			continue
		}
		if !changed {
			b.Grow(len(s))
			changed = true
		}
		b.WriteString(s[lastEnd:m[0]])
		b.WriteString(keyTok)
		b.WriteString(s[m[4]:m[5]])
		b.WriteString(`"***"`)
		lastEnd = m[1]
	}
	if !changed {
		return s
	}
	b.WriteString(s[lastEnd:])
	return b.String()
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
func DbInsertLogOpt(db database.Querier, LogItem *SysOptLogItem) error {
	if db == nil || LogItem == nil {
		return fmt.Errorf("写操作日志参数为空")
	}
	prepareLogItem(LogItem)
	ctx, cancel := context.WithTimeout(context.Background(), optLogWriteTimeout)
	defer cancel()
	_, err := db.Exec(ctx, `INSERT INTO db_sys_logopt
		(device_id, user_type, user_id, type, events, details, page_path, page_query, page_form, ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		LogItem.DeviceId, LogItem.UserType, LogItem.UserId, LogItem.Type, LogItem.Events,
		LogItem.Details, LogItem.PagePath, LogItem.PageQuery, LogItem.PageForm, LogItem.Ip)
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
	db   database.DB
	item SysOptLogItem
}

// AsyncStats 异步操作日志队列的实时运行态观测指标。
type AsyncStats struct {
	Running  bool  `json:"running"`
	QueueLen int   `json:"queue_len"`
	QueueCap int   `json:"queue_cap"`
	Written  int64 `json:"written"`
	Dropped  int64 `json:"dropped"`
}

type asyncLogWriter struct {
	mu           sync.RWMutex
	running      bool
	ch           chan asyncLogEntry
	flushCh      chan chan struct{}
	stopped      chan struct{}
	written      atomic.Int64
	dropped      atomic.Int64
	lastDropWarn atomic.Int64 // UnixNano，控制队列满丢弃告警频率
}

// Stats 返回异步审计日志写入器的当前水位、累计写入与累计丢弃快照（零阻塞，供工作台监控展示）。
func Stats() AsyncStats {
	w := &defaultAsyncWriter
	w.mu.RLock()
	running := w.running
	qLen := 0
	qCap := asyncLogBufSize
	if w.ch != nil {
		qLen = len(w.ch)
		qCap = cap(w.ch)
	}
	w.mu.RUnlock()
	return AsyncStats{
		Running:  running,
		QueueLen: qLen,
		QueueCap: qCap,
		Written:  w.written.Load(),
		Dropped:  w.dropped.Load(),
	}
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
	flushCh := make(chan chan struct{}, 16)
	stopped := make(chan struct{})
	if err := tasks.Go("optlog-async-writer", func(_ context.Context) error {
		w.run(ch, flushCh, stopped, tasks.Quit())
		return nil
	}); err != nil {
		return err
	}
	w.ch = ch
	w.flushCh = flushCh
	w.stopped = stopped
	w.running = true
	return nil
}

// Flush 在查询操作日志前触发一次即时刷盘，确保调用方刚刚提交的异步操作日志立即可见（Read-Your-Own-Writes）。
// 若异步写入器未运行或正在优雅停机则立即返回；受调用方 ctx 或 2 秒保护超时约束，绝不无限阻塞读接口。
func Flush(ctx context.Context) {
	w := &defaultAsyncWriter
	w.mu.RLock()
	if !w.running || w.flushCh == nil {
		w.mu.RUnlock()
		return
	}
	fch := w.flushCh
	stopped := w.stopped
	w.mu.RUnlock()

	if ctx == nil {
		ctx = context.Background()
	}
	waitCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	done := make(chan struct{})
	select {
	case fch <- done:
	case <-stopped:
		return
	case <-waitCtx.Done():
		return
	}
	select {
	case <-done:
	case <-stopped:
	case <-waitCtx.Done():
	}
}

// EnqueueLogOpt 将一条常规业务操作日志以非阻塞方式投递至有界异步批量队列：
//   - 若异步写入器尚未启动或已进入优雅停机收尾阶段，自动回退为同步 DbInsertLogOpt 写库（保障停机在途尾部请求不丢日志）；
//   - 若有界队列（4096）已满，立即降级丢弃并限频输出警告日志，严禁阻塞请求或导致内存无限堆积。
func EnqueueLogOpt(db database.DB, logItem *SysOptLogItem) {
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

func (w *asyncLogWriter) run(ch chan asyncLogEntry, flushCh <-chan chan struct{}, stopped chan struct{}, quit <-chan struct{}) {
	defer close(stopped)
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
			// 再无超时排空通道内全部剩余缓冲日志后返回；flushCh 不关闭，由 defer close(stopped) 唤醒所有 Flush 等待方。
			w.mu.Lock()
			if w.ch == ch {
				w.running = false
				w.ch = nil
				w.flushCh = nil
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

		case done := <-flushCh:
			// 捞尽当前通道中所有已入队日志并一次性刷盘，保障调用 Flush 前的异步审计记录立即可查。
		drainLoop:
			for {
				select {
				case entry := <-ch:
					batch = append(batch, entry)
					if len(batch) >= asyncLogBatchSize {
						flush()
					}
				default:
					break drainLoop
				}
			}
			flush()
			close(done)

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

// flushLogEntries 按 *pgxpool.Pool 分组后执行管道批量入库（生产中绝大多数场景全批共享同一主库，仅 1 次 TCP 往返）。
func flushLogEntries(entries []asyncLogEntry) {
	if len(entries) == 0 {
		return
	}
	// 快速路径：整批指向同一数据库连接池（99.9% 场景零额外 map 分配）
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
		} else {
			defaultAsyncWriter.written.Add(int64(len(items)))
		}
		return
	}

	byDB := make(map[database.DB][]SysOptLogItem)
	for _, e := range entries {
		byDB[e.db] = append(byDB[e.db], e.item)
	}
	for db, items := range byDB {
		if err := batchInsertFn(db, items); err != nil {
			log.Errorf("批量写操作日志失败（%d 条）: %v", len(items), err)
		} else {
			defaultAsyncWriter.written.Add(int64(len(items)))
		}
	}
}

// dbInsertLogOptBatch 使用原生 pgx.Batch 管道在单次网络 RTT 内批量写入操作日志，大幅降低高频请求对 PostgreSQL 的往返延迟与 IOPS 压力。
func dbInsertLogOptBatch(db database.DB, items []SysOptLogItem) error {
	if db == nil || len(items) == 0 {
		return nil
	}
	const insertSQL = `INSERT INTO db_sys_logopt
		(device_id, user_type, user_id, type, events, details, page_path, page_query, page_form, ip)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`
	batch := &pgx.Batch{}
	for _, it := range items {
		batch.Queue(insertSQL,
			it.DeviceId, it.UserType, it.UserId, it.Type, it.Events,
			it.Details, it.PagePath, it.PageQuery, it.PageForm, it.Ip,
		)
	}
	ctx, cancel := context.WithTimeout(context.Background(), optLogWriteTimeout)
	defer cancel()
	return database.ExecBatch(ctx, db, batch)
}
