package sysauth

import (
	"errors"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/session"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/jackc/pgx/v5"
)

type UserAuthService struct {
	pageservice.PageService
}

// InsertTokenList 登记一个新令牌，返回这一行的 id。
// 一个账号在令牌表里最多一行（唯一约束 user_type + user_id），这个账号已经有令牌时：
//
//	takeover 为 false：仅当该账号原有令牌已过期（created_at < now - TokenLife）时原子覆盖；若仍在有效期内则什么都不写、返回 0（登录据此回"已在别处登录"，要二次密码）；
//	takeover 为 true ：无论是否过期都把那一行换成新令牌，原来的令牌随即失效，也就是把别处的登录踢掉。
//
// 有没有、过没过期、换不换都在这一条原子 UPSERT 语句里由数据库按唯一索引判断，无需在每次登录前全表 DELETE 过期行。
func (c *UserAuthService) InsertTokenList(pnctx *pncontext.PnContext, params map[string]interface{}, takeover bool) (nRet int64, err error) {
	params["menusets"] = database.Array(params["menuset"])
	params["roles"] = database.Array(params["roles"])
	onConflict := "DO UPDATE SET token_id=EXCLUDED.token_id, roles=EXCLUDED.roles, menuset=EXCLUDED.menuset, " +
		"ip=EXCLUDED.ip, created_at=EXCLUDED.created_at, updated_at=EXCLUDED.updated_at"
	if !takeover {
		params["expired_before"] = time.Now().Add(-middleware.TokenLife)
		onConflict += " WHERE db_sys_tokenlist.created_at < @expired_before"
	}
	sqlStr :=
		"INSERT INTO db_sys_tokenlist (" +
			"token_id," +
			"user_type," +
			"user_id," +
			"roles," +
			"menuset," +
			"ip," +
			"created_at" +
			") VALUES (" +
			"@token_id," +
			"@user_type," +
			"@user_id," +
			"@roles," +
			"@menusets," +
			"@ip," +
			"@created_at" +
			") ON CONFLICT (user_type, user_id) " + onConflict + " RETURNING id"
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	nLastInsertId, err := database.GetScalar[int64](ctx, pnctx.DB, sqlStr, pgx.NamedArgs(params))
	if database.IsNoRows(err) {
		return 0, nil
	}
	if err != nil {
		log.Println(err)
	}
	if err = utils.GetVerfication(err); err != nil {
		return 0, err
	}
	// 新令牌原子写入成功后立即失效该账号可能残留在 L1/L2 中的旧令牌缓存（顶号/重新登录均即时生效）
	if nLastInsertId > 0 {
		if uid, ok := params["user_id"].(string); ok && uid != "" {
			session.Default().InvalidateUsers(ctx, false, uid)
		}
	}
	return nLastInsertId, nil
}

// SignedIn 这个管理员账号现在是不是登录着：令牌表里有他还没过期的一行。只是提前看一眼（登录时据此先要二次密码）；
// "有没有、换不换"最后由 InsertTokenList 那一条语句定。查不了只记日志、当作没有登录着，后面 InsertTokenList 照样把关
func (c *UserAuthService) SignedIn(pnctx *pncontext.PnContext, userId string) bool {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	exists, err := database.GetScalar[bool](ctx, pnctx.DB, "select exists(select 1 from db_sys_tokenlist where user_type=1 and user_id=$1 and created_at >= $2)",
		userId, time.Now().Add(-middleware.TokenLife))
	if err != nil {
		log.Println(err)
	}
	return exists
}

// 外部账号落到管理员表里时的两种失败（ExtAccount 回、登录页据此回错误码）
var (
	errExtDeleted   = errors.New("这个外部账号在管理员表里已经被删除")
	errExtNameTaken = errors.New("用户名和加上来源后缀的用户名都已经有人用了")
)

// ExtAccount 外部认证通过的人在管理员表里的那一行：按 (auth_src, ext_id) 找，找到了只更新姓名、邮箱（外部给了才更新），
// 角色不动（管理员在管理员管理页里改过的要留着）；没有就建一行，角色是 roles。
// 被删除过的外部账号不再建新的（唯一索引也不让），返回 errExtDeleted；状态（停用等）由调用的地方照本地登录的规则查。
func (c *UserAuthService) ExtAccount(pnctx *pncontext.PnContext, u authservice.ExtUser, roles []string) (*SysAdmin, error) {
	db := pnctx.DB
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	u.RealName, u.Email = authservice.Clip(u.RealName, 100), authservice.Clip(u.Email, 100) // 列是 varchar(100)
	foundUser, err := database.Get[SysAdmin](ctx, db, "select "+adminCols+" from db_sys_admin where auth_src=$1 and ext_id=$2 and deleted_at is null", u.Src, u.ExtId)
	if err == nil {
		//只是给页面看的,更新不了只记日志,不让这次登录失败
		if _, err := db.Exec(ctx, `update db_sys_admin set real_name=COALESCE(NULLIF($1,''),real_name), email=COALESCE(NULLIF($2,''),email)
			where auth_src=$3 and ext_id=$4`, u.RealName, u.Email, u.Src, u.ExtId); err != nil {
			log.Println(err)
		}
		return &foundUser, nil
	}
	if !database.IsNoRows(err) {
		return nil, err
	}

	exists, err := database.GetScalar[bool](ctx, db, "select exists(select 1 from db_sys_admin where auth_src=$1 and ext_id=$2)", u.Src, u.ExtId)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, errExtDeleted
	}

	//用户名:先用外部的,重了加后缀 _ldap / _oidc,再重就不建(不去猜一个别人认不出的名字)
	//"重"是和任何一行的 user_id、username、phone、email 撞上:本地登录按这四列找人,
	//外部给的用户名(比如身份提供方上的人把自己改成 superadmin)不能变成别的账号也认的登录标识
	name := authservice.Clip(u.Username, 100-len(u.Src)-1)
	taken := true
	for _, candidate := range []string{name, name + "_" + u.Src} {
		taken, err = database.GetScalar[bool](ctx, db, "select exists(select 1 from db_sys_admin where user_id=$1 or username=$1 or phone=$1 or email=$1)", candidate)
		if err != nil {
			return nil, err
		}
		if !taken {
			name = candidate
			break
		}
	}
	if taken {
		return nil, errExtNameTaken
	}

	id, err := utils.GenerateSnowFlakeId()
	if err != nil {
		return nil, err
	}
	user := &SysAdmin{
		UserId:   u.Src + "_" + id,
		Username: name,
		Password: "!" + authservice.RandToken(16), //本地口令比的是三重MD5或bcrypt,带 ! 的串谁也对不上;本地登录也先按 auth_src = '' 过滤
		Roles:    roles,
		Status:   1,
		AuthSrc:  u.Src,
	}
	//两处同时第一次登录时,后到的撞上唯一约束、这次登录失败,再登录一次就是"找到了"
	_, err = db.Exec(ctx, `insert into db_sys_admin (user_id, username, password, real_name, email, roles, status, created_ip, auth_src, ext_id)
		values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		user.UserId, user.Username, user.Password, u.RealName, u.Email, database.Array(roles), user.Status, pnctx.IP(), u.Src, u.ExtId)
	if err != nil {
		return nil, err
	}
	return user, nil
}
