<script setup lang="ts">
import { ref, computed, watch } from "vue";
import ReCol from "@/components/ReCol";
import { formRules } from "./utils/rule";
import { FormProps } from "./utils/types";
import { transformI18n } from "@/plugins/i18n";
import { IconSelect } from "@/components/ReIcon";
import Segmented from "@/components/ReSegmented";
import ReAnimateSelector from "@/components/ReAnimateSelector";
import {
  menuClassOptions,
  menuTypeOptions,
  showLinkOptions,
  fixedTagOptions,
  keepAliveOptions,
  hiddenTagOptions,
  showParentOptions,
  frameLoadingOptions,
  logedOptions
} from "./utils/enums";

const props = withDefaults(defineProps<FormProps>(), {
  formInline: () => ({
    id: 0,
    menuClass: 0,
    menuType: 0,
    higherMenuOptions: [],
    parentId: 0,
    title: "",
    name: "",
    path: "",
    component: "",
    rank: 99,
    redirect: "",
    icon: "",
    extraIcon: "",
    enterTransition: "",
    leaveTransition: "",
    activePath: "",
    auths: "",
    frameSrc: "",
    frameLoading: true,
    keepAlive: true,
    hiddenTag: false,
    fixedTag: false,
    showLink: true,
    showParent: false,
    loged: false
  })
});

const ruleFormRef = ref();
const newFormInline = ref(props.formInline);
const advancedCollapse = ref<string[]>([]);

/** 检测是否修改过高级设置，便于在折叠标题上给出“已自定义”提示 */
const hasAdvancedCustom = computed(() => {
  const f = newFormInline.value;
  return Boolean(
    f.component ||
      f.redirect ||
      f.extraIcon ||
      f.enterTransition ||
      f.leaveTransition ||
      f.activePath ||
      !f.showLink ||
      f.showParent ||
      !f.keepAlive ||
      f.hiddenTag ||
      f.fixedTag
  );
});

/** 在上级菜单的下拉（树）里按 id 找那一项 */
function findMenu(list, id) {
  for (const item of list ?? []) {
    if (item.id === id) return item;
    const found = findMenu(item.children, id);
    if (found) return found;
  }
  return undefined;
}

/** 选了上级菜单时，上级所在的菜单分组；没选上级是 undefined */
const parentClass = computed<number | undefined>(() => {
  const pid = newFormInline.value.parentId;
  if (!pid) return undefined;
  return findMenu(newFormInline.value.higherMenuOptions, pid)?.menuClass;
});

// 有上级菜单的跟着上级的分组走（后端也以上级的为准），这里一并改过来，显示的和提交的一致
watch(
  parentClass,
  cls => {
    if (cls === 0 || cls === 1) newFormInline.value.menuClass = cls;
  },
  { immediate: true }
);

function getRef() {
  return ruleFormRef.value;
}

defineExpose({ getRef });
</script>

<template>
  <el-form
    ref="ruleFormRef"
    :model="newFormInline"
    :rules="formRules"
    label-width="82px"
  >
    <!-- 核心必填与高频字段 -->
    <el-row :gutter="30">
      <re-col v-show="false">
        <el-form-item label="id" prop="id">
          <el-input v-model="newFormInline.id" />
        </el-form-item>
      </re-col>

      <re-col>
        <!-- 菜单分组：选了上级菜单时置灰，显示上级所在的那一组 -->
        <el-form-item label="菜单分组">
          <Segmented
            v-model="newFormInline.menuClass"
            :options="menuClassOptions"
            :disabled="!!newFormInline.parentId"
          />
        </el-form-item>
      </re-col>

      <re-col>
        <el-form-item label="菜单类型">
          <Segmented
            :modelValue="
              Math.max(
                0,
                menuTypeOptions.findIndex(
                  o => o.value === newFormInline.menuType
                )
              )
            "
            :options="menuTypeOptions"
            @change="
              ({ option: { value } }) => {
                newFormInline.menuType = value;
              }
            "
          />
        </el-form-item>
      </re-col>

      <re-col>
        <el-form-item label="上级菜单">
          <el-cascader
            v-model="newFormInline.parentId"
            class="w-full"
            :options="newFormInline.higherMenuOptions"
            :props="{
              value: 'id',
              label: 'title',
              emitPath: false,
              checkStrictly: true
            }"
            clearable
            filterable
            :placeholder="
              newFormInline.menuType === 4
                ? 'Tab菜单须选择上级普通菜单'
                : '请选择上级菜单'
            "
            @change="
              val => {
                if (!val) newFormInline.parentId = 0;
              }
            "
          >
            <template #default="{ node, data }">
              <span>{{ transformI18n(data.title) }}</span>
              <span v-if="!node.isLeaf"> ({{ data.children.length }}) </span>
            </template>
          </el-cascader>
        </el-form-item>
      </re-col>

      <re-col :value="12" :xs="24" :sm="24">
        <el-form-item label="菜单名称" prop="title">
          <el-input
            v-model="newFormInline.title"
            clearable
            placeholder="请输入菜单名称"
          />
        </el-form-item>
      </re-col>
      <re-col v-if="newFormInline.menuType !== 3" :value="12" :xs="24" :sm="24">
        <el-form-item label="路由名称" prop="name">
          <el-input
            v-model="newFormInline.name"
            clearable
            placeholder="须与页面 defineOptions.name 一致（如 m_sysdept）"
          />
        </el-form-item>
      </re-col>

      <re-col v-if="newFormInline.menuType !== 3" :value="12" :xs="24" :sm="24">
        <el-form-item label="路由路径" prop="path">
          <el-input
            v-model="newFormInline.path"
            clearable
            placeholder="如 /sysmgr/sysset/sysdept/index"
          />
        </el-form-item>
      </re-col>

      <re-col :value="12" :xs="24" :sm="24">
        <el-form-item label="菜单排序">
          <el-input-number
            v-model="newFormInline.rank"
            class="w-full!"
            :min="1"
            :max="9999"
            controls-position="right"
          />
        </el-form-item>
      </re-col>

      <re-col
        v-show="newFormInline.menuType !== 3"
        :value="12"
        :xs="24"
        :sm="24"
      >
        <el-form-item label="菜单图标">
          <IconSelect v-model="newFormInline.icon" class="w-full" />
        </el-form-item>
      </re-col>

      <re-col v-if="newFormInline.menuType === 3" :value="12" :xs="24" :sm="24">
        <el-form-item label="权限标识" prop="auths">
          <el-input
            v-model="newFormInline.auths"
            clearable
            placeholder="格式：m_<页面>:<act>（如 m_sysdept:add）"
          />
        </el-form-item>
      </re-col>
      <re-col v-if="newFormInline.menuType === 3" :value="12" :xs="24" :sm="24">
        <el-form-item label="记录日志">
          <Segmented
            :modelValue="newFormInline.loged ? 0 : 1"
            :options="logedOptions"
            @change="
              ({ option: { value } }) => {
                newFormInline.loged = value;
              }
            "
          />
        </el-form-item>
      </re-col>

      <re-col
        v-show="newFormInline.menuType === 1"
        :value="12"
        :xs="24"
        :sm="24"
      >
        <el-form-item label="链接地址">
          <el-input
            v-model="newFormInline.frameSrc"
            clearable
            placeholder="请输入 iframe 链接地址"
          />
        </el-form-item>
      </re-col>
    </el-row>

    <!-- 渐进式折叠：低频高级路由与标签页显示设置（按钮类型无需展示） -->
    <el-collapse
      v-if="newFormInline.menuType !== 3"
      v-model="advancedCollapse"
      class="mt-2"
    >
      <el-collapse-item name="advanced">
        <template #title>
          <span class="text-sm font-medium">高级路由与显示设置（可选）</span>
          <el-tag
            v-if="hasAdvancedCustom"
            size="small"
            type="info"
            effect="plain"
            class="ml-2"
          >
            已自定义
          </el-tag>
        </template>
        <el-row :gutter="30" class="pt-3">
          <re-col
            v-show="
              newFormInline.menuType === 0 || newFormInline.menuType === 4
            "
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="组件路径">
              <el-input
                v-model="newFormInline.component"
                clearable
                placeholder="默认按路由路径自动匹配"
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="
              newFormInline.menuType === 0 || newFormInline.menuType === 4
            "
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="路由重定向">
              <el-input
                v-model="newFormInline.redirect"
                clearable
                placeholder="请输入默认跳转地址"
              />
            </el-form-item>
          </re-col>
          <re-col :value="12" :xs="24" :sm="24">
            <el-form-item label="右侧图标">
              <el-input
                v-model="newFormInline.extraIcon"
                clearable
                placeholder="菜单名称右侧的额外图标"
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="
              newFormInline.menuType === 0 || newFormInline.menuType === 4
            "
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="菜单激活">
              <el-input
                v-model="newFormInline.activePath"
                clearable
                placeholder="请输入需要激活的菜单"
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="newFormInline.menuType < 2"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="进场动画">
              <ReAnimateSelector
                v-model="newFormInline.enterTransition"
                placeholder="请选择页面进场加载动画"
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="newFormInline.menuType < 2"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="离场动画">
              <ReAnimateSelector
                v-model="newFormInline.leaveTransition"
                placeholder="请选择页面离场加载动画"
              />
            </el-form-item>
          </re-col>
          <re-col
            v-if="newFormInline.menuType === 1"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="加载动画">
              <Segmented
                :modelValue="newFormInline.frameLoading ? 0 : 1"
                :options="frameLoadingOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.frameLoading = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
          <re-col :value="12" :xs="24" :sm="24">
            <el-form-item label="菜单">
              <Segmented
                :modelValue="newFormInline.showLink ? 0 : 1"
                :options="showLinkOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.showLink = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="newFormInline.menuType !== 4"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="父级菜单">
              <Segmented
                :modelValue="newFormInline.showParent ? 0 : 1"
                :options="showParentOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.showParent = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="
              newFormInline.menuType < 2 || newFormInline.menuType === 4
            "
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="缓存页面">
              <Segmented
                :modelValue="newFormInline.keepAlive ? 0 : 1"
                :options="keepAliveOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.keepAlive = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="newFormInline.menuType < 2"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="标签页">
              <Segmented
                :modelValue="newFormInline.hiddenTag ? 1 : 0"
                :options="hiddenTagOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.hiddenTag = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
          <re-col
            v-show="newFormInline.menuType < 2"
            :value="12"
            :xs="24"
            :sm="24"
          >
            <el-form-item label="固定标签页">
              <Segmented
                :modelValue="newFormInline.fixedTag ? 0 : 1"
                :options="fixedTagOptions"
                @change="
                  ({ option: { value } }) => {
                    newFormInline.fixedTag = value;
                  }
                "
              />
            </el-form-item>
          </re-col>
        </el-row>
      </el-collapse-item>
    </el-collapse>
  </el-form>
</template>
