import { http } from "@/utils/http";
import { profile_url } from "@/api/sysmgr/sysmgr_define";

const pageUrl = profile_url;

type Result<T> = {
  code: number;
  message: string;
  data?: T;
};

/** 当前账号的信息。auth_src 是账号的来源：空串本地账号，ldap、oidc 是外部账号 */
export type ProfileInfo = {
  user_id: string;
  username: string;
  real_name: string;
  avatar: string;
  email: string;
  phone: string;
  remark: string;
  auth_src: string;
  totp_on: boolean;
  has_password2: boolean;
};

/** 管理员本人安全/操作日志项 */
export type ProfileLogItem = {
  id: number;
  type: string;
  events: string;
  details: string;
  ip: string;
  created_at: string;
};

/** 管理员本人安全/操作日志分页结果 */
export type ProfileLogPage = {
  list: ProfileLogItem[];
  total: number;
  pageSize: number;
  currentPage: number;
};

/** 开启两步验证用的密钥（base32）和给验证器 App 扫的 otpauth 地址；这时还没有入库 */
export type TotpSetup = {
  secret: string;
  url: string;
};

/** 受信浏览器：验过两步验证码、勾了"信任这个浏览器"的那些 */
export type TrustedBrowser = {
  id: number;
  name: string;
  ip: string;
  created_at: string;
  last_used_at: string;
  expires_at: string;
};

/** 账号信息 */
export const actProfileGet = (data?: object) => {
  return http.request<Result<ProfileInfo>>("post", pageUrl.concat("/get"), {
    data
  });
};
/** 修改本人资料：{real_name, remark} */
export const actProfileEdit = (data: { real_name: string; remark: string }) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/edit"), {
    data
  });
};
/** 更新本人头像：{avatar}（base64 Data URI，上限 200KB） */
export const actProfileSetAvatar = (data: { avatar: string }) => {
  return http.request<Result<{ avatar: string }>>(
    "post",
    pageUrl.concat("/setavatar"),
    { data }
  );
};
/** 修改本人登录密码/二次密码：{old_password, new_password?, new_password2?}（随 X-Pwd-Mode: plain 协议提交，由服务端 Argon2id 校验落库） */
export const actProfilePassword = (data: {
  old_password: string;
  new_password?: string;
  new_password2?: string;
}) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/password"), {
    data
  });
};
/** 管理员本人安全/操作日志（分页） */
export const actProfileLogs = (data?: {
  currentPage?: number;
  pageSize?: number;
}) => {
  return http.request<Result<ProfileLogPage>>("post", pageUrl.concat("/logs"), {
    data
  });
};
/** 生成开启两步验证用的密钥 */
export const actProfileTotpSetup = (data?: object) => {
  return http.request<Result<TotpSetup>>("post", pageUrl.concat("/totpsetup"), {
    data
  });
};
/** 开启两步验证：{secret, code}，用这个密钥验过 code 才存 */
export const actProfileTotpEnable = (data?: object) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/totpenable"), {
    data
  });
};
/** 关闭两步验证：{code}，用现在的密钥验过 code 才关，受信浏览器一并删掉 */
export const actProfileTotpDisable = (data?: object) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/totpdisable"), {
    data
  });
};
/** 受信浏览器列表（只有没过期的） */
export const actProfileTrustedList = (data?: object) => {
  return http.request<Result<TrustedBrowser[]>>(
    "post",
    pageUrl.concat("/trustedlist"),
    { data }
  );
};
/** 移除受信浏览器：{ids:[...]} */
export const actProfileTrustedDel = (data?: object) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/trusteddel"), {
    data
  });
};
