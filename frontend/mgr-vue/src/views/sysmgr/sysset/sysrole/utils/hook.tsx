import dayjs from "dayjs";
import editForm from "../form.vue";
import { handleTree } from "@/utils/tree";
import { message } from "@/utils/message";
import { ElMessageBox } from "element-plus";
import { hasAuth } from "@/router/utils";
import { usePublicHooks } from "../../hooks";
import { transformI18n } from "@/plugins/i18n";
import { addDialog } from "@/components/ReDialog";
import type { FormItemProps } from "../utils/types";
import { getKeyList, deviceDetection, cloneDeep } from "@pureadmin/utils";
import { actRoleMenuList } from "@/api/sysmgr/sysset/sysmenus";
import {
  actRoleList,
  actRoleAdd,
  actRoleEdit,
  actRoleDel,
  actMenuSetGet,
  actMenuSetSave
} from "@/api/sysmgr/sysset/sysrole";
import { useUserStoreHook } from "@/store/modules/user";
import {
  type Ref,
  computed,
  reactive,
  ref,
  onMounted,
  h,
  watch,
  nextTick
} from "vue";

export function useRole(treeRef: Ref) {
  const form = reactive({
    name: "",
    code: "",
    status: ""
  });
  const curRow = ref();
  const formRef = ref();
  const dataList = ref([]);
  const treeIds = ref([]);
  const treeData = ref([]);
  /** 权限面板列的是哪一组菜单：0 管理（管理员用的管理菜单），1 用户（用户登录后用的用户菜单）。一次只列一组 */
  const menuClass = ref(0);
  /** 当前角色只能配哪一组（另一组的切换按钮灰掉）：管理角色 0，用户角色 1；认不出是哪一种的两组都能配，是 null */
  const lockedClass = ref<number | null>(null);
  /** 面板上现在列着的是哪一组（树的数据只在 showClass 里换） */
  let shownClass = -1;
  /** 两组菜单（树形），面板按 menuClass 从里面取一组 */
  let allMenus = [];
  /** 当前角色的权限键，两组的都在：面板上没列出来的那一组靠它留着，保存时一起交上去 */
  let roleKeys: string[] = [];
  const isShow = ref(false);
  const loading = ref(true);
  const isLinkage = ref(true);
  const treeSearchValue = ref();
  const switchLoadMap = ref({});
  const isExpandAll = ref(false);
  const isSelectAll = ref(false);
  /** 当前展示分组中已勾选的叶子权限数量与总叶子权限数量 */
  const checkedPermCount = ref(0);
  const totalPermCount = ref(0);
  const { switchStyle } = usePublicHooks();
  const canEdit = hasAuth("m_sysrole:edit");
  const isSuperAdmin = computed(
    () => useUserStoreHook().userid === "superadmin"
  );
  const treeProps = {
    value: "name",
    label: "title",
    children: "children"
  };

  const columns: TableColumnList = [
    {
      label: "角色名称",
      prop: "name",
      width: 200,
      align: "left"
    },
    {
      label: "角色标识",
      prop: "code",
      width: 180,
      align: "left"
    },
    {
      label: "排序",
      prop: "sort",
      width: 70,
      align: "left"
    },
    {
      label: "状态",
      cellRenderer: scope => (
        <el-switch
          size={scope.props.size === "small" ? "small" : "default"}
          loading={switchLoadMap.value[scope.index]?.loading}
          disabled={!canEdit}
          v-model={scope.row.status}
          active-value={1}
          inactive-value={0}
          active-text="已启用"
          inactive-text="已停用"
          inline-prompt
          style={switchStyle.value}
          onChange={() => onChange(scope as any)}
        />
      ),
      minWidth: 90,
      width: 90
    },
    {
      label: "备注",
      prop: "remark",
      minWidth: 160
    },
    {
      label: "创建时间",
      prop: "created_at",
      minWidth: 160,
      width: 190,
      formatter: ({ created_at }) =>
        dayjs(created_at).format("YYYY-MM-DD HH:mm:ss")
    },
    {
      label: "操作",
      fixed: "right",
      width: 210,
      slot: "operation"
    }
  ];

  function onChange({ row, index }) {
    ElMessageBox.confirm(
      `确认要<strong>${
        row.status === 0 ? "停用" : "启用"
      }</strong><strong style='color:var(--el-color-primary)'>${
        row.name
      }</strong>吗?`,
      "系统提示",
      {
        confirmButtonText: "确定",
        cancelButtonText: "取消",
        type: "warning",
        dangerouslyUseHTMLString: true,
        draggable: true
      }
    )
      .then(() => {
        switchLoadMap.value[index] = Object.assign(
          {},
          switchLoadMap.value[index],
          { loading: true }
        );
        actRoleEdit({
          id: row.id,
          parent_id: row.parent_id ?? 0,
          name: row.name,
          code: row.code,
          sort: row.sort,
          status: row.status,
          remark: row.remark ?? ""
        }).then(res => {
          switchLoadMap.value[index] = Object.assign(
            {},
            switchLoadMap.value[index],
            { loading: false }
          );
          if (res.code === 0) {
            message(`已${row.status === 0 ? "停用" : "启用"}${row.name}`, {
              type: "success"
            });
          } else {
            message(res.message || "操作失败", { type: "error" });
            row.status === 0 ? (row.status = 1) : (row.status = 0);
          }
        });
      })
      .catch(() => {
        row.status === 0 ? (row.status = 1) : (row.status = 0);
      });
  }

  async function handleDelete(row) {
    const res = await actRoleDel({ ids: [row.id] }).catch(() => null);
    if (res?.code === 0) {
      message(res.message || `已删除角色 ${row.name}`, { type: "success" });
      if (curRow.value?.id === row.id) {
        curRow.value = null;
        isShow.value = false;
        lockedClass.value = null;
      }
      onSearch();
    } else {
      message(res?.message || "删除角色失败", { type: "error" });
    }
  }

  async function onSearch() {
    loading.value = true;
    const res = await actRoleList({ ...form });
    if (res.code === 0) {
      // 后端返回平铺数组，handleTree 按 id/parent_id 构建树
      dataList.value = handleTree(res.data, "id", "parent_id");
    } else {
      message(res.message || "获取角色列表失败", { type: "error" });
    }
    setTimeout(() => {
      loading.value = false;
    }, 500);
  }

  const resetForm = formEl => {
    if (!formEl) return;
    formEl.resetFields();
    onSearch();
  };

  /** 将已停用角色标记为 disabled，用于上级角色级联选择器 */
  function formatHigherRoleOptions(treeList) {
    if (!treeList || !treeList.length) return [];
    return treeList.map(item => {
      const node = { ...item, disabled: item.status === 0 };
      if (node.children?.length) {
        node.children = formatHigherRoleOptions(node.children);
      }
      return node;
    });
  }

  function openDialog(title = "新增", row?: FormItemProps) {
    addDialog({
      title: `${title}角色`,
      props: {
        formInline: {
          higherRoleOptions: formatHigherRoleOptions(cloneDeep(dataList.value)),
          id: row?.id ?? 0,
          parent_id: row?.parent_id ?? 0,
          name: row?.name ?? "",
          code: row?.code ?? "",
          sort: row?.sort ?? 99,
          status: row?.status ?? 1,
          remark: row?.remark ?? ""
        }
      },
      width: "40%",
      draggable: true,
      fullscreen: deviceDetection(),
      fullscreenIcon: true,
      closeOnClickModal: false,
      contentRenderer: () => h(editForm, { ref: formRef, formInline: null }),
      beforeSure: (done, { options }) => {
        const FormRef = formRef.value.getRef();
        const curData = options.props.formInline as FormItemProps;
        function chores() {
          done();
          onSearch();
        }
        FormRef.validate(valid => {
          if (valid) {
            if (title === "新增") {
              actRoleAdd(curData).then(res => {
                if (res.code === 0) {
                  message(res.message || "操作成功", { type: "success" });
                  chores();
                } else {
                  message(res.message || "操作失败", { type: "error" });
                }
              });
            } else {
              actRoleEdit(curData).then(res => {
                if (res.code === 0) {
                  message(res.message || "操作成功", { type: "success" });
                  chores();
                } else {
                  message(res.message || "操作失败", { type: "error" });
                }
              });
            }
          }
        });
      }
    });
  }

  /** 菜单权限 */
  async function handleMenu(row?: any) {
    const { id } = row;
    if (id) {
      curRow.value = row;
      isShow.value = true;
      const { code, data } = await actMenuSetGet({ id });
      if (code === 0) {
        // 后端回的是权限键的数组（接口类型沿用分页定义，保持不变）
        roleKeys = Array.isArray(data) ? data : [];
        // 管理角色只能配管理菜单、用户角色只能配用户菜单：面板切到那一组，另一组的切换按钮灰掉
        lockedClass.value = roleClass(row);
        if (lockedClass.value !== null) menuClass.value = lockedClass.value;
        if (menuClass.value !== shownClass) {
          // 直接换组，不走 onClassChange：面板上勾着的是上一个角色的，不能记进这个角色
          await showClass(menuClass.value);
        } else {
          await checkRoleKeys();
        }
      }
    } else {
      curRow.value = null;
      isShow.value = false;
      lockedClass.value = null;
    }
  }

  /** 这个角色只能配哪一组菜单：挂在"系统角色"（id 1）下面的是管理角色，挂在"用户角色"（id 2）下面的是用户角色。
   *  和管理员管理页、用户管理页给的角色选项是同一个分法（它们按 parent_id 1、2 取）。别的两组都能配，返回 null */
  function roleClass(row): number | null {
    if (row.parent_id === 1) return 0;
    if (row.parent_id === 2) return 1;
    return null;
  }

  /** 一组菜单树里的权限键（各级的 name）；leafOnly 为真时只要没有下级的那些（按钮，和没有按钮的页面） */
  function namesOf(list, leafOnly = false): Set<string> {
    const names = new Set<string>();
    const walk = items =>
      items?.forEach(m => {
        if (!leafOnly || !m.children?.length) names.add(m.name);
        walk(m.children);
      });
    walk(list);
    return names;
  }

  /** 统计当前展示分组中已勾选的叶子权限数，实时反馈给角色权限面板角标 */
  function syncCheckedCount() {
    const leaves = namesOf(treeData.value, true);
    totalPermCount.value = leaves.size;
    if (!treeRef.value) {
      checkedPermCount.value = 0;
      return;
    }
    const checked: string[] = treeRef.value.getCheckedKeys() ?? [];
    checkedPermCount.value = checked.filter(k => leaves.has(k)).length;
  }

  /** 判断某个权限键是否属于只读查看类操作 */
  function isReadOnlyPermKey(key: string): boolean {
    if (!key) return false;
    const idx = key.lastIndexOf(":");
    if (idx < 0) return true; // 无动作后缀的纯展示叶子页面
    const act = key.slice(idx + 1).toLowerCase();
    return (
      act === "list" ||
      act === "get" ||
      act === "logs" ||
      act === "overview" ||
      act === "getmainmenu" ||
      act === "getsysconfig" ||
      act === "schemaget" ||
      act === "syncpreview" ||
      act === "menusetget" ||
      act === "menulist" ||
      act === "rolelist" ||
      act === "deptlist" ||
      act === "trustedlist"
    );
  }

  /** 快捷勾选当前菜单分组下的全部只读（列表/查看）权限 */
  function selectReadOnly() {
    if (!treeRef.value) return;
    const leaves = namesOf(treeData.value, true);
    const readOnlyKeys = Array.from(leaves).filter(isReadOnlyPermKey);
    treeRef.value.setCheckedKeys(readOnlyKeys);
    nextTick(syncCheckedCount);
  }

  /** 树勾选状态变化回调 */
  function onTreeCheck() {
    syncCheckedCount();
  }

  /** 把当前角色的权限勾到面板上这一组。
   *  父子联动开着（默认）：只勾没有下级的那些，上级由树自己算——下级全勾了的勾上，勾了一部分的半选。
   *  连目录、页面也勾的话，联动会把它下面的全部连带勾上，面板上显示的比角色实际有的多，一保存就都写进角色。
   *  联动关着：照角色存的原样勾 */
  async function checkRoleKeys() {
    await nextTick();
    if (!treeRef.value) return;
    const leaves = namesOf(allMenus, true);
    treeRef.value.setCheckedKeys(
      isLinkage.value ? roleKeys.filter(k => leaves.has(k)) : roleKeys
    );
    await nextTick();
    syncCheckedCount();
  }

  /** 把面板上这一组现在勾着的记进 roleKeys：这一组原来的换掉，另一组的不动。切换分组、保存之前调 */
  function keepChecked() {
    if (!treeRef.value) return;
    const shown = namesOf(treeData.value);
    roleKeys = roleKeys
      .filter(k => !shown.has(k))
      .concat(treeRef.value.getCheckedKeys());
  }

  /** 面板改列另一组菜单，勾上当前角色在这一组里有的 */
  async function showClass(cls: number) {
    shownClass = cls;
    treeData.value = allMenus.filter(m => m.menuClass === cls);
    treeIds.value = getKeyList(treeData.value, "name");
    if (!isShow.value) return;
    await checkRoleKeys();
    if (treeSearchValue.value) treeRef.value?.filter(treeSearchValue.value);
  }

  /** 在面板上点了切换：这时面板上还是切换之前那一组，先把它勾着的记下来，再换。
   *  只接点击（切换按钮的 change），点开角色时程序切的组不经过这里（见 handleMenu）；点的是已经选着的那一组什么也不做 */
  function onClassChange() {
    if (menuClass.value === shownClass) return;
    keepChecked();
    showClass(menuClass.value);
  }

  /** 高亮当前权限选中行 */
  function rowStyle({ row: { id } }) {
    return {
      cursor: "pointer",
      background: id === curRow.value?.id ? "var(--el-fill-color-light)" : ""
    };
  }

  /** 菜单权限-保存：两组一起交上去（面板上这一组按现在勾着的，另一组按 roleKeys 里记着的）。
   *  只交菜单里有的权限键：和原来只交树上勾着的一样，已经删掉的菜单的键不再留着 */
  function handleSave() {
    const { id, name } = curRow.value;
    if (!allMenus.length) {
      // 菜单还没取到：这时交上去的会是空的，角色的权限就全清了
      message("菜单还没有加载完，请稍后再保存", { type: "warning" });
      return;
    }
    keepChecked();
    const known = namesOf(allMenus);
    actMenuSetSave({
      id,
      menuset: roleKeys.filter(k => known.has(k))
    }).then(res => {
      if (res.code === 0) {
        message(res.message || `${name}操作成功`, { type: "success" });
      } else {
        message(res.message || `${name}操作失败`, { type: "error" });
      }
    });
  }

  const onQueryChanged = (query: string) => {
    treeRef.value?.filter(query);
  };

  const filterMethod = (query: string, node) => {
    return transformI18n(node.title)?.includes(query);
  };

  onMounted(async () => {
    onSearch();
    // 两组菜单（管理菜单、用户菜单）一次取回来，面板按分组切换着列
    const { code, data } = await actRoleMenuList(undefined, "all");
    if (code === 0) {
      allMenus = data ?? [];
      showClass(menuClass.value);
    }
  });

  watch(isExpandAll, val => {
    val
      ? treeRef.value.setExpandedKeys(treeIds.value)
      : treeRef.value.setExpandedKeys([]);
  });

  watch(isSelectAll, val => {
    val
      ? treeRef.value.setCheckedKeys(Array.from(namesOf(treeData.value, isLinkage.value)))
      : treeRef.value.setCheckedKeys([]);
    nextTick(syncCheckedCount);
  });

  function handleSelectionChange(val) {
    console.log("selection:", val);
  }

  return {
    form,
    isShow,
    curRow,
    isSuperAdmin,
    loading,
    columns,
    rowStyle,
    dataList,
    treeData,
    treeProps,
    menuClass,
    lockedClass,
    onClassChange,
    isLinkage,
    isExpandAll,
    isSelectAll,
    checkedPermCount,
    totalPermCount,
    selectReadOnly,
    onTreeCheck,
    treeSearchValue,
    onSearch,
    resetForm,
    openDialog,
    handleMenu,
    handleSave,
    handleDelete,
    filterMethod,
    transformI18n,
    onQueryChanged,
    handleSelectionChange
  };
}
