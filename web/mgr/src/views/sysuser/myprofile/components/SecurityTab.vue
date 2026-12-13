<!-- 普通用户个人中心-安全设置：登录密码修改、支付密码设置/修改、绑定邮箱（UI）与最近登录安全概览 -->
<script setup lang="ts">
import md5 from "md5";
import dayjs from "dayjs";
import { zxcvbn } from "@zxcvbn-ts/core";
import { ref, reactive, computed } from "vue";
import { message } from "@/utils/message";
import type { FormInstance, FormRules } from "element-plus";
import { deviceDetection, isAllEmpty } from "@pureadmin/utils";
import EmailChangeDialog from "./EmailChangeDialog.vue";
import {
  type MyProfileInfo,
  actMyProfilePassword,
  actMyProfilePayPassword
} from "@/api/sysuser/myprofile";

defineOptions({
  name: "UserSecurityTab"
});

const props = defineProps<{
  profile: MyProfileInfo | null;
  canPassword: boolean;
  canPayPassword: boolean;
}>();

const emit = defineEmits<{
  (e: "updated"): void;
}>();

const boundEmail = computed(() => props.profile?.email?.trim() ?? "");
const hasPayPwd = computed(() => Boolean(props.profile?.has_pay_pwd));
const emailDialogVisible = ref(false);

const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

/** 登录密码：3 重 MD5；支付（资金）密码：5 重 MD5（与后台重置资金密码协议一致） */
const hashLoginPwd = (raw: string) => (raw ? md5(md5(md5(raw))) : "");
const hashPayPwd = (raw: string) =>
  raw ? md5(md5(md5(md5(md5(raw))))) : "";

const pwdProgress = [
  { color: "#e74242", text: "非常弱" },
  { color: "#EFBD47", text: "弱" },
  { color: "#ffa500", text: "一般" },
  { color: "#1bbf1b", text: "强" },
  { color: "#008000", text: "非常强" }
];

// ─── 修改登录密码弹窗 ────────────────────────────────────────────────────────
const pwdDialogVisible = ref(false);
const pwdFormRef = ref<FormInstance>();
const saving = ref(false);
const pwdForm = reactive({
  old_password: "",
  new_password: "",
  confirm_password: ""
});

const pwdScore = computed(() =>
  isAllEmpty(pwdForm.new_password) ? -1 : zxcvbn(pwdForm.new_password).score
);

/** 新密码的规则照「用户管理」页重置密码的：6-255 个字符 */
const pwdRules: FormRules = {
  old_password: [{ required: true, message: "请输入原密码", trigger: "blur" }],
  new_password: [
    { required: true, message: "请输入新密码", trigger: "blur" },
    { min: 6, max: 255, message: "密码长度为 6-255 个字符", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value && value === pwdForm.old_password) {
          callback(new Error("新密码不能与原密码相同"));
          return;
        }
        callback();
      },
      trigger: "blur"
    }
  ],
  confirm_password: [
    { required: true, message: "请再输一次新密码", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value !== pwdForm.new_password) {
          callback(new Error("两次输入的新密码不一样"));
        } else {
          callback();
        }
      },
      trigger: "blur"
    }
  ]
};

function openPwdDialog() {
  pwdForm.old_password = "";
  pwdForm.new_password = "";
  pwdForm.confirm_password = "";
  pwdFormRef.value?.clearValidate();
  pwdDialogVisible.value = true;
}

function onSavePassword() {
  pwdFormRef.value?.validate(async valid => {
    if (!valid || saving.value) return;
    saving.value = true;
    try {
      const res = await actMyProfilePassword({
        old_password: hashLoginPwd(pwdForm.old_password),
        new_password: hashLoginPwd(pwdForm.new_password)
      }).catch(() => null);
      if (res?.code === 0) {
        message(res.message || "密码已修改", { type: "success" });
        pwdDialogVisible.value = false;
      } else {
        // 原密码不正确（-90002）、错太多（-10041）等，显示后端的 message
        message(res?.message || "修改密码失败", { type: "error" });
      }
    } finally {
      saving.value = false;
    }
  });
}

// ─── 设置/修改支付密码弹窗 ───────────────────────────────────────────────────
const payDialogVisible = ref(false);
const payFormRef = ref<FormInstance>();
const paySaving = ref(false);
const payForm = reactive({
  login_password: "",
  old_pay_password: "",
  new_pay_password: "",
  confirm_pay_password: ""
});

const payScore = computed(() =>
  isAllEmpty(payForm.new_pay_password)
    ? -1
    : zxcvbn(payForm.new_pay_password).score
);

const payRules = computed<FormRules>(() => ({
  login_password: hasPayPwd.value
    ? []
    : [{ required: true, message: "请输入当前登录密码", trigger: "blur" }],
  old_pay_password: hasPayPwd.value
    ? [{ required: true, message: "请输入原支付密码", trigger: "blur" }]
    : [],
  new_pay_password: [
    { required: true, message: "请输入新支付密码", trigger: "blur" },
    { min: 6, max: 255, message: "支付密码长度为 6-255 个字符", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (hasPayPwd.value && value && value === payForm.old_pay_password) {
          callback(new Error("新支付密码不能与原支付密码相同"));
          return;
        }
        callback();
      },
      trigger: "blur"
    }
  ],
  confirm_pay_password: [
    { required: true, message: "请再输一次新支付密码", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value !== payForm.new_pay_password) {
          callback(new Error("两次输入的新支付密码不一样"));
        } else {
          callback();
        }
      },
      trigger: "blur"
    }
  ]
}));

function openPayDialog() {
  payForm.login_password = "";
  payForm.old_pay_password = "";
  payForm.new_pay_password = "";
  payForm.confirm_pay_password = "";
  payFormRef.value?.clearValidate();
  payDialogVisible.value = true;
}

function onSavePayPassword() {
  payFormRef.value?.validate(async valid => {
    if (!valid || paySaving.value) return;
    paySaving.value = true;
    try {
      const payload = hasPayPwd.value
        ? {
            old_pay_password: hashPayPwd(payForm.old_pay_password),
            new_pay_password: hashPayPwd(payForm.new_pay_password)
          }
        : {
            login_password: hashLoginPwd(payForm.login_password),
            new_pay_password: hashPayPwd(payForm.new_pay_password)
          };
      const res = await actMyProfilePayPassword(payload).catch(() => null);
      if (res?.code === 0) {
        message(
          res.message || (hasPayPwd.value ? "支付密码已修改" : "支付密码已设置"),
          { type: "success" }
        );
        payDialogVisible.value = false;
        emit("updated");
      } else {
        message(res?.message || "操作失败", { type: "error" });
      }
    } finally {
      paySaving.value = false;
    }
  });
}
</script>

<template>
  <div class="pt-1">
    <!-- 账户密码 -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">账户密码</p>
        <el-text type="info" size="small">
          定期更换高强度登录密码可提升账号安全性，修改后当前登录状态保持有效
        </el-text>
      </div>
      <el-button
        v-if="canPassword"
        type="primary"
        plain
        @click="openPwdDialog"
      >
        修改
      </el-button>
    </div>
    <el-divider />

    <!-- 支付密码 -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">
          支付密码
          <el-tag
            v-if="profile"
            size="small"
            class="ml-2"
            :type="hasPayPwd ? 'success' : 'info'"
          >
            {{ hasPayPwd ? "已设置" : "未设置" }}
          </el-tag>
        </p>
        <el-text type="info" size="small">
          {{
            hasPayPwd
              ? "用于资金支付、提现等敏感操作校验，修改时需验证原支付密码"
              : "用于资金支付、提现等敏感操作校验，首次设置需验证当前登录密码"
          }}
        </el-text>
      </div>
      <el-button
        v-if="canPayPassword && profile"
        type="primary"
        plain
        @click="openPayDialog"
      >
        {{ hasPayPwd ? "修改" : "设置" }}
      </el-button>
    </div>
    <el-divider />

    <!-- 绑定邮箱 -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">
          绑定邮箱
          <el-tag
            v-if="profile"
            size="small"
            class="ml-2"
            :type="boundEmail ? 'success' : 'info'"
          >
            {{ boundEmail || "未绑定" }}
          </el-tag>
        </p>
        <el-text type="info" size="small">
          {{
            boundEmail
              ? "修改绑定邮箱需先通过旧邮箱验证码校验，再点击新邮箱验证链接完成确认"
              : "尚未绑定邮箱；绑定需校验当前登录密码并点击新邮箱验证链接完成确认"
          }}
        </el-text>
      </div>
      <el-button
        v-if="profile"
        type="primary"
        plain
        @click="emailDialogVisible = true"
      >
        {{ boundEmail ? "修改" : "绑定" }}
      </el-button>
    </div>
    <el-divider />

    <!-- 最近登录安全概览 -->
    <div class="pt-1">
      <div class="text-sm font-medium mb-3 text-(--el-text-color-primary)">
        登录安全概览
      </div>
      <el-descriptions :column="deviceDetection() ? 1 : 2" border>
        <el-descriptions-item label="最近登录时间">
          {{ fmtTime(profile?.last_login_at) }}
        </el-descriptions-item>
        <el-descriptions-item label="最近登录地址">
          {{ profile?.last_login_ip || "-" }}
        </el-descriptions-item>
      </el-descriptions>
    </div>

    <!-- 修改登录密码弹窗 -->
    <el-dialog
      v-model="pwdDialogVisible"
      title="修改登录密码"
      width="440px"
      destroy-on-close
      :closeOnClickModal="false"
      :fullscreen="deviceDetection()"
    >
      <el-form
        ref="pwdFormRef"
        :model="pwdForm"
        :rules="pwdRules"
        label-width="110px"
      >
        <el-form-item label="原密码" prop="old_password">
          <el-input
            v-model="pwdForm.old_password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入原密码"
          />
        </el-form-item>
        <el-form-item label="新密码" prop="new_password">
          <el-input
            v-model="pwdForm.new_password"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="6-255 个字符"
          />
        </el-form-item>
        <div v-if="pwdForm.new_password" class="mb-4 ml-[110px] flex">
          <div
            v-for="({ color, text }, idx) in pwdProgress"
            :key="text"
            class="flex-1"
            :style="{ marginLeft: idx !== 0 ? '4px' : 0 }"
          >
            <el-progress
              striped
              striped-flow
              :duration="pwdScore === idx ? 6 : 0"
              :percentage="pwdScore >= idx ? 100 : 0"
              :color="color"
              :stroke-width="8"
              :show-text="false"
            />
            <p
              class="text-center text-xs mt-1"
              :style="{ color: pwdScore === idx ? color : '' }"
            >
              {{ text }}
            </p>
          </div>
        </div>
        <el-form-item label="再输一次新密码" prop="confirm_password">
          <el-input
            v-model="pwdForm.confirm_password"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="请再输一次新密码"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="pwdDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="saving" @click="onSavePassword">
          确认修改
        </el-button>
      </template>
    </el-dialog>

    <!-- 设置/修改支付密码弹窗 -->
    <el-dialog
      v-model="payDialogVisible"
      :title="hasPayPwd ? '修改支付密码' : '设置支付密码'"
      width="440px"
      destroy-on-close
      :closeOnClickModal="false"
      :fullscreen="deviceDetection()"
    >
      <el-form
        ref="payFormRef"
        :model="payForm"
        :rules="payRules"
        label-width="110px"
      >
        <el-form-item
          v-if="!hasPayPwd"
          label="当前登录密码"
          prop="login_password"
        >
          <el-input
            v-model="payForm.login_password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入当前登录密码进行身份核验"
          />
        </el-form-item>
        <el-form-item v-else label="原支付密码" prop="old_pay_password">
          <el-input
            v-model="payForm.old_pay_password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入原支付密码"
          />
        </el-form-item>
        <el-form-item label="新支付密码" prop="new_pay_password">
          <el-input
            v-model="payForm.new_pay_password"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="6-255 个字符"
          />
        </el-form-item>
        <div v-if="payForm.new_pay_password" class="mb-4 ml-[110px] flex">
          <div
            v-for="({ color, text }, idx) in pwdProgress"
            :key="text"
            class="flex-1"
            :style="{ marginLeft: idx !== 0 ? '4px' : 0 }"
          >
            <el-progress
              striped
              striped-flow
              :duration="payScore === idx ? 6 : 0"
              :percentage="payScore >= idx ? 100 : 0"
              :color="color"
              :stroke-width="8"
              :show-text="false"
            />
            <p
              class="text-center text-xs mt-1"
              :style="{ color: payScore === idx ? color : '' }"
            >
              {{ text }}
            </p>
          </div>
        </div>
        <el-form-item label="确认支付密码" prop="confirm_pay_password">
          <el-input
            v-model="payForm.confirm_pay_password"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="请再输一次新支付密码"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="payDialogVisible = false">取消</el-button>
        <el-button
          type="primary"
          :loading="paySaving"
          @click="onSavePayPassword"
        >
          {{ hasPayPwd ? "确认修改" : "确认设置" }}
        </el-button>
      </template>
    </el-dialog>

    <!-- 绑定/修改邮箱分步弹窗 -->
    <EmailChangeDialog
      v-model="emailDialogVisible"
      :current-email="boundEmail"
    />
  </div>
</template>

<style lang="scss" scoped>
.el-divider--horizontal {
  margin: 16px 0;
  border-top: 0.1px var(--el-border-color) var(--el-border-style);
}
</style>
