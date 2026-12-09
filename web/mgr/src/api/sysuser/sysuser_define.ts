// 用户（「用户管理」里的用户，db_sys_users）用的接口地址。请求的地址是它后面接 /<act>，例如 sysuserauth_url + "/login"
/** 用户登录：手机号、邮箱或用户名称加密码 */
const sysuserauth_url = "/web/sysuser/auth";
/** 用户的个人中心 */
const myprofile_url = "/web/sysuser/myprofile";

export { sysuserauth_url, myprofile_url };
