<!-- 通用 Tab 页面容器：承载挂载了 menu_type=4（Tab菜单）子项的父级路由，支持纯 Tab 容器与混合容器，按权限渲染并同步标准子路径 /<container>/<slug> -->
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
import { transformI18n } from "@/plugins/i18n";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import { hasOwnContainerTab, rememberTabContainerActive } from "@/router/utils";

defineOptions({
  name: "LayTabPage"
});

interface TabEntry {
  name: string;
  slug: string;
  tabPath: string;
  title: string;
  icon?: string | FunctionalComponent;
  keepAlive: boolean;
  component: Component | null;
}

const route = useRoute();
const router = useRouter();

// 快照当前容器实例绑定的路由元信息，避免在 KeepAlive 缓存期间切往其他 Tab 容器路由时被响应式 route.meta 污染
const containerMeta = route.meta;
const containerPath = (containerMeta?.tabContainerPath as string) || route.path;
const containerName =
  (containerMeta?.tabContainerName as string) ||
  (route.name as string) ||
  containerPath;

// 将路由级异步组件工厂函数包装为 Vue 异步组件并 markRaw，避免 <component :is> 把 () => import(...) 当作函数式组件执行
function resolveTabComponent(comp?: RouteComponent): Component | null {
  if (!comp) return null;
  if (typeof comp === "function") {
    return markRaw(defineAsyncComponent(comp as AsyncComponentLoader));
  }
  return markRaw(comp as Component);
}

// 组装当前角色可见的 Tab 列表：
//   - 混合容器：父节点本身命中业务组件且具备自身按钮权限（或超管）时，将父页面置为首位 Tab（路径仍为 containerPath）；
//   - 纯 Tab 容器或当前角色无父页自身权限时，仅渲染有权限的 tabChildren（各自对应标准子路径 /<container>/<slug>，绝不挂载无权组件）。
const tabs: TabEntry[] = [];
const ownComponent = resolveTabComponent(containerMeta?.ownComponent);
if (ownComponent && hasOwnContainerTab(containerMeta)) {
  tabs.push({
    name: containerName,
    slug: containerName.replace(/^m_/i, ""),
    tabPath: containerPath,
    title: containerMeta?.title || "",
    icon: containerMeta?.icon,
    keepAlive: containerMeta?.keepAlive !== false,
    component: ownComponent
  });
}
for (const child of containerMeta?.tabChildren ?? []) {
  tabs.push({
    name: child.name || child.path,
    slug: child.slug,
    tabPath: child.tabPath,
    title: child.meta?.title || "",
    icon: child.meta?.icon,
    keepAlive: child.meta?.keepAlive !== false,
    component: resolveTabComponent(child.component)
  });
}

// 当前容器实例归属的全部合法路径（容器根路径 + 各可见子 Tab 标准路径），用于隔离 KeepAlive 后台态监听
const ownedPaths = new Set<string>([
  containerPath,
  ...tabs.map(item => item.tabPath).filter(Boolean)
]);

function pickQueryTab(raw: unknown): string {
  if (Array.isArray(raw)) {
    return typeof raw[0] === "string" ? raw[0].trim() : "";
  }
  return typeof raw === "string" ? raw.trim() : "";
}

/** 优先按当前标准路径 /<container>/<slug> 匹配 Tab，其次兼容过渡期 ?tab=<name|slug> 查询参数 */
function resolveTabFromRoute(curPath: string, rawQueryTab: unknown): string {
  const byPath = tabs.find(item => item.tabPath === curPath);
  if (byPath) return byPath.name;
  const requested = pickQueryTab(rawQueryTab);
  if (requested) {
    const byQuery = tabs.find(
      item => item.name === requested || item.slug === requested
    );
    if (byQuery) return byQuery.name;
  }
  return "";
}

const activeTab = ref<string>(
  resolveTabFromRoute(route.path, route.query.tab) || (tabs[0]?.name ?? "")
);
if (activeTab.value) {
  rememberTabContainerActive(containerPath, activeTab.value);
}

// 响应外部直达跳转（如 router.push(tabChild.path) 重定向至 /<container>/<slug>）、浏览器前进/后退或从缓存页切回
watch([() => route.path, () => route.query.tab], ([curPath, raw]) => {
  if (!ownedPaths.has(curPath)) return;
  const matched = resolveTabFromRoute(curPath, raw);
  if (matched) {
    if (matched !== activeTab.value) {
      activeTab.value = matched;
      nextTick(() => {
        window.dispatchEvent(new Event("resize"));
      });
    }
    rememberTabContainerActive(containerPath, matched);
  } else if (!tabs.some(item => item.name === activeTab.value)) {
    activeTab.value = tabs[0]?.name ?? "";
  }
});

function onTabChange(name: TabPaneName) {
  const nextName = String(name);
  const target = tabs.find(item => item.name === nextName);
  if (target) {
    rememberTabContainerActive(containerPath, target.name);
    if (ownedPaths.has(route.path)) {
      const hadLegacyTabQuery = "tab" in route.query;
      if (route.path !== target.tabPath) {
        // 用户手动切换至另一子 Tab：更新地址栏为干净的标准子路径 /<container>/<slug>（不携带上一个页签残留的业务 query）
        router.replace({ path: target.tabPath });
      } else if (hadLegacyTabQuery) {
        // 仅兜底清除残余 ?tab=，保留当前页签自身业务 query
        const nextQuery = { ...route.query };
        delete nextQuery.tab;
        router.replace({ path: target.tabPath, query: nextQuery });
      }
    }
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
      <el-tab-pane v-for="tab in tabs" :key="tab.name" :name="tab.name" lazy>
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
