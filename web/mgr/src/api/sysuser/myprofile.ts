import { http } from "@/utils/http";
import { myprofile_url } from "@/api/sysuser/sysuser_define";

const pageUrl = myprofile_url;

type Result<T> = {
  code: number;
  message: string;
  data?: T;
};

/** 用户自己的资料。type：1 个人、2 个体户、3 企业 */
export type MyProfileInfo = {
  user_id: string;
  name: string;
  avatar: string;
  type: number;
  email: string;
  phone: string;
  remark: string;
  last_login_ip: string;
  last_login_at: string | null;
  created_at: string | null;
  has_pay_pwd: boolean;
};

/** 普通用户本人安全/操作日志项 */
export type MyProfileLogItem = {
  id: number;
  type: string;
  events: string;
  details: string;
  ip: string;
  created_at: string;
};

/** 普通用户本人安全/操作日志分页结果 */
export type MyProfileLogPage = {
  list: MyProfileLogItem[];
  total: number;
  pageSize: number;
  currentPage: number;
};

/** 自己的资料 */
export const actMyProfileGet = (data?: object) => {
  return http.request<Result<MyProfileInfo>>("post", pageUrl.concat("/get"), {
    data
  });
};

/** 修改本人资料：{name, remark} */
export const actMyProfileEdit = (data: { name: string; remark: string }) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/edit"), {
    data
  });
};

/** 更新本人头像：{avatar}（base64 Data URI，上限 200KB） */
export const actMyProfileSetAvatar = (data: { avatar: string }) => {
  return http.request<Result<{ avatar: string }>>(
    "post",
    pageUrl.concat("/setavatar"),
    { data }
  );
};

/** 普通用户本人安全/操作日志（分页） */
export const actMyProfileLogs = (data?: {
  currentPage?: number;
  pageSize?: number;
}) => {
  return http.request<Result<MyProfileLogPage>>(
    "post",
    pageUrl.concat("/logs"),
    { data }
  );
};

/** 修改登录密码：{old_password, new_password}，两个都是三重 md5 之后的。
 *  原密码不对回 -90002，错太多回 -10041 */
export const actMyProfilePassword = (data: {
  old_password: string;
  new_password: string;
}) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/password"), {
    data
  });
};

/** 首次设置或修改支付（资金）密码：
 *  首次设置传 {login_password(三重md5), new_pay_password(五重md5)}；
 *  修改已有传 {old_pay_password(五重md5), new_pay_password(五重md5)} */
export const actMyProfilePayPassword = (data: {
  login_password?: string;
  old_pay_password?: string;
  new_pay_password: string;
}) => {
  return http.request<Result<unknown>>("post", pageUrl.concat("/paypassword"), {
    data
  });
};
