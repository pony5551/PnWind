package utils

import (
	"database/sql"
	"github.com/pony5551/PnWind/core/pncontext"
)

type SysSysConfigValue struct {
	Value sql.NullString `db:"value"`
}

func GetWebApiStatus(pnctx *pncontext.PnContext) (string, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	var configVal []SysSysConfigValue
	strSQL := "select value from db_sys_config where sort='web' and key='apistatus'"
	err := pnctx.DB.SelectContext(ctx, &configVal, strSQL)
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
	var configVal []SysSysConfigValue
	strSQL := "select value from db_sys_config where sort='web' and key=$1"
	err := pnctx.DB.SelectContext(ctx, &configVal, strSQL, key)
	if err != nil {
		return "", err
	}
	if len(configVal) < 1 {
		return "", nil
	}
	return configVal[0].Value.String, nil
}
