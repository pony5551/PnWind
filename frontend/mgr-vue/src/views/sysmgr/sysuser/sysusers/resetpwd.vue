<script setup lang="ts">
import { ref } from "vue";
import { resetPwdRules } from "./utils/rule";
import type { ResetPwdFormDialogProps } from "./utils/types";

const props = withDefaults(defineProps<ResetPwdFormDialogProps>(), {
  formInline: () => ({
    id: 0,
    password: ""
  })
});

const ruleFormRef = ref();
const newFormInline = ref(props.formInline);

function getRef() {
  return ruleFormRef.value;
}

defineExpose({ getRef });
</script>

<template>
  <el-form
    ref="ruleFormRef"
    :model="newFormInline"
    :rules="resetPwdRules"
    label-width="96px"
  >
    <el-alert
      title="重置后该用户当前在线会话将立即下线，请妥善告知新密码"
      type="info"
      :closable="false"
      class="mb-4"
    />

    <el-form-item label="新登录密码" prop="password">
      <el-input
        v-model="newFormInline.password"
        type="password"
        show-password
        clearable
        placeholder="请输入新登录密码（至少 6 位）"
      />
    </el-form-item>
  </el-form>
</template>
