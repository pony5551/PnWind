import { reactive } from "vue";
import type { FormRules } from "element-plus";
import { $t, transformI18n } from "@/plugins/i18n";

/** 6位数字验证码正则 */
export const REGEXP_SIX = /^\d{6}$/;

/** 密码正则（密码格式应为8-18位数字、字母、符号的任意两种组合） */
export const REGEXP_PWD =
  /^(?![0-9]+$)(?![a-z]+$)(?![A-Z]+$)(?!([^(0-9a-zA-Z)]|[()])+$)(?!^.*[\u4E00-\u9FA5].*$)([^(0-9a-zA-Z)]|[()]|[a-z]|[A-Z]|[0-9]){8,18}$/;

/** 登录校验 */
const loginRules = reactive<FormRules>({
  password: [
    {
      validator: (_rule, value, callback) => {
        if (value === "") {
          callback(new Error(transformI18n($t("login.purePassWordReg"))));
        } else if (!REGEXP_PWD.test(value)) {
          callback(new Error(transformI18n($t("login.purePassWordRuleReg"))));
        } else {
          callback();
        }
      },
      trigger: "blur"
    }
  ],
  // 两步验证码：开了两步验证的账号，登录时后端要了才显示这一栏
  totp: [
    {
      validator: (_rule, value, callback) => {
        if (value === "") {
          callback(new Error("请输入两步验证码"));
        } else if (!REGEXP_SIX.test(value)) {
          callback(new Error("两步验证码是 6 位数字"));
        } else {
          callback();
        }
      },
      trigger: "blur"
    }
  ]
});

/** LDAP 登录校验：口令由 LDAP 服务器判断，这里只要求不为空，本地口令的格式规则不适用 */
const ldapLoginRules = reactive<FormRules>({
  password: [
    {
      validator: (_rule, value, callback) => {
        if (value === "") {
          callback(new Error(transformI18n($t("login.purePassWordReg"))));
        } else {
          callback();
        }
      },
      trigger: "blur"
    }
  ]
});

/** 用户登录校验（「用户管理」里的用户）：密码只要求不为空，用户的密码规则和管理员的不一样，由后端判断 */
const userLoginRules = reactive<FormRules>({
  password: ldapLoginRules.password
});

export { loginRules, ldapLoginRules, userLoginRules };
