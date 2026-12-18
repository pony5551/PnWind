<!-- 普通用户个人中心-个人信息：只读展示我的基础资料，并维护本人头像、昵称（name）与简介（remark），不含邮箱与手机号编辑 -->
<script setup lang="ts">
import dayjs from "dayjs";
import { reactive, ref, watch } from "vue";
import { message } from "@/utils/message";
import type { FormInstance, FormRules } from "element-plus";
import ReCropperPreview from "@/components/ReCropperPreview";
import { deviceDetection } from "@pureadmin/utils";
import {
  type MyProfileInfo,
  actMyProfileEdit,
  actMyProfileSetAvatar
} from "@/api/sysuser/myprofile";
import { patchUserInfo } from "@/utils/auth";
import uploadLine from "~icons/ri/upload-line";

defineOptions({
  name: "UserProfileTab"
});

const props = defineProps<{
  profile: MyProfileInfo | null;
  canGet: boolean;
  canEdit: boolean;
  canSetAvatar: boolean;
}>();

const emit = defineEmits<{
  (e: "updated"): void;
}>();

/** 用户类型：1 个人、2 个体户、3 企业 */
const typeNames: Record<number, string> = {
  1: "个人",
  2: "个体户",
  3: "企业"
};

const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

const imgSrc = ref("");
const cropperBase64 = ref("");
const cropRef = ref();
const uploadRef = ref();
const isShow = ref(false);
const avatarSaving = ref(false);
const infoSaving = ref(false);
const userInfoFormRef = ref<FormInstance>();

/** 头像裁剪后缩放至 192×192，确保导出 PNG base64 远低于后端 200KB 上限 */
const avatarCanvas = {
  width: 192,
  height: 192,
  imageSmoothingQuality: "high"
} as const;

const form = reactive({
  avatar: "",
  name: "",
  remark: ""
});

const rules = reactive<FormRules>({
  name: [
    { required: true, message: "昵称必填", trigger: "blur" },
    { max: 128, message: "昵称最多 128 个字符", trigger: "blur" }
  ],
  remark: [{ max: 2000, message: "简介最多 2000 个字符", trigger: "blur" }]
});

watch(
  () => props.profile,
  val => {
    if (!val) return;
    form.avatar = val.avatar ?? "";
    form.name = val.name ?? "";
    form.remark = val.remark ?? "";
  },
  { immediate: true }
);

const onChange = uploadFile => {
  const raw = uploadFile?.raw;
  if (!raw) return;
  const reader = new FileReader();
  reader.onload = e => {
    const src = e.target?.result as string;
    const img = new Image();
    img.onload = () => {
      imgSrc.value = src;
      cropperBase64.value = "";
      isShow.value = true;
    };
    img.onerror = () => {
      uploadRef.value?.clearFiles();
      message("这张图片打不开，请换一张", { type: "warning" });
    };
    img.src = src;
  };
  reader.readAsDataURL(raw);
};

const handleClose = () => {
  cropRef.value?.hidePopover?.();
  uploadRef.value?.clearFiles();
  cropperBase64.value = "";
  isShow.value = false;
};

const onCropper = ({ base64 }) => {
  cropperBase64.value = base64 || "";
};

const handleSubmitImage = async () => {
  if (!cropperBase64.value) {
    message("请先裁剪头像", { type: "warning" });
    return;
  }
  if (avatarSaving.value) return;
  avatarSaving.value = true;
  try {
    const res = await actMyProfileSetAvatar({
      avatar: cropperBase64.value
    }).catch(() => null);
    if (res?.code === 0) {
      const nextAvatar = res.data?.avatar ?? cropperBase64.value;
      form.avatar = nextAvatar;
      patchUserInfo({ avatar: nextAvatar });
      message(res.message || "更新头像成功", { type: "success" });
      handleClose();
      emit("updated");
    } else {
      message(res?.message || "更新头像失败", { type: "error" });
    }
  } finally {
    avatarSaving.value = false;
  }
};

const onSubmit = async (formEl: FormInstance | undefined) => {
  if (!formEl || infoSaving.value) return;
  await formEl.validate(async valid => {
    if (!valid) return;
    infoSaving.value = true;
    try {
      const name = form.name.trim();
      const res = await actMyProfileEdit({
        name,
        remark: form.remark
      }).catch(() => null);
      if (res?.code === 0) {
        form.name = name;
        patchUserInfo({ nickname: name, username: name });
        message(res.message || "更新信息成功", { type: "success" });
        emit("updated");
      } else {
        message(res?.message || "更新信息失败", { type: "error" });
      }
    } finally {
      infoSaving.value = false;
    }
  });
};
</script>

<template>
  <div class="pt-1">
    <!-- 我的资料（只读） -->
    <template v-if="canGet">
      <div class="text-sm font-medium mb-3 text-(--el-text-color-primary)">
        我的资料
      </div>
      <el-descriptions :column="deviceDetection() ? 1 : 2" border class="mb-6">
        <el-descriptions-item label="编号">
          {{ profile?.user_id || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="名称">
          {{ profile?.name || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="类型">
          {{ profile ? (typeNames[profile.type] ?? "-") : "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="邮箱">
          {{ profile?.email || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="手机号">
          {{ profile?.phone || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="注册时间">
          {{ fmtTime(profile?.created_at) }}
        </el-descriptions-item>
        <el-descriptions-item label="最近登录时间">
          {{ fmtTime(profile?.last_login_at) }}
        </el-descriptions-item>
        <el-descriptions-item label="最近登录地址">
          {{ profile?.last_login_ip || "-" }}
        </el-descriptions-item>
      </el-descriptions>
    </template>

    <!-- 个人资料维护（仅头像、昵称、简介，不含邮箱与手机号编辑） -->
    <template v-if="canSetAvatar || canEdit">
      <div class="text-sm font-medium mb-4 text-(--el-text-color-primary)">
        个人资料
      </div>
      <div
        :class="['min-w-45', deviceDetection() ? 'max-w-full' : 'max-w-[640px]']"
      >
        <el-form
          ref="userInfoFormRef"
          label-position="top"
          :rules="rules"
          :model="form"
        >
          <el-form-item v-if="canSetAvatar" label="头像">
            <el-avatar
              :size="76"
              :src="form.avatar || undefined"
              icon="UserFilled"
            />
            <el-upload
              ref="uploadRef"
              accept="image/*"
              action="#"
              :limit="1"
              :auto-upload="false"
              :show-file-list="false"
              :on-change="onChange"
            >
              <el-button plain class="ml-4!">
                <IconifyIconOffline :icon="uploadLine" />
                <span class="ml-2">更新头像</span>
              </el-button>
            </el-upload>
          </el-form-item>
          <template v-if="canEdit">
            <el-form-item label="昵称" prop="name">
              <el-input
                v-model="form.name"
                maxlength="128"
                clearable
                placeholder="请输入昵称"
              />
            </el-form-item>
            <el-form-item label="简介" prop="remark">
              <el-input
                v-model="form.remark"
                placeholder="请输入简介"
                type="textarea"
                :autosize="{ minRows: 5, maxRows: 8 }"
                maxlength="2000"
                show-word-limit
              />
            </el-form-item>
            <el-button
              type="primary"
              :loading="infoSaving"
              @click="onSubmit(userInfoFormRef)"
            >
              更新信息
            </el-button>
          </template>
        </el-form>
      </div>
    </template>

    <el-dialog
      v-model="isShow"
      width="40%"
      title="编辑头像"
      destroy-on-close
      :closeOnClickModal="false"
      :before-close="handleClose"
      :fullscreen="deviceDetection()"
    >
      <ReCropperPreview
        ref="cropRef"
        :imgSrc="imgSrc"
        :canvasOptions="avatarCanvas"
        @cropper="onCropper"
      />
      <template #footer>
        <div class="dialog-footer">
          <el-button bg text @click="handleClose">取消</el-button>
          <el-button
            bg
            text
            type="primary"
            :loading="avatarSaving"
            @click="handleSubmitImage"
          >
            确定
          </el-button>
        </div>
      </template>
    </el-dialog>
  </div>
</template>
