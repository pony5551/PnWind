import { http } from "@/utils/http";
import { sysconfigs_url } from "@/api/sysmgr/sysmgr_define";

const pageUrl = sysconfigs_url;

type Result<T = any> = {
  code: number;
  message: string;
  data?: T;
};

export type ConfigFieldType =
  | "string"
  | "int"
  | "bool"
  | "select"
  | "textarea"
  | "json";

export interface ConfigFieldOption {
  label: string;
  value: string;
}

export interface ConfigFieldView {
  key: string;
  label: string;
  description?: string;
  type: ConfigFieldType;
  default?: string;
  placeholder?: string;
  options?: ConfigFieldOption[];
  readonly?: boolean;
  required?: boolean;
  value: string;
  config_id: number;
  exists: boolean;
}

export interface ConfigGroupView {
  code: string;
  title: string;
  description?: string;
  icon?: string;
  order: number;
  readonly?: boolean;
  fields: ConfigFieldView[];
}

/** 基础设置列表 */
export const actConfigList = (data?: object) =>
  http.request<Result>("post", pageUrl + "/list", { data });

/** 新增配置项 */
export const actConfigAdd = (data?: object) =>
  http.request<Result>("post", pageUrl + "/add", { data });

/** 修改配置值 */
export const actConfigEdit = (data?: object) =>
  http.request<Result>("post", pageUrl + "/edit", { data });

/** 删除配置项 */
export const actConfigDel = (data?: object) =>
  http.request<Result>("post", pageUrl + "/del", { data });

/** 重新加载系统配置到内存 */
export const actLoadSysConfig = (data?: object) =>
  http.request<Result>("post", pageUrl + "/loadsysconfig", { data });

/** 获取系统配置（前端初始化使用） */
export const actGetSysConfig = () =>
  http.request<Result<Record<string, string>>>("get", pageUrl + "/getsysconfig");

/** 获取 Schema 化分组配置与当前值 */
export const actConfigSchemaGet = () =>
  http.request<Result<ConfigGroupView[]>>("get", pageUrl + "/schemaget");

/** 按 Schema 分组批量保存配置 */
export const actConfigSchemaSave = (data: {
  group: string;
  values: Record<string, string>;
}) => http.request<Result>("post", pageUrl + "/schemasave", { data });
