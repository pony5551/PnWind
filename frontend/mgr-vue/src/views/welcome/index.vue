<!-- PnWind 真实可插拔工作台：管理员与普通用户通道严格隔离，支持 core/registry 动态扩展卡片 -->
<script setup lang="ts">
import { computed, onMounted, ref } from "vue";
import { useRouter } from "vue-router";
import dayjs from "dayjs";
import { message } from "@/utils/message";
import { useUserStoreHook } from "@/store/modules/user";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import { getDashboardWidgets } from "@/core/registry";
import {
  actDashboardOverview,
  type AdminDashboardOverview,
  type DashboardOverview,
  type UserDashboardOverview
} from "@/api/sysmgr/dashboard";
import TrendChart from "./components/TrendChart.vue";

import Refresh from "~icons/ep/refresh";
import AdminIcon from "~icons/ri/admin-line";
import UserIcon from "~icons/ri/user-3-line";
import OnlineIcon from "~icons/ri/pulse-line";
import LogIcon from "~icons/ri/file-list-3-line";

defineOptions({
  name: "Welcome"
});

const router = useRouter();
const userStore = useUserStoreHook();
const loading = ref(false);
const overview = ref<DashboardOverview | null>(null);

const isAdminView = computed(() => overview.value?.channel === "admin");
const adminData = computed(() =>
  overview.value?.channel === "admin"
    ? (overview.value as AdminDashboardOverview)
    : null
);
const userData = computed(() =>
  overview.value?.channel === "user"
    ? (overview.value as UserDashboardOverview)
    : null
);

const extWidgets = computed(() =>
  getDashboardWidgets(isAdminView.value ? "admin" : "user")
);

const greeting = computed(() => {
  const h = new Date().getHours();
  if (h < 6) return "夜深了";
  if (h < 12) return "早上好";
  if (h < 14) return "中午好";
  if (h < 18) return "下午好";
  return "晚上好";
});

function formatUptime(sec?: number): string {
  if (!sec || sec < 0) return "-";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  if (d > 0) return `${d}天 ${h}小时`;
  if (h > 0) return `${h}小时 ${m}分`;
  return `${m}分钟`;
}

function fmtTime(t?: string | null): string {
  if (!t || t.startsWith("0001-01-01")) return "-";
  return dayjs(t).format("YYYY-MM-DD HH:mm:ss");
}

async function loadOverview() {
  loading.value = true;
  try {
    const res = await actDashboardOverview().catch(() => null);
    if (res?.code === 0 && res.data) {
      overview.value = res.data;
    } else if (res?.message) {
      message(res.message, { type: "error" });
    }
  } finally {
    loading.value = false;
  }
}

const kpiCards = computed(() => {
  const st = adminData.value?.stats;
  if (!st) return [];
  return [
    {
      label: "管理员账号",
      value: st.admin_count,
      sub: `已启用 ${st.admin_active} · 已开两步验证 ${st.totp_enabled}`,
      icon: AdminIcon,
      color: "#409EFF",
      path: "/sysmgr/sysset/sysadmin/index"
    },
    {
      label: "注册用户",
      value: st.user_count,
      sub: `正常状态 ${st.user_active} · 部门 ${st.dept_count} / 角色 ${st.role_count}`,
      icon: UserIcon,
      color: "#67C23A",
      path: "/sysmgr/sysuser/sysusers/index"
    },
    {
      label: "当前在线会话",
      value: st.online_count,
      sub: "来自实时在线令牌表 db_sys_tokenlist",
      icon: OnlineIcon,
      color: "#E6A23C",
      path: "/sysmgr/sysset/systokenlist/index"
    },
    {
      label: "今日审计日志",
      value: st.today_logs,
      sub: "当日记录的操作与认证安全事件总数",
      icon: LogIcon,
      color: "#909399",
      path: "/sysmgr/syslog/syslogopt/index"
    }
  ];
});

const quickLinks = [
  { label: "管理员管理", path: "/sysmgr/sysset/sysadmin/index" },
  { label: "用户管理", path: "/sysmgr/sysuser/sysusers/index" },
  { label: "角色权限", path: "/sysmgr/sysset/sysrole/index" },
  { label: "菜单管理", path: "/sysmgr/sysset/sysmenus/index" },
  { label: "基础设置", path: "/sysmgr/sysset/sysconfigs/index" },
  { label: "在线用户", path: "/sysmgr/sysset/systokenlist/index" }
];

function go(path: string) {
  router.push(path).catch(() => {});
}

onMounted(loadOverview);
</script>

<template>
  <div v-loading="loading" class="p-1">
    <!-- 顶部欢迎与运行态栏 -->
    <el-card shadow="never" class="mb-4">
      <div class="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h2 class="text-lg font-semibold text-(--el-text-color-primary)">
            {{ greeting }}，{{ userStore.nickname || userStore.username }}
          </h2>
          <p class="mt-1 text-xs text-(--el-text-color-secondary)">
            按
            <el-tag size="small" effect="plain" class="mx-1">Ctrl + K</el-tag>
            可随时呼出全局命令面板快速跳转菜单或切换外观。
          </p>
        </div>
        <div class="flex flex-wrap items-center gap-2">
          <template v-if="adminData">
            <el-tag type="info" effect="plain" size="small">
              PnWind {{ adminData.runtime.version }} ·
              {{ adminData.runtime.go_version }}
            </el-tag>
            <el-tag type="success" effect="plain" size="small">
              已运行 {{ formatUptime(adminData.runtime.uptime_sec) }}
            </el-tag>
          </template>
          <el-button
            size="small"
            :icon="useRenderIcon(Refresh)"
            :loading="loading"
            @click="loadOverview"
          >
            刷新
          </el-button>
        </div>
      </div>
    </el-card>

    <!-- 管理员工作台视图 -->
    <template v-if="adminData">
      <el-row :gutter="16" class="mb-4">
        <el-col
          v-for="card in kpiCards"
          :key="card.label"
          :xs="24"
          :sm="12"
          :lg="6"
          class="mb-3 lg:mb-0"
        >
          <el-card
            shadow="hover"
            class="cursor-pointer h-full"
            @click="go(card.path)"
          >
            <div class="flex items-center justify-between">
              <span class="text-sm text-(--el-text-color-secondary)">
                {{ card.label }}
              </span>
              <IconifyIconOffline
                :icon="card.icon"
                :color="card.color"
                width="20"
                height="20"
              />
            </div>
            <div class="mt-2 text-2xl font-bold text-(--el-text-color-primary)">
              {{ card.value }}
            </div>
            <div class="mt-1 text-xs text-(--el-text-color-secondary) truncate">
              {{ card.sub }}
            </div>
          </el-card>
        </el-col>
      </el-row>

      <!-- 业务扩展插槽卡片区（来自 src/core/registry.ts） -->
      <el-row v-if="extWidgets.length > 0" :gutter="16" class="mb-4">
        <el-col
          v-for="w in extWidgets"
          :key="w.id"
          :xs="24"
          :md="w.span ?? 12"
          class="mb-3"
        >
          <el-card shadow="never" :header="w.title">
            <component :is="w.component" :overview="adminData" />
          </el-card>
        </el-col>
      </el-row>

      <el-row :gutter="16">
        <el-col :xs="24" :lg="15" class="mb-4">
          <el-card shadow="never" class="mb-4">
            <template #header>
              <span class="font-medium">近 7 日操作与认证审计趋势</span>
            </template>
            <TrendChart :data="adminData.trend" />
          </el-card>

          <el-card shadow="never">
            <template #header>
              <div class="flex items-center justify-between">
                <span class="font-medium">最近操作动态</span>
                <el-button
                  link
                  type="primary"
                  size="small"
                  @click="go('/sysmgr/syslog/syslogopt/index')"
                >
                  查看全部
                </el-button>
              </div>
            </template>
            <el-table :data="adminData.recent_logs" size="small" border>
              <el-table-column prop="user_id" label="操作者" width="110" />
              <el-table-column prop="type" label="类型" width="90">
                <template #default="{ row }">
                  <el-tag
                    size="small"
                    :type="row.type === '认证安全' ? 'warning' : 'info'"
                  >
                    {{ row.type }}
                  </el-tag>
                </template>
              </el-table-column>
              <el-table-column
                prop="details"
                label="详情"
                min-width="180"
                show-overflow-tooltip
              />
              <el-table-column prop="ip" label="IP" width="125" />
              <el-table-column label="时间" width="160">
                <template #default="{ row }">
                  {{ fmtTime(row.created_at) }}
                </template>
              </el-table-column>
            </el-table>
          </el-card>
        </el-col>

        <el-col :xs="24" :lg="9" class="mb-4">
          <el-card shadow="never" class="mb-4">
            <template #header>
              <span class="font-medium">快捷入口</span>
            </template>
            <div class="flex flex-wrap gap-2">
              <el-button
                v-for="item in quickLinks"
                :key="item.path"
                size="small"
                plain
                @click="go(item.path)"
              >
                {{ item.label }}
              </el-button>
            </div>
          </el-card>

          <el-card shadow="never">
            <template #header>
              <div class="flex items-center justify-between">
                <span class="font-medium">后台定时任务</span>
                <el-tag size="small" type="info" effect="plain">
                  {{ adminData.tasks.length }} 项
                </el-tag>
              </div>
            </template>
            <div
              v-if="adminData.tasks.length === 0"
              class="py-6 text-center text-xs text-(--el-text-color-secondary)"
            >
              暂无已登记定时任务
            </div>
            <div v-else class="flex flex-col gap-3">
              <div
                v-for="task in adminData.tasks"
                :key="task.name"
                class="p-2.5 rounded border border-(--el-border-color-lighter)"
              >
                <div class="flex items-center justify-between gap-2">
                  <span class="font-medium text-sm">{{ task.name }}</span>
                  <el-tag
                    size="small"
                    :type="
                      task.paused
                        ? 'info'
                        : task.running
                          ? 'warning'
                          : 'success'
                    "
                  >
                    {{
                      task.paused ? "已暂停" : task.running ? "运行中" : "正常"
                    }}
                  </el-tag>
                </div>
                <div
                  class="mt-1 text-xs text-(--el-text-color-secondary) flex flex-wrap gap-x-3 gap-y-1"
                >
                  <span>Cron: {{ task.spec }}</span>
                  <span>执行 {{ task.runs }} 次</span>
                  <span v-if="task.fails > 0" class="text-red-500">
                    失败 {{ task.fails }} 次
                  </span>
                </div>
                <div class="mt-1 text-xs text-(--el-text-color-secondary)">
                  下次触发：{{ fmtTime(task.nextTime) }}
                </div>
              </div>
            </div>
          </el-card>
        </el-col>
      </el-row>
    </template>

    <!-- 普通用户工作台视图（严格仅显示本人信息） -->
    <template v-else-if="userData">
      <el-card shadow="never" class="mb-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="flex flex-wrap gap-x-6 gap-y-2 text-sm">
            <span>
              用户编号：<strong>{{ userData.user_id }}</strong>
            </span>
            <span>
              最近登录 IP：<strong>{{ userData.last_login_ip || "-" }}</strong>
            </span>
            <span>
              最近登录时间：<strong>{{ fmtTime(userData.last_login_at) }}</strong>
            </span>
          </div>
          <el-button
            type="primary"
            size="small"
            plain
            @click="go('/sysuser/myprofile')"
          >
            前往个人中心
          </el-button>
        </div>
      </el-card>

      <el-row v-if="extWidgets.length > 0" :gutter="16" class="mb-4">
        <el-col
          v-for="w in extWidgets"
          :key="w.id"
          :xs="24"
          :md="w.span ?? 12"
          class="mb-3"
        >
          <el-card shadow="never" :header="w.title">
            <component :is="w.component" :overview="userData" />
          </el-card>
        </el-col>
      </el-row>

      <el-card shadow="never">
        <template #header>
          <span class="font-medium">近期安全记录</span>
        </template>
        <el-table :data="userData.recent_logs" size="small" border>
          <el-table-column prop="type" label="类型" width="100" />
          <el-table-column
            prop="details"
            label="详情"
            min-width="200"
            show-overflow-tooltip
          />
          <el-table-column prop="ip" label="IP" width="135" />
          <el-table-column label="时间" width="170">
            <template #default="{ row }">
              {{ fmtTime(row.created_at) }}
            </template>
          </el-table-column>
        </el-table>
      </el-card>
    </template>
  </div>
</template>
