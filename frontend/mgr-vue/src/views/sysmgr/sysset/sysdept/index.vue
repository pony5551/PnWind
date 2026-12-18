<!-- 部门管理页：树形 CRUD 示范页面（基于 PnCrudPage + PnAuthBtn 原语） -->
<script setup lang="ts">
import { ref } from "vue";
import { useDept } from "./utils/hook";
import PnCrudPage from "@/components/PnCrudPage/index.vue";
import PnAuthBtn from "@/components/PnAuthBtn/index.vue";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";

import Delete from "~icons/ep/delete";
import EditPen from "~icons/ep/edit-pen";
import AddFill from "~icons/ri/add-circle-line";

defineOptions({
  name: "m_sysdept"
});

const crudRef = ref();
const {
  form,
  loading,
  columns,
  dataList,
  onSearch,
  resetForm,
  openDialog,
  handleDelete,
  handleSelectionChange
} = useDept();
</script>

<template>
  <PnCrudPage
    ref="crudRef"
    title="部门管理"
    :model="form"
    :columns="columns"
    :data="dataList"
    :loading="loading"
    :border="false"
    :default-expand-all="true"
    :offset-bottom="20"
    @search="onSearch"
    @reset="resetForm(crudRef?.getFormRef())"
    @refresh="onSearch"
    @selection-change="handleSelectionChange"
  >
    <template #filters>
      <el-form-item label="部门名称：" prop="name">
        <el-input
          v-model="form.name"
          placeholder="请输入部门名称"
          clearable
          class="w-45!"
        />
      </el-form-item>
      <el-form-item label="状态：" prop="status">
        <el-select
          v-model="form.status"
          placeholder="请选择状态"
          clearable
          class="w-45!"
          @change="onSearch"
        >
          <el-option label="启用" value="1" />
          <el-option label="停用" value="0" />
        </el-select>
      </el-form-item>
    </template>

    <template #buttons>
      <PnAuthBtn
        perm="m_sysdept:add"
        type="primary"
        :icon="useRenderIcon(AddFill)"
        @click="openDialog()"
      >
        新增部门
      </PnAuthBtn>
    </template>

    <template #operation="{ row, size }">
      <PnAuthBtn
        perm="m_sysdept:edit"
        class="reset-margin"
        link
        type="primary"
        :size="size"
        :icon="useRenderIcon(EditPen)"
        @click="openDialog('修改', row)"
      >
        修改
      </PnAuthBtn>
      <PnAuthBtn
        perm="m_sysdept:add"
        class="reset-margin"
        link
        type="primary"
        :size="size"
        :icon="useRenderIcon(AddFill)"
        @click="openDialog('新增', { parent_id: row.id } as any)"
      >
        新增
      </PnAuthBtn>
      <PnAuthBtn
        perm="m_sysdept:del"
        class="reset-margin"
        link
        type="primary"
        :size="size"
        :icon="useRenderIcon(Delete)"
        :confirm="`是否确认删除部门名称为${row.name}的这条数据`"
        @confirm="handleDelete(row)"
      >
        删除
      </PnAuthBtn>
    </template>
  </PnCrudPage>
</template>
