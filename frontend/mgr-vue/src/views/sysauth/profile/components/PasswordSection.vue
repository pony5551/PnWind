<!-- 管理员安全设置子组件：登录密码与二次密码设置/修改弹窗（含 zxcvbn 强度校验） -->
<script setup lang="ts">
import { zxcvbn } from "@zxcvbn-ts/core";
import { ref, reactive, computed } from "vue";
import { message } from "@/utils/message";
import { type FormInstance, type FormRules } from "element-plus";
import { deviceDetection, isAllEmpty } from "@pureadmin/utils";
import { type ProfileInfo, actProfilePassword } from "@/api/sysauth/profile";

defineOptions({
  name: "AdminPasswordSection"
});

const props = defineProps<{
  profile: ProfileInfo | null;
  canPassword: boolean;
}>();

const emit = defineEmits<{
  /** 修改登录密码成功后触发：后端会清空受信浏览器，通知父级刷新受信列表 */
  (e: "password-changed"): void;
  /** 设置或修改二次密码成功后触发：通知父级刷新个人资料（更新 has_password2 与安全评分） */
  (e: "updated"): void;
}>();

const isExternal = computed(() => Boolean(props.profile?.auth_src));
const hasPassword2 = computed(() => Boolean(props.profile?.has_password2));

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
    {
      min: 8,
      max: 128,
      message: "登录密码长度为 8-128 个字符",
      trigger: "blur"
    },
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
        emit("password-changed");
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
    {
      min: 8,
      max: 128,
      message: "二次密码长度为 8-128 个字符",
      trigger: "blur"
    }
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
          res.message ||
            (hasPassword2.value ? "二次密码已修改" : "二次密码已设置"),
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
</script>

<template>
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
      <el-button type="primary" :loading="pwd2Saving" @click="submitPassword2">
        确认保存
      </el-button>
    </template>
  </el-dialog>
</template>
