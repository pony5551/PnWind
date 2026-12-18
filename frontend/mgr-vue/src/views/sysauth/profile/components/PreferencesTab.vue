<!-- 管理员个人中心-偏好设置：接入真实本地持久化配置（外观模式、语言、标签页与辅助模式） -->
<script setup lang="ts">
import { computed, reactive, watch } from "vue";
import { emitter } from "@/utils/mitt";
import { message } from "@/utils/message";
import { useGlobal, deviceDetection } from "@pureadmin/utils";
import { useDataThemeChange } from "@/layout/hooks/useDataThemeChange";
import { useTranslationLang } from "@/layout/hooks/useTranslationLang";
import { useMultiTagsStoreHook } from "@/store/modules/multiTags";

defineOptions({
  name: "AdminPreferencesTab"
});

const { $storage } = useGlobal<GlobalPropertiesApi>();
const { dataTheme, themeMode, toggleClass, dataThemeChange } =
  useDataThemeChange();
const { locale, translationCh, translationEn } = useTranslationLang();

const currentThemeMode = computed({
  get: () => {
    const mode = $storage.layout?.themeMode;
    if (mode === "system") return "system";
    return $storage.layout?.darkMode ? "dark" : "light";
  },
  set: (val: "light" | "dark" | "system") => {
    if (val === "dark") {
      dataTheme.value = true;
    } else if (val === "system") {
      dataTheme.value = window.matchMedia(
        "(prefers-color-scheme: dark)"
      ).matches;
    } else {
      dataTheme.value = false;
    }
    themeMode.value = val;
    dataThemeChange(val);
    message("外观模式已更新", { type: "success" });
  }
});

const currentLocale = computed({
  get: () => locale.value || "zh",
  set: (val: "zh" | "en") => {
    if (val === "en") {
      translationEn();
    } else {
      translationCh();
    }
    message("界面语言已切换", { type: "success" });
  }
});

const prefs = reactive({
  hideTabs: Boolean($storage.configure?.hideTabs),
  multiTagsCache: Boolean($storage.configure?.multiTagsCache),
  weak: Boolean($storage.configure?.weak)
});

watch(
  () => $storage.configure,
  cfg => {
    if (!cfg) return;
    prefs.hideTabs = Boolean(cfg.hideTabs);
    prefs.multiTagsCache = Boolean(cfg.multiTagsCache);
    prefs.weak = Boolean(cfg.weak);
  },
  { deep: true }
);

function saveConfigure<T>(key: string, val: T) {
  const cfg = $storage.configure;
  cfg[key] = val;
  $storage.configure = cfg;
}

function onHideTabsChange(val: boolean) {
  saveConfigure("hideTabs", val);
  emitter.emit("tagViewsChange", val as unknown as string);
  message(val ? "已隐藏多标签页" : "已显示多标签页", { type: "success" });
}

function onMultiTagsCacheChange(val: boolean) {
  saveConfigure("multiTagsCache", val);
  useMultiTagsStoreHook().multiTagsCacheChange(val);
  message(val ? "已开启标签页持久化" : "已关闭标签页持久化", {
    type: "success"
  });
}

function onWeakChange(val: boolean) {
  const htmlEl = document.querySelector("html");
  toggleClass(val, "html-weakness", htmlEl);
  saveConfigure("weak", val);
  message(val ? "已开启色弱辅助模式" : "已关闭色弱辅助模式", {
    type: "success"
  });
}
</script>

<template>
  <div
    :class="['pt-2 min-w-45', deviceDetection() ? 'max-w-full' : 'max-w-[70%]']"
  >
    <div class="flex items-center justify-between gap-4">
      <div class="flex-1">
        <p class="font-medium">外观模式</p>
        <el-text type="info" size="small">
          切换浅色、深色或跟随操作系统外观，立即生效并保存在本机
        </el-text>
      </div>
      <el-radio-group v-model="currentThemeMode" size="small">
        <el-radio-button value="light">浅色</el-radio-button>
        <el-radio-button value="dark">深色</el-radio-button>
        <el-radio-button value="system">跟随系统</el-radio-button>
      </el-radio-group>
    </div>
    <el-divider />

    <div class="flex items-center justify-between gap-4">
      <div class="flex-1">
        <p class="font-medium">界面语言</p>
        <el-text type="info" size="small">
          切换管理控制台界面显示语言，保存在本机浏览器
        </el-text>
      </div>
      <el-radio-group v-model="currentLocale" size="small">
        <el-radio-button value="zh">简体中文</el-radio-button>
        <el-radio-button value="en">English</el-radio-button>
      </el-radio-group>
    </div>
    <el-divider />

    <div class="flex items-center justify-between gap-4">
      <div class="flex-1">
        <p class="font-medium">隐藏多标签页</p>
        <el-text type="info" size="small">
          关闭顶部多页签栏，仅保留当前视图，提供更简洁的工作区
        </el-text>
      </div>
      <el-switch
        v-model="prefs.hideTabs"
        inline-prompt
        active-text="开"
        inactive-text="关"
        @change="val => onHideTabsChange(Boolean(val))"
      />
    </div>
    <el-divider />

    <div class="flex items-center justify-between gap-4">
      <div class="flex-1">
        <p class="font-medium">标签页持久化</p>
        <el-text type="info" size="small">
          刷新页面后保留已打开的多标签页列表
        </el-text>
      </div>
      <el-switch
        v-model="prefs.multiTagsCache"
        inline-prompt
        active-text="开"
        inactive-text="关"
        @change="val => onMultiTagsCacheChange(Boolean(val))"
      />
    </div>
    <el-divider />

    <div class="flex items-center justify-between gap-4">
      <div class="flex-1">
        <p class="font-medium">色弱辅助模式</p>
        <el-text type="info" size="small">
          调整界面配色滤镜以提升色觉障碍用户的辨识度
        </el-text>
      </div>
      <el-switch
        v-model="prefs.weak"
        inline-prompt
        active-text="开"
        inactive-text="关"
        @change="val => onWeakChange(Boolean(val))"
      />
    </div>
    <el-divider />
  </div>
</template>

<style lang="scss" scoped>
.el-divider--horizontal {
  border-top: 0.1px var(--el-border-color) var(--el-border-style);
}
</style>
