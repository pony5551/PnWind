<!-- 管理员个人中心页（菜单 m_profile，独立调用 /web/sysauth/profile/*）：合并账户设置，顶部按标签页划分个人信息、偏好设置与安全设置 -->
<script setup lang="ts">
import { ref, onMounted } from "vue";
import { message } from "@/utils/message";
import { hasAuth } from "@/router/utils";
import { patchUserInfo } from "@/utils/auth";
import { type ProfileInfo, actProfileGet } from "@/api/sysauth/profile";
import ProfileTab from "./components/ProfileTab.vue";
import PreferencesTab from "./components/PreferencesTab.vue";
import SecurityTab from "./components/SecurityTab.vue";

defineOptions({
  name: "m_profile"
});

// 按钮权限：进页面时按当前路由判一次（页面会被缓存，之后当前路由可能已经是别的页面）
const auth = {
  get: hasAuth("m_profile:get"),
  edit: hasAuth("m_profile:edit"),
  setavatar: hasAuth("m_profile:setavatar"),
  password: hasAuth("m_profile:password"),
  totpEnable: hasAuth(["m_profile:totpsetup", "m_profile:totpenable"]),
  totpDisable: hasAuth("m_profile:totpdisable"),
  trustedList: hasAuth("m_profile:trustedlist"),
  trustedDel: hasAuth("m_profile:trusteddel")
};

const activeTab = ref("profile");
const info = ref<ProfileInfo | null>(null);

async function loadInfo() {
  if (!auth.get) return;
  const res = await actProfileGet({}).catch(() => null);
  if (res?.code === 0) {
    info.value = res.data ?? null;
    if (info.value) {
      patchUserInfo({
        avatar: info.value.avatar ?? "",
        nickname: info.value.real_name || info.value.username || ""
      });
    }
  } else {
    message(res?.message || "获取账号信息失败", { type: "error" });
  }
}

onMounted(() => {
  loadInfo();
});
</script>

<template>
  <div class="main">
    <el-card shadow="never" class="profile-card">
      <el-tabs v-model="activeTab" class="profile-tabs">
        <el-tab-pane label="个人信息" name="profile">
          <ProfileTab
            :profile="info"
            :can-get="auth.get"
            :can-edit="auth.edit"
            :can-set-avatar="auth.setavatar"
            @updated="loadInfo"
          />
        </el-tab-pane>
        <el-tab-pane label="偏好设置" name="preferences" lazy>
          <PreferencesTab />
        </el-tab-pane>
        <el-tab-pane label="安全设置" name="security" lazy>
          <SecurityTab
            :profile="info"
            :can-password="auth.password"
            :can-totp-enable="auth.totpEnable"
            :can-totp-disable="auth.totpDisable"
            :can-trusted-list="auth.trustedList"
            :can-trusted-del="auth.trustedDel"
            @updated="loadInfo"
          />
        </el-tab-pane>
      </el-tabs>
    </el-card>
  </div>
</template>

<style lang="scss" scoped>
.profile-card {
  :deep(.el-card__body) {
    padding-top: 8px;
  }
}

.profile-tabs {
  :deep(.el-tabs__header) {
    margin-bottom: 16px;
  }
}

.main-content {
  margin: 12px 24px !important;
}
</style>
