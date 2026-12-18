<!-- PnFilterBar：统一检索栏原语（支持回车提交、重置、可选 URL Query 双向同步） -->
<script setup lang="ts">
import { onMounted, ref } from "vue";
import { useRoute, useRouter } from "vue-router";
import type { FormInstance } from "element-plus";
import { useRenderIcon } from "@/components/ReIcon/src/hooks";
import Refresh from "~icons/ep/refresh";

defineOptions({
  name: "PnFilterBar"
});

const props = withDefaults(
  defineProps<{
    model: Record<string, any>;
    loading?: boolean;
    /** 是否将筛选条件双向同步到 URL Query（刷新页面或分享链接自动保留筛选态） */
    syncQuery?: boolean;
    /** 指定参与 URL Query 同步的字段白名单；省略时同步 model 的全部字符串/数字键 */
    queryKeys?: string[];
  }>(),
  {
    loading: false,
    syncQuery: false
  }
);

const emit = defineEmits<{
  (e: "search"): void;
  (e: "reset"): void;
}>();

const route = useRoute();
const router = useRouter();
const formRef = ref<FormInstance>();

function syncKeys(): string[] {
  return props.queryKeys?.length ? props.queryKeys : Object.keys(props.model);
}

function writeQuery() {
  if (!props.syncQuery) return;
  const nextQuery: Record<string, any> = { ...route.query };
  for (const k of syncKeys()) {
    const val = props.model[k];
    if (val === undefined || val === null || val === "") {
      delete nextQuery[k];
    } else if (typeof val === "string" || typeof val === "number") {
      nextQuery[k] = String(val);
    }
  }
  router.replace({ query: nextQuery }).catch(() => {});
}

function restoreFromQuery() {
  if (!props.syncQuery) return;
  let restored = false;
  for (const k of syncKeys()) {
    const qv = route.query[k];
    if (typeof qv === "string" && qv !== "") {
      const cur = props.model[k];
      props.model[k] = typeof cur === "number" ? Number(qv) : qv;
      restored = true;
    }
  }
  if (restored) {
    emit("search");
  }
}

function onSubmit() {
  writeQuery();
  emit("search");
}

function onReset() {
  formRef.value?.resetFields();
  writeQuery();
  emit("reset");
}

onMounted(restoreFromQuery);

defineExpose({
  formRef,
  reset: onReset
});
</script>

<template>
  <el-form
    ref="formRef"
    :inline="true"
    :model="model"
    class="pn-filter-bar search-form bg-bg_color w-full pl-8 pt-3 overflow-auto"
    @submit.prevent="onSubmit"
  >
    <slot />
    <el-form-item>
      <el-button
        type="primary"
        native-type="submit"
        :icon="useRenderIcon('ri/search-line')"
        :loading="loading"
      >
        搜索
      </el-button>
      <el-button :icon="useRenderIcon(Refresh)" @click="onReset">
        重置
      </el-button>
      <slot name="actions" />
    </el-form-item>
  </el-form>
</template>

<style lang="scss" scoped>
.pn-filter-bar {
  :deep(.el-form-item) {
    margin-bottom: 12px;
  }
}
</style>
