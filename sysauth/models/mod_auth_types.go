package models

import (
	coremodels "github.com/pony5551/PnWind/syscore/models"
)

// 向下兼容类型别名：底层共享契约已上提至 syscore/models，保留原包导出类型确保业务代码与下游零破坏。
type (
	LoginClaims = coremodels.LoginClaims
	SysMenuAuth = coremodels.SysMenuAuth
)
