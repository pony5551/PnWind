import { http } from "@/utils/http";
import type { UserResult } from "@/api/user";
import { sysuserauth_url } from "@/api/sysuser/sysuser_define";

const pageUrl = sysuserauth_url;

/** 不用登录的接口不带令牌：本地留着过期的令牌时，默认的请求拦截会先去刷新它（和 @/api/user 的 getAuthConfig 一样） */
const noToken = { beforeRequestCallback: () => {} };

/** 用户登录（「用户管理」里的用户）：{account, password}，account 是手机号、邮箱或用户名称，password 随 X-Pwd-Mode: plain 协议提交由服务端 Argon2id 校验。
 *  返回的和管理员登录的一样，另外多一个 usertype: 2。退出登录和管理员共用 @/api/user 的 getLogout */
export const getUserLogin = (data: { account: string; password: string }) => {
  return http.request<UserResult>(
    "post",
    pageUrl.concat("/login"),
    { data },
    noToken
  );
};
