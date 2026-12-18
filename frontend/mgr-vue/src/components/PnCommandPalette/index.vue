<!-- PnCommandPalette：全局 Ctrl+K / Cmd+K 命令与路由快速跳转面板 -->
<script setup lang="ts">
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from "vue";
import { useRouter } from "vue-router";
import { match } from "pinyin-pro";
import { transformI18n } from "@/plugins/i18n";
import { hasOwnContainerTab } from "@/router/utils";
import { usePermissionStoreHook } from "@/store/modules/permission";
import { useUserStoreHook } from "@/store/modules/user";
import { isUserLogin } from "@/utils/auth";
import { useDataThemeChange } from "@/layout/hooks/useDataThemeChange";
import { useTranslationLang } from "@/layout/hooks/useTranslationLang";
import { getRegisteredCommands } from "@/core/registry";
import { useGlobal } from "@pureadmin/utils";
import Search from "~icons/ri/search-line";

defineOptions({
  name: "PnCommandPalette"
});

interface PaletteItem {
  id: string;
  title: string;
  subtitle: string;
  group: string;
  keywords: string;
  run: () => void;
}

const router = useRouter();
const { $storage } = useGlobal<GlobalPropertiesApi>();
const { dataTheme, themeMode, dataThemeChange } = useDataThemeChange();
const { locale, translationCh, translationEn } = useTranslationLang();

const visible = ref(false);
const keyword = ref("");
const activeIdx = ref(0);
const inputRef = ref();

/** 递归提取当前账号所有有权访问的叶子菜单路由（含 Tab 容器下的可见子 Tab 标准路径） */
function collectMenuItems(nodes: any[], trail: string[] = []): PaletteItem[] {
  const out: PaletteItem[] = [];
  for (const node of nodes ?? []) {
    if (node.meta?.showLink === false) continue;
    const label = transformI18n(node.meta?.title || node.name || "");
    const nextTrail = label ? [...trail, label] : trail;
    if (node.children?.length) {
      out.push(...collectMenuItems(node.children, nextTrail));
    } else if (node.meta?.tabChildren?.length) {
      // 混合 Tab 容器自身具备主页面权限时保留容器入口
      if (hasOwnContainerTab(node.meta) && node.path) {
        out.push({
          id: `route:${node.path}`,
          title: label || node.path,
          subtitle: nextTrail.join(" / "),
          group: "页面导航",
          keywords: `${label} ${node.path} ${node.name || ""}`,
          run: () => {
            router.push(node.path).catch(() => {});
          }
        });
      }
      // 展开所有可见子 Tab（如「账号与权限」下的管理员管理/角色管理/部门管理/在线用户），支持 Ctrl+K 直接跳转对应 Tab
      for (const tab of node.meta.tabChildren) {
        const tabLabel = transformI18n(tab.meta?.title || tab.name || "");
        const tabPath = tab.tabPath || tab.path;
        if (!tabPath) continue;
        out.push({
          id: `route:${tabPath}`,
          title: tabLabel || tabPath,
          subtitle: [...nextTrail, tabLabel].filter(Boolean).join(" / "),
          group: "页面导航",
          keywords: `${tabLabel} ${label} ${tabPath} ${tab.name || ""}`,
          run: () => {
            router.push(tabPath).catch(() => {});
          }
        });
      }
    } else if (node.path) {
      out.push({
        id: `route:${node.path}`,
        title: label || node.path,
        subtitle: nextTrail.join(" / "),
        group: "页面导航",
        keywords: `${label} ${node.path} ${node.name || ""}`,
        run: () => {
          router.push(node.path).catch(() => {});
        }
      });
    }
  }
  return out;
}

const allItems = computed<PaletteItem[]>(() => {
  const menus = collectMenuItems(usePermissionStoreHook().wholeMenus);
  const isUser = isUserLogin();
  const profilePath = isUser ? "/sysuser/myprofile" : "/sysauth/profile";

  const builtins: PaletteItem[] = [
    {
      id: "action:home",
      title: "返回工作台",
      subtitle: "跳转到系统概览首页",
      group: "快捷操作",
      keywords: "首页 工作台 home welcome dashboard",
      run: () => router.push("/welcome").catch(() => {})
    },
    {
      id: "action:profile",
      title: "打开个人中心",
      subtitle: "查看资料、修改密码与安全设置",
      group: "快捷操作",
      keywords: "个人中心 密码 安全 profile account",
      run: () => router.push(profilePath).catch(() => {})
    },
    {
      id: "action:theme",
      title: $storage.layout?.darkMode ? "切换为浅色模式" : "切换为深色模式",
      subtitle: "立即切换全局暗黑 / 亮色外观",
      group: "快捷操作",
      keywords: "深色 浅色 暗黑 主题 theme dark light",
      run: () => {
        const nextDark = !$storage.layout?.darkMode;
        dataTheme.value = nextDark;
        themeMode.value = nextDark ? "dark" : "light";
        dataThemeChange(themeMode.value);
      }
    },
    {
      id: "action:locale",
      title: locale.value === "zh" ? "切换语言为 English" : "切换语言为 简体中文",
      subtitle: "切换控制台界面显示语言",
      group: "快捷操作",
      keywords: "语言 中文 英文 language locale i18n",
      run: () => {
        if (locale.value === "zh") translationEn();
        else translationCh();
      }
    },
    {
      id: "action:logout",
      title: "退出登录",
      subtitle: "结束当前会话并返回登录页",
      group: "快捷操作",
      keywords: "退出 登出 注销 logout signout",
      run: () => useUserStoreHook().logOut()
    }
  ];

  const extItems: PaletteItem[] = getRegisteredCommands().map(cmd => ({
    id: `ext:${cmd.id}`,
    title: cmd.title,
    subtitle: cmd.subtitle || "",
    group: cmd.group || "扩展命令",
    keywords: `${cmd.title} ${cmd.subtitle || ""} ${(cmd.keywords || []).join(" ")}`,
    run: () => {
      void cmd.handler();
    }
  }));

  return [...menus, ...builtins, ...extItems];
});

const filteredItems = computed<PaletteItem[]>(() => {
  const q = keyword.value.trim().toLowerCase();
  if (!q) return allItems.value.slice(0, 14);
  return allItems.value
    .filter(item => {
      const hay = item.keywords.toLowerCase();
      if (hay.includes(q)) return true;
      try {
        return Boolean(match(item.title, q));
      } catch {
        return false;
      }
    })
    .slice(0, 20);
});

watch(filteredItems, () => {
  activeIdx.value = 0;
});

function open() {
  visible.value = true;
  keyword.value = "";
  activeIdx.value = 0;
  nextTick(() => inputRef.value?.focus());
}

function close() {
  visible.value = false;
}

function execute(item?: PaletteItem) {
  if (!item) return;
  close();
  item.run();
}

function onGlobalKeydown(e: KeyboardEvent) {
  if ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === "k") {
    e.preventDefault();
    if (visible.value) close();
    else open();
    return;
  }
  if (!visible.value) return;
  if (e.key === "ArrowDown") {
    e.preventDefault();
    if (filteredItems.value.length > 0) {
      activeIdx.value = (activeIdx.value + 1) % filteredItems.value.length;
    }
  } else if (e.key === "ArrowUp") {
    e.preventDefault();
    if (filteredItems.value.length > 0) {
      activeIdx.value =
        (activeIdx.value - 1 + filteredItems.value.length) %
        filteredItems.value.length;
    }
  } else if (e.key === "Enter") {
    e.preventDefault();
    execute(filteredItems.value[activeIdx.value]);
  } else if (e.key === "Escape") {
    e.preventDefault();
    close();
  }
}

onMounted(() => window.addEventListener("keydown", onGlobalKeydown));
onUnmounted(() => window.removeEventListener("keydown", onGlobalKeydown));

defineExpose({ open, close });
</script>

<template>
  <el-dialog
    v-model="visible"
    :show-close="false"
    width="560px"
    top="12vh"
    class="pn-cmd-dialog"
    append-to-body
  >
    <template #header>
      <div class="flex items-center gap-2 pb-1">
        <el-input
          ref="inputRef"
          v-model="keyword"
          clearable
          size="large"
          placeholder="搜索菜单页面或快捷操作（支持中文拼音）..."
        >
          <template #prefix>
            <IconifyIconOffline :icon="Search" />
          </template>
        </el-input>
      </div>
    </template>

    <el-scrollbar max-height="360px">
      <div v-if="filteredItems.length === 0" class="py-10 text-center text-sm text-(--el-text-color-secondary)">
        未找到匹配的页面或命令
      </div>
      <div v-else class="flex flex-col gap-1">
        <div
          v-for="(item, idx) in filteredItems"
          :key="item.id"
          :class="[
            'flex items-center justify-between px-3 py-2.5 rounded-md cursor-pointer transition-colors',
            idx === activeIdx
              ? 'bg-(--el-color-primary-light-9) text-(--el-color-primary)'
              : 'hover:bg-(--el-fill-color-light)'
          ]"
          @mouseenter="activeIdx = idx"
          @click="execute(item)"
        >
          <div class="min-w-0 flex-1">
            <p class="font-medium text-sm truncate">{{ item.title }}</p>
            <p class="text-xs text-(--el-text-color-secondary) truncate">
              {{ item.subtitle }}
            </p>
          </div>
          <el-tag size="small" effect="plain" type="info" class="ml-3 shrink-0">
            {{ item.group }}
          </el-tag>
        </div>
      </div>
    </el-scrollbar>

    <template #footer>
      <div class="flex items-center justify-between text-xs text-(--el-text-color-secondary)">
        <div class="flex items-center gap-3">
          <span><kbd class="pn-kbd">↑</kbd> <kbd class="pn-kbd">↓</kbd> 选择</span>
          <span><kbd class="pn-kbd">Enter</kbd> 执行</span>
          <span><kbd class="pn-kbd">Esc</kbd> 关闭</span>
        </div>
        <span>快捷键 <kbd class="pn-kbd">Ctrl</kbd>+<kbd class="pn-kbd">K</kbd></span>
      </div>
    </template>
  </el-dialog>
</template>

<style lang="scss" scoped>
.pn-kbd {
  display: inline-block;
  padding: 1px 5px;
  font-size: 11px;
  line-height: 1.4;
  border: 1px solid var(--el-border-color);
  border-radius: 4px;
  background: var(--el-fill-color-light);
}
</style>
