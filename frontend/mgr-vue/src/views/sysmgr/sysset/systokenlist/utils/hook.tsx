import dayjs from "dayjs";
import { message } from "@/utils/message";
import { hasAuth } from "@/router/utils";
import type { PaginationProps } from "@pureadmin/table";
import { actTokenList, actTokenDel } from "@/api/sysmgr/sysset/systokenlist";
import { reactive, ref, onMounted, type Ref } from "vue";
import { useSysconfigStoreHook } from "@/store/modules/sysconfig";

/** 起止时间带上时区再发（例如 2026-11-15T00:00:00+08:00）：库里的时间带时区，不带的话后端不收 */
const zoned = (t: string) => (t ? dayjs(t).format() : "");

function startOfDay(d: Date): Date {
  const x = new Date(d);
  x.setHours(0, 0, 0, 0);
  return x;
}
function endOfDay(d: Date): Date {
  const x = new Date(d);
  x.setHours(23, 59, 59, 0);
  return x;
}

export const dateShortcuts = [
  {
    text: "今天",
    value: () => {
      const d = new Date();
      return [startOfDay(d), endOfDay(d)] as [Date, Date];
    }
  },
  {
    text: "昨天",
    value: () => {
      const d = new Date();
      d.setDate(d.getDate() - 1);
      return [startOfDay(d), endOfDay(d)] as [Date, Date];
    }
  },
  {
    text: "近 7 天",
    value: () => {
      const start = new Date();
      start.setDate(start.getDate() - 6);
      return [startOfDay(start), endOfDay(new Date())] as [Date, Date];
    }
  },
  {
    text: "近 30 天",
    value: () => {
      const start = new Date();
      start.setDate(start.getDate() - 29);
      return [startOfDay(start), endOfDay(new Date())] as [Date, Date];
    }
  }
];

export function useTokenList(tableRef?: Ref) {
  const canDel = hasAuth("m_systokenlist:del");
  const form = reactive({
    user_id: "",
    user_type: null as number | null,
    ip: "",
    timeRange: null as [string, string] | null
  });

  const dataList = ref([]);
  const loading = ref(true);
  const selectedNum = ref(0);
  const selectedIds = ref<number[]>([]);

  const pagination = reactive<PaginationProps>({
    total: 0,
    pageSize: useSysconfigStoreHook().pageSize,
    pageSizes: useSysconfigStoreHook().pageSizeOptions,
    currentPage: 1,
    background: true
  });

  const columns: TableColumnList = [
    ...(canDel
      ? [
          {
            type: "selection" as const,
            width: 55,
            reserveSelection: true,
            fixed: "left" as const
          }
        ]
      : []),
    { label: "ID", prop: "id", width: 80 },
    { label: "用户ID", prop: "user_id", minWidth: 120 },
    {
      label: "用户类型",
      prop: "user_type",
      width: 110,
      cellRenderer: ({ row }) => {
        if (row.user_type === 1)
          return (
            <el-tag type="primary" size="small">
              管理员
            </el-tag>
          );
        if (row.user_type === 2)
          return (
            <el-tag type="success" size="small">
              用户
            </el-tag>
          );
        return (
          <el-tag type="info" size="small">
            {row.user_type}
          </el-tag>
        );
      }
    },
    { label: "IP地址", prop: "ip", minWidth: 140 },
    {
      label: "TokenID",
      prop: "token_id",
      minWidth: 280,
      showOverflowTooltip: true
    },
    {
      label: "登录时间",
      prop: "created_at",
      minWidth: 180,
      formatter: ({ created_at }) =>
        created_at ? dayjs(created_at).format("YYYY-MM-DD HH:mm:ss") : "-"
    },
    {
      label: "最后活跃",
      prop: "updated_at",
      minWidth: 180,
      formatter: ({ updated_at }) =>
        updated_at ? dayjs(updated_at).format("YYYY-MM-DD HH:mm:ss") : "-"
    },
    ...(canDel
      ? [
          {
            label: "操作",
            fixed: "right" as const,
            width: 80,
            slot: "operation"
          }
        ]
      : [])
  ];

  async function onSearch() {
    loading.value = true;
    try {
      const [start, end] = form.timeRange ?? ["", ""];
      const res = await actTokenList({
        user_id: form.user_id,
        user_type: form.user_type,
        ip: form.ip,
        starttime: zoned(start),
        endtime: zoned(end),
        pageSize: pagination.pageSize,
        currentPage: pagination.currentPage
      });
      if (res.code === 0) {
        dataList.value = res.data?.list ?? [];
        pagination.total = res.data?.total ?? 0;
      } else {
        message(res.message || "获取在线用户列表失败", { type: "error" });
      }
    } finally {
      loading.value = false;
    }
  }

  function handleSearch() {
    pagination.currentPage = 1;
    onSearch();
  }

  function resetForm(formEl) {
    if (!formEl) return;
    formEl.resetFields();
    form.user_type = null;
    form.timeRange = null;
    pagination.currentPage = 1;
    onSearch();
  }

  function handleSizeChange(val: number) {
    pagination.currentPage = 1;
    pagination.pageSize = val;
    onSearch();
  }

  function handleCurrentChange(val: number) {
    pagination.currentPage = val;
    onSearch();
  }

  function handleSelectionChange(rows: any[]) {
    selectedIds.value = rows.map(r => r.id);
    selectedNum.value = rows.length;
  }

  function onSelectionCancel() {
    selectedNum.value = 0;
    selectedIds.value = [];
    tableRef?.value?.getTableRef()?.clearSelection();
  }

  async function handleDelete(row) {
    const res = await actTokenDel({ ids: [row.id] }).catch(() => null);
    if (res?.code === 0) {
      message("强制下线成功", { type: "success" });
      onSearch();
    } else {
      message(res?.message || "操作失败", { type: "error" });
    }
  }

  async function onBatchDel() {
    if (!selectedIds.value.length) return;
    const res = await actTokenDel({ ids: selectedIds.value }).catch(() => null);
    if (res?.code === 0) {
      message("批量强制下线成功", { type: "success" });
      onSelectionCancel();
      onSearch();
    } else {
      message(res?.message || "操作失败", { type: "error" });
    }
  }

  onMounted(() => onSearch());

  return {
    form,
    loading,
    columns,
    dataList,
    pagination,
    selectedNum,
    dateShortcuts,
    onSearch,
    handleSearch,
    resetForm,
    handleDelete,
    handleSizeChange,
    handleCurrentChange,
    handleSelectionChange,
    onSelectionCancel,
    onBatchDel
  };
}
