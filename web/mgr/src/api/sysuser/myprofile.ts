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
  type: number;
  email: string;
  phone: string;
  last_login_ip: string;
  last_login_at: string | null;
  created_at: string | null;
};

/** 自己的资料 */
export const actMyProfileGet = (data?: object) => {
  return http.request<Result<MyProfileInfo>>("post", pageUrl.concat("/get"), {
    data
  });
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
