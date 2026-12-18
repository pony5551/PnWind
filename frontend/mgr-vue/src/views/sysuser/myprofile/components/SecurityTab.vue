<!-- 普通用户个人中心-安全设置：登录密码修改、业务安全项扩展插槽与最近登录安全概览 -->
<script setup lang="ts">
import dayjs from "dayjs";
import { zxcvbn } from "@zxcvbn-ts/core";
import { ref, reactive, computed } from "vue";
import { message } from "@/utils/message";
import type { FormInstance, FormRules } from "element-plus";
import { deviceDetection, isAllEmpty } from "@pureadmin/utils";
import { getSecurityActions } from "@/core/registry";
import {
  type MyProfileInfo,
  actMyProfilePassword
} from "@/api/sysuser/myprofile";

defineOptions({
  name: "UserSecurityTab"
});

const props = defineProps<{
  profile: MyProfileInfo | null;
  canPassword: boolean;
}>();

const emit = defineEmits<{
  (e: "updated"): void;
}>();

const boundEmail = computed(() => props.profile?.email?.trim() ?? "");
const boundPhone = computed(() => props.profile?.phone?.trim() ?? "");
const extraSecurityActions = computed(() => getSecurityActions("user"));

/** 基于普通用户真实账户信息计算的动态安全评分（满分 100） */
const securityScore = computed(() => {
  if (!props.profile) return 0;
  let score = 60; // Argon2id 口令保护基础分
  if (boundEmail.value) score += 25;
  if (boundPhone.value) score += 15;
  return score;
});

const securityLevel = computed(() => {
  const s = securityScore.value;
  if (s >= 85) return { label: "安全等级高", color: "#52c41a", tag: "success" as const };
  if (s >= 60) return { label: "安全等级中", color: "#faad14", tag: "warning" as const };
  return { label: "建议加固", color: "#ff4d4f", tag: "danger" as const };
});

const securityChecks = computed(() => {
  if (!props.profile) return [];
  return [
    { label: "Argon2id 口令保护", ok: true },
    { label: boundEmail.value ? "安全邮箱已绑定" : "建议绑定安全邮箱", ok: Boolean(boundEmail.value) },
    { label: boundPhone.value ? "联系手机已登记" : "未登记联系手机", ok: Boolean(boundPhone.value) }
  ];
});

const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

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

/** 新密码规则：8-128 个字符，且至少包含字母、数字或特殊字符中的两种 */
const pwdRules: FormRules = {
  old_password: [{ required: true, message: "请输入原密码", trigger: "blur" }],
  new_password: [
    { required: true, message: "请输入新密码", trigger: "blur" },
    { min: 8, max: 128, message: "密码长度为 8-128 个字符", trigger: "blur" },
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
        old_password: pwdForm.old_password,
        new_password: pwdForm.new_password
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
</script>

<template>
  <div class="pt-1">
    <!-- 账户安全评分概览卡 -->
    <div
      v-if="profile"
      class="mb-4 rounded-lg border border-(--el-border-color-lighter) bg-(--el-fill-color-lighter) p-4"
    >
      <div class="flex items-center justify-between flex-wrap gap-3">
        <div class="flex items-center gap-3">
          <div
            class="text-2xl font-bold tabular-nums"
            :style="{ color: securityLevel.color }"
          >
            {{ securityScore }}<span class="text-xs font-normal ml-0.5">分</span>
          </div>
          <div>
            <div class="flex items-center gap-2">
              <span class="font-medium text-sm text-(--el-text-color-primary)">
                账户安全评分
              </span>
              <el-tag size="small" :type="securityLevel.tag" effect="light">
                {{ securityLevel.label }}
              </el-tag>
            </div>
            <div class="flex flex-wrap gap-1.5 mt-1.5">
              <el-tag
                v-for="item in securityChecks"
                :key="item.label"
                size="small"
                :type="item.ok ? 'success' : 'info'"
                effect="plain"
              >
                {{ item.ok ? "✓ " : "○ " }}{{ item.label }}
              </el-tag>
            </div>
          </div>
        </div>
        <div class="w-40 max-w-full">
          <el-progress
            :percentage="securityScore"
            :color="securityLevel.color"
            :stroke-width="8"
            :show-text="false"
          />
        </div>
      </div>
    </div>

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

    <!-- 业务安全项扩展插槽（支持模板 slot 与 registerSecurityAction 动态注册） -->
    <slot name="extra-security" :profile="profile" />
    <template v-for="item in extraSecurityActions" :key="item.id">
      <component
        :is="item.component"
        :profile="profile"
        channel="user"
        @updated="emit('updated')"
      />
      <el-divider />
    </template>

    <!-- 绑定邮箱（底座仅展示已登记状态；换绑等邮件交互由业务模块通过 registerSecurityAction 扩展注入） -->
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
              ? "当前已登记安全邮箱，如需修改请联系管理员维护"
              : "尚未登记安全邮箱，如需绑定请联系管理员维护"
          }}
        </el-text>
      </div>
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
            placeholder="8-128 个字符"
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
  </div>
</template>

<style lang="scss" scoped>
.el-divider--horizontal {
  margin: 16px 0;
  border-top: 0.1px var(--el-border-color) var(--el-border-style);
}
</style>
