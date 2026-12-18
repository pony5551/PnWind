<script setup lang="ts">
import { useI18n } from "vue-i18n";
import Motion from "./utils/motion";
import { useRoute, useRouter } from "vue-router";
import { message } from "@/utils/message";
import { loginRules, ldapLoginRules, userLoginRules } from "./utils/rule";
import Segmented from "@/components/ReSegmented";
import { getAuthConfig, oidcLoginUrl } from "@/api/user";
import { debounce } from "@pureadmin/utils";
import { useNav } from "@/layout/hooks/useNav";
import { useEventListener } from "@vueuse/core";
import { ElMessageBox, type FormInstance } from "element-plus";
import { $t, transformI18n } from "@/plugins/i18n";
import { oidcErrorText } from "./utils/enums";
import { useLayout } from "@/layout/hooks/useLayout";
import { useUserStoreHook } from "@/store/modules/user";
import { initRouter, getTopMenu } from "@/router/utils";
import { bg, avatar, illustration } from "./utils/static";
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
import ShieldCheck from "~icons/ri/shield-check-line";

defineOptions({
  name: "Login"
});

const loginDay = ref(7);
const route = useRoute();
const router = useRouter();
const loading = ref(false);
const checked = ref(false);
const disabled = ref(false);
const ruleFormRef = ref<FormInstance>();

const { t } = useI18n();
const { initStorage } = useLayout();
initStorage();
const { dataTheme, themeMode, dataThemeChange } = useDataThemeChange();
dataThemeChange(themeMode.value);
const { title, getDropdownItemStyle, getDropdownItemClass } = useNav();
const { locale, translationCh, translationEn } = useTranslationLang();

/**
 * 登录身份通道：0 普通用户（手机号、邮箱或用户名称登录），1 管理员。
 * 记录在 localStorage，下次打开自动停在上次选择的通道；首次打开默认管理员或用户。
 */
const LOGIN_KIND_KEY = "pnwind-login-kind";
const KIND_USER = 0;
const KIND_ADMIN = 1;
const loginKindOptions = [{ label: "用户" }, { label: "管理员" }];
const readLoginKind = () => {
  try {
    return localStorage.getItem(LOGIN_KIND_KEY) === "user"
      ? KIND_USER
      : KIND_ADMIN;
  } catch {
    return KIND_ADMIN;
  }
};
const loginKind = ref(readLoginKind());
const isUserKind = computed(() => loginKind.value === KIND_USER);

/** 生产环境严禁预填默认账号密码，避免将默认凭据暴露在发布产物中 */
const ruleForm = reactive({
  username: "",
  password: "",
  totp: ""
});

/** 登录页入口配置：后端启用才显示 LDAP、OIDC 单点登录 */
const authCfg = reactive({ ldap: false, oidc: false, oidcPrimary: false });
getAuthConfig()
  .then(res => {
    if (res.code !== 0 || !res.data) return;
    authCfg.ldap = !!res.data.ldap;
    authCfg.oidc = !!res.data.oidc;
    authCfg.oidcPrimary = !!res.data.oidcPrimary;
  })
  .catch(() => {});

/** 登录方式："" 是本地账号，"ldap" 是 LDAP 账号 */
const authMode = ref("");
const authModes = [
  { label: "本地账号", value: "" },
  { label: "LDAP", value: "ldap" }
];
/** 单点登录是主入口时，账号密码表单收起，点击"用账号密码登录"才展开；普通用户始终显示表单 */
const pwdOpened = ref(false);
const showPwdForm = computed(
  () =>
    isUserKind.value ||
    !(authCfg.oidc && authCfg.oidcPrimary) ||
    pwdOpened.value
);

/** 单点登录：整页跳到后端，由其转到身份提供方，登录完带着一次性票回到本页 */
const toOidc = () => {
  window.location.href = oidcLoginUrl;
};

/** 后端登录状态码：已在别处登录（需二次密码）、二次密码错、需两步验证、两步验证错、两步验证锁定 */
const NEED_PASSWORD2 = -10034;
const WRONG_PASSWORD2 = -10035;
const NEED_TOTP = -10036;
const WRONG_TOTP = -10037;
const TOTP_LOCKED = -10039;
const asking = ref(false);
let password2 = "";
const needTotp = ref(false);
const trustBrowser = ref(false);
const totpRef = ref();

// 切换账号或登录方式时作废上一次的二次密码与两步验证状态
watch([() => ruleForm.username, authMode], () => {
  password2 = "";
  needTotp.value = false;
  ruleForm.totp = "";
});

// 切换用户 / 管理员通道：记住选择并清空表单与校验态
watch(loginKind, kind => {
  try {
    localStorage.setItem(
      LOGIN_KIND_KEY,
      kind === KIND_ADMIN ? "admin" : "user"
    );
  } catch {
    // 浏览器禁用存储时静默忽略
  }
  ruleForm.username = "";
  ruleForm.password = "";
  ruleForm.totp = "";
  password2 = "";
  needTotp.value = false;
  nextTick(() => ruleFormRef.value?.clearValidate());
});

const formRules = computed(() =>
  isUserKind.value
    ? userLoginRules
    : authMode.value === "ldap"
      ? ldapLoginRules
      : loginRules
);

/** 计算登录成功后的安全站内跳转地址（优先回跳登录前携带的 redirect 参数，防开放重定向） */
const resolveLoginTarget = () => {
  const raw = route.query.redirect;
  if (
    typeof raw === "string" &&
    raw.startsWith("/") &&
    !raw.startsWith("//") &&
    raw !== "/login"
  ) {
    return raw;
  }
  return getTopMenu(true)?.path || "/welcome";
};

/** 登录成功：加载动态菜单并跳转（若为无权 redirect 则安全回落首页） */
const afterLogin = async () => {
  await initRouter();
  disabled.value = true;
  const target = resolveLoginTarget();
  router
    .push(target)
    .catch(() => router.push(getTopMenu(true)?.path || "/welcome"))
    .then(() => {
      message(t("login.pureLoginSuccess"), { type: "success" });
    });
};

const failReason = (err: any) =>
  (typeof err?.code === "number"
    ? err.message
    : err?.response?.data?.message) || t("login.pureLoginFail");

/** 普通用户登录：账号支持手机号、邮箱或唯一用户名称，口令经 X-Pwd-Mode: plain 直传（服务端 Argon2id 核验与自动升级） */
const doUserLogin = () => {
  loading.value = true;
  useUserStoreHook()
    .loginByUser({
      account: ruleForm.username.trim(),
      password: ruleForm.password
    })
    .then(afterLogin)
    .catch(err => message(failReason(err), { type: "error" }))
    .finally(() => {
      disabled.value = false;
      loading.value = false;
    });
};

/** 管理员登录：支持本地 / LDAP / 顶号二次密码 / TOTP 两步验证与 30 天受信浏览器 */
const doLogin = (newPassword2?: string) => {
  if (loading.value) return;
  if (isUserKind.value) {
    doUserLogin();
    return;
  }
  if (newPassword2) password2 = newPassword2;
  loading.value = true;
  useUserStoreHook()
    .loginByUsername({
      username: ruleForm.username,
      password: ruleForm.password,
      password2: password2 || undefined,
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
          { type: first ? "warning" : "error" }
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

/** OIDC 回调处理：先清理地址栏一次性票据或错误参数再交换会话 */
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

const askPassword2 = (tip: string) => {
  password2 = "";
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
            <h2 class="outline-hidden">{{ title }}</h2>
          </Motion>

          <!-- 登录通道：用户 / 管理员 -->
          <Motion :delay="50">
            <div class="mb-6">
              <Segmented
                v-model="loginKind"
                :options="loginKindOptions"
                block
              />
            </div>
          </Motion>

          <!-- 单点登录为主入口（仅管理员通道） -->
          <Motion
            v-if="!isUserKind && authCfg.oidc && authCfg.oidcPrimary"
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
            v-if="showPwdForm"
            ref="ruleFormRef"
            :model="ruleForm"
            :rules="formRules"
            :validate-on-rule-change="false"
            size="large"
            @submit.prevent="onLogin(ruleFormRef)"
          >
            <!-- 登录方式：后端启用 LDAP 才显示（仅管理员通道） -->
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
                  autocomplete="username"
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
                  autocomplete="current-password"
                  :placeholder="t('login.purePassword')"
                  :prefix-icon="useRenderIcon(Lock)"
                />
              </el-form-item>
            </Motion>

            <!-- 两步验证（仅管理员通道） -->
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

            <Motion :delay="200">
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
                </div>
                <el-button
                  class="w-full mt-4!"
                  size="default"
                  type="primary"
                  native-type="submit"
                  :loading="loading"
                  :disabled="disabled"
                >
                  {{ t("login.pureLogin") }}
                </el-button>
                <!-- 单点登录非主入口时放在登录按钮下方 -->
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
          </el-form>
        </div>
      </div>
    </div>
    <div
      class="w-full flex-c absolute bottom-3 text-sm text-[rgba(0,0,0,0.6)] dark:text-[rgba(220,220,242,0.8)]"
    >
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
