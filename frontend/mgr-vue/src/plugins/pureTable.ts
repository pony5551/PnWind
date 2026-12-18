/**
 * PnWind 全局 PureTable 封装插件。
 *
 * 职责与约定：
 * 1. 对外以全局组件名 `PureTable` 注册，完整透传 `@pureadmin/table` 原生 `PureTable`
 *    的表格属性、插槽、事件与实例方法（`getTableRef`、`getTableDoms`、`setAdaptive`、`setHeaderSticky`）。
 * 2. 当传入包含 `currentPage` 与 `pageSize` 的 `pagination` 配置时，由本封装接管分页栏渲染：
 *    - 默认布局顺序：`总数: {total}条,显示: {start}-{end}` -> `< 1 ... 4 5 6 7 8 ... N >` -> `{size}条/页` -> `跳至 [ ] 页`
 *    - 强制关闭 Element Plus 实心背景（`background: false`），配合 `style/element-plus.scss` 中的
 *      `.pn-pagination` 样式呈现白底细框与主题色描边激活态，自动适配亮/暗色与主题色。
 *    - 分页栏固定 `default` 尺寸（32px 高）与紧凑上边距（`margin: 8px 0 0`），避免切换表格密度时
 *      破坏自适应表格的底部留白对齐（配合页面 `offsetBottom: 60` 精确保持 12px 底部灰边）。
 */
import {
  computed,
  defineComponent,
  h,
  ref,
  type App,
  type PropType
} from "vue";
import {
  PureTable as BasePureTable,
  type PaginationProps
} from "@pureadmin/table";
import { ElPagination } from "element-plus";
import { i18n } from "@/plugins/i18n";

const DEFAULT_LAYOUT = "slot, prev, pager, next, sizes, jumper";
const DEFAULT_PAGE_SIZES = [20, 50, 100, 200, 500];

const PnPureTable = defineComponent({
  name: "PureTable",
  inheritAttrs: false,
  props: {
    /** 分页配置（与 `@pureadmin/table` 的 `PaginationProps` 保持兼容） */
    pagination: {
      type: Object as PropType<PaginationProps>,
      default: undefined
    }
  },
  emits: ["page-size-change", "page-current-change"],
  setup(props, { attrs, slots, emit, expose }) {
    const innerRef = ref<any>(null);

    /** 是否启用分页：与 `@pureadmin/table` 原生判定条件一致 */
    const hasPagination = computed(() => {
      const p = props.pagination;
      return Boolean(p && p.currentPage && p.pageSize);
    });

    /** 计算“总数 + 当前页起止区间”文本，支持中英文切换并兜底空表与越界页码 */
    const rangeText = computed(() => {
      const p = props.pagination;
      const total = Math.max(0, Number(p?.total ?? 0));
      const pageSize = Math.max(1, Number(p?.pageSize ?? 20));
      const maxPage = Math.max(1, Math.ceil(total / pageSize));
      const currentPage = Math.min(
        Math.max(1, Number(p?.currentPage ?? 1)),
        maxPage
      );
      const start = total === 0 ? 0 : (currentPage - 1) * pageSize + 1;
      const end = total === 0 ? 0 : Math.min(currentPage * pageSize, total);
      const localeVal =
        typeof i18n.global.locale === "string"
          ? i18n.global.locale
          : i18n.global.locale.value;
      return localeVal === "zh"
        ? `总数: ${total}条,显示: ${start}-${end}`
        : `Total: ${total}, Showing: ${start}-${end}`;
    });

    /** 完整转发 `@pureadmin/table` 实例方法，保证外部 `tableRef` 调用零破坏 */
    expose({
      getTableRef: () => innerRef.value?.getTableRef(),
      getTableDoms: () => innerRef.value?.getTableDoms(),
      setAdaptive: () => innerRef.value?.setAdaptive(),
      setHeaderSticky: (zIndex?: number) =>
        innerRef.value?.setHeaderSticky(zIndex)
    });

    return () => {
      const tableNode = h(
        BasePureTable as any,
        {
          ...attrs,
          ref: innerRef,
          // 由外层统一渲染细边框分页栏，关闭内置分页避免重复渲染
          pagination: undefined
        },
        slots
      );

      if (!hasPagination.value || !props.pagination) {
        return tableNode;
      }

      const p = props.pagination as PaginationProps & {
        class?: unknown;
        small?: boolean;
      };
      const {
        align = "right",
        style: customStyle,
        class: customClass,
        background: _ignoredBackground,
        size: _ignoredSize,
        small: _ignoredSmall,
        layout,
        pageSizes,
        pagerCount,
        ...restPagination
      } = p;

      const justifyContent =
        align === "left"
          ? "flex-start"
          : align === "center"
            ? "center"
            : "flex-end";

      const paginationStyle = Object.assign(
        {
          width: "100%",
          margin: "8px 0 0",
          display: "flex",
          flexWrap: "wrap",
          justifyContent
        },
        customStyle ?? {}
      );

      const paginationNode = h(
        ElPagination,
        {
          ...restPagination,
          class: ["pure-pagination", "pn-pagination", customClass],
          style: paginationStyle,
          background: false,
          size: "default",
          pagerCount: pagerCount ?? 7,
          layout: layout ?? DEFAULT_LAYOUT,
          pageSizes: pageSizes ?? DEFAULT_PAGE_SIZES,
          onSizeChange: (val: number) => {
            if (props.pagination) {
              props.pagination.pageSize = val;
            }
            emit("page-size-change", val);
          },
          onCurrentChange: (val: number) => {
            if (props.pagination) {
              props.pagination.currentPage = val;
            }
            emit("page-current-change", val);
          }
        } as any,
        {
          default: () =>
            h("span", { class: "pn-pagination__total" }, rangeText.value)
        }
      );

      return h("div", { class: "pn-pure-table", style: "width: 100%" }, [
        tableNode,
        paginationNode
      ]);
    };
  }
});

/** 注册全局 `PureTable` 组件，并提供 `@pureadmin/table` 期望的默认 locale 注入 */
export function usePureTable(app: App) {
  app.component(PnPureTable.name!, PnPureTable);
  app.provide("locale", { locale: null, i18n: null, ssr: false });
}
