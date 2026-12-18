<script setup lang="ts">
import { useRole } from "./utils/hook";
import { hasAuth } from "@/router/utils";
import { ref, computed, nextTick, onMounted } from "vue";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Segmented from "@/components/ReSegmented";
import {
  delay,
  subBefore,
  deviceDetection,
  useResizeObserver
} from "@pureadmin/utils";

import Delete from "~icons/ep/delete";
import EditPen from "~icons/ep/edit-pen";
import Refresh from "~icons/ep/refresh";
import Menu from "~icons/ep/menu";
import AddFill from "~icons/ri/add-circle-line";
import Close from "~icons/ep/close";
import Check from "~icons/ep/check";

defineOptions({
  name: "m_sysrole"
});

const auth = {
  add: hasAuth("m_sysrole:add"),
  edit: hasAuth("m_sysrole:edit"),
  menusetget: hasAuth("m_sysrole:menusetget"),
  menusetsave: hasAuth("m_sysrole:menusetsave")
};

const iconClass = computed(() => {
  return [
    "size-5.5",
    "flex-c",
    "outline-hidden",
    "rounded-sm",
    "cursor-pointer",
    "transition-colors",
    "hover:bg-[#0000000f]",
    "dark:hover:bg-[#ffffff1f]",
    "dark:hover:text-[#ffffffd9]"
  ];
});

const treeRef = ref();
const formRef = ref();
const tableRef = ref();
const contentRef = ref();
const treeHeight = ref();

const {
  form,
  isShow,
  curRow,
  isSuperAdmin,
  loading,
  columns,
  rowStyle,
  dataList,
  treeData,
  treeProps,
  menuClass,
  lockedClass,
  onClassChange,
  isLinkage,
  isExpandAll,
  isSelectAll,
  checkedPermCount,
  totalPermCount,
  selectReadOnly,
  onTreeCheck,
  treeSearchValue,
  onSearch,
  resetForm,
  openDialog,
  handleMenu,
  handleSave,
  handleDelete,
  filterMethod,
  transformI18n,
  onQueryChanged,
  handleSelectionChange
} = useRole(treeRef);

/** 权限面板列哪一组菜单。选项的下标就是菜单分组（menu_class）：0 管理，1 用户。
 *  管理角色只能配管理菜单、用户角色只能配用户菜单：另一组灰掉、点不了（lockedClass 见 useRole） */
const menuClassOptions = computed(() => [
  { label: "管理", disabled: lockedClass.value === 1 },
  { label: "用户", disabled: lockedClass.value === 0 }
]);

function onFullscreen() {
  tableRef.value.setAdaptive();
}

onMounted(() => {
  useResizeObserver(contentRef, async () => {
    await nextTick();
    delay(60).then(() => {
      // 防御组件在 60ms 延时回调前已被卸载（如顶栏右键「重新加载」或关闭 Tab 容器标签页），避免 tableRef 置空触发未捕获 TypeError
      const height =
        tableRef.value?.getTableDoms?.()?.tableWrapper?.style?.height;
      if (!height) return;
      treeHeight.value = parseFloat(subBefore(height, "px"));
    });
  });
});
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
      <el-form-item label="角色名称：" prop="name">
        <el-input
          v-model="form.name"
          placeholder="请输入角色名称"
          clearable
          class="w-45!"
        />
      </el-form-item>
      <el-form-item label="角色标识：" prop="code">
        <el-input
          v-model="form.code"
          placeholder="请输入角色标识"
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
          <el-option label="已启用" value="1" />
          <el-option label="已停用" value="0" />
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

    <div
      ref="contentRef"
      :class="['flex', deviceDetection() ? 'flex-wrap' : '']"
    >
      <PureTableBar
        :class="[isShow && !deviceDetection() ? 'w-[60vw]!' : 'w-full']"
        style="transition: width 220ms cubic-bezier(0.4, 0, 0.2, 1)"
        title="角色管理"
        :columns="columns"
        :tableRef="tableRef?.getTableRef()"
        @refresh="onSearch"
        @fullscreen="onFullscreen"
      >
        <template #buttons>
          <el-button
            v-if="auth.add"
            type="primary"
            :icon="useRenderIcon(AddFill)"
            @click="openDialog()"
          >
            新增角色
          </el-button>
        </template>
        <template v-slot="{ size, dynamicColumns }">
          <pure-table
            ref="tableRef"
            border
            default-expand-all
            row-key="id"
            align-whole="center"
            showOverflowTooltip
            table-layout="auto"
            :loading="loading"
            :size="size"
            adaptive
            :row-style="rowStyle"
            :adaptiveConfig="{ offsetBottom: 20 }"
            :data="dataList"
            :columns="dynamicColumns"
            :tree-props="{
              children: 'children',
              hasChildren: 'hasChildren',
              checkStrictly: false
            }"
            :header-cell-style="{
              background: 'var(--el-fill-color-light)',
              color: 'var(--el-text-color-primary)'
            }"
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
              <el-popconfirm
                v-if="isSuperAdmin && row.parent_id !== 0"
                :title="`是否确认删除角色名称为${row.name}的这条数据`"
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
              <el-button
                v-if="auth.menusetget && row.parent_id !== 0"
                class="reset-margin"
                link
                type="primary"
                :size="size"
                :icon="useRenderIcon(Menu)"
                @click="handleMenu(row)"
              >
                权限
              </el-button>
            </template>
          </pure-table>
        </template>
      </PureTableBar>

      <div
        v-if="isShow"
        class="min-w-[calc(100vw-60vw-268px)]! w-full mt-2 px-2 pb-2 bg-bg_color ml-2 overflow-auto"
      >
        <div class="flex justify-between w-full px-3 pt-5 pb-4">
          <div class="flex">
            <span :class="iconClass">
              <IconifyIconOffline
                v-tippy="{
                  content: '关闭'
                }"
                class="dark:text-white"
                width="18px"
                height="18px"
                :icon="Close"
                @click="handleMenu"
              />
            </span>
            <span v-if="auth.menusetsave" :class="[iconClass, 'ml-2']">
              <IconifyIconOffline
                v-tippy="{
                  content: '保存菜单权限'
                }"
                class="dark:text-white"
                width="18px"
                height="18px"
                :icon="Check"
                @click="handleSave"
              />
            </span>
          </div>
          <div class="flex items-center gap-2 min-w-0">
            <p class="font-bold truncate">
              菜单权限
              {{ `${curRow?.name ? `（${curRow.name}）` : ""}` }}
            </p>
            <el-tag size="small" type="info" effect="plain" class="shrink-0">
              已选 {{ checkedPermCount }} / {{ totalPermCount }}
            </el-tag>
          </div>
        </div>
        <!-- 菜单分组：管理（管理员用的菜单）、用户（用户登录后用的菜单），一次只列一组；点开角色时切到它那一组，另一组灰掉。
             切过去以后另一组勾着的照样留着，保存时两组一起交上去 -->
        <Segmented
          v-model="menuClass"
          :options="menuClassOptions"
          block
          class="mb-2"
          @change="onClassChange"
        />
        <el-input
          v-model="treeSearchValue"
          placeholder="请输入菜单进行搜索"
          class="mb-1"
          clearable
          @input="onQueryChanged"
        />
        <div class="flex flex-wrap items-center justify-between gap-1">
          <div class="flex flex-wrap">
            <el-checkbox v-model="isExpandAll" label="展开/折叠" />
            <el-checkbox v-model="isSelectAll" label="全选/全不选" />
            <el-checkbox v-model="isLinkage" label="父子联动" />
          </div>
          <el-button
            link
            type="primary"
            size="small"
            title="快速勾选当前分组下的所有列表/查看类只读权限"
            @click="selectReadOnly"
          >
            仅选只读
          </el-button>
        </div>
        <el-tree-v2
          ref="treeRef"
          show-checkbox
          :data="treeData"
          :props="treeProps"
          :height="treeHeight"
          :check-strictly="!isLinkage"
          :filter-method="filterMethod"
          @check="onTreeCheck"
        >
          <template #default="{ node }">
            <span>{{ transformI18n(node.label) }}</span>
          </template>
        </el-tree-v2>
      </div>
    </div>
  </div>
</template>

<style lang="scss" scoped>
:deep(.el-dropdown-menu__item i) {
  margin: 0;
}

:deep(.el-table__inner-wrapper::before) {
  height: 0;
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
