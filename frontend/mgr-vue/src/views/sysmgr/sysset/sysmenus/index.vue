<script setup lang="ts">
import { ref } from "vue";
import { useMenu } from "./utils/hook";
import { hasAuth } from "@/router/utils";
import { message } from "@/utils/message";
import { transformI18n } from "@/plugins/i18n";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Segmented from "@/components/ReSegmented";
import PnAuthBtn from "@/components/PnAuthBtn/index.vue";
import { menuClassOptions } from "./utils/enums";
import {
  actMenuSyncPreview,
  actMenuSyncApply,
  type MenuSyncPreviewData
} from "@/api/sysmgr/sysset/sysmenus";

import Delete from "~icons/ep/delete";
import EditPen from "~icons/ep/edit-pen";
import Refresh from "~icons/ep/refresh";
import AddFill from "~icons/ri/add-circle-line";

defineOptions({
  name: "m_sysmenus"
});

const auth = {
  add: hasAuth("m_sysmenus:add"),
  edit: hasAuth("m_sysmenus:edit"),
  del: hasAuth("m_sysmenus:del")
};

const formRef = ref();
const tableRef = ref();
const {
  form,
  menuClass,
  loading,
  columns,
  dataList,
  onSearch,
  resetForm,
  openDialog,
  handleDelete,
  handleSelectionChange
} = useMenu();

function onFullscreen() {
  // 重置表格高度
  tableRef.value.setAdaptive();
}

// ─── 后端路由权限扫描与一键同步（仅 superadmin） ────────────────────────────
const syncVisible = ref(false);
const syncLoading = ref(false);
const syncApplying = ref(false);
const syncData = ref<MenuSyncPreviewData | null>(null);

async function openSyncDialog() {
  syncVisible.value = true;
  syncLoading.value = true;
  try {
    const res = await actMenuSyncPreview("web").catch(() => null);
    if (res?.code === 0 && res.data) {
      syncData.value = res.data;
    } else {
      message(res?.message || "扫描后端路由权限失败", { type: "error" });
    }
  } finally {
    syncLoading.value = false;
  }
}

async function applySync() {
  syncApplying.value = true;
  try {
    const res = await actMenuSyncApply("web").catch(() => null);
    if (res?.code === 0 && res.data) {
      message(`同步完成：新增 ${res.data.inserted_buttons} 个按钮权限`, {
        type: "success"
      });
      await openSyncDialog();
      onSearch();
    } else {
      message(res?.message || "同步权限失败", { type: "error" });
    }
  } finally {
    syncApplying.value = false;
  }
}
</script>

<template>
  <div class="main">
    <el-form
      ref="formRef"
      :inline="true"
      :model="form"
      class="search-form bg-bg_color w-full pl-8 pt-3 overflow-auto"
      @submit.prevent="onSearch"
    >
      <!-- 菜单分组：后台（管理员的菜单）、用户（用户的菜单）。不带 prop，"重置"不改它 -->
      <el-form-item label="菜单分组：">
        <Segmented
          v-model="menuClass"
          :options="menuClassOptions"
          @change="onSearch"
        />
      </el-form-item>
      <el-form-item label="菜单名称：" prop="title">
        <el-input
          v-model="form.title"
          placeholder="请输入菜单名称"
          clearable
          class="w-45!"
        />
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

    <PureTableBar
      title="菜单管理"
      :columns="columns"
      :isExpandAll="false"
      :tableRef="tableRef?.getTableRef()"
      @refresh="onSearch"
      @fullscreen="onFullscreen"
    >
      <template #buttons>
        <PnAuthBtn
          super-only
          :icon="useRenderIcon(Refresh)"
          @click="openSyncDialog"
        >
          同步后端权限
        </PnAuthBtn>
        <el-button
          v-if="auth.add"
          type="primary"
          :icon="useRenderIcon(AddFill)"
          @click="openDialog()"
        >
          新增菜单
        </el-button>
      </template>
      <template v-slot="{ size, dynamicColumns }">
        <pure-table
          ref="tableRef"
          border
          adaptive
          :adaptiveConfig="{ offsetBottom: 20 }"
          align-whole="center"
          row-key="id"
          showOverflowTooltip
          table-layout="auto"
          :loading="loading"
          :size="size"
          :data="dataList"
          :columns="dynamicColumns"
          :header-cell-style="{
            background: 'var(--el-fill-color-light)',
            color: 'var(--el-text-color-primary)'
          }"
          :row-class-name="({ row }) => (row.parentId === 0 ? 'root-row' : '')"
          @selection-change="handleSelectionChange"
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
            <el-button
              v-if="auth.add && row.menuType !== 3"
              class="reset-margin"
              link
              type="primary"
              :size="size"
              :icon="useRenderIcon(AddFill)"
              @click="
                openDialog('新增', {
                  parentId: row.id,
                  menuType: row.menuType === 4 ? 3 : 0
                } as any)
              "
            >
              新增
            </el-button>
            <el-popconfirm
              v-if="auth.del"
              :title="`是否确认删除菜单名称为【${transformI18n(row.title)}】的这条数据${row?.children?.length > 0 ? '。注意下级菜单也会一并删除，请谨慎操作' : ''}`"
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
          </template>
        </pure-table>
      </template>
    </PureTableBar>

    <!-- 后端路由权限扫描同步弹窗 -->
    <el-dialog
      v-model="syncVisible"
      title="同步后端注册路由权限"
      width="720px"
      draggable
      destroy-on-close
    >
      <div v-loading="syncLoading">
        <template v-if="syncData">
          <div class="flex flex-wrap gap-2 mb-4">
            <el-tag type="success" effect="plain">
              已同步按钮：{{ syncData.existing_buttons }}
            </el-tag>
            <el-tag
              :type="syncData.missing_buttons.length > 0 ? 'warning' : 'info'"
              effect="plain"
            >
              待补齐按钮：{{ syncData.missing_buttons.length }}
            </el-tag>
            <el-tag
              :type="syncData.missing_pages.length > 0 ? 'danger' : 'info'"
              effect="plain"
            >
              未建菜单页面的路由：{{ syncData.missing_pages.length }}
            </el-tag>
          </div>

          <el-alert
            type="info"
            :closable="false"
            class="mb-3!"
            title="一键同步仅幂等插入缺失的按钮行（menu_type=3），绝不覆盖已存在菜单的标题、图标、排序与日志设置。"
          />

          <el-table
            v-if="syncData.missing_buttons.length > 0"
            :data="syncData.missing_buttons"
            size="small"
            border
            max-height="260"
            class="mb-4"
          >
            <el-table-column prop="perm_key" label="权限标识" min-width="190" />
            <el-table-column prop="parent_name" label="所属页面" width="130" />
            <el-table-column prop="title" label="默认名称" width="110" />
            <el-table-column label="默认记日志" width="100" align="center">
              <template #default="{ row }">
                <el-tag size="small" :type="row.loged ? 'warning' : 'info'">
                  {{ row.loged ? "是" : "否" }}
                </el-tag>
              </template>
            </el-table-column>
          </el-table>
          <el-empty
            v-else
            description="所有已建页面的后端操作按钮均已同步完整"
            :image-size="60"
          />

          <div v-if="syncData.missing_pages.length > 0" class="mt-3">
            <p class="text-xs font-medium text-(--el-text-color-secondary) mb-2">
              以下后端注册控制器尚未在菜单树中创建页面行（请先手工挂到合适目录后再同步按钮）：
            </p>
            <el-table
              :data="syncData.missing_pages"
              size="small"
              border
              max-height="180"
            >
              <el-table-column prop="perm_prefix" label="路由名称" width="140" />
              <el-table-column prop="path" label="后端路径" min-width="180" />
              <el-table-column prop="title" label="控制器名称" width="120" />
              <el-table-column label="操作列表" min-width="140">
                <template #default="{ row }">
                  {{ (row.acts || []).join(", ") }}
                </template>
              </el-table-column>
            </el-table>
          </div>
        </template>
      </div>
      <template #footer>
        <el-button @click="syncVisible = false">关闭</el-button>
        <el-button
          type="primary"
          :loading="syncApplying"
          :disabled="!syncData || syncData.missing_buttons.length === 0"
          @click="applySync"
        >
          立即同步补齐（{{ syncData?.missing_buttons.length ?? 0 }}）
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style lang="scss" scoped>
:deep(.el-table__inner-wrapper::before) {
  height: 0;
}

:deep(.root-row) {
  background-color: #f5ffe8;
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
