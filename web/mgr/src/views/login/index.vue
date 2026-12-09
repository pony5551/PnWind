<script setup lang="ts">
import { useI18n } from "vue-i18n";
import md5 from "md5";
import Motion from "./utils/motion";
import { useRoute, useRouter } from "vue-router";
import { message } from "@/utils/message";
import { loginRules, ldapLoginRules, userLoginRules } from "./utils/rule";
import Segmented from "@/components/ReSegmented";
import { getAuthConfig, oidcLoginUrl } from "@/api/user";
import TypeIt from "@/components/ReTypeit";
import { debounce } from "@pureadmin/utils";
import { useNav } from "@/layout/hooks/useNav";
import { useEventListener } from "@vueuse/core";
import { ElMessageBox, type FormInstance } from "element-plus";
import { $t, transformI18n } from "@/plugins/i18n";
import { operates, thirdParty, oidcErrorText } from "./utils/enums";
import { useLayout } from "@/layout/hooks/useLayout";
import LoginPhone from "./components/LoginPhone.vue";
import LoginRegist from "./components/LoginRegist.vue";
import LoginUpdate from "./components/LoginUpdate.vue";
import LoginQrCode from "./components/LoginQrCode.vue";
import { useUserStoreHook } from "@/store/modules/user";
import { initRouter, getTopMenu } from "@/router/utils";
import { bg, avatar, illustration } from "./utils/static";
import { ReImageVerify } from "@/components/ReImageVerify";
import { ref, toRaw, reactive, watch, computed, nextTick } from "vue";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import { useTranslationLang } from "@/layout/hooks/useTranslationLang";
import { useDataThemeChange } from "@/layout/hooks/useDataThemeChange";

import dayIcon from "@/assets/svg/day.svg?component";
import darkIcon from "@/assets/svg/dark.svg?component";
import globalization from "@/assets/svg/globalization.svg?component";
import Lock from "~icons/ri/lock-fill";
import Check from "~icons/ep/check";
import User from "~icons/ri/user-3-fill";
import Info from "~icons/ri/information-line";
import Keyhole from "~icons/ri/shield-keyhole-line";
import ShieldCheck from "~icons/ri/shield-check-line";

defineOptions({
  name: "Login"
});

const imgCode = ref("");
const loginDay = ref(7);
const route = useRoute();
const router = useRouter();
const loading = ref(false);
const checked = ref(false);
const disabled = ref(false);
const ruleFormRef = ref<FormInstance>();
const currentPage = computed(() => {
  return useUserStoreHook().currentPage;
});

const { t } = useI18n();
const { initStorage } = useLayout();
initStorage();
const { dataTheme, themeMode, dataThemeChange } = useDataThemeChange();
dataThemeChange(themeMode.value);
const { title, getDropdownItemStyle, getDropdownItemClass } = useNav();
const { locale, translationCh, translationEn } = useTranslationLang();

/**
 * 登录的是哪一种人：0 用户（「用户管理」里的用户，手机号、邮箱或用户名称登录），1 管理员。
 * 选的是哪个记在 localStorage 的 LOGIN_KIND_KEY 里（值是 "user"、"admin"），下次打开停在上次选的；第一次打开是用户。
 * 读写 localStorage 都可能出错（浏览器禁用了存储），出错时当第一次打开
 */
const LOGIN_KIND_KEY = "pnwind-login-kind";
const KIND_USER = 0;
const KIND_ADMIN = 1;
const loginKindOptions = [{ label: "用户" }, { label: "管理员" }];
const readLoginKind = () => {
  try {
    return localStorage.getItem(LOGIN_KIND_KEY) === "admin"
      ? KIND_ADMIN
      : KIND_USER;
  } catch {
    return KIND_USER;
  }
};
const loginKind = ref(readLoginKind());
const isUserKind = computed(() => loginKind.value === KIND_USER);

/** 管理员的账号密码框照原来预填；用户的不预填 */
const presetAccount = (kind: number) =>
  kind === KIND_ADMIN
    ? { username: "admin", password: "admin123" }
    : { username: "", password: "" };

const ruleForm = reactive({
  ...presetAccount(loginKind.value),
  verifyCode: "",
  totp: ""
});

/** 登录页的入口：后端配了才显示 LDAP 登录、单点登录。取不到配置时只有本地账号登录 */
const authCfg = reactive({ ldap: false, oidc: false, oidcPrimary: false });
getAuthConfig()
  .then(res => {
    if (res.code !== 0 || !res.data) return;
    authCfg.ldap = !!res.data.ldap;
    authCfg.oidc = !!res.data.oidc;
    authCfg.oidcPrimary = !!res.data.oidcPrimary;
  })
  .catch(() => {});

/** 登录方式：""是本地账号，"ldap"是 LDAP 账号 */
const authMode = ref("");
const authModes = [
  { label: "本地账号", value: "" },
  { label: "LDAP", value: "ldap" }
];
/** 单点登录是主入口时，账号密码表单收起来，点了"用账号密码登录"才展开。用户登录没有单点登录，表单一直显示 */
const pwdOpened = ref(false);
const showPwdForm = computed(
  () =>
    isUserKind.value ||
    !(authCfg.oidc && authCfg.oidcPrimary) ||
    pwdOpened.value
);

/** 单点登录：整页跳到后端，由它转到身份提供方，登录完再带着一次性票回到这一页 */
const toOidc = () => {
  window.location.href = oidcLoginUrl;
};

/** 后端的登录错误码：该账号已在别处登录（要二次密码）、二次密码错误、要两步验证码、两步验证码错误、验证码错得太多被锁住 */
const NEED_PASSWORD2 = -10034;
const WRONG_PASSWORD2 = -10035;
const NEED_TOTP = -10036;
const WRONG_TOTP = -10037;
const TOTP_LOCKED = -10039;
/** 二次密码的输入框开着的时候，回车归它，不再触发登录 */
const asking = ref(false);
/** 二次密码：输过以后留着，接着还要两步验证码时一起再提交，不用再输一遍 */
let password2 = "";
/** 后端要了两步验证码之后，登录框里才显示验证码一栏 */
const needTotp = ref(false);
/** 验证码对了以后信任这个浏览器 30 天，期间在这个浏览器上登录不再要验证码 */
const trustBrowser = ref(false);
const totpRef = ref();

// 换了账号或登录方式，前一个账号的二次密码、两步验证都作废
watch([() => ruleForm.username, authMode], () => {
  password2 = "";
  needTotp.value = false;
  ruleForm.totp = "";
});

/** 选用户还是管理员：记下来，换上那一种的预填，清掉上一种的校验提示 */
watch(loginKind, kind => {
  try {
    localStorage.setItem(
      LOGIN_KIND_KEY,
      kind === KIND_ADMIN ? "admin" : "user"
    );
  } catch {
    // 存不了就不记，下次打开停在用户
  }
  Object.assign(ruleForm, presetAccount(kind));
  nextTick(() => ruleFormRef.value?.clearValidate());
});

/** 这一次的校验规则：用户的密码只要求不为空（密码的规则由后端管）；管理员的照原来 */
const formRules = computed(() =>
  isUserKind.value
    ? userLoginRules
    : authMode.value === "ldap"
      ? ldapLoginRules
      : loginRules
);

/** 用户登录：账号是手机号、邮箱或用户名称，密码三重 md5 后提交。没有 LDAP、单点登录、两步验证、二次密码 */
const doUserLogin = () => {
  loading.value = true;
  useUserStoreHook()
    .loginByUser({
      account: ruleForm.username.trim(),
      password: md5(md5(md5(ruleForm.password)))
    })
    .then(afterLogin)
    // 失败时显示后端的 message（账号或密码不正确、失败次数过多、审核中、冻结、已注销、没开通权限）
    .catch(err => message(failReason(err), { type: "error" }))
    .finally(() => {
      disabled.value = false;
      loading.value = false;
    });
};

/** 登录失败的提示：后端没让登录时 reject 的是它的响应（code 是数字），优先显示具体原因 */
const failReason = err =>
  (typeof err?.code === "number"
    ? err.message
    : err?.response?.data?.message) || t("login.pureLoginFail");

/** 登录成功之后：取后端路由，进首页 */
const afterLogin = async () => {
  await initRouter();
  disabled.value = true;
  router.push(getTopMenu(true).path).then(() => {
    message(t("login.pureLoginSuccess"), { type: "success" });
  });
};

/** 提交登录。newPassword2 是刚输入的二次密码：这个账号已在别处登录时才有 */
const doLogin = (newPassword2?: string) => {
  // 上一次登录还没回来就不再发：回车和点按钮同时触发时，多发的那一次会被当成"已在别处登录"
  if (loading.value) return;
  if (isUserKind.value) {
    doUserLogin();
    return;
  }
  if (newPassword2) password2 = newPassword2;
  const ldap = authMode.value === "ldap";
  loading.value = true;
  useUserStoreHook()
    .loginByUsername({
      username: ruleForm.username,
      // 本地账号的密码三重 md5 加密后再提交，二次密码也一样；LDAP 要拿明文去绑定，不做 md5
      password: ldap ? ruleForm.password : md5(md5(md5(ruleForm.password))),
      password2: password2 ? md5(md5(md5(password2))) : undefined,
      code: ruleForm.verifyCode,
      auth: authMode.value,
      totp: needTotp.value ? ruleForm.totp : undefined,
      remember: needTotp.value ? trustBrowser.value : undefined
    })
    .then(afterLogin)
    .catch(err => {
      if (err?.code === NEED_PASSWORD2 || err?.code === WRONG_PASSWORD2) {
        askPassword2(err.message);
        return;
      }
      if ([NEED_TOTP, WRONG_TOTP, TOTP_LOCKED].includes(err?.code)) {
        const first = err.code === NEED_TOTP;
        needTotp.value = true;
        ruleForm.totp = "";
        message(
          err.message || (first ? "请输入两步验证码" : "两步验证码错误"),
          {
            type: first ? "warning" : "error"
          }
        );
        nextTick(() => totpRef.value?.focus());
        return;
      }
      message(failReason(err), { type: "error" });
    })
    .finally(() => {
      disabled.value = false;
      loading.value = false;
    });
};

/** 单点登录回来：地址里带着一次性票（成功）或错误码（失败）。先把参数从地址里去掉，再处理 */
const handleOidcReturn = () => {
  const { ticket, oidc_error } = route.query;
  if (!ticket && !oidc_error) return;
  router.replace({ path: "/login" });
  if (oidc_error) {
    message(oidcErrorText(String(oidc_error)), { type: "error" });
    return;
  }
  if (typeof ticket !== "string") return;
  loading.value = true;
  useUserStoreHook()
    .loginByTicket({ ticket })
    .then(afterLogin)
    .catch(err => message(failReason(err), { type: "error" }))
    .finally(() => {
      disabled.value = false;
      loading.value = false;
    });
};
handleOidcReturn();

/** 一个账号只能有一处登录：已在别处登录时要输二次密码，输对了才登录，并把别处的登录踢下线 */
const askPassword2 = (tip: string) => {
  password2 = ""; // 前一次输的（可能是错的）不再带；取消的话下次登录照常先问
  asking.value = true;
  ElMessageBox.prompt(`${tip}。继续登录会把别处的登录踢下线。`, "系统提示", {
    inputType: "password",
    inputPlaceholder: "二次密码（没有单独设置过的话，就是登录密码）",
    inputValidator: value => !!value || "请输入二次密码",
    confirmButtonText: "继续登录",
    cancelButtonText: "取消",
    closeOnClickModal: false
  })
    .then(({ value }) => doLogin(value))
    .catch(() => {})
    .finally(() => (asking.value = false));
};

const onLogin = async (formEl: FormInstance | undefined) => {
  if (!formEl) return;
  await formEl.validate(valid => {
    if (valid) doLogin();
  });
};

const immediateDebounce: any = debounce(
  formRef => onLogin(formRef),
  1000,
  true
);

useEventListener(document, "keydown", ({ code }) => {
  if (
    ["Enter", "NumpadEnter"].includes(code) &&
    !disabled.value &&
    !loading.value &&
    !asking.value
  )
    immediateDebounce(ruleFormRef.value);
});

watch(imgCode, value => {
  useUserStoreHook().SET_VERIFYCODE(value);
});
watch(checked, bool => {
  useUserStoreHook().SET_ISREMEMBERED(bool);
});
watch(loginDay, value => {
  useUserStoreHook().SET_LOGINDAY(value);
});
</script>

<template>
  <div class="select-none">
    <img :src="bg" class="wave" />
    <div class="flex-c absolute right-5 top-3">
      <!-- 主题 -->
      <el-switch
        v-model="dataTheme"
        inline-prompt
        :active-icon="dayIcon"
        :inactive-icon="darkIcon"
        @change="dataThemeChange"
      />
      <!-- 国际化 -->
      <el-dropdown trigger="click">
        <globalization
          class="hover:text-primary hover:bg-transparent! size-5 ml-1.5 cursor-pointer outline-hidden duration-300"
        />
        <template #dropdown>
          <el-dropdown-menu class="translation">
            <el-dropdown-item
              :style="getDropdownItemStyle(locale, 'zh')"
              :class="['dark:text-white!', getDropdownItemClass(locale, 'zh')]"
              @click="translationCh"
            >
              <IconifyIconOffline
                v-show="locale === 'zh'"
                class="check-zh"
                :icon="Check"
              />
              简体中文
            </el-dropdown-item>
            <el-dropdown-item
              :style="getDropdownItemStyle(locale, 'en')"
              :class="['dark:text-white!', getDropdownItemClass(locale, 'en')]"
              @click="translationEn"
            >
              <span v-show="locale === 'en'" class="check-en">
                <IconifyIconOffline :icon="Check" />
              </span>
              English
            </el-dropdown-item>
          </el-dropdown-menu>
        </template>
      </el-dropdown>
    </div>
    <div class="login-container">
      <div class="img">
        <component :is="toRaw(illustration)" />
      </div>
      <div class="login-box">
        <div class="login-form">
          <avatar class="avatar" />
          <Motion>
            <h2 class="outline-hidden">
              <TypeIt
                :options="{ strings: [title], cursor: false, speed: 100 }"
              />
            </h2>
          </Motion>

          <!-- 登录的是哪一种人：用户（手机号、邮箱或用户名称）、管理员。选的是哪个记在 localStorage 里 -->
          <Motion v-if="currentPage === 0" :delay="50">
            <div class="mb-6">
              <Segmented
                v-model="loginKind"
                :options="loginKindOptions"
                block
              />
            </div>
          </Motion>

          <!-- 单点登录是主入口：放在最上面，账号密码表单收在链接后面。只有管理员有 -->
          <Motion
            v-if="
              currentPage === 0 &&
              !isUserKind &&
              authCfg.oidc &&
              authCfg.oidcPrimary
            "
            :delay="100"
          >
            <div class="mb-6">
              <el-button
                class="w-full"
                size="large"
                type="primary"
                :loading="loading"
                @click="toOidc"
              >
                单点登录
              </el-button>
              <div v-if="!pwdOpened" class="w-full flex-c mt-4">
                <el-button link type="primary" @click="pwdOpened = true">
                  用账号密码登录
                </el-button>
              </div>
            </div>
          </Motion>

          <el-form
            v-if="currentPage === 0 && showPwdForm"
            ref="ruleFormRef"
            :model="ruleForm"
            :rules="formRules"
            :validate-on-rule-change="false"
            size="large"
          >
            <!-- 登录方式：后端开了 LDAP 才显示。只有管理员有 -->
            <Motion v-if="!isUserKind && authCfg.ldap" :delay="50">
              <el-form-item>
                <el-segmented
                  v-model="authMode"
                  :options="authModes"
                  block
                  class="w-full"
                />
              </el-form-item>
            </Motion>

            <Motion :delay="100">
              <el-form-item
                :rules="[
                  {
                    required: true,
                    message: isUserKind
                      ? '请输入手机号、邮箱或用户名称'
                      : transformI18n($t('login.pureUsernameReg')),
                    trigger: 'blur'
                  }
                ]"
                prop="username"
              >
                <el-input
                  v-model="ruleForm.username"
                  clearable
                  :placeholder="
                    isUserKind
                      ? '手机号、邮箱或用户名称'
                      : t('login.pureUsername')
                  "
                  :prefix-icon="useRenderIcon(User)"
                />
              </el-form-item>
            </Motion>

            <Motion :delay="150">
              <el-form-item prop="password">
                <el-input
                  v-model="ruleForm.password"
                  clearable
                  show-password
                  :placeholder="t('login.purePassword')"
                  :prefix-icon="useRenderIcon(Lock)"
                />
              </el-form-item>
            </Motion>

            <Motion :delay="200">
              <el-form-item prop="verifyCode">
                <el-input
                  v-model="ruleForm.verifyCode"
                  clearable
                  :placeholder="t('login.pureVerifyCode')"
                  :prefix-icon="useRenderIcon(Keyhole)"
                >
                  <template v-slot:append>
                    <ReImageVerify v-model:code="imgCode" />
                  </template>
                </el-input>
              </el-form-item>
            </Motion>

            <!-- 两步验证：账号开了两步验证、这个浏览器又不是受信的，后端要了验证码才显示。只有管理员有 -->
            <template v-if="!isUserKind && needTotp">
              <el-form-item prop="totp">
                <el-input
                  ref="totpRef"
                  v-model="ruleForm.totp"
                  clearable
                  maxlength="6"
                  inputmode="numeric"
                  autocomplete="one-time-code"
                  placeholder="两步验证码（验证器 App 上的 6 位数字）"
                  :prefix-icon="useRenderIcon(ShieldCheck)"
                />
              </el-form-item>
              <el-form-item>
                <el-checkbox v-model="trustBrowser">
                  信任这个浏览器 30 天，期间在这里登录不再要验证码
                </el-checkbox>
              </el-form-item>
            </template>

            <Motion :delay="250">
              <el-form-item>
                <div class="w-full h-5 flex-bc">
                  <el-checkbox v-model="checked">
                    <span class="flex">
                      <select
                        v-model="loginDay"
                        :style="{
                          width: loginDay < 10 ? '10px' : '16px',
                          outline: 'none',
                          background: 'none',
                          appearance: 'none',
                          border: 'none'
                        }"
                      >
                        <option value="1">1</option>
                        <option value="7">7</option>
                        <option value="30">30</option>
                      </select>
                      {{ t("login.pureRemember") }}
                      <IconifyIconOffline
                        v-tippy="{
                          content: t('login.pureRememberInfo'),
                          placement: 'top'
                        }"
                        :icon="Info"
                        class="ml-1"
                      />
                    </span>
                  </el-checkbox>
                  <el-button
                    link
                    type="primary"
                    @click="useUserStoreHook().SET_CURRENTPAGE(4)"
                  >
                    {{ t("login.pureForget") }}
                  </el-button>
                </div>
                <el-button
                  class="w-full mt-4!"
                  size="default"
                  type="primary"
                  :loading="loading"
                  :disabled="disabled"
                  @click="onLogin(ruleFormRef)"
                >
                  {{ t("login.pureLogin") }}
                </el-button>
                <!-- 单点登录不是主入口时，放在登录按钮下面。只有管理员有 -->
                <el-button
                  v-if="!isUserKind && authCfg.oidc && !authCfg.oidcPrimary"
                  class="w-full mt-4! ml-0!"
                  size="default"
                  :disabled="loading || disabled"
                  @click="toOidc"
                >
                  单点登录
                </el-button>
              </el-form-item>
            </Motion>

            <Motion :delay="300">
              <el-form-item>
                <div class="w-full h-5 flex-bc">
                  <el-button
                    v-for="(item, index) in operates"
                    :key="index"
                    class="w-full mt-4!"
                    size="default"
                    @click="useUserStoreHook().SET_CURRENTPAGE(index + 1)"
                  >
                    {{ t(item.title) }}
                  </el-button>
                </div>
              </el-form-item>
            </Motion>
          </el-form>

          <Motion v-if="currentPage === 0" :delay="350">
            <el-form-item>
              <el-divider>
                <p class="text-gray-500 text-xs">
                  {{ t("login.pureThirdLogin") }}
                </p>
              </el-divider>
              <div class="w-full flex justify-evenly">
                <span
                  v-for="(item, index) in thirdParty"
                  :key="index"
                  :title="t(item.title)"
                >
                  <IconifyIconOnline
                    :icon="`ri:${item.icon}-fill`"
                    width="20"
                    class="cursor-pointer text-gray-500 hover:text-blue-400"
                  />
                </span>
              </div>
            </el-form-item>
          </Motion>
          <!-- 手机号登录 -->
          <LoginPhone v-if="currentPage === 1" />
          <!-- 二维码登录 -->
          <LoginQrCode v-if="currentPage === 2" />
          <!-- 注册 -->
          <LoginRegist v-if="currentPage === 3" />
          <!-- 忘记密码 -->
          <LoginUpdate v-if="currentPage === 4" />
        </div>
      </div>
    </div>
    <div
      class="w-full flex-c absolute bottom-3 text-sm text-[rgba(0,0,0,0.6)] dark:text-[rgba(220,220,242,0.8)]"
    >
      <!-- 品牌名随 platform-config.json 的 Title 动态读取，移除上游 vue-pure-admin 外部仓库链接 -->
      Copyright © 2020-present
      <span>&nbsp;{{ title }}</span>
    </div>
  </div>
</template>

<style scoped>
@import url("@/style/login.css");
</style>

<style lang="scss" scoped>
:deep(.el-input-group__append, .el-input-group__prepend) {
  padding: 0;
}

.translation {
  :deep(.el-dropdown-menu__item) {
    padding: 5px 40px;
  }

  .check-zh {
    position: absolute;
    left: 20px;
  }

  .check-en {
    position: absolute;
    left: 20px;
  }
}
</style>
