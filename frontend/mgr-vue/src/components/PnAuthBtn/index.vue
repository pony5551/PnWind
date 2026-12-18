<!-- PnAuthBtn：按钮级权限守卫与可选二次确认原语（兼容 KeepAlive，初始化期捕获权限状态） -->
<script setup lang="ts">
import { computed } from "vue";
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

// 在 setup 阶段一次性捕获菜单按钮权限，防止 KeepAlive 切页时读取到其他路由的 meta.auths
const initialPermAllowed = (() => {
  if (!props.perm) return true;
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
