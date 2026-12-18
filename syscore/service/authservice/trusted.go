package authservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// trustedDBTimeout 受信浏览器单次数据库校验/登记的超时上限，避免数据库锁等待拖死登录协程。
const trustedDBTimeout = 5 * time.Second

// 受信浏览器：开了两步验证的本地账号，登录时验证码对了而且勾了"信任这个浏览器"，就在这个浏览器里种一个 cookie，
// 30 天内带着它来登录不用再输验证码（口令照样要对）。到期时间从登记那一刻算，用了也不往后推。
// 这里管库里的登记（表 db_sys_trusted）和 cookie 的值；cookie 本身由登录页（sysauth 的 auth_controller.go）种、读。

// TrustedLife 受信浏览器的有效期：库里的到期时间、登录页种的 cookie 都按它
const TrustedLife = 30 * 24 * time.Hour

// TrustedHash cookie 值在库里的样子：sha256 的十六进制。库里的内容泄露了也拿不出能用的 cookie。
// OIDC 的 oidc_ticket cookie 存的也是票经它算出来的值
func TrustedHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// TrustedValid 浏览器带来的受信浏览器 cookie 的值（token）是不是这个账号的、没过期的；是就顺手记下这次使用的时间。
// db 是这次请求的库连接。查库出错只记日志、当作不受信：多要一次验证码，不会放过不该放过的人
func TrustedValid(db database.Querier, userId, token string) bool {
	if token == "" || db == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), trustedDBTimeout)
	defer cancel()
	_, err := database.GetScalar[int64](ctx, db, `update db_sys_trusted set last_used_at=$1
		where token_hash=$2 and user_id=$3 and expires_at > $1 returning id`, time.Now(), TrustedHash(token), userId)
	if err != nil {
		if !database.IsNoRows(err) {
			log.Println(err)
		}
		return false
	}
	return true
}

// IssueTrusted 登记一个受信浏览器，返回要种进 cookie 的值。userAgent、ip 是这次请求的：库里记认出来的浏览器和系统、来源地址，
// 给个人中心的列表看。登记失败返回空串、只记日志：这次登录照常，只是下次还要输验证码
func IssueTrusted(db database.Querier, userId, userAgent, ip string) string {
	if db == nil {
		return ""
	}
	token := RandToken(32)
	now := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), trustedDBTimeout)
	defer cancel()
	_, err := db.Exec(ctx, `insert into db_sys_trusted (user_id, token_hash, name, ip, created_at, last_used_at, expires_at)
		values ($1, $2, $3, $4, $5, $5, $6)`, userId, TrustedHash(token), uaName(userAgent), ip, now, now.Add(TrustedLife))
	if err != nil {
		log.Println(err)
		return ""
	}
	return token
}

// PurgeExpiredTrusted 清理 db_sys_trusted 中已过期的受信浏览器记录，配合每日定时任务防止历史过期行无限堆积。
func PurgeExpiredTrusted(ctx context.Context, db database.Querier) (int64, error) {
	if db == nil {
		return 0, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tag, err := db.Exec(qCtx, `DELETE FROM db_sys_trusted WHERE expires_at <= now()`)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// uaName 从 User-Agent 粗略认出浏览器和系统，例如 "Chrome · Windows"，给个人中心的列表看，认错了也不影响什么。
// 只存认出来的名字、不存原始的 User-Agent：短，也不会把请求里任意的内容写进库。
// 按顺序认：Edge、Opera 的 User-Agent 里也带 Chrome，Chrome 的也带 Safari，所以它们排在前面
func uaName(ua string) string {
	browser := "未知浏览器"
	for _, b := range [][2]string{
		{"Edg", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"FxiOS/", "Firefox"},
		{"Chrome/", "Chrome"}, {"CriOS/", "Chrome"}, {"Safari/", "Safari"},
	} {
		if strings.Contains(ua, b[0]) {
			browser = b[1]
			break
		}
	}
	system := "未知系统"
	for _, s := range [][2]string{
		{"Windows", "Windows"}, {"Android", "Android"}, {"iPhone", "iOS"}, {"iPad", "iOS"},
		{"Mac OS X", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, s[0]) {
			system = s[1]
			break
		}
	}
	return browser + " · " + system
}
