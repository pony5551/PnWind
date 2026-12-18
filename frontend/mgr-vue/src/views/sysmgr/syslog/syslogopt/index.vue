<!-- 操作日志管理页：基于 PnCrudPage + PnAuthBtn 骨架原语构建 -->
<script setup lang="ts">
import { ref } from "vue";
import { useLogOpt } from "./utils/hook";
import { hasAuth } from "@/router/utils";
import PnCrudPage from "@/components/PnCrudPage/index.vue";
import PnAuthBtn from "@/components/PnAuthBtn/index.vue";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Delete from "~icons/ep/delete";

defineOptions({
  name: "m_syslogopt"
});

// 页面初始化期捕获删除权限，用于控制批量操作条显隐（KeepAlive 安全）
const canDel = hasAuth("m_syslogopt:del");
const crudRef = ref();

const {
  form,
  loading,
  columns,
  dataList,
  pagination,
  selectedNum,
  userTypeOptions,
  optTypeOptions,
  dateShortcuts,
  onSearch,
  resetForm,
  handleSizeChange,
  handleCurrentChange,
  handleSelectionChange,
  onSelectionCancel,
  onbatchDel,
  onClear
} = useLogOpt(crudRef);
</script>

<template>
  <PnCrudPage
    ref="crudRef"
    title="操作日志"
    :model="form"
    :columns="columns"
    :data="dataList"
    :loading="loading"
    :pagination="pagination"
    :selected-num="selectedNum"
    :show-batch-bar="canDel"
    @search="onSearch"
    @reset="resetForm(crudRef?.getFormRef())"
    @refresh="onSearch"
    @selection-change="handleSelectionChange"
    @selection-cancel="onSelectionCancel"
    @page-size-change="handleSizeChange"
    @page-current-change="handleCurrentChange"
  >
    <template #filters>
      <el-form-item label="用户：" prop="user_id">
        <el-input
          v-model="form.user_id"
          clearable
          placeholder="请输入用户ID"
          class="w-44!"
        />
      </el-form-item>
      <el-form-item label="用户类型：" prop="user_type">
        <el-select
          v-model="form.user_type"
          clearable
          placeholder="全部"
          class="w-32!"
          @change="onSearch"
        >
          <el-option
            v-for="o in userTypeOptions"
            :key="o.value"
            :label="o.label"
            :value="o.value"
          />
        </el-select>
      </el-form-item>
      <el-form-item label="操作类型：" prop="type">
        <el-select
          v-model="form.type"
          filterable
          allow-create
          default-first-option
          clearable
          placeholder="全部类型"
          class="w-40!"
          @change="onSearch"
        >
          <el-option
            v-for="o in optTypeOptions"
            :key="o.value"
            :label="o.label"
            :value="o.value"
          />
        </el-select>
      </el-form-item>
      <el-form-item label="关键词：" prop="skey">
        <el-input
          v-model="form.skey"
          placeholder="关键词"
          clearable
          class="w-44!"
        />
      </el-form-item>
      <el-form-item label="时间：" prop="timeRange">
        <el-date-picker
          v-model="form.timeRange"
          type="datetimerange"
          range-separator="→"
          start-placeholder="开始时间"
          end-placeholder="结束时间"
          format="YYYY-MM-DD HH:mm:ss"
          value-format="YYYY-MM-DD HH:mm:ss"
          :default-time="[
            new Date(2000, 0, 1, 0, 0, 0),
            new Date(2000, 0, 1, 23, 59, 59)
          ]"
          :shortcuts="dateShortcuts"
          clearable
          class="w-100!"
        />
      </el-form-item>
    </template>

    <template #buttons>
      <PnAuthBtn
        perm="m_syslogopt:clear"
        type="danger"
        plain
        :icon="useRenderIcon(Delete)"
        @click="onClear"
      >
        清空日志
      </PnAuthBtn>
    </template>

    <template #batch-actions>
      <PnAuthBtn
        perm="m_syslogopt:del"
        type="danger"
        size="small"
        plain
        confirm="是否确认批量删除?"
        @confirm="onbatchDel"
      >
        批量删除
      </PnAuthBtn>
    </template>
  </PnCrudPage>
</template>
