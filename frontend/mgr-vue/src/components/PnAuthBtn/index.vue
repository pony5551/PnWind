<!-- PnAuthBtn：按钮级权限守卫与可选二次确认原语（兼容 KeepAlive，支持从 PnCrudPage 注入页面级权限快照或初始化期独立捕获） -->
<script lang="ts">
import type { InjectionKey } from "vue";

/** 页面级按钮权限快照注入键：由 PnCrudPage 在 setup 阶段捕获并提供，避免 KeepAlive 切页后异步渲染的表格行读错当前路由权限 */
export const PN_PAGE_AUTHS_KEY: InjectionKey<readonly string[]> =
  Symbol("pn-page-auths");
</script>

<script setup lang="ts">
import { computed, inject } from "vue";
import { hasAuth } from "@/router/utils";
import { useUserStoreHook } from "@/store/modules/user";

defineOptions({
  name: "PnAuthBtn",
  inheritAttrs: false
});

const props = withDefaults(
  defineProps<{
    /** 权限键（单个或多个满足其一即可），为空时仅判断 superOnly */
    perm?: string | string[];
    /** 是否仅限超级管理员（user_id === "superadmin"）可见 */
    superOnly?: boolean;
    /** 传入提示文案时自动包裹 el-popconfirm 二次确认框 */
    confirm?: string;
    confirmButtonText?: string;
    cancelButtonText?: string;
  }>(),
  {
    superOnly: false,
    confirmButtonText: "确定",
    cancelButtonText: "取消"
  }
);

const emit = defineEmits<{
  (e: "click", evt: MouseEvent): void;
  (e: "confirm"): void;
}>();

// 优先读取父级 PnCrudPage 在页面 setup 阶段固化的按钮权限快照；独立使用时在当前 setup 阶段一次性捕获
const injectedPageAuths = inject(PN_PAGE_AUTHS_KEY, null);
const initialPermAllowed = (() => {
  if (!props.perm) return true;
  if (injectedPageAuths !== null) {
    if (Array.isArray(props.perm)) {
      return props.perm.some(p => injectedPageAuths.includes(p));
    }
    return injectedPageAuths.includes(props.perm);
  }
  if (Array.isArray(props.perm)) {
    return props.perm.some(p => hasAuth(p));
  }
  return hasAuth(props.perm);
})();

const visible = computed(() => {
  if (props.superOnly && useUserStoreHook().userid !== "superadmin") {
    return false;
  }
  return initialPermAllowed;
});
</script>

<template>
  <template v-if="visible">
    <el-popconfirm
      v-if="confirm"
      :title="confirm"
      :confirm-button-text="confirmButtonText"
      :cancel-button-text="cancelButtonText"
      @confirm="emit('confirm')"
    >
      <template #reference>
        <el-button v-bind="$attrs">
          <slot />
        </el-button>
      </template>
    </el-popconfirm>
    <el-button v-else v-bind="$attrs" @click="e => emit('click', e)">
      <slot />
    </el-button>
  </template>
</template>
