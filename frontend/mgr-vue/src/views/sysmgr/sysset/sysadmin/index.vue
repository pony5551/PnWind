<script setup lang="ts">
import { ref } from "vue";
import tree from "./tree.vue";
import { useAdmin } from "./utils/hook";
import { hasAuth } from "@/router/utils";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";

import Upload from "~icons/ri/upload-line";
import Role from "~icons/ri/admin-line";
import Password from "~icons/ri/lock-password-line";
import ShieldKeyhole from "~icons/ri/shield-keyhole-line";
import More from "~icons/ep/more-filled";
import Delete from "~icons/ep/delete";
import EditPen from "~icons/ep/edit-pen";
import Refresh from "~icons/ep/refresh";
import AddFill from "~icons/ri/add-circle-line";

defineOptions({ name: "m_sysadmin" });

// 进页时捕获一次按钮权限，避免 KeepAlive 切换标签时读取到目标路由权限
const auth = {
  add: hasAuth("m_sysadmin:add"),
  edit: hasAuth("m_sysadmin:edit"),
  del: hasAuth("m_sysadmin:del"),
  setavatar: hasAuth("m_sysadmin:setavatar"),
  resetpwd: hasAuth("m_sysadmin:resetpwd"),
  rolesave: hasAuth("m_sysadmin:rolesave"),
  resettotp: hasAuth("m_sysadmin:resettotp")
};
const hasMoreMenu =
  auth.setavatar || auth.resetpwd || auth.rolesave || auth.resettotp;

const treeRef = ref();
const formRef = ref();
const tableRef = ref();

const {
  form,
  loading,
  columns,
  dataList,
  treeData,
  treeLoading,
  selectedNum,
  pagination,
  buttonClass,
  deviceDetection,
  onSearch,
  resetForm,
  onbatchDel,
  openDialog,
  onTreeSelect,
  handleDelete,
  handleUpload,
  handleReset,
  handleResetTotp,
  handleRole,
  handleSizeChange,
  onSelectionCancel,
  handleCurrentChange,
  handleSelectionChange
} = useAdmin(tableRef, treeRef);
</script>

<template>
  <div :class="['flex', 'justify-between', deviceDetection() && 'flex-wrap']">
    <tree
      ref="treeRef"
      :class="['mr-2', deviceDetection() ? 'w-full' : 'min-w-50']"
      :treeData="treeData"
      :treeLoading="treeLoading"
      @tree-select="onTreeSelect"
    />
    <div
      :class="[deviceDetection() ? ['w-full', 'mt-2'] : 'w-[calc(100%-200px)]']"
    >
      <el-form
        ref="formRef"
        :inline="true"
        :model="form"
        class="search-form bg-bg_color w-full pl-8 pt-3 overflow-auto"
        @submit.prevent="onSearch"
      >
        <el-form-item label="管理员：" prop="username">
          <el-input
            v-model="form.username"
            placeholder="请输入用户名/真实姓名"
            clearable
            class="w-45!"
          />
        </el-form-item>
        <el-form-item label="手机号码：" prop="phone">
          <el-input
            v-model="form.phone"
            placeholder="请输入手机号码"
            clearable
            class="w-45!"
          />
        </el-form-item>
        <el-form-item label="状态：" prop="status">
          <el-select
            v-model="form.status"
            placeholder="请选择"
            clearable
            class="w-45!"
            @change="onSearch"
          >
            <el-option label="启用" value="1" />
            <el-option label="停用" value="0" />
          </el-select>
        </el-form-item>
        <el-form-item>
          <el-button
            type="primary"
            native-type="submit"
            :icon="useRenderIcon('ri/search-line')"
            :loading="loading"
          >
            搜索
          </el-button>
          <el-button :icon="useRenderIcon(Refresh)" @click="resetForm(formRef)">
            重置
          </el-button>
        </el-form-item>
      </el-form>

      <PureTableBar title="管理员管理" :columns="columns" @refresh="onSearch">
        <template #buttons>
          <el-button
            v-if="auth.add"
            type="primary"
            :icon="useRenderIcon(AddFill)"
            @click="openDialog()"
          >
            新增管理员
          </el-button>
        </template>

        <template v-slot="{ size, dynamicColumns }">
          <div
            v-if="auth.del && selectedNum > 0"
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
                @click="onSelectionCancel"
              >
                取消选择
              </el-button>
            </div>

            <el-divider direction="vertical" class="h-5! mx-0" />

            <el-popconfirm title="是否确认批量删除?" @confirm="onbatchDel">
              <template #reference>
                <el-button type="danger" size="small" plain>批量删除</el-button>
              </template>
            </el-popconfirm>
          </div>

          <pure-table
            ref="tableRef"
            row-key="id"
            adaptive
            :adaptiveConfig="{ offsetBottom: 60 }"
            align-whole="center"
            table-layout="auto"
            :loading="loading"
            :size="size"
            :data="dataList"
            :columns="dynamicColumns"
            :pagination="{ ...pagination, size }"
            :header-cell-style="{
              background: 'var(--el-fill-color-light)',
              color: 'var(--el-text-color-primary)'
            }"
            @selection-change="handleSelectionChange"
            @page-size-change="handleSizeChange"
            @page-current-change="handleCurrentChange"
          >
            <template #operation="{ row }">
              <el-button
                v-if="auth.edit"
                class="reset-margin"
                link
                type="primary"
                :size="size"
                :icon="useRenderIcon(EditPen)"
                @click="openDialog('修改', row)"
              >
                修改
              </el-button>
              <el-popconfirm
                v-if="auth.del"
                :title="`确认删除管理员「${row.username}」吗？`"
                @confirm="handleDelete(row)"
              >
                <template #reference>
                  <el-button
                    class="reset-margin"
                    link
                    type="primary"
                    :size="size"
                    :icon="useRenderIcon(Delete)"
                  >
                    删除
                  </el-button>
                </template>
              </el-popconfirm>
              <el-dropdown v-if="hasMoreMenu">
                <el-button
                  class="ml-3! mt-0.5!"
                  link
                  type="primary"
                  :size="size"
                  :icon="useRenderIcon(More)"
                />
                <template #dropdown>
                  <el-dropdown-menu>
                    <el-dropdown-item v-if="auth.setavatar">
                      <el-button
                        :class="buttonClass"
                        link
                        type="primary"
                        :size="size"
                        :icon="useRenderIcon(Upload)"
                        @click="handleUpload(row)"
                      >
                        上传头像
                      </el-button>
                    </el-dropdown-item>
                    <el-dropdown-item v-if="auth.resetpwd">
                      <el-button
                        :class="buttonClass"
                        link
                        type="primary"
                        :size="size"
                        :icon="useRenderIcon(Password)"
                        @click="handleReset(row)"
                      >
                        重置密码
                      </el-button>
                    </el-dropdown-item>
                    <el-dropdown-item
                      v-if="auth.resettotp && row.totp_on && !row.auth_src"
                    >
                      <el-button
                        :class="buttonClass"
                        link
                        type="warning"
                        :size="size"
                        :icon="useRenderIcon(ShieldKeyhole)"
                        @click="handleResetTotp(row)"
                      >
                        重置两步验证
                      </el-button>
                    </el-dropdown-item>
                    <el-dropdown-item v-if="auth.rolesave">
                      <el-button
                        :class="buttonClass"
                        link
                        type="primary"
                        :size="size"
                        :icon="useRenderIcon(Role)"
                        @click="handleRole(row)"
                      >
                        分配角色
                      </el-button>
                    </el-dropdown-item>
                  </el-dropdown-menu>
                </template>
              </el-dropdown>
            </template>
          </pure-table>
        </template>
      </PureTableBar>
    </div>
  </div>
</template>

<style lang="scss" scoped>
:deep(.el-dropdown-menu__item i) {
  margin: 0;
}

:deep(.el-button:focus-visible) {
  outline: none;
}

.main-content {
  margin: 12px 24px 0 !important;
}

.search-form {
  :deep(.el-form-item) {
    margin-bottom: 12px;
  }
}
</style>
