import { $t } from "@/plugins/i18n";

const operates = [
  {
    title: $t("login.purePhoneLogin")
  },
  {
    title: $t("login.pureQRCodeLogin")
  },
  {
    title: $t("login.pureRegister")
  }
];

const thirdParty = [
  {
    title: $t("login.pureWeChatLogin"),
    icon: "wechat"
  },
  {
    title: $t("login.pureAlipayLogin"),
    icon: "alipay"
  },
  {
    title: $t("login.pureQQLogin"),
    icon: "qq"
  },
  {
    title: $t("login.pureWeiBoLogin"),
    icon: "weibo"
  }
];

/**
 * 单点登录失败时后端带回的错误码（只有小写字母和下划线）对应的说明。
 * 码是后端定的：syscore/service/authservice/oidc.go 的 OidcFinish 和 sysauth/auth_controller.go 的 Page_OidcCallback，两边要一起改
 */
const oidcErrors = new Map([
  ["invalid_state", "登录请求已失效，请重新点击单点登录"],
  ["idp_error", "身份提供方拒绝了这次登录"],
  ["no_code", "身份提供方没有给出授权码"],
  ["token_exchange_failed", "向身份提供方换取令牌失败"],
  ["invalid_token", "身份令牌没有通过校验"],
  ["invalid_nonce", "身份令牌没有通过校验"],
  ["no_sub", "身份提供方没有给出账号标识"],
  ["no_username", "身份提供方没有给出用户名或邮箱"],
  ["not_allowed", "这个账号没有被允许登录"],
  ["account_disabled", "这个账号已被停用或删除"],
  ["login_failed", "登录没有完成，原因见服务器的日志"],
  ["busy", "服务器正忙，请稍后再试"]
]);

/** 单点登录失败的提示：认得的错误码给出原因，认不出的只说失败 */
const oidcErrorText = (code: string) => {
  const reason = /^[a-z_]{1,64}$/.test(code) ? oidcErrors.get(code) : "";
  return reason ? `单点登录失败：${reason}` : "单点登录失败";
};

export { operates, thirdParty, oidcErrorText };
