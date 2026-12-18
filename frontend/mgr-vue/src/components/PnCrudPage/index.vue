<!-- PnCrudPage：标准列表 CRUD 页面骨架原语（检索栏 + 批量条 + PureTableBar + 分页表格） -->
<script setup lang="ts">
import { ref } from "vue";
import type { PaginationProps } from "@pureadmin/table";
import { PureTableBar } from "@/components/RePureTableBar";
import PnFilterBar from "@/components/PnFilterBar/index.vue";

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
    syncQuery?: boolean;
    queryKeys?: string[];
    offsetBottom?: number;
  }>(),
  {
    loading: false,
    rowKey: "id",
    selectedNum: 0,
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

const tableRef = ref();
const filterRef = ref();

defineExpose({
  tableRef,
  filterRef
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
    >
      <template v-if="$slots.buttons" #buttons>
        <slot name="buttons" />
      </template>

      <template v-slot="{ size, dynamicColumns }">
        <div
          v-if="selectedNum > 0 && $slots['batch-actions']"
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
          border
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
