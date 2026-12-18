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

export interface MenuSyncMissingPage {
  pool_name: string;
  path: string;
  perm_prefix: string;
  menu_class: number;
  parent_title: string;
  title: string;
  acts: string[];
}

export interface MenuSyncMissingButton {
  parent_id: number;
  parent_name: string;
  menu_class: number;
  act: string;
  perm_key: string;
  title: string;
  loged: boolean;
}

export interface MenuSyncPreviewData {
  existing_buttons: number;
  missing_pages: MenuSyncMissingPage[];
  missing_buttons: MenuSyncMissingButton[];
}

export interface MenuSyncApplyData {
  inserted_buttons: number;
  skipped_pages: MenuSyncMissingPage[];
  applied: MenuSyncMissingButton[];
}

/** 扫描后端注册路由与菜单表差异（仅 superadmin） */
export const actMenuSyncPreview = (pool = "web") =>
  http.request<{ code: number; message: string; data?: MenuSyncPreviewData }>(
    "post",
    pageUrl.concat("/syncpreview"),
    { params: { pool } }
  );

/** 一键幂等补齐缺失的按钮权限行（仅 superadmin，不覆盖人工修改） */
export const actMenuSyncApply = (pool = "web") =>
  http.request<{ code: number; message: string; data?: MenuSyncApplyData }>(
    "post",
    pageUrl.concat("/syncapply"),
    { params: { pool } }
  );
