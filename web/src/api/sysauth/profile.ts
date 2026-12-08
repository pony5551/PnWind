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
  email: string;
  phone: string;
  auth_src: string;
  totp_on: boolean;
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
