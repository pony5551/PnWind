package utils

import (
	"database/sql"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
)

type SysSysConfigValue struct {
	Value sql.NullString `db:"value"`
}

func GetWebApiStatus(pnctx *pncontext.PnContext) (string, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	configVal, err := database.Select[SysSysConfigValue](ctx, pnctx.DB, "select value from db_sys_config where sort='web' and key='apistatus'")
	if err != nil {
		return "", err
	}
	if len(configVal) < 1 {
		return "", nil
	}
	return configVal[0].Value.String, nil
}

func GetWebVar(pnctx *pncontext.PnContext, key string) (string, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	configVal, err := database.Select[SysSysConfigValue](ctx, pnctx.DB, "select value from db_sys_config where sort='web' and key=$1", key)
	if err != nil {
		return "", err
	}
	if len(configVal) < 1 {
		return "", nil
	}
	return configVal[0].Value.String, nil
}
