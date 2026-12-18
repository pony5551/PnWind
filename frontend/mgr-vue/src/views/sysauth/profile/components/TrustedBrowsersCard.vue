<!-- 管理员安全设置子组件：受信浏览器登记列表与移除 -->
<script setup lang="ts">
import dayjs from "dayjs";
import { ref, computed, onMounted } from "vue";
import { message } from "@/utils/message";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Delete from "~icons/ep/delete";
import {
  type TrustedBrowser,
  actProfileTrustedList,
  actProfileTrustedDel
} from "@/api/sysauth/profile";

defineOptions({
  name: "AdminTrustedBrowsersCard"
});

const props = defineProps<{
  canTrustedDel: boolean;
}>();

const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

const trusted = ref<TrustedBrowser[]>([]);
const trustedLoading = ref(false);

const columns = computed<TableColumnList>(() => {
  const base: TableColumnList = [
    { label: "浏览器", prop: "name", minWidth: 160 },
    { label: "地址", prop: "ip", minWidth: 140 },
    {
      label: "登记时间",
      prop: "created_at",
      minWidth: 170,
      formatter: ({ created_at }) => fmtTime(created_at)
    },
    {
      label: "最近使用",
      prop: "last_used_at",
      minWidth: 170,
      formatter: ({ last_used_at }) => fmtTime(last_used_at)
    },
    {
      label: "过期时间",
      prop: "expires_at",
      minWidth: 170,
      formatter: ({ expires_at }) => fmtTime(expires_at)
    }
  ];
  if (props.canTrustedDel) {
    base.push({ label: "操作", fixed: "right", width: 90, slot: "operation" });
  }
  return base;
});

async function loadTrusted() {
  trustedLoading.value = true;
  try {
    const res = await actProfileTrustedList({}).catch(() => null);
    if (res?.code === 0) {
      trusted.value = res.data ?? [];
    } else {
      message(res?.message || "获取受信浏览器失败", { type: "error" });
    }
  } finally {
    trustedLoading.value = false;
  }
}

async function handleTrustedDel(row: TrustedBrowser) {
  const res = await actProfileTrustedDel({ ids: [row.id] }).catch(() => null);
  if (res?.code === 0) {
    message(res.message || "已移除", { type: "success" });
    loadTrusted();
  } else {
    message(res?.message || "移除失败", { type: "error" });
  }
}

onMounted(() => {
  loadTrusted();
});

defineExpose({
  refresh: loadTrusted
});
</script>

<template>
  <PureTableBar
    title="受信浏览器"
    :columns="columns"
    class="mt-0! pt-0!"
    @refresh="loadTrusted"
  >
    <template v-slot="{ size, dynamicColumns }">
      <pure-table
        row-key="id"
        border
        align-whole="center"
        showOverflowTooltip
        table-layout="auto"
        :loading="trustedLoading"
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
</template>

<style lang="scss" scoped>
:deep(.el-table__inner-wrapper::before) {
  height: 0;
}
</style>
