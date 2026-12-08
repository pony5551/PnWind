<script setup lang="ts">
import md5 from "md5";
import dayjs from "dayjs";
import { ref, reactive, onMounted } from "vue";
import type { FormInstance, FormRules } from "element-plus";
import { message } from "@/utils/message";
import { hasAuth } from "@/router/utils";
import { deviceDetection } from "@pureadmin/utils";
import {
  type MyProfileInfo,
  actMyProfileGet,
  actMyProfilePassword
} from "@/api/sysuser/myprofile";

// 用户（「用户管理」里的用户）的个人中心：看自己的资料、改登录密码
defineOptions({
  name: "m_myprofile"
});

// 按钮权限：进页面时按当前路由判一次（页面会被缓存，之后当前路由可能已经是别的页面）
const auth = {
  get: hasAuth("m_myprofile:get"),
  password: hasAuth("m_myprofile:password")
};

const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

/** 用户类型：1 个人、2 个体户、3 企业 */
const typeNames = { 1: "个人", 2: "个体户", 3: "企业" };

const info = ref<MyProfileInfo | null>(null);

async function loadInfo() {
  const res = await actMyProfileGet({}).catch(() => null);
  if (res?.code === 0) {
    info.value = res.data ?? null;
  } else {
    message(res?.message || "获取资料失败", { type: "error" });
  }
}

// ─── 修改登录密码 ───────────────────────────────────────────────────────────
const pwdFormRef = ref<FormInstance>();
const saving = ref(false);
const pwdForm = reactive({
  old_password: "",
  new_password: "",
  confirm_password: ""
});

/** 新密码的规则照「用户管理」页重置密码的：6-255 个字符 */
const pwdRules: FormRules = {
  old_password: [{ required: true, message: "请输入原密码", trigger: "blur" }],
  new_password: [
    { required: true, message: "请输入新密码", trigger: "blur" },
    { min: 6, max: 255, message: "密码长度为6-255个字符", trigger: "blur" }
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

function onSavePassword() {
  pwdFormRef.value?.validate(async valid => {
    if (!valid || saving.value) return;
    saving.value = true;
    try {
      // 和登录一样，三重 md5 之后再提交
      const res = await actMyProfilePassword({
        old_password: md5(md5(md5(pwdForm.old_password))),
        new_password: md5(md5(md5(pwdForm.new_password)))
      }).catch(() => null);
      if (res?.code === 0) {
        message(res.message || "密码已修改", { type: "success" });
        pwdFormRef.value?.resetFields();
      } else {
        // 原密码不正确（-90002）、错太多（-10041）等，显示后端的 message
        message(res?.message || "修改密码失败", { type: "error" });
      }
    } finally {
      saving.value = false;
    }
  });
}

onMounted(() => {
  if (auth.get) loadInfo();
});
</script>

<template>
  <div class="main">
    <el-card v-if="auth.get" shadow="never" class="mb-2">
      <template #header>
        <span class="font-medium">我的资料</span>
      </template>
      <el-descriptions :column="deviceDetection() ? 1 : 2" border>
        <el-descriptions-item label="编号">
          {{ info?.user_id || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="名称">
          {{ info?.name || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="类型">
          {{ info ? (typeNames[info.type] ?? "-") : "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="邮箱">
          {{ info?.email || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="手机号">
          {{ info?.phone || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="注册时间">
          {{ fmtTime(info?.created_at) }}
        </el-descriptions-item>
        <el-descriptions-item label="最近登录时间">
          {{ fmtTime(info?.last_login_at) }}
        </el-descriptions-item>
        <el-descriptions-item label="最近登录地址">
          {{ info?.last_login_ip || "-" }}
        </el-descriptions-item>
      </el-descriptions>
    </el-card>

    <el-card v-if="auth.password" shadow="never" class="mb-2">
      <template #header>
        <span class="font-medium">修改登录密码</span>
      </template>
      <el-form
        ref="pwdFormRef"
        :model="pwdForm"
        :rules="pwdRules"
        label-width="120px"
        class="max-w-130"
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
        <el-form-item>
          <el-button type="primary" :loading="saving" @click="onSavePassword">
            修改密码
          </el-button>
        </el-form-item>
      </el-form>
    </el-card>
  </div>
</template>

<style lang="scss" scoped>
.main-content {
  margin: 24px 24px 0 !important;
}
</style>
