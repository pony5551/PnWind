<!-- IconSelect：图标选择器，按需动态懒加载 data.ts 图标索引，避免将 3,800+ 行图标表打入首屏/菜单主包 -->
<script lang="ts">
type IconDataMap = Record<string, string[]>;

// 模块级单次懒加载缓存：所有 IconSelect 实例共享同一份索引数据，首次点击弹窗时才异步拉取独立 chunk
let iconDataCache: IconDataMap | null = null;
let iconDataPromise: Promise<IconDataMap> | null = null;

function loadIconData(): Promise<IconDataMap> {
  if (iconDataCache) return Promise.resolve(iconDataCache);
  if (!iconDataPromise) {
    iconDataPromise = import("@/components/ReIcon/data")
      .then(mod => {
        iconDataCache = mod.IconJson as IconDataMap;
        return iconDataCache;
      })
      .catch(err => {
        // 加载失败时清空失败态 Promise，允许下次展开弹窗重试
        iconDataPromise = null;
        throw err;
      });
  }
  return iconDataPromise;
}
</script>

<script setup lang="ts">
import { isAllEmpty } from "@pureadmin/utils";
import { ref, computed, CSSProperties, watch } from "vue";
import Search from "~icons/ri/search-eye-line";

type ParameterCSSProperties = (item?: string) => CSSProperties | undefined;

defineOptions({
  name: "IconSelect"
});

const inputValue = defineModel({ type: String });

const emptyIconList: IconDataMap = {
  "ep:": [],
  "ri:": [],
  "fa-solid:": []
};

const iconList = ref<IconDataMap>(iconDataCache ?? emptyIconList);
const iconLoading = ref(false);
const icon = ref();
const currentActiveType = ref("ep:");
// 每页显示35个图标
const pageSize = ref(35);
const currentPage = ref(1);

// 搜索条件
const filterValue = ref("");

const tabsList = [
  {
    label: "Element Plus",
    name: "ep:"
  },
  {
    label: "Remix Icon",
    name: "ri:"
  },
  {
    label: "Font Awesome 5 Solid",
    name: "fa-solid:"
  }
];

const filteredList = computed(() => {
  const list = iconList.value[currentActiveType.value] ?? [];
  return filterValue.value ? list.filter(i => i.includes(filterValue.value)) : list;
});

const totalPage = computed(() => filteredList.value.length);

const pageList = computed(() =>
  filteredList.value.slice(
    (currentPage.value - 1) * pageSize.value,
    currentPage.value * pageSize.value
  )
);

const iconItemStyle = computed((): ParameterCSSProperties => {
  return item => {
    if (inputValue.value === currentActiveType.value + item) {
      return {
        borderColor: "var(--el-color-primary)",
        color: "var(--el-color-primary)"
      };
    }
  };
});

function setVal() {
  if (!inputValue.value) return;
  const sep = inputValue.value.indexOf(":");
  if (sep === -1) {
    icon.value = inputValue.value;
    return;
  }
  currentActiveType.value = inputValue.value.substring(0, sep + 1);
  icon.value = inputValue.value.substring(sep + 1);
}

async function ensureIconData() {
  if (iconDataCache) {
    iconList.value = iconDataCache;
    return;
  }
  iconLoading.value = true;
  try {
    iconList.value = await loadIconData();
  } catch {
    // 异步 chunk 拉取失败时保持空态，下次打开弹窗可再次重试
  } finally {
    iconLoading.value = false;
  }
}

async function onBeforeEnter() {
  await ensureIconData();
  if (isAllEmpty(icon.value)) return;
  setVal();
  // 寻找当前图标在第几页；未命中内置列表时回退到第 1 页
  const list = iconList.value[currentActiveType.value] ?? [];
  const curIconIndex = list.findIndex(i => i === icon.value);
  currentPage.value =
    curIconIndex >= 0 ? Math.ceil((curIconIndex + 1) / pageSize.value) : 1;
}

function onAfterLeave() {
  filterValue.value = "";
}

function handleClick({ props }) {
  currentPage.value = 1;
  currentActiveType.value = props.name;
}

function onChangeIcon(item) {
  icon.value = item;
  inputValue.value = currentActiveType.value + item;
}

function onCurrentChange(page) {
  currentPage.value = page;
}

function onClear() {
  icon.value = "";
  inputValue.value = "";
}

watch(
  () => inputValue.value,
  val => val && setVal(),
  { immediate: true }
);
watch(
  () => filterValue.value,
  () => (currentPage.value = 1)
);
</script>

<template>
  <div class="selector">
    <el-input v-model="inputValue" disabled>
      <template #append>
        <el-popover
          :width="350"
          trigger="click"
          popper-class="pure-popper"
          :popper-options="{
            placement: 'auto'
          }"
          @before-enter="onBeforeEnter"
          @after-leave="onAfterLeave"
        >
          <template #reference>
            <div class="w-10 h-8 cursor-pointer flex-c">
              <IconifyIconOffline v-if="!icon" :icon="Search" />
              <IconifyIconOnline v-else :icon="inputValue" />
            </div>
          </template>

          <el-input
            v-model="filterValue"
            class="px-2 pt-2"
            placeholder="搜索图标"
            clearable
          />

          <el-tabs v-model="currentActiveType" @tab-click="handleClick">
            <el-tab-pane
              v-for="(pane, index) in tabsList"
              :key="index"
              :label="pane.label"
              :name="pane.name"
            >
              <el-scrollbar v-loading="iconLoading" height="220px">
                <ul class="flex flex-wrap px-2! ml-2!">
                  <li
                    v-for="(item, key) in pageList"
                    :key="key"
                    :title="item"
                    class="icon-item p-2 cursor-pointer mr-2 mt-1 flex-c border border-[#e5e7eb]"
                    :style="iconItemStyle(item)"
                    @click="onChangeIcon(item)"
                  >
                    <IconifyIconOnline
                      :icon="currentActiveType + item"
                      width="20px"
                      height="20px"
                    />
                  </li>
                </ul>
                <el-empty
                  v-show="!iconLoading && pageList.length === 0"
                  :description="`${filterValue} 图标不存在`"
                  :image-size="60"
                />
              </el-scrollbar>
            </el-tab-pane>
          </el-tabs>

          <div
            class="w-full h-9 flex items-center overflow-auto border-t border-[#e5e7eb]"
          >
            <el-pagination
              class="flex-auto ml-2"
              :total="totalPage"
              :current-page="currentPage"
              :page-size="pageSize"
              :pager-count="5"
              layout="pager"
              background
              size="small"
              @current-change="onCurrentChange"
            />
            <el-button
              class="justify-end mx-2!"
              type="danger"
              size="small"
              text
              bg
              @click="onClear"
            >
              清空
            </el-button>
          </div>
        </el-popover>
      </template>
    </el-input>
  </div>
</template>

<style lang="scss" scoped>
.icon-item {
  &:hover {
    color: var(--el-color-primary);
    border-color: var(--el-color-primary);
    transform: scaleX(1.05);
    transition: all 0.4s;
  }
}

:deep(.el-tabs__nav-next) {
  font-size: 15px;
  line-height: 32px;
  box-shadow: -5px 0 5px -6px #ccc;
}

:deep(.el-tabs__nav-prev) {
  font-size: 15px;
  line-height: 32px;
  box-shadow: 5px 0 5px -6px #ccc;
}

:deep(.el-input-group__append) {
  padding: 0;
}

:deep(.el-tabs__item) {
  height: 30px;
  font-size: 12px;
  font-weight: normal;
  line-height: 30px;
}

:deep(.el-tabs__header),
:deep(.el-tabs__nav-wrap) {
  position: static;
  margin: 0;
  box-shadow: 0 2px 5px rgb(0 0 0 / 6%);
}

:deep(.el-tabs__nav-wrap::after) {
  height: 0;
}

:deep(.el-tabs__nav-wrap) {
  padding: 0 24px;
}

:deep(.el-tabs__content) {
  margin-top: 4px;
}
</style>
