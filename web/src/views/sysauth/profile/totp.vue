<!-- 开启两步验证弹窗表单：渲染 otpauth 二维码与可复制密钥，并校验用户输入的 6 位动态验证码 -->
<script setup lang="ts">
import QRCode from "qrcode";
import { ref } from "vue";
import { message } from "@/utils/message";
import type { FormRules } from "element-plus";
import { copyTextToClipboard } from "@pureadmin/utils";
import type { TotpFormProps } from "./utils/types";

/** 接收父级弹窗传入的密钥、otpauth 地址及验证码绑定对象 */
const props = withDefaults(defineProps<TotpFormProps>(), {
  formInline: () => ({ secret: "", url: "", code: "" })
});

const ruleFormRef = ref();
const newFormInline = ref(props.formInline);

/** otpauth 地址画成的二维码（data URL），给验证器 App 扫 */
const qrcode = ref("");
QRCode.toDataURL(props.formInline.url, { width: 200, margin: 1 })
  .then(v => (qrcode.value = v))
  .catch(() => message("二维码生成失败，请手动输入密钥", { type: "warning" }));

/** 表单校验规则：要求输入 6 位纯数字验证码 */
const rules: FormRules = {
  code: [
    {
      required: true,
      pattern: /^\d{6}$/,
      message: "请输入验证器 App 上的 6 位数字",
      trigger: "blur"
    }
  ]
};

/** 复制 TOTP 明文密钥到剪贴板，供无法扫码时手动录入 */
function copySecret() {
  copyTextToClipboard(newFormInline.value.secret)
    ? message("复制成功", { type: "success" })
    : message("复制失败", { type: "error" });
}

/** 暴露 el-form 实例给父弹窗 beforeSure 回调触发校验 */
function getRef() {
  return ruleFormRef.value;
}

defineExpose({ getRef });
</script>

<template>
  <div>
    <p class="text-sm mb-3">
      1. 用验证器 App（例如 Google Authenticator、Microsoft
      Authenticator）扫描下面的二维码；扫不了的话，在 App 里手动输入密钥。
    </p>
    <div class="flex-c mb-3">
      <img v-if="qrcode" :src="qrcode" alt="两步验证二维码" class="size-50" />
    </div>
    <div class="flex items-center gap-2 mb-4">
      <span class="secret-text flex-1">{{ newFormInline.secret }}</span>
      <el-button size="small" @click="copySecret">复制</el-button>
    </div>
    <p class="text-sm mb-2">2. 输入 App 上显示的 6 位验证码：</p>
    <!-- 只有一个输入框的表单，回车会触发浏览器原生的提交，要拦住 -->
    <el-form
      ref="ruleFormRef"
      :model="newFormInline"
      :rules="rules"
      @submit.prevent
    >
      <el-form-item prop="code">
        <el-input
          v-model="newFormInline.code"
          maxlength="6"
          inputmode="numeric"
          autocomplete="one-time-code"
          placeholder="6 位验证码"
          clearable
        />
      </el-form-item>
    </el-form>
  </div>
</template>

<style lang="scss" scoped>
/* 密钥：等宽字体，长串可以折行 */
.secret-text {
  padding: 6px 8px;
  font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace;
  font-size: 13px;
  letter-spacing: 1px;
  word-break: break-all;
  background: var(--el-fill-color-light);
  border-radius: 4px;
}
</style>
