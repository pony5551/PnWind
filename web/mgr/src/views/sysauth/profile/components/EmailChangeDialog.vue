<!-- 管理员个人中心-绑定/修改邮箱分步弹窗（UI）：已绑定走「旧邮箱验证码 → 新邮箱验证链接」，未绑定走「登录密码 → 新邮箱验证链接」 -->
<script setup lang="ts">
import { computed, onUnmounted, reactive, ref, watch } from "vue";
import type { FormInstance, FormRules } from "element-plus";
import { deviceDetection } from "@pureadmin/utils";
import { message } from "@/utils/message";

defineOptions({
  name: "AdminEmailChangeDialog"
});

const props = defineProps<{
  modelValue: boolean;
  currentEmail: string;
}>();

const emit = defineEmits<{
  (e: "update:modelValue", value: boolean): void;
}>();

const visible = computed({
  get: () => props.modelValue,
  set: val => emit("update:modelValue", val)
});

/** 当前是否已绑定邮箱：已绑定走旧邮箱验证码，未绑定走当前登录密码校验 */
const hasEmail = computed(() => Boolean(props.currentEmail?.trim()));
const dialogTitle = computed(() =>
  hasEmail.value ? "修改绑定邮箱" : "绑定邮箱"
);

/** 脱敏展示旧邮箱，保留首尾特征字符与域名 */
const maskedCurrentEmail = computed(() => {
  const email = props.currentEmail?.trim() ?? "";
  const at = email.indexOf("@");
  if (at <= 0) return email;
  const local = email.slice(0, at);
  const domain = email.slice(at);
  if (local.length <= 2) return `${local[0] ?? "*"}***${domain}`;
  return `${local.slice(0, 2)}***${local.slice(-1)}${domain}`;
});

// 0: 验证原邮箱/登录密码；1: 填写新邮箱并发送验证链接；2: 等待新邮箱链接确认
const step = ref(0);
const sendingOldCode = ref(false);
const verifyingStep1 = ref(false);
const sendingNewLink = ref(false);

const oldCodeCountdown = ref(0);
const resendLinkCountdown = ref(0);
let oldCodeTimer: ReturnType<typeof setInterval> | null = null;
let resendLinkTimer: ReturnType<typeof setInterval> | null = null;

const step1FormRef = ref<FormInstance>();
const step2FormRef = ref<FormInstance>();

const step1Form = reactive({
  old_code: "",
  password: ""
});

const step2Form = reactive({
  new_email: ""
});

const emailPattern = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

const step1Rules = computed<FormRules>(() =>
  hasEmail.value
    ? {
        old_code: [
          { required: true, message: "请输入旧邮箱收到的 6 位验证码", trigger: "blur" },
          { pattern: /^\d{6}$/, message: "验证码为 6 位数字", trigger: "blur" }
        ]
      }
    : {
        password: [
          { required: true, message: "请输入当前登录密码", trigger: "blur" }
        ]
      }
);

const step2Rules: FormRules = {
  new_email: [
    { required: true, message: "请输入新邮箱地址", trigger: "blur" },
    { max: 128, message: "邮箱长度不能超过 128 个字符", trigger: "blur" },
    {
      validator: (_rule, value, callback) => {
        const v = String(value ?? "").trim().toLowerCase();
        if (!emailPattern.test(v)) {
          callback(new Error("请输入正确的邮箱地址"));
          return;
        }
        if (hasEmail.value && v === props.currentEmail.trim().toLowerCase()) {
          callback(new Error("新邮箱不能与当前绑定邮箱相同"));
          return;
        }
        callback();
      },
      trigger: "blur"
    }
  ]
};

function clearTimers() {
  if (oldCodeTimer) {
    clearInterval(oldCodeTimer);
    oldCodeTimer = null;
  }
  if (resendLinkTimer) {
    clearInterval(resendLinkTimer);
    resendLinkTimer = null;
  }
}

function startOldCodeCountdown() {
  if (oldCodeTimer) clearInterval(oldCodeTimer);
  oldCodeCountdown.value = 60;
  oldCodeTimer = setInterval(() => {
    oldCodeCountdown.value -= 1;
    if (oldCodeCountdown.value <= 0) {
      oldCodeCountdown.value = 0;
      if (oldCodeTimer) {
        clearInterval(oldCodeTimer);
        oldCodeTimer = null;
      }
    }
  }, 1000);
}

function startResendLinkCountdown() {
  if (resendLinkTimer) clearInterval(resendLinkTimer);
  resendLinkCountdown.value = 60;
  resendLinkTimer = setInterval(() => {
    resendLinkCountdown.value -= 1;
    if (resendLinkCountdown.value <= 0) {
      resendLinkCountdown.value = 0;
      if (resendLinkTimer) {
        clearInterval(resendLinkTimer);
        resendLinkTimer = null;
      }
    }
  }, 1000);
}

function resetState() {
  clearTimers();
  step.value = 0;
  oldCodeCountdown.value = 0;
  resendLinkCountdown.value = 0;
  step1Form.old_code = "";
  step1Form.password = "";
  step2Form.new_email = "";
  step1FormRef.value?.clearValidate();
  step2FormRef.value?.clearValidate();
}

watch(visible, val => {
  if (val) {
    resetState();
  } else {
    clearTimers();
  }
});

onUnmounted(clearTimers);

/** 发送旧邮箱 6 位验证码（当前仅前端交互演示，待接入后端发信接口） */
function handleSendOldCode() {
  if (oldCodeCountdown.value > 0 || sendingOldCode.value) return;
  sendingOldCode.value = true;
  try {
    startOldCodeCountdown();
    message("验证码发送流程待接入后端，当前为界面预览", { type: "info" });
  } finally {
    sendingOldCode.value = false;
  }
}

/** 步骤 1 校验通过后进入填写新邮箱 */
function handleStep1Next() {
  step1FormRef.value?.validate(valid => {
    if (!valid || verifyingStep1.value) return;
    verifyingStep1.value = true;
    try {
      step.value = 1;
    } finally {
      verifyingStep1.value = false;
    }
  });
}

/** 步骤 2 提交新邮箱并触发验证链接邮件（当前仅前端交互演示，待接入后端接口） */
function handleSendVerifyLink() {
  step2FormRef.value?.validate(valid => {
    if (!valid || sendingNewLink.value) return;
    sendingNewLink.value = true;
    try {
      step2Form.new_email = step2Form.new_email.trim().toLowerCase();
      startResendLinkCountdown();
      step.value = 2;
      message("新邮箱验证链接发送待接入后端，当前为界面预览", { type: "info" });
    } finally {
      sendingNewLink.value = false;
    }
  });
}

function handleResendVerifyLink() {
  if (resendLinkCountdown.value > 0 || sendingNewLink.value) return;
  startResendLinkCountdown();
  message("验证链接重发待接入后端，当前为界面预览", { type: "info" });
}
</script>

<template>
  <el-dialog
    v-model="visible"
    :title="dialogTitle"
    width="520px"
    destroy-on-close
    :closeOnClickModal="false"
    :fullscreen="deviceDetection()"
  >
    <el-steps :active="step" align-center finish-status="success" class="mb-6">
      <el-step :title="hasEmail ? '验证旧邮箱' : '验证登录密码'" />
      <el-step title="输入新邮箱" />
      <el-step title="新邮箱链接确认" />
    </el-steps>

    <!-- 步骤 1：已绑定则发旧邮箱验证码；未绑定则校验当前登录密码 -->
    <el-form
      v-if="step === 0"
      ref="step1FormRef"
      :model="step1Form"
      :rules="step1Rules"
      label-width="100px"
      @submit.prevent
    >
      <template v-if="hasEmail">
        <el-form-item label="当前邮箱">
          <el-input :model-value="maskedCurrentEmail" disabled />
        </el-form-item>
        <el-form-item label="邮箱验证码" prop="old_code">
          <div class="flex w-full gap-2">
            <el-input
              v-model="step1Form.old_code"
              maxlength="6"
              inputmode="numeric"
              clearable
              placeholder="请输入 6 位数字验证码"
              class="flex-1"
            />
            <el-button
              :disabled="oldCodeCountdown > 0"
              :loading="sendingOldCode"
              @click="handleSendOldCode"
            >
              {{
                oldCodeCountdown > 0
                  ? `${oldCodeCountdown}s 后重发`
                  : "发送验证码"
              }}
            </el-button>
          </div>
        </el-form-item>
      </template>
      <template v-else>
        <el-alert
          type="info"
          :closable="false"
          show-icon
          class="mb-4!"
          title="当前账号尚未绑定邮箱，请先验证登录密码，随后向新邮箱发送确认链接。"
        />
        <el-form-item label="当前密码" prop="password">
          <el-input
            v-model="step1Form.password"
            type="password"
            show-password
            clearable
            autocomplete="current-password"
            placeholder="请输入当前登录密码"
          />
        </el-form-item>
      </template>
    </el-form>

    <!-- 步骤 2：输入新邮箱并发送验证链接 -->
    <el-form
      v-else-if="step === 1"
      ref="step2FormRef"
      :model="step2Form"
      :rules="step2Rules"
      label-width="100px"
      @submit.prevent
    >
      <el-alert
        type="info"
        :closable="false"
        show-icon
        class="mb-4!"
        title="系统将向新邮箱发送一次性验证链接，点击链接完成确认后邮箱变更才会生效。"
      />
      <el-form-item label="新邮箱" prop="new_email">
        <el-input
          v-model="step2Form.new_email"
          maxlength="128"
          clearable
          placeholder="请输入新的邮箱地址"
        />
      </el-form-item>
    </el-form>

    <!-- 步骤 3：等待点击新邮箱中的验证链接 -->
    <div v-else class="py-2">
      <el-result
        icon="success"
        title="验证链接已发送"
        :sub-title="`请登录新邮箱 ${step2Form.new_email} 查收邮件，并在有效期内点击确认链接完成${hasEmail ? '换绑' : '绑定'}。`"
      >
        <template #extra>
          <el-button
            :disabled="resendLinkCountdown > 0"
            @click="handleResendVerifyLink"
          >
            {{
              resendLinkCountdown > 0
                ? `${resendLinkCountdown}s 后可重新发送`
                : "重新发送验证链接"
            }}
          </el-button>
        </template>
      </el-result>
    </div>

    <template #footer>
      <template v-if="step === 0">
        <el-button @click="visible = false">取消</el-button>
        <el-button
          type="primary"
          :loading="verifyingStep1"
          @click="handleStep1Next"
        >
          下一步
        </el-button>
      </template>
      <template v-else-if="step === 1">
        <el-button @click="step = 0">上一步</el-button>
        <el-button
          type="primary"
          :loading="sendingNewLink"
          @click="handleSendVerifyLink"
        >
          发送验证链接
        </el-button>
      </template>
      <template v-else>
        <el-button type="primary" @click="visible = false">完成</el-button>
      </template>
    </template>
  </el-dialog>
</template>
