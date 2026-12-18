<!-- 管理员个人中心-安全设置：安全评分概览与子模块编排（密码、绑定邮箱、安全项扩展插槽、TOTP、受信浏览器） -->
<script setup lang="ts">
import { ref, computed } from "vue";
import { getSecurityActions } from "@/core/registry";
import type { ProfileInfo } from "@/api/sysauth/profile";
import PasswordSection from "./PasswordSection.vue";
import TotpSection from "./TotpSection.vue";
import TrustedBrowsersCard from "./TrustedBrowsersCard.vue";

defineOptions({
  name: "AdminSecurityTab"
});

const props = defineProps<{
  profile: ProfileInfo | null;
  canPassword: boolean;
  canTotpEnable: boolean;
  canTotpDisable: boolean;
  canTrustedList: boolean;
  canTrustedDel: boolean;
}>();

const emit = defineEmits<{
  (e: "updated"): void;
}>();

const trustedRef = ref<InstanceType<typeof TrustedBrowsersCard>>();

const isExternal = computed(() => Boolean(props.profile?.auth_src));
const boundEmail = computed(() => props.profile?.email?.trim() ?? "");
const hasPassword2 = computed(() => Boolean(props.profile?.has_password2));
const extraSecurityActions = computed(() => getSecurityActions("admin"));

/** 基于真实账户状态计算的动态安全评分（满分 100） */
const securityScore = computed(() => {
  if (!props.profile) return 0;
  if (isExternal.value) return 100;
  let score = 40; // 已启用 Argon2id 口令保护与会话签发
  if (props.profile.totp_on) score += 30;
  if (hasPassword2.value) score += 15;
  if (boundEmail.value) score += 15;
  return score;
});

const securityLevel = computed(() => {
  const s = securityScore.value;
  if (s >= 85)
    return { label: "安全等级高", color: "#52c41a", tag: "success" as const };
  if (s >= 60)
    return { label: "安全等级中", color: "#faad14", tag: "warning" as const };
  return { label: "建议加固", color: "#ff4d4f", tag: "danger" as const };
});

const securityChecks = computed(() => {
  if (!props.profile) return [];
  if (isExternal.value) {
    return [
      {
        label: `外部身份源托管（${props.profile.auth_src.toUpperCase()}）`,
        ok: true
      },
      { label: "会话与令牌保护已启用", ok: true }
    ];
  }
  return [
    { label: "Argon2id 口令保护", ok: true },
    {
      label: props.profile.totp_on ? "两步验证已开启" : "建议开启两步验证",
      ok: Boolean(props.profile.totp_on)
    },
    {
      label: hasPassword2.value ? "独立二次密码已设" : "未设独立二次密码",
      ok: hasPassword2.value
    },
    {
      label: boundEmail.value ? "安全邮箱已绑定" : "尚未绑定安全邮箱",
      ok: Boolean(boundEmail.value)
    }
  ];
});

function refreshTrusted() {
  if (props.canTrustedList) {
    trustedRef.value?.refresh();
  }
}
</script>

<template>
  <div class="security-tab pt-1">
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
            {{ securityScore
            }}<span class="text-xs font-normal ml-0.5">分</span>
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

    <!-- 登录密码与二次密码 -->
    <PasswordSection
      :profile="profile"
      :can-password="canPassword"
      @password-changed="refreshTrusted"
      @updated="emit('updated')"
    />
    <el-divider />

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
            isExternal
              ? "外部账号的邮箱由身份提供方管理"
              : boundEmail
                ? "当前已登记安全邮箱，如需修改请联系超级管理员或在个人信息中维护"
                : "尚未登记安全邮箱，可在「个人信息」中补充或由管理员维护"
          }}
        </el-text>
      </div>
    </div>
    <el-divider />

    <!-- 下游业务模块通过 registerSecurityAction() 注册的安全扩展项 -->
    <template v-for="item in extraSecurityActions" :key="item.id">
      <component
        :is="item.component"
        :profile="profile"
        channel="admin"
        @updated="emit('updated')"
      />
      <el-divider />
    </template>

    <!-- 两步验证（TOTP） -->
    <TotpSection
      :profile="profile"
      :can-totp-enable="canTotpEnable"
      :can-totp-disable="canTotpDisable"
      @updated="emit('updated')"
      @trusted-invalidated="refreshTrusted"
    />

    <!-- 受信浏览器 -->
    <template v-if="canTrustedList">
      <el-divider />
      <TrustedBrowsersCard ref="trustedRef" :can-trusted-del="canTrustedDel" />
    </template>
  </div>
</template>

<style lang="scss" scoped>
.security-tab {
  :deep(.el-divider--horizontal) {
    margin: 16px 0;
    border-top: 0.1px var(--el-border-color) var(--el-border-style);
  }
}
</style>
