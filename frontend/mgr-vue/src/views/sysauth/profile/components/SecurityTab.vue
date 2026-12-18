<!-- 管理员个人中心-安全设置：登录密码修改、二次密码修改、绑定邮箱（UI）、TOTP 两步验证启停与受信浏览器管理 -->
<script setup lang="ts">
import dayjs from "dayjs";
import { zxcvbn } from "@zxcvbn-ts/core";
import { h, ref, reactive, computed, onMounted } from "vue";
import { message } from "@/utils/message";
import { ElMessageBox, type FormInstance, type FormRules } from "element-plus";
import { addDialog } from "@/components/ReDialog";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import { deviceDetection, isAllEmpty } from "@pureadmin/utils";
import Delete from "~icons/ep/delete";
import totpForm from "../totp.vue";
import EmailChangeDialog from "./EmailChangeDialog.vue";
import type { TotpFormItem } from "../utils/types";
import {
  type ProfileInfo,
  type TrustedBrowser,
  actProfilePassword,
  actProfileTotpSetup,
  actProfileTotpEnable,
  actProfileTotpDisable,
  actProfileTrustedList,
  actProfileTrustedDel
} from "@/api/sysauth/profile";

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

const isExternal = computed(() => Boolean(props.profile?.auth_src));
const boundEmail = computed(() => props.profile?.email?.trim() ?? "");
const hasPassword2 = computed(() => Boolean(props.profile?.has_password2));
const emailDialogVisible = ref(false);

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
  if (s >= 85) return { label: "安全等级高", color: "#52c41a", tag: "success" as const };
  if (s >= 60) return { label: "安全等级中", color: "#faad14", tag: "warning" as const };
  return { label: "建议加固", color: "#ff4d4f", tag: "danger" as const };
});

const securityChecks = computed(() => {
  if (!props.profile) return [];
  if (isExternal.value) {
    return [
      { label: `外部身份源托管（${props.profile.auth_src.toUpperCase()}）`, ok: true },
      { label: "会话与令牌保护已启用", ok: true }
    ];
  }
  return [
    { label: "Argon2id 口令保护", ok: true },
    { label: props.profile.totp_on ? "两步验证已开启" : "建议开启两步验证", ok: Boolean(props.profile.totp_on) },
    { label: hasPassword2.value ? "独立二次密码已设" : "未设独立二次密码", ok: hasPassword2.value },
    { label: boundEmail.value ? "安全邮箱已绑定" : "尚未绑定安全邮箱", ok: Boolean(boundEmail.value) }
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
const pwdSaving = ref(false);
const pwdFormRef = ref<FormInstance>();
const pwdForm = reactive({
  old_password: "",
  new_password: "",
  confirm_password: ""
});

const pwdScore = computed(() =>
  isAllEmpty(pwdForm.new_password) ? -1 : zxcvbn(pwdForm.new_password).score
);

const pwdRules: FormRules = {
  old_password: [
    { required: true, message: "请输入原登录密码", trigger: "blur" }
  ],
  new_password: [
    { required: true, message: "请输入新登录密码", trigger: "blur" },
    { min: 8, max: 128, message: "登录密码长度为 8-128 个字符", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value && value === pwdForm.old_password) {
          callback(new Error("新登录密码不能与原登录密码相同"));
          return;
        }
        callback();
      },
      trigger: "blur"
    }
  ],
  confirm_password: [
    { required: true, message: "请再次输入新登录密码", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value !== pwdForm.new_password) {
          callback(new Error("两次输入的新登录密码不一致"));
          return;
        }
        callback();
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

function submitPassword() {
  pwdFormRef.value?.validate(async valid => {
    if (!valid || pwdSaving.value) return;
    pwdSaving.value = true;
    try {
      const res = await actProfilePassword({
        old_password: pwdForm.old_password,
        new_password: pwdForm.new_password
      }).catch(() => null);
      if (res?.code === 0) {
        message(res.message || "登录密码已修改", { type: "success" });
        pwdDialogVisible.value = false;
        // 修改登录密码后后端会清空受信浏览器，同步刷新列表
        if (props.canTrustedList) {
          loadTrusted();
        }
      } else {
        message(res?.message || "修改登录密码失败", { type: "error" });
      }
    } finally {
      pwdSaving.value = false;
    }
  });
}

// ─── 设置/修改二次密码弹窗 ───────────────────────────────────────────────────
const pwd2DialogVisible = ref(false);
const pwd2Saving = ref(false);
const pwd2FormRef = ref<FormInstance>();
const pwd2Form = reactive({
  old_password: "",
  new_password2: "",
  confirm_password2: ""
});

const pwd2Score = computed(() =>
  isAllEmpty(pwd2Form.new_password2) ? -1 : zxcvbn(pwd2Form.new_password2).score
);

const pwd2Rules: FormRules = {
  old_password: [
    { required: true, message: "请输入当前登录密码", trigger: "blur" }
  ],
  new_password2: [
    { required: true, message: "请输入新二次密码", trigger: "blur" },
    { min: 8, max: 128, message: "二次密码长度为 8-128 个字符", trigger: "blur" }
  ],
  confirm_password2: [
    { required: true, message: "请再次输入新二次密码", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        if (value !== pwd2Form.new_password2) {
          callback(new Error("两次输入的新二次密码不一致"));
          return;
        }
        callback();
      },
      trigger: "blur"
    }
  ]
};

function openPwd2Dialog() {
  pwd2Form.old_password = "";
  pwd2Form.new_password2 = "";
  pwd2Form.confirm_password2 = "";
  pwd2FormRef.value?.clearValidate();
  pwd2DialogVisible.value = true;
}

function submitPassword2() {
  pwd2FormRef.value?.validate(async valid => {
    if (!valid || pwd2Saving.value) return;
    pwd2Saving.value = true;
    try {
      const res = await actProfilePassword({
        old_password: pwd2Form.old_password,
        new_password2: pwd2Form.new_password2
      }).catch(() => null);
      if (res?.code === 0) {
        message(
          res.message || (hasPassword2.value ? "二次密码已修改" : "二次密码已设置"),
          { type: "success" }
        );
        pwd2DialogVisible.value = false;
        emit("updated");
      } else {
        message(res?.message || "修改二次密码失败", { type: "error" });
      }
    } finally {
      pwd2Saving.value = false;
    }
  });
}

// ─── 两步验证（TOTP） ────────────────────────────────────────────────────────
const totpFormRef = ref();

async function openTotpEnable() {
  const res = await actProfileTotpSetup({}).catch(() => null);
  if (res?.code !== 0 || !res.data) {
    message(res?.message || "生成密钥失败", { type: "error" });
    return;
  }
  const formInline: TotpFormItem = {
    secret: res.data.secret,
    url: res.data.url,
    code: ""
  };
  addDialog({
    title: "开启两步验证",
    props: { formInline },
    width: "440px",
    draggable: true,
    fullscreen: deviceDetection(),
    closeOnClickModal: false,
    sureBtnLoading: true,
    contentRenderer: () => h(totpForm, { ref: totpFormRef, formInline: null }),
    beforeSure: (done, { options, closeLoading }) => {
      const cur = options.props.formInline as TotpFormItem;
      totpFormRef.value.getRef().validate(async valid => {
        if (!valid) return closeLoading();
        const r = await actProfileTotpEnable({
          secret: cur.secret,
          code: cur.code
        }).catch(() => null);
        if (r?.code === 0) {
          message(r.message || "两步验证已开启", { type: "success" });
          done();
          emit("updated");
        } else {
          message(r?.message || "开启失败", { type: "error" });
          closeLoading();
        }
      });
    }
  });
}

function totpDisable() {
  ElMessageBox.prompt(
    "关闭后登录只需要账号密码，受信浏览器也会全部移除。请输入验证器 App 上的 6 位验证码：",
    "关闭两步验证",
    {
      inputPattern: /^\d{6}$/,
      inputErrorMessage: "验证码是 6 位数字",
      inputPlaceholder: "6 位验证码",
      confirmButtonText: "关闭两步验证",
      cancelButtonText: "取消",
      type: "warning",
      closeOnClickModal: false
    }
  )
    .then(async ({ value }) => {
      const res = await actProfileTotpDisable({ code: value }).catch(
        () => null
      );
      if (res?.code === 0) {
        message(res.message || "两步验证已关闭", { type: "success" });
        emit("updated");
        if (props.canTrustedList) loadTrusted();
      } else {
        message(res?.message || "关闭失败", { type: "error" });
      }
    })
    .catch(() => {});
}

// ─── 受信浏览器 ──────────────────────────────────────────────────────────────
const trusted = ref<TrustedBrowser[]>([]);
const trustedLoading = ref(false);

const columns = computed<TableColumnList>(() => {
  const base: TableColumnList = [
    { label: "浏览器", prop: "name", minWidth: 160 },
    { label: "地址", prop: "ip", minWidth: 140 },
    {
      label: "登记时间",
      prop: "created_at",
      minWidth: 170,
      formatter: ({ created_at }) => fmtTime(created_at)
    },
    {
      label: "最近使用",
      prop: "last_used_at",
      minWidth: 170,
      formatter: ({ last_used_at }) => fmtTime(last_used_at)
    },
    {
      label: "过期时间",
      prop: "expires_at",
      minWidth: 170,
      formatter: ({ expires_at }) => fmtTime(expires_at)
    }
  ];
  if (props.canTrustedDel) {
    base.push({ label: "操作", fixed: "right", width: 90, slot: "operation" });
  }
  return base;
});

async function loadTrusted() {
  trustedLoading.value = true;
  try {
    const res = await actProfileTrustedList({}).catch(() => null);
    if (res?.code === 0) {
      trusted.value = res.data ?? [];
    } else {
      message(res?.message || "获取受信浏览器失败", { type: "error" });
    }
  } finally {
    trustedLoading.value = false;
  }
}

async function handleTrustedDel(row: TrustedBrowser) {
  const res = await actProfileTrustedDel({ ids: [row.id] }).catch(() => null);
  if (res?.code === 0) {
    message(res.message || "已移除", { type: "success" });
    loadTrusted();
  } else {
    message(res?.message || "移除失败", { type: "error" });
  }
}

onMounted(() => {
  if (props.canTrustedList) {
    loadTrusted();
  }
});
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

    <!-- 账户密码（登录密码） -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">账户密码</p>
        <el-text type="info" size="small">
          {{
            isExternal
              ? "外部账号的密码由身份提供方管理"
              : "修改本人登录密码；修改后将同步清除已登记的受信浏览器"
          }}
        </el-text>
      </div>
      <el-button
        v-if="!isExternal && canPassword"
        type="primary"
        plain
        @click="openPwdDialog"
      >
        修改
      </el-button>
    </div>
    <el-divider />

    <!-- 二次密码 -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">
          二次密码
          <el-tag
            v-if="!isExternal && profile"
            size="small"
            class="ml-2"
            :type="hasPassword2 ? 'success' : 'info'"
          >
            {{ hasPassword2 ? "已设置" : "未单独设置" }}
          </el-tag>
        </p>
        <el-text type="info" size="small">
          {{
            isExternal
              ? "外部账号的二次密码由身份提供方管理"
              : "用于账号已在别处登录时的顶号校验；未单独设置时默认等同登录密码"
          }}
        </el-text>
      </div>
      <el-button
        v-if="!isExternal && canPassword"
        type="primary"
        plain
        @click="openPwd2Dialog"
      >
        {{ hasPassword2 ? "修改" : "设置" }}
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
            isExternal
              ? "外部账号的邮箱由身份提供方管理"
              : boundEmail
                ? "修改绑定邮箱需先通过旧邮箱验证码校验，再点击新邮箱验证链接完成确认"
                : "尚未绑定邮箱；绑定需校验当前登录密码并点击新邮箱验证链接完成确认"
          }}
        </el-text>
      </div>
      <el-button
        v-if="!isExternal && profile"
        type="primary"
        plain
        @click="emailDialogVisible = true"
      >
        {{ boundEmail ? "修改" : "绑定" }}
      </el-button>
    </div>
    <el-divider />

    <!-- 两步验证 -->
    <div class="flex items-center flex-wrap gap-3 py-1">
      <div class="flex-1 min-w-50">
        <p class="font-medium text-(--el-text-color-primary)">
          两步验证（TOTP）
          <el-tag
            v-if="!isExternal && profile"
            size="small"
            class="ml-2"
            :type="profile.totp_on ? 'success' : 'info'"
          >
            {{ profile.totp_on ? "已开启" : "未开启" }}
          </el-tag>
        </p>
        <el-text type="info" size="small">
          {{
            isExternal
              ? "由身份提供方管理"
              : "开启后，用账号密码登录时还要输入验证器 App 上的 6 位验证码。"
          }}
        </el-text>
      </div>
      <template v-if="!isExternal && profile">
        <el-button
          v-if="profile.totp_on && canTotpDisable"
          type="danger"
          plain
          @click="totpDisable"
        >
          关闭
        </el-button>
        <el-button
          v-else-if="!profile.totp_on && canTotpEnable"
          type="primary"
          @click="openTotpEnable"
        >
          开启
        </el-button>
      </template>
    </div>

    <!-- 受信浏览器 -->
    <template v-if="canTrustedList">
      <el-divider />
      <PureTableBar
        title="受信浏览器"
        :columns="columns"
        class="mt-0! pt-0!"
        @refresh="loadTrusted"
      >
        <template v-slot="{ size, dynamicColumns }">
          <pure-table
            row-key="id"
            border
            align-whole="center"
            showOverflowTooltip
            table-layout="auto"
            :loading="trustedLoading"
            :size="size"
            :data="trusted"
            :columns="dynamicColumns"
            :header-cell-style="{
              background: 'var(--el-fill-color-light)',
              color: 'var(--el-text-color-primary)'
            }"
          >
            <template #operation="{ row }">
              <el-popconfirm
                title="确定移除这个受信浏览器吗？移除后在它上面登录要重新输入两步验证码。"
                width="260"
                @confirm="handleTrustedDel(row)"
              >
                <template #reference>
                  <el-button
                    class="reset-margin"
                    link
                    type="danger"
                    :size="size"
                    :icon="useRenderIcon(Delete)"
                  >
                    移除
                  </el-button>
                </template>
              </el-popconfirm>
            </template>
          </pure-table>
        </template>
      </PureTableBar>
    </template>

    <!-- 修改登录密码弹窗 -->
    <el-dialog
      v-model="pwdDialogVisible"
      title="修改登录密码"
      width="460px"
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
        <el-form-item label="原登录密码" prop="old_password">
          <el-input
            v-model="pwdForm.old_password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入当前登录密码"
          />
        </el-form-item>
        <el-form-item label="新登录密码" prop="new_password">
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
        <el-form-item label="确认登录密码" prop="confirm_password">
          <el-input
            v-model="pwdForm.confirm_password"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="请再次输入新登录密码"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="pwdDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="pwdSaving" @click="submitPassword">
          确认修改
        </el-button>
      </template>
    </el-dialog>

    <!-- 设置/修改二次密码弹窗 -->
    <el-dialog
      v-model="pwd2DialogVisible"
      :title="hasPassword2 ? '修改二次密码' : '设置二次密码'"
      width="460px"
      destroy-on-close
      :closeOnClickModal="false"
      :fullscreen="deviceDetection()"
    >
      <el-form
        ref="pwd2FormRef"
        :model="pwd2Form"
        :rules="pwd2Rules"
        label-width="110px"
      >
        <el-form-item label="当前登录密码" prop="old_password">
          <el-input
            v-model="pwd2Form.old_password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入当前登录密码进行身份核验"
          />
        </el-form-item>
        <el-form-item label="新二次密码" prop="new_password2">
          <el-input
            v-model="pwd2Form.new_password2"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="8-128 个字符（单点顶号登录时使用）"
          />
        </el-form-item>
        <div v-if="pwd2Form.new_password2" class="mb-4 ml-[110px] flex">
          <div
            v-for="({ color, text }, idx) in pwdProgress"
            :key="text"
            class="flex-1"
            :style="{ marginLeft: idx !== 0 ? '4px' : 0 }"
          >
            <el-progress
              striped
              striped-flow
              :duration="pwd2Score === idx ? 6 : 0"
              :percentage="pwd2Score >= idx ? 100 : 0"
              :color="color"
              :stroke-width="8"
              :show-text="false"
            />
            <p
              class="text-center text-xs mt-1"
              :style="{ color: pwd2Score === idx ? color : '' }"
            >
              {{ text }}
            </p>
          </div>
        </div>
        <el-form-item label="确认二次密码" prop="confirm_password2">
          <el-input
            v-model="pwd2Form.confirm_password2"
            type="password"
            show-password
            clearable
            autocomplete="new-password"
            placeholder="请再次输入新二次密码"
          />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="pwd2DialogVisible = false">取消</el-button>
        <el-button
          type="primary"
          :loading="pwd2Saving"
          @click="submitPassword2"
        >
          确认保存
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
:deep(.el-table__inner-wrapper::before) {
  height: 0;
}

.el-divider--horizontal {
  margin: 16px 0;
  border-top: 0.1px var(--el-border-color) var(--el-border-style);
}
</style>
