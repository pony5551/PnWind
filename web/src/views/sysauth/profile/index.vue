<!-- 管理员个人中心页：展示当前账号基础信息、两步验证（TOTP）开关与受信浏览器管理列表 -->
<script setup lang="ts">
import { useProfile } from "./utils/hook";
import { deviceDetection } from "@pureadmin/utils";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Delete from "~icons/ep/delete";

defineOptions({
  name: "m_profile"
});

// 从组合式 hook 注入账号信息、受信浏览器表格状态及两步验证操作方法
const {
  info,
  authSrcName,
  loading,
  columns,
  trusted,
  loadTrusted,
  handleTrustedDel,
  openTotpEnable,
  totpDisable
} = useProfile();
</script>

<template>
  <div class="main">
    <el-card shadow="never" class="mb-2">
      <template #header>
        <span class="font-medium">账号信息</span>
      </template>
      <el-descriptions :column="deviceDetection() ? 1 : 2" border>
        <el-descriptions-item label="用户ID">
          {{ info?.user_id || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="用户名">
          {{ info?.username || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="姓名">
          {{ info?.real_name || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="账号来源">
          {{ info ? authSrcName : "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="邮箱">
          {{ info?.email || "-" }}
        </el-descriptions-item>
        <el-descriptions-item label="手机">
          {{ info?.phone || "-" }}
        </el-descriptions-item>
      </el-descriptions>
    </el-card>

    <el-card shadow="never" class="mb-2">
      <template #header>
        <span class="font-medium">两步验证</span>
      </template>
      <!-- 外部账号（LDAP、单点登录）不看本地的两步验证 -->
      <el-text v-if="info?.auth_src" type="info">由身份提供方管理</el-text>
      <div v-else-if="info" class="flex items-center flex-wrap gap-3">
        <el-tag :type="info.totp_on ? 'success' : 'info'">
          {{ info.totp_on ? "已开启" : "未开启" }}
        </el-tag>
        <span class="text-sm text-(--el-text-color-secondary)">
          开启后，用账号密码登录时还要输入验证器 App 上的 6 位验证码。
        </span>
        <el-button v-if="info.totp_on" type="danger" plain @click="totpDisable">
          关闭
        </el-button>
        <el-button v-else type="primary" @click="openTotpEnable">
          开启
        </el-button>
      </div>
    </el-card>

    <PureTableBar title="受信浏览器" :columns="columns" @refresh="loadTrusted">
      <template v-slot="{ size, dynamicColumns }">
        <pure-table
          row-key="id"
          border
          align-whole="center"
          showOverflowTooltip
          table-layout="auto"
          :loading="loading"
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
  </div>
</template>

<style lang="scss" scoped>
:deep(.el-table__inner-wrapper::before) {
  height: 0;
}

.main-content {
  margin: 24px 24px 0 !important;
}
</style>
