import { http } from "@/utils/http";
import { sysmenus_url } from "@/api/sysmgr/sysmgr_define";
const pageUrl = sysmenus_url;

type Result = {
  code: number;
  message: string;
  data?: Array<any>;
};

/** 获取系统管理-菜单管理列表 */
export const getMenuList = (data?: object) => {
  return http.request<Result>("post", "/menu", { data });
};

/** 菜单分组（地址参数 menuclass）："0" 管理菜单（默认），"1" 用户菜单，"all" 两组都要 */
export type MenuClassParam = "0" | "1" | "all";

/** 获取角色菜单；menuclass 见 MenuClassParam */
export const actRoleMenuList = (
  data?: object,
  menuclass: MenuClassParam = "0"
) => {
  const lurl = pageUrl.concat("/menulist");
  return http.request<Result>("post", lurl, { data, params: { menuclass } });
};

/** 系统菜单列表；menuclass 见 MenuClassParam。每一行带 menuClass（0 或 1） */
export const actMenuList = (data?: object, menuclass: MenuClassParam = "0") => {
  const lurl = pageUrl.concat("/list");
  return http.request<Result>("post", lurl, {
    data,
    params: { menuclass }
  });
};

/** 新增系统菜单 */
export const actMenuAdd = (data?: object) => {
  const lurl = pageUrl.concat("/add");
  return http.request<Result>("post", lurl, {
    data
  });
};

/** 编辑系统菜单 */
export const actMenuEdit = (data?: object) => {
  const lurl = pageUrl.concat("/edit");
  return http.request<Result>("post", lurl, {
    data
  });
};

/** 删除系统菜单 */
export const actMenuDel = (data?: object) => {
  const lurl = pageUrl.concat("/del");
  return http.request<Result>("post", lurl, {
    data
  });
};
