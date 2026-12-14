<!-- 通用 Tab 页面容器：承载挂载了 menu_type=4（Tab菜单）子项的父级路由，支持纯 Tab 容器与混合容器，按权限渲染并同步 ?tab= 查询参数 -->
<script setup lang="ts">
import {
  type AsyncComponentLoader,
  type Component,
  type FunctionalComponent,
  defineAsyncComponent,
  markRaw,
  nextTick,
  ref,
  toRaw,
  watch
} from "vue";
import { type RouteComponent, useRoute, useRouter } from "vue-router";
import type { TabPaneName } from "element-plus";
import { isUserLogin } from "@/utils/auth";
import { transformI18n } from "@/plugins/i18n";
import { useUserStoreHook } from "@/store/modules/user";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";

defineOptions({
  name: "LayTabPage"
});

interface TabEntry {
  name: string;
  title: string;
  icon?: string | FunctionalComponent;
  keepAlive: boolean;
  component: Component | null;
}

const route = useRoute();
const router = useRouter();

// 快照当前容器实例绑定的路由元信息，避免在 KeepAlive 缓存期间切往其他 Tab 容器路由时被响应式 route.meta 污染
const containerPath = route.path;
const containerName = (route.name as string) || containerPath;
const containerMeta = route.meta;

// 将路由级异步组件工厂函数包装为 Vue 异步组件并 markRaw，避免 <component :is> 把 () => import(...) 当作函数式组件执行
function resolveTabComponent(comp?: RouteComponent): Component | null {
  if (!comp) return null;
  if (typeof comp === "function") {
    return markRaw(defineAsyncComponent(comp as AsyncComponentLoader));
  }
  return markRaw(comp as Component);
}

// 超级管理员判定与后端 token.IsSuperAdmin() 对齐：仅管理员通道（usertype != 2）且 userid === "superadmin"
const isSuperAdmin =
  useUserStoreHook().userid === "superadmin" && !isUserLogin();

// 组装当前角色可见的 Tab 列表：
//   - 混合容器：父节点本身命中业务组件且具备自身按钮权限（或超管）时，将父页面置为首位 Tab；
//   - 纯 Tab 容器或当前角色无父页自身权限时，仅渲染有权限的 tabChildren（绝不挂载无权组件）。
const tabs: TabEntry[] = [];
const ownComponent = resolveTabComponent(containerMeta?.ownComponent);
const ownAuths = Array.isArray(containerMeta?.ownAuths)
  ? containerMeta.ownAuths
  : [];
if (ownComponent && (ownAuths.length > 0 || isSuperAdmin)) {
  tabs.push({
    name: containerName,
    title: containerMeta?.title || "",
    icon: containerMeta?.icon,
    keepAlive: containerMeta?.keepAlive !== false,
    component: ownComponent
  });
}
for (const child of containerMeta?.tabChildren ?? []) {
  tabs.push({
    name: child.name || child.path,
    title: child.meta?.title || "",
    icon: child.meta?.icon,
    keepAlive: child.meta?.keepAlive !== false,
    component: resolveTabComponent(child.component)
  });
}

function pickQueryTab(raw: unknown): string {
  if (Array.isArray(raw)) {
    return typeof raw[0] === "string" ? raw[0] : "";
  }
  return typeof raw === "string" ? raw : "";
}

function findValidTab(requested: string): string {
  if (requested && tabs.some(item => item.name === requested)) {
    return requested;
  }
  return tabs[0]?.name ?? "";
}

const activeTab = ref<string>(findValidTab(pickQueryTab(route.query.tab)));

// 响应外部直达跳转（如 router.push(tabChild.path) 重定向至 ?tab=<name>）或从缓存页切回
watch(
  [() => route.path, () => route.query.tab],
  ([curPath, raw]) => {
    if (curPath !== containerPath) return;
    const requested = pickQueryTab(raw);
    if (requested) {
      const next = findValidTab(requested);
      if (next && next !== activeTab.value) {
        activeTab.value = next;
      }
    } else if (!tabs.some(item => item.name === activeTab.value)) {
      activeTab.value = tabs[0]?.name ?? "";
    }
  }
);

function onTabChange(name: TabPaneName) {
  const nextName = String(name);
  if (
    route.path === containerPath &&
    pickQueryTab(route.query.tab) !== nextName
  ) {
    // 保留其余 query 参数（如 user_id、status、addDevId），确保子页面消费不受影响
    router.replace({
      path: route.path,
      query: {
        ...route.query,
        tab: nextName
      }
    });
  }
  // 通知隐藏期间可能发生视口尺寸变化的子页自适应表格重算高度
  nextTick(() => {
    window.dispatchEvent(new Event("resize"));
  });
}
</script>

<template>
  <div class="pn-tab-page">
    <!-- 单 Tab 退化展示：受限角色仅可见 1 个 Tab 时直接渲染对应业务组件，不渲染多余切换栏 -->
    <template v-if="tabs.length === 1">
      <component :is="tabs[0].component" v-if="tabs[0].component" />
    </template>
    <el-tabs
      v-else-if="tabs.length > 1"
      v-model="activeTab"
      class="pn-tab-page__tabs"
      @tab-change="onTabChange"
    >
      <el-tab-pane
        v-for="tab in tabs"
        :key="tab.name"
        :name="tab.name"
        lazy
      >
        <template #label>
          <span class="inline-flex items-center gap-1.5">
            <component
              :is="useRenderIcon(toRaw(tab.icon))"
              v-if="tab.icon"
              class="text-sm"
            />
            <span>{{ transformI18n(tab.title) }}</span>
          </span>
        </template>
        <component
          :is="tab.component"
          v-if="tab.component && (tab.keepAlive || activeTab === tab.name)"
        />
      </el-tab-pane>
    </el-tabs>
  </div>
</template>

<style lang="scss" scoped>
.pn-tab-page__tabs {
  :deep(> .el-tabs__header) {
    padding: 0 20px;
    margin-bottom: 10px;
    background-color: var(--el-bg-color);
    border-radius: 4px;
  }

  :deep(> .el-tabs__header .el-tabs__nav-wrap::after) {
    height: 1px;
  }

  :deep(> .el-tabs__content) {
    overflow: visible;
  }
}
</style>
