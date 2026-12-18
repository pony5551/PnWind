<script setup lang="ts">
import { ref, reactive, computed, onMounted } from "vue";
import { hasAuth } from "@/router/utils";
import { PureTableBar } from "@/components/RePureTableBar";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Segmented from "@/components/ReSegmented";
import { message } from "@/utils/message";
import { getSettingTabs } from "@/core/registry";
import { useSysconfigStoreHook } from "@/store/modules/sysconfig";
import Delete from "~icons/ep/delete";
import EditPen from "~icons/ep/edit-pen";
import Refresh from "~icons/ep/refresh";
import AddFill from "~icons/ri/add-circle-line";
import {
  type ConfigGroupView,
  actConfigList,
  actConfigAdd,
  actConfigEdit,
  actConfigDel,
  actLoadSysConfig,
  actGetSysConfig,
  actConfigSchemaGet,
  actConfigSchemaSave
} from "@/api/sysmgr/sysset/sysconfigs";

defineOptions({ name: "m_sysconfigs" });

const auth = {
  add: hasAuth("m_sysconfigs:add"),
  edit: hasAuth("m_sysconfigs:edit"),
  del: hasAuth("m_sysconfigs:del"),
  reload: hasAuth("m_sysconfigs:loadsysconfig")
};

// ─── 视图模式切换（0: Schema 分组表单 / 1: 高级键值列表）─────────────────────
const viewMode = ref(0);
const viewModeOptions = [
  { label: "分组表单" },
  { label: "高级键值列表" }
];

// ─── Schema 分组视图状态 ─────────────────────────────────────────────────────
const schemaLoading = ref(false);
const schemaSaving = ref(false);
const schemaGroups = ref<ConfigGroupView[]>([]);
const activeTab = ref("");
const groupFormMap = reactive<Record<string, Record<string, string>>>({});
const groupOriginMap = reactive<Record<string, Record<string, string>>>({});
const extTabs = computed(() => getSettingTabs());

function normalizeBoolVal(val: string): string {
  const s = (val ?? "").trim().toLowerCase();
  return s === "1" || s === "true" ? "1" : "0";
}

function fillGroupForm(groups: ConfigGroupView[]) {
  for (const g of groups) {
    const vals: Record<string, string> = {};
    for (const f of g.fields) {
      vals[f.key] =
        f.type === "bool" ? normalizeBoolVal(f.value) : (f.value ?? "");
    }
    groupFormMap[g.code] = { ...vals };
    groupOriginMap[g.code] = { ...vals };
  }
}

async function loadSchema() {
  schemaLoading.value = true;
  try {
    const res = await actConfigSchemaGet().catch(() => null);
    if (res?.code === 0) {
      const list = Array.isArray(res.data) ? res.data : [];
      schemaGroups.value = list;
      fillGroupForm(list);
      if (!activeTab.value) {
        if (list.length > 0) {
          activeTab.value = "group:" + list[0].code;
        } else if (extTabs.value.length > 0) {
          activeTab.value = "ext:" + extTabs.value[0].id;
        }
      }
    } else {
      message(res?.message || "加载分组配置失败", { type: "error" });
    }
  } finally {
    schemaLoading.value = false;
  }
}

function isGroupDirty(code: string): boolean {
  const cur = groupFormMap[code];
  const orig = groupOriginMap[code];
  if (!cur || !orig) return false;
  return Object.keys(cur).some(k => cur[k] !== orig[k]);
}

function resetGroupForm(code: string) {
  const orig = groupOriginMap[code];
  if (!orig) return;
  groupFormMap[code] = { ...orig };
}

async function syncClientSysConfig() {
  const cfgRes = await actGetSysConfig().catch(() => null);
  if (cfgRes?.code === 0 && cfgRes.data) {
    useSysconfigStoreHook().setSysConfig(cfgRes.data);
  }
}

async function handleSchemaSave(group: ConfigGroupView) {
  if (schemaSaving.value) return;
  const values = groupFormMap[group.code] ?? {};
  // 前端轻量必填校验
  for (const f of group.fields) {
    if (f.required && !f.readonly && !(values[f.key] ?? "").trim()) {
      message(`配置项【${f.label}】不能为空`, { type: "warning" });
      return;
    }
  }
  schemaSaving.value = true;
  try {
    const res = await actConfigSchemaSave({
      group: group.code,
      values
    }).catch(() => null);
    if (res?.code === 0) {
      message(res.message || "配置已保存并立即生效", { type: "success" });
      groupOriginMap[group.code] = { ...values };
      await syncClientSysConfig();
    } else {
      message(res?.message || "保存配置失败", { type: "error" });
    }
  } finally {
    schemaSaving.value = false;
  }
}

function handleViewModeChange() {
  if (viewMode.value === 1) {
    onSearch();
  } else {
    loadSchema();
  }
}

// ─── 高级键值列表状态 ────────────────────────────────────────────────────────

const loading = ref(false);
const dataList = ref<any[]>([]);
const editingId = ref<number | null>(null);
const editingValue = ref("");
const tableRef = ref();

const searchForm = reactive({ sort: "" });

// 新增对话框状态
const addVisible = ref(false);
const addSaving = ref(false);
const addForm = reactive({
  sort: "",
  key: "",
  value: "",
  remark: ""
});

// ─── 表格列定义 ───────────────────────────────────────────────────────────────

const columns: TableColumnList = [
  { type: "selection", width: 40, reserveSelection: true, align: "center" },
  {
    label: "配置键",
    prop: "key",
    minWidth: 130,
    align: "left",
    showOverflowTooltip: true
  },
  {
    label: "配置值",
    prop: "value",
    minWidth: 160,
    align: "left",
    slot: "value"
  },
  {
    label: "说明",
    prop: "remark",
    minWidth: 140,
    align: "left",
    showOverflowTooltip: true
  },
  {
    label: "完整引用键",
    prop: "varname",
    width: 190,
    align: "left",
    slot: "varname"
  },
  {
    label: "操作",
    fixed: "right",
    width: 120,
    align: "center",
    slot: "operation"
  }
];

// ─── 数据加载 ─────────────────────────────────────────────────────────────────

async function onSearch() {
  loading.value = true;
  try {
    const res = await actConfigList({
      sort: searchForm.sort,
      pageSize: 5000,
      currentPage: 1
    });
    if (res.code === 0) {
      dataList.value = res.data?.list ?? [];
    } else {
      message(res.message || "加载失败", { type: "error" });
    }
  } finally {
    loading.value = false;
  }
}

function resetForm() {
  searchForm.sort = "";
  onSearch();
}

// ─── 行样式 ───────────────────────────────────────────────────────────────────

function rowClassName({ row }: { row: any }) {
  return row.sort === "sys" ? "sys-row" : "";
}

// ─── 内联编辑 ─────────────────────────────────────────────────────────────────

function startEdit(row: any) {
  editingId.value = row.config_id;
  editingValue.value = row.value;
}

async function confirmEdit(row: any) {
  if (!editingValue.value && editingValue.value !== "0") {
    message("修改值不能为空", { type: "warning" });
    return;
  }
  try {
    const res = await actConfigEdit({
      config_id: row.config_id,
      value: editingValue.value
    });
    if (res.code === 0) {
      row.value = editingValue.value;
      message("修改成功", { type: "success" });
      await syncClientSysConfig();
    } else {
      message(res.message || "修改失败", { type: "error" });
    }
  } finally {
    editingId.value = null;
  }
}

function cancelEdit() {
  editingId.value = null;
}

// ─── 删除 ─────────────────────────────────────────────────────────────────────

async function handleDelete(row: any) {
  const res = await actConfigDel({ ids: [row.config_id] });
  if (res.code === 0) {
    message("删除成功", { type: "success" });
    onSearch();
    await syncClientSysConfig();
  } else {
    message(res.message || "删除失败", { type: "error" });
  }
}

// ─── 新增对话框 ───────────────────────────────────────────────────────────────

function openAddDialog() {
  addForm.sort = "";
  addForm.key = "";
  addForm.value = "";
  addForm.remark = "";
  addVisible.value = true;
}

async function handleAddSave() {
  if (!addForm.sort) {
    message("分组不能为空", { type: "warning" });
    return;
  }
  if (!addForm.key) {
    message("键不能为空", { type: "warning" });
    return;
  }
  if (!addForm.value) {
    message("值不能为空", { type: "warning" });
    return;
  }
  addSaving.value = true;
  try {
    const res = await actConfigAdd({ ...addForm });
    if (res.code === 0) {
      message("新增成功", { type: "success" });
      addVisible.value = false;
      onSearch();
      await syncClientSysConfig();
    } else {
      message(res.message || "新增失败", { type: "error" });
    }
  } finally {
    addSaving.value = false;
  }
}

// ─── 重新加载系统配置 ─────────────────────────────────────────────────────────

async function handleReload() {
  const res = await actLoadSysConfig({});
  if (res.code === 0) {
    message("系统配置已重新加载", { type: "success" });
    await syncClientSysConfig();
  } else {
    message(res.message || "加载失败", { type: "error" });
  }
}

onMounted(() => {
  loadSchema();
});
</script>

<template>
  <div class="main">
    <!-- 顶部视图模式切换条 -->
    <div
      class="bg-bg_color w-full px-6 py-3 mb-2 flex items-center justify-between flex-wrap gap-3"
    >
      <div class="flex items-center gap-3">
        <Segmented
          v-model="viewMode"
          :options="viewModeOptions"
          @change="handleViewModeChange"
        />
        <span class="text-xs text-(--el-text-color-secondary) hidden sm:inline">
          {{
            viewMode === 0
              ? "按业务模块 Schema 分组直观维护，保存后自动刷新内存缓存"
              : "查看并管理全部原始键值配置项（支持自定义扩展键）"
          }}
        </span>
      </div>
      <div class="flex items-center gap-2">
        <el-button
          v-if="auth.reload"
          :icon="useRenderIcon(Refresh)"
          @click="handleReload"
        >
          刷新缓存
        </el-button>
      </div>
    </div>

    <!-- 模式 0：Schema 分组表单视图 -->
    <div
      v-if="viewMode === 0"
      v-loading="schemaLoading"
      class="bg-bg_color p-5 min-h-100"
    >
      <el-tabs v-if="schemaGroups.length || extTabs.length" v-model="activeTab">
        <el-tab-pane
          v-for="group in schemaGroups"
          :key="group.code"
          :name="'group:' + group.code"
          :label="group.title"
        >
          <div class="max-w-3xl pt-2">
            <div
              class="mb-5 flex items-center justify-between flex-wrap gap-2 rounded bg-(--el-fill-color-lighter) px-4 py-3"
            >
              <div>
                <div class="flex items-center gap-2">
                  <span class="font-medium text-(--el-text-color-primary)">
                    {{ group.title }}
                  </span>
                  <el-tag size="small" type="info" effect="plain">
                    {{ group.code }}
                  </el-tag>
                  <el-tag
                    v-if="group.readonly"
                    size="small"
                    type="warning"
                    effect="plain"
                  >
                    系统只读
                  </el-tag>
                  <el-tag
                    v-else-if="isGroupDirty(group.code)"
                    size="small"
                    type="primary"
                    effect="light"
                  >
                    有未保存修改
                  </el-tag>
                </div>
                <p
                  v-if="group.description"
                  class="text-xs text-(--el-text-color-secondary) mt-1"
                >
                  {{ group.description }}
                </p>
              </div>
              <el-button
                link
                type="primary"
                size="small"
                :icon="useRenderIcon(Refresh)"
                @click="loadSchema"
              >
                重新读取
              </el-button>
            </div>

            <el-form
              v-if="groupFormMap[group.code]"
              label-width="140px"
              label-position="right"
            >
              <el-form-item
                v-for="field in group.fields"
                :key="field.key"
                :label="field.label"
                :required="Boolean(field.required && !field.readonly)"
              >
                <div class="w-full">
                  <el-switch
                    v-if="field.type === 'bool'"
                    v-model="groupFormMap[group.code][field.key]"
                    active-value="1"
                    inactive-value="0"
                    active-text="开启"
                    inactive-text="关闭"
                    inline-prompt
                    :disabled="Boolean(field.readonly || !auth.edit)"
                  />
                  <el-select
                    v-else-if="field.type === 'select'"
                    v-model="groupFormMap[group.code][field.key]"
                    :placeholder="field.placeholder || '请选择'"
                    :disabled="Boolean(field.readonly || !auth.edit)"
                    class="w-60!"
                  >
                    <el-option
                      v-for="opt in field.options ?? []"
                      :key="opt.value"
                      :label="opt.label"
                      :value="opt.value"
                    />
                  </el-select>
                  <el-input
                    v-else-if="field.type === 'textarea'"
                    v-model="groupFormMap[group.code][field.key]"
                    type="textarea"
                    :rows="3"
                    :placeholder="field.placeholder"
                    :disabled="Boolean(field.readonly || !auth.edit)"
                  />
                  <el-input
                    v-else-if="field.type === 'json'"
                    v-model="groupFormMap[group.code][field.key]"
                    type="textarea"
                    :rows="4"
                    class="font-mono"
                    :placeholder="field.placeholder || '请输入合法 JSON'"
                    :disabled="Boolean(field.readonly || !auth.edit)"
                  />
                  <el-input
                    v-else-if="field.type === 'int'"
                    v-model="groupFormMap[group.code][field.key]"
                    :placeholder="field.placeholder || '请输入整数'"
                    :disabled="Boolean(field.readonly || !auth.edit)"
                    class="w-60!"
                  />
                  <el-input
                    v-else
                    v-model="groupFormMap[group.code][field.key]"
                    :placeholder="field.placeholder"
                    :disabled="Boolean(field.readonly || !auth.edit)"
                    clearable
                  />

                  <div
                    class="mt-1 flex items-center justify-between flex-wrap gap-2 text-xs text-(--el-text-color-secondary)"
                  >
                    <span>{{ field.description || "" }}</span>
                    <code
                      class="rounded bg-(--el-fill-color-light) px-1.5 py-0.5 text-[11px] text-(--el-text-color-placeholder)"
                    >
                      {{ "{" + group.code + "." + field.key + "}" }}
                    </code>
                  </div>
                </div>
              </el-form-item>

              <el-form-item v-if="!group.readonly && auth.edit" class="pt-2">
                <el-button
                  type="primary"
                  :loading="schemaSaving"
                  :disabled="!isGroupDirty(group.code)"
                  @click="handleSchemaSave(group)"
                >
                  保存当前分组
                </el-button>
                <el-button
                  :disabled="!isGroupDirty(group.code)"
                  @click="resetGroupForm(group.code)"
                >
                  还原修改
                </el-button>
              </el-form-item>
            </el-form>
          </div>
        </el-tab-pane>

        <!-- 下游业务模块通过 registerSettingTab() 注册的扩展标签页 -->
        <el-tab-pane
          v-for="tab in extTabs"
          :key="tab.id"
          :name="'ext:' + tab.id"
          :label="tab.title"
        >
          <component :is="tab.component" />
        </el-tab-pane>
      </el-tabs>

      <el-empty v-else description="暂无已注册的配置分组，可切换至高级键值列表" />
    </div>

    <!-- 模式 1：高级键值列表视图 -->
    <template v-else>
      <!-- 搜索栏 -->
      <el-form
        :inline="true"
        :model="searchForm"
        class="search-form bg-bg_color w-full pl-8 pt-3 overflow-auto"
        @submit.prevent="onSearch"
      >
        <el-form-item label="分组：" prop="sort">
          <el-input
            v-model="searchForm.sort"
            placeholder="按分组筛选（如 sys / web）"
            clearable
            class="w-50!"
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
          <el-button :icon="useRenderIcon(Refresh)" @click="resetForm">
            重置
          </el-button>
        </el-form-item>
      </el-form>

      <!-- 表格区域 -->
      <PureTableBar title="基础设置（全部键值）" :columns="columns" @refresh="onSearch">
        <template #buttons>
          <el-button
            v-if="auth.add"
            type="primary"
            :icon="useRenderIcon(AddFill)"
            @click="openAddDialog"
          >
            新增
          </el-button>
        </template>

        <template v-slot="{ size, dynamicColumns }">
          <pure-table
            ref="tableRef"
            row-key="config_id"
            border
            showOverflowTooltip
            table-layout="auto"
            :loading="loading"
            :size="size"
            adaptive
            :adaptiveConfig="{ offsetBottom: 20 }"
            :data="dataList"
            :columns="dynamicColumns"
            :row-class-name="rowClassName"
            :header-cell-style="{
              background: 'var(--el-fill-color-light)',
              color: 'var(--el-text-color-primary)'
            }"
          >
            <!-- 变量值：内联编辑 -->
            <template #value="{ row }">
              <template v-if="editingId === row.config_id">
                <div class="flex items-center gap-1">
                  <el-input
                    v-model="editingValue"
                    size="small"
                    class="flex-1"
                    @keyup.enter="confirmEdit(row)"
                    @keyup.esc="cancelEdit"
                  />
                  <el-button
                    type="primary"
                    size="small"
                    link
                    @click="confirmEdit(row)"
                  >
                    确认
                  </el-button>
                  <el-button size="small" link @click="cancelEdit">
                    取消
                  </el-button>
                </div>
              </template>
              <template v-else>
                <span class="mr-1">{{ row.value || "-" }}</span>
                <el-icon
                  v-if="auth.edit && row.sort !== 'sys'"
                  class="cursor-pointer text-primary hover:opacity-70"
                  @click="startEdit(row)"
                >
                  <component :is="useRenderIcon(EditPen)" />
                </el-icon>
              </template>
            </template>

            <!-- 变量名：{sort.key} 格式 -->
            <template #varname="{ row }">
              <el-tag type="info" size="small" effect="plain">
                {{ "{" + row.sort + "." + row.key + "}" }}
              </el-tag>
            </template>

            <!-- 操作列 -->
            <template #operation="{ row }">
              <template v-if="row.sort !== 'sys'">
                <el-popconfirm
                  v-if="auth.del"
                  :title="'确认删除 {' + row.sort + '.' + row.key + '} 吗？'"
                  @confirm="handleDelete(row)"
                >
                  <template #reference>
                    <el-button
                      class="reset-margin"
                      link
                      type="danger"
                      :size="size"
                      :icon="useRenderIcon(Delete)"
                    >
                      删除
                    </el-button>
                  </template>
                </el-popconfirm>
              </template>
              <template v-else>
                <span class="text-(--el-text-color-placeholder) text-xs">
                  系统项
                </span>
              </template>
            </template>
          </pure-table>
        </template>
      </PureTableBar>
    </template>

    <!-- 新增对话框 -->
    <el-dialog
      v-model="addVisible"
      title="新增配置项"
      width="480px"
      draggable
      destroy-on-close
    >
      <el-form :model="addForm" label-width="82px">
        <el-row :gutter="20">
          <el-col :span="12">
            <el-form-item label="分组">
              <el-input
                v-model="addForm.sort"
                placeholder="如 web / app"
                clearable
              />
            </el-form-item>
          </el-col>
          <el-col :span="12">
            <el-form-item label="键">
              <el-input
                v-model="addForm.key"
                placeholder="如 siteName"
                clearable
              />
            </el-form-item>
          </el-col>
          <el-col :span="24">
            <el-form-item label="值">
              <el-input
                v-model="addForm.value"
                placeholder="配置值"
                clearable
              />
            </el-form-item>
          </el-col>
          <el-col :span="24">
            <el-form-item label="备注">
              <el-input
                v-model="addForm.remark"
                placeholder="备注说明（可选）"
                clearable
              />
            </el-form-item>
          </el-col>
        </el-row>
      </el-form>
      <template #footer>
        <el-button @click="addVisible = false">取消</el-button>
        <el-button type="primary" :loading="addSaving" @click="handleAddSave">
          确定
        </el-button>
      </template>
    </el-dialog>
  </div>
</template>

<style lang="scss" scoped>
.search-form {
  :deep(.el-form-item) {
    margin-bottom: 12px;
  }
}

.main-content {
  margin: 12px 24px 0 !important;
}

/* sys 分组行：浅绿背景 */
:deep(.sys-row) {
  --el-table-tr-bg-color: #f0f9eb;

  &:hover > td {
    background-color: #e8f5e1 !important;
  }
}
</style>
