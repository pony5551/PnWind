<!-- 在线用户/会话管理页：基于 PnCrudPage + PnAuthBtn 骨架原语构建 -->
<script setup lang="ts">
import { ref } from "vue";
import { useTokenList } from "./utils/hook";
import { hasAuth } from "@/router/utils";
import PnCrudPage from "@/components/PnCrudPage/index.vue";
import PnAuthBtn from "@/components/PnAuthBtn/index.vue";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Delete from "~icons/ep/delete";

defineOptions({
  name: "m_systokenlist"
});

// 页面初始化期捕获强踢权限，用于控制批量操作条显隐（KeepAlive 安全）
const canDel = hasAuth("m_systokenlist:del");
const crudRef = ref();

const {
  form,
  loading,
  columns,
  dataList,
  pagination,
  selectedNum,
  dateShortcuts,
  onSearch,
  handleSearch,
  resetForm,
  handleDelete,
  handleSizeChange,
  handleCurrentChange,
  handleSelectionChange,
  onSelectionCancel,
  onBatchDel
} = useTokenList(crudRef);
</script>

<template>
  <PnCrudPage
    ref="crudRef"
    title="在线用户"
    :model="form"
    :columns="columns"
    :data="dataList"
    :loading="loading"
    :pagination="pagination"
    :selected-num="selectedNum"
    :show-batch-bar="canDel"
    @search="handleSearch"
    @reset="resetForm(crudRef?.getFormRef())"
    @refresh="onSearch"
    @selection-change="handleSelectionChange"
    @selection-cancel="onSelectionCancel"
    @page-size-change="handleSizeChange"
    @page-current-change="handleCurrentChange"
  >
    <template #filters>
      <el-form-item label="用户ID：" prop="user_id">
        <el-input
          v-model="form.user_id"
          placeholder="请输入用户ID"
          clearable
          class="w-45!"
        />
      </el-form-item>
      <el-form-item label="用户类型：" prop="user_type">
        <el-select
          v-model="form.user_type"
          placeholder="全部"
          clearable
          class="w-36!"
          @change="handleSearch"
        >
          <el-option :value="1" label="管理员" />
          <el-option :value="2" label="用户" />
        </el-select>
      </el-form-item>
      <el-form-item label="IP地址：" prop="ip">
        <el-input
          v-model="form.ip"
          placeholder="请输入IP地址"
          clearable
          class="w-45!"
        />
      </el-form-item>
      <el-form-item label="登录时间：" prop="timeRange">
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

    <template #batch-actions>
      <PnAuthBtn
        perm="m_systokenlist:del"
        type="danger"
        size="small"
        plain
        confirm="是否确认批量强制下线？"
        @confirm="onBatchDel"
      >
        批量强制下线
      </PnAuthBtn>
    </template>

    <template #operation="{ row, size }">
      <PnAuthBtn
        perm="m_systokenlist:del"
        class="reset-margin"
        link
        type="danger"
        :size="size"
        :icon="useRenderIcon(Delete)"
        :confirm="`确认强制下线用户 ${row.user_id}？`"
        @confirm="handleDelete(row)"
      >
        下线
      </PnAuthBtn>
    </template>
  </PnCrudPage>
</template>
