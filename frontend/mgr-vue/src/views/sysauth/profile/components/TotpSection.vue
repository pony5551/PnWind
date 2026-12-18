<!-- 管理员安全设置子组件：TOTP 两步验证启停控制 -->
<script setup lang="ts">
import { h, ref, computed } from "vue";
import { message } from "@/utils/message";
import { ElMessageBox } from "element-plus";
import { addDialog } from "@/components/ReDialog";
import { deviceDetection } from "@pureadmin/utils";
import totpForm from "../totp.vue";
import type { TotpFormItem } from "../utils/types";
import {
  type ProfileInfo,
  actProfileTotpSetup,
  actProfileTotpEnable,
  actProfileTotpDisable
} from "@/api/sysauth/profile";

defineOptions({
  name: "AdminTotpSection"
});

const props = defineProps<{
  profile: ProfileInfo | null;
  canTotpEnable: boolean;
  canTotpDisable: boolean;
}>();

const emit = defineEmits<{
  /** TOTP 状态变更后通知父级刷新个人资料 */
  (e: "updated"): void;
  /** 关闭 TOTP 后后端会移除全部受信浏览器，通知父级刷新受信列表 */
  (e: "trusted-invalidated"): void;
}>();

const isExternal = computed(() => Boolean(props.profile?.auth_src));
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
        emit("trusted-invalidated");
      } else {
        message(res?.message || "关闭失败", { type: "error" });
      }
    })
    .catch(() => {});
}
</script>

<template>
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
</template>
