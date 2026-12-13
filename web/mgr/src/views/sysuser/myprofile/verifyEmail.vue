<!-- 普通用户绑定邮箱链接验证页（免登录访问，路由 /sysuser/verify-email?token=xxx，后端确认接口待接入） -->
<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import { getToken, isUserLogin } from "@/utils/auth";

defineOptions({
  name: "UserVerifyEmail"
});

type VerifyStatus = "verifying" | "success" | "invalid" | "pending";

const route = useRoute();
const router = useRouter();

const token = computed(() => String(route.query.token ?? "").trim());
const status = ref<VerifyStatus>("verifying");
const detailMsg = ref("正在校验邮箱验证链接，请稍候...");

/** 已登录普通用户可直接回到个人中心，其余情况跳转登录页 */
const isNormalUserLoggedIn = computed(() => {
  const tok = getToken();
  return Boolean(tok?.accessToken) && isUserLogin();
});

function goNext() {
  if (isNormalUserLoggedIn.value) {
    router.replace("/sysuser/myprofile/index");
  } else {
    router.replace("/login");
  }
}

onMounted(() => {
  if (!token.value) {
    status.value = "invalid";
    detailMsg.value = "验证链接缺少必要参数，请重新从个人中心发起邮箱修改。";
    return;
  }
  // 后端确认接口接入后在此调用用户新邮箱确认接口
  status.value = "pending";
  detailMsg.value =
    "邮箱验证链接确认接口待接入后端，接入后打开本页将自动完成新邮箱绑定。";
});
</script>

<template>
  <div class="verify-page flex-c min-h-screen px-4">
    <el-card shadow="never" class="verify-card w-full max-w-[460px]">
      <div class="text-center text-base font-medium mb-2">
        用户邮箱验证
      </div>
      <el-result
        v-if="status === 'verifying'"
        icon="info"
        title="正在验证"
        :sub-title="detailMsg"
      />
      <el-result
        v-else-if="status === 'success'"
        icon="success"
        title="邮箱绑定成功"
        :sub-title="detailMsg"
      >
        <template #extra>
          <el-button type="primary" @click="goNext">
            {{ isNormalUserLoggedIn ? "返回个人中心" : "前往登录" }}
          </el-button>
        </template>
      </el-result>
      <el-result
        v-else-if="status === 'invalid'"
        icon="error"
        title="验证链接无效"
        :sub-title="detailMsg"
      >
        <template #extra>
          <el-button type="primary" @click="goNext">
            {{ isNormalUserLoggedIn ? "返回个人中心" : "返回登录" }}
          </el-button>
        </template>
      </el-result>
      <el-result
        v-else
        icon="warning"
        title="等待接入后端验证"
        :sub-title="detailMsg"
      >
        <template #extra>
          <el-button type="primary" @click="goNext">
            {{ isNormalUserLoggedIn ? "返回个人中心" : "前往登录" }}
          </el-button>
        </template>
      </el-result>
    </el-card>
  </div>
</template>

<style lang="scss" scoped>
.verify-page {
  background: var(--el-bg-color-page);
}
</style>
