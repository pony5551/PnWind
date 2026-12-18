<!-- PnCrudPage：标准列表 CRUD 页面骨架原语（检索栏 + 批量条 + PureTableBar + 分页/树形表格） -->
<script setup lang="ts">
import { provide, ref } from "vue";
import type { PaginationProps } from "@pureadmin/table";
import { getAuths } from "@/router/utils";
import { PureTableBar } from "@/components/RePureTableBar";
import PnFilterBar from "@/components/PnFilterBar/index.vue";
import { PN_PAGE_AUTHS_KEY } from "@/components/PnAuthBtn/index.vue";

defineOptions({
  name: "PnCrudPage"
});

withDefaults(
  defineProps<{
    title: string;
    model?: Record<string, any>;
    columns: TableColumnList;
    data: any[];
    loading?: boolean;
    rowKey?: string;
    pagination?: PaginationProps;
    selectedNum?: number;
    /** 是否允许展示多选批量操作栏（常绑定删除等批量权限，避免无权时出现空工具条） */
    showBatchBar?: boolean;
    /** 表格是否带竖向边框（树形列表可设为 false） */
    border?: boolean;
    /** 树形表格是否默认全部展开 */
    defaultExpandAll?: boolean;
    syncQuery?: boolean;
    queryKeys?: string[];
    offsetBottom?: number;
  }>(),
  {
    loading: false,
    rowKey: "id",
    selectedNum: 0,
    showBatchBar: true,
    border: true,
    defaultExpandAll: false,
    syncQuery: false,
    offsetBottom: 60
  }
);

const emit = defineEmits<{
  (e: "search"): void;
  (e: "reset"): void;
  (e: "refresh"): void;
  (e: "selection-change", rows: any[]): void;
  (e: "selection-cancel"): void;
  (e: "page-size-change", size: number): void;
  (e: "page-current-change", page: number): void;
}>();

// 页面挂载时一次性固化当前路由的按钮权限列表，向下注入给 PnAuthBtn，防止 KeepAlive 切页后行内异步按钮读错路由
const routeAuths = getAuths();
provide(PN_PAGE_AUTHS_KEY, Array.isArray(routeAuths) ? [...routeAuths] : []);

const tableRef = ref();
const filterRef = ref();

defineExpose({
  tableRef,
  filterRef,
  getTableRef: () => tableRef.value?.getTableRef(),
  getFormRef: () => filterRef.value?.formRef,
  setAdaptive: () => tableRef.value?.setAdaptive()
});
</script>

<template>
  <div class="main">
    <PnFilterBar
      v-if="model && $slots.filters"
      ref="filterRef"
      :model="model"
      :loading="loading"
      :sync-query="syncQuery"
      :query-keys="queryKeys"
      @search="emit('search')"
      @reset="emit('reset')"
    >
      <slot name="filters" />
      <template v-if="$slots['filter-actions']" #actions>
        <slot name="filter-actions" />
      </template>
    </PnFilterBar>

    <PureTableBar
      :title="title"
      :columns="columns"
      :tableRef="tableRef?.getTableRef()"
      @refresh="emit('refresh')"
      @fullscreen="tableRef?.setAdaptive()"
    >
      <template v-if="$slots.buttons" #buttons>
        <slot name="buttons" />
      </template>

      <template v-slot="{ size, dynamicColumns }">
        <div
          v-if="showBatchBar && selectedNum > 0 && $slots['batch-actions']"
          v-motion-fade
          class="w-full mb-2 px-4 py-2 flex items-center gap-x-3 gap-y-2 flex-wrap bg-(--el-fill-color-light) border-b-2 border-(--el-color-primary-light-7)"
        >
          <div class="flex items-center gap-1.5 shrink-0">
            <el-tag type="primary" size="small" effect="dark" round>
              已选 {{ selectedNum }} 项
            </el-tag>
            <el-button
              type="primary"
              link
              size="small"
              @click="emit('selection-cancel')"
            >
              取消选择
            </el-button>
          </div>
          <el-divider direction="vertical" class="h-5! mx-0" />
          <slot name="batch-actions" />
        </div>

        <pure-table
          ref="tableRef"
          :row-key="rowKey"
          :border="border"
          :default-expand-all="defaultExpandAll"
          align-whole="center"
          showOverflowTooltip
          table-layout="auto"
          :loading="loading"
          :size="size"
          adaptive
          :adaptiveConfig="{ offsetBottom }"
          :data="data"
          :columns="dynamicColumns"
          :pagination="pagination ? { ...pagination, size } : undefined"
          :header-cell-style="{
            background: 'var(--el-fill-color-light)',
            color: 'var(--el-text-color-primary)'
          }"
          @selection-change="rows => emit('selection-change', rows)"
          @page-size-change="val => emit('page-size-change', val)"
          @page-current-change="val => emit('page-current-change', val)"
        >
          <template v-if="$slots.operation" #operation="scope">
            <slot name="operation" v-bind="scope" :size="size" />
          </template>
        </pure-table>
      </template>
    </PureTableBar>
  </div>
</template>

<style lang="scss" scoped>
.main-content {
  margin: 12px 24px 0 !important;
}

:deep(.el-table__inner-wrapper::before) {
  height: 0;
}
</style>
