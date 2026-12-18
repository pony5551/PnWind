import {
  type RouterHistory,
  type RouteRecordRaw,
  type RouteComponent,
  createWebHistory,
  createWebHashHistory
} from "vue-router";
import { router } from "./index";
import { h, isProxy, toRaw, defineComponent } from "vue";
import { useTimeoutFn } from "@vueuse/core";
import {
  ElButton,
  ElNotification,
  type NotificationHandle
} from "element-plus";
import {
  isEqual,
  isString,
  cloneDeep,
  isAllEmpty,
  intersection,
  storageLocal,
  isIncludeAllChildren
} from "@pureadmin/utils";
import { getConfig } from "@/config";
import { buildHierarchyTree } from "@/utils/tree";
import { userKey, isUserLogin, removeToken, type DataInfo } from "@/utils/auth";
import { actGetSysConfig } from "@/api/sysmgr/sysset/sysconfigs";
import { useSysconfigStoreHook } from "@/store/modules/sysconfig";
import { type menuType, routerArrays } from "@/layout/types";
import { useMultiTagsStoreHook } from "@/store/modules/multiTags";
import { usePermissionStoreHook } from "@/store/modules/permission";
const IFrame = () => import("@/layout/frame.vue");
const TabPage = () => import("@/layout/tab-page.vue");
// https://cn.vitejs.dev/guide/features.html#glob-import
const modulesRoutes = import.meta.glob("/src/views/**/*.{vue,tsx}");

// 动态路由
import { getAsyncRoutes } from "@/api/routes";

function handRank(routeInfo: any) {
  const { name, path, parentId, meta } = routeInfo;
  return isAllEmpty(parentId)
    ? isAllEmpty(meta?.rank) ||
      (meta?.rank === 0 && name !== "Home" && path !== "/")
      ? true
      : false
    : false;
}

/** 按照路由中meta下的rank等级升序来排序路由 */
function ascending(arr: any[]) {
  arr.forEach((v, index) => {
    // 当rank不存在时，根据顺序自动创建，首页路由永远在第一位
    if (handRank(v)) v.meta.rank = index + 2;
  });
  return arr.sort(
    (a: { meta: { rank: number } }, b: { meta: { rank: number } }) => {
      return a?.meta.rank - b?.meta.rank;
    }
  );
}

/** 过滤meta中showLink为false的菜单 */
function filterTree(data: RouteComponent[]) {
  const newTree = cloneDeep(data).filter(
    (v: { meta: { showLink: boolean } }) => v.meta?.showLink !== false
  );
  newTree.forEach(
    (v: { children }) => v.children && (v.children = filterTree(v.children))
  );
  return newTree;
}

/** 过滤children长度为0的的目录，当目录下没有菜单时，会过滤此目录，目录没有赋予roles权限，当目录下只要有一个菜单有显示权限，那么此目录就会显示 */
function filterChildrenTree(data: RouteComponent[]) {
  const newTree = cloneDeep(data).filter((v: any) => v?.children?.length !== 0);
  newTree.forEach(
    (v: { children }) => v.children && (v.children = filterTree(v.children))
  );
  return newTree;
}

/** 判断两个数组彼此是否存在相同值 */
function isOneOfArray(a: Array<string>, b: Array<string>) {
  return Array.isArray(a) && Array.isArray(b)
    ? intersection(a, b).length > 0
      ? true
      : false
    : true;
}

/** 从localStorage里取出当前登录用户的角色roles，过滤无权限的菜单 */
function filterNoPermissionTree(data: RouteComponent[]) {
  const currentRoles =
    storageLocal().getItem<DataInfo<number>>(userKey)?.roles ?? [];
  const newTree = cloneDeep(data).filter((v: any) =>
    isOneOfArray(v.meta?.roles, currentRoles)
  );
  newTree.forEach(
    (v: any) => v.children && (v.children = filterNoPermissionTree(v.children))
  );
  return filterChildrenTree(newTree);
}

/** 通过指定 `key` 获取父级路径集合，默认 `key` 为 `path` */
function getParentPaths(value: string, routes: RouteRecordRaw[], key = "path") {
  // 深度遍历查找
  function dfs(routes: RouteRecordRaw[], value: string, parents: string[]) {
    for (let i = 0; i < routes.length; i++) {
      const item = routes[i];
      // 返回父级path
      if (item[key] === value) return parents;
      // children不存在或为空则不递归
      if (!item.children || !item.children.length) continue;
      // 往下查找时将当前path入栈
      parents.push(item.path);

      if (dfs(item.children, value, parents).length) return parents;
      // 深度遍历查找未找到时当前path 出栈
      parents.pop();
    }
    // 未找到时返回空数组
    return [];
  }

  return dfs(routes, value, []);
}

/** 查找对应 `path` 的路由信息 */
function findRouteByPath(path: string, routes: RouteRecordRaw[]) {
  let res = routes.find((item: { path: string }) => item.path == path);
  if (res) {
    return isProxy(res) ? toRaw(res) : res;
  } else {
    for (let i = 0; i < routes.length; i++) {
      if (
        routes[i].children instanceof Array &&
        routes[i].children.length > 0
      ) {
        res = findRouteByPath(path, routes[i].children);
        if (res) {
          return isProxy(res) ? toRaw(res) : res;
        }
      }
    }
    return null;
  }
}

/** 动态路由注册完成后，再添加全屏404（页面不存在）页面，避免刷新动态路由页面时误跳转到404页面 */
function addPathMatch() {
  if (!router.hasRoute("pathMatch")) {
    router.addRoute({
      path: "/:pathMatch(.*)*",
      name: "PageNotFound",
      component: () => import("@/views/error/404.vue"),
      meta: {
        title: "menus.purePageNotFound",
        showLink: false
      }
    });
  }
}

/** 处理动态路由（后端返回的路由） */
function handleAsyncRoutes(routeList) {
  if (routeList.length === 0) {
    usePermissionStoreHook().handleWholeMenus(routeList);
  } else {
    const tabRedirectRoutes: Array<RouteRecordRaw> = [];
    const resolvedRoutes = addAsyncRoutes(routeList, tabRedirectRoutes) ?? [];
    [...formatFlatteningRoutes(resolvedRoutes), ...tabRedirectRoutes].map(
      (v: RouteRecordRaw) => {
        // 防止重复添加路由
        if (
          router.options.routes[0].children.findIndex(
            value => value.path === v.path
          ) !== -1
        ) {
          return;
        } else {
          // 切记将路由push到routes后还需要使用addRoute，这样路由才能正常跳转
          router.options.routes[0].children.push(v);
          // 最终路由进行升序
          ascending(router.options.routes[0].children);
          if (!router.hasRoute(v?.name)) router.addRoute(v);
          const flattenRouters: any = router
            .getRoutes()
            .find(n => n.path === "/");
          // 保持router.options.routes[0].children与path为"/"的children一致，防止数据不一致导致异常
          flattenRouters.children = router.options.routes[0].children;
          router.addRoute(flattenRouters);
        }
      }
    );
    usePermissionStoreHook().handleWholeMenus(resolvedRoutes);
  }
  if (!useMultiTagsStoreHook().getMultiTagsCache) {
    useMultiTagsStoreHook().handleTags("equal", [
      ...routerArrays,
      ...usePermissionStoreHook().flatteningRoutes.filter(
        v => v?.meta?.fixedTag
      )
    ]);
  }
  addPathMatch();
}

// 管理员管理页路由路径（用于在默认密码等安全告警中提供一键跳转修改密码入口）
const SYS_ADMIN_ROUTE_PATH = "/sysmgr/sysset/sysadmin/index";

// 当前展示的主菜单安全告警通知句柄（单实例管理，避免路由重初始化时叠加多条常驻通知）
let mainMenuNoticeHandle: NotificationHandle | null = null;

/** 关闭由 getmainmenu 触发的常驻安全告警通知（退出登录、鉴权失败或新响应无告警时调用） */
function closeMainMenuNotice() {
  if (mainMenuNoticeHandle) {
    const handle = mainMenuNoticeHandle;
    mainMenuNoticeHandle = null;
    handle.close();
  }
}

/**
 * 展示 getmainmenu 响应中的安全提示（例如超管仍在使用初始默认密码）。
 * 采用纯 VNode 渲染（禁止 dangerouslyUseHTMLString 防 XSS），常驻右上角不自动关闭；
 * 仅当当前登录主体拥有管理员管理路由时附带「去修改密码」一键跳转按钮。
 */
function showMainMenuNotice(notice?: string) {
  closeMainMenuNotice();
  const text = typeof notice === "string" ? notice.trim() : "";
  if (!text) return;

  const canJumpSysAdmin = router
    .getRoutes()
    .some(r => r.path === SYS_ADMIN_ROUTE_PATH);

  const children = [h("p", { style: "margin: 0; line-height: 1.5;" }, text)];
  if (canJumpSysAdmin) {
    children.push(
      h("div", { style: "margin-top: 10px;" }, [
        h(
          ElButton,
          {
            type: "warning",
            size: "small",
            plain: true,
            onClick: () => {
              closeMainMenuNotice();
              router.push(SYS_ADMIN_ROUTE_PATH);
            }
          },
          () => "去修改密码"
        )
      ])
    );
  }

  let currentHandle: NotificationHandle | null = null;
  currentHandle = ElNotification({
    title: "安全提示",
    type: "warning",
    duration: 0,
    showClose: true,
    message: h("div", null, children),
    onClose: () => {
      if (mainMenuNoticeHandle === currentHandle) {
        mainMenuNoticeHandle = null;
      }
    }
  });
  mainMenuNoticeHandle = currentHandle;
}

/** 加载系统配置并初始化路由（`new Promise` 写法防止在异步请求中造成无限循环）*/
function initRouter() {
  /** 动态路由获取失败：清 token + 关安全提示 + 跳登录 */
  const onAsyncRoutesFail = () => {
    closeMainMenuNotice();
    removeToken();
    storageLocal().removeItem("async-routes");
    router.push("/login");
  };

  // 先加载系统配置，再加载菜单路由
  return new Promise(resolve => {
    actGetSysConfig()
      .then(res => {
        if (res.code === 0) {
          useSysconfigStoreHook().setSysConfig(res.data);
        }
      })
      .catch(() => {
        // 配置加载失败不阻断路由初始化
      })
      .finally(() => {
        // 系统配置加载完成后，加载动态路由菜单
        if (getConfig()?.CachingAsyncRoutes) {
          const key = "async-routes";
          const asyncRouteList = storageLocal().getItem(key) as any;
          if (asyncRouteList && asyncRouteList?.length > 0) {
            handleAsyncRoutes(asyncRouteList);
            resolve(router);
          } else {
            getAsyncRoutes()
              .then(({ code, message, data }) => {
                if (code === 0) {
                  handleAsyncRoutes(cloneDeep(data));
                  storageLocal().setItem(key, data);
                  showMainMenuNotice(message);
                } else {
                  onAsyncRoutesFail();
                }
                resolve(router);
              })
              .catch(() => {
                onAsyncRoutesFail();
                resolve(router);
              });
          }
        } else {
          getAsyncRoutes()
            .then(({ code, message, data }) => {
              if (code === 0) {
                handleAsyncRoutes(cloneDeep(data));
                showMainMenuNotice(message);
              } else {
                onAsyncRoutesFail();
              }
              resolve(router);
            })
            .catch(() => {
              onAsyncRoutesFail();
              resolve(router);
            });
        }
      });
  });
}

/**
 * 将多级嵌套路由处理成一维数组
 * @param routesList 传入路由
 * @returns 返回处理后的一维路由
 */
function formatFlatteningRoutes(routesList: RouteRecordRaw[]) {
  if (routesList.length === 0) return routesList;
  let hierarchyList = buildHierarchyTree(routesList);
  for (let i = 0; i < hierarchyList.length; i++) {
    if (hierarchyList[i].children) {
      hierarchyList = hierarchyList
        .slice(0, i + 1)
        .concat(hierarchyList[i].children, hierarchyList.slice(i + 1));
    }
  }
  return hierarchyList;
}

/**
 * 一维数组处理成多级嵌套数组（三级及以上的路由全部拍成二级，keep-alive 只支持到二级缓存）
 * https://github.com/pure-admin/vue-pure-admin/issues/67
 * @param routesList 处理后的一维路由菜单数组
 * @returns 返回将一维数组重新处理成规定路由的格式
 */
function formatTwoStageRoutes(routesList: RouteRecordRaw[]) {
  if (routesList.length === 0) return routesList;
  const newRoutesList: RouteRecordRaw[] = [];
  routesList.forEach((v: RouteRecordRaw) => {
    if (v.path === "/") {
      newRoutesList.push({
        component: v.component,
        name: v.name,
        path: v.path,
        redirect: v.redirect,
        meta: v.meta,
        children: []
      });
    } else {
      newRoutesList[0]?.children.push({ ...v });
    }
  });
  return newRoutesList;
}

/** 处理缓存路由（添加、删除、刷新；Tab 容器子路径统一归并到容器路由名，与 KeepAlive 组件 name 及多标签对齐） */
function handleAliveRoute({ name, meta }: ToRouteType, mode?: string) {
  const cacheName = meta?.tabContainerName || name;
  switch (mode) {
    case "add":
      usePermissionStoreHook().cacheOperate({
        mode: "add",
        name: cacheName
      });
      break;
    case "delete":
      usePermissionStoreHook().cacheOperate({
        mode: "delete",
        name: cacheName
      });
      break;
    case "refresh":
      usePermissionStoreHook().cacheOperate({
        mode: "refresh",
        name: cacheName
      });
      break;
    default:
      usePermissionStoreHook().cacheOperate({
        mode: "delete",
        name: cacheName
      });
      useTimeoutFn(() => {
        usePermissionStoreHook().cacheOperate({
          mode: "add",
          name: cacheName
        });
      }, 100);
  }
}

/** 按既有规则解析路由对应的视图组件（iframe 走 IFrame，其余按 component 或 path 匹配视图文件） */
function resolveViewComponent(
  route: RouteRecordRaw,
  modulesRoutesKeys: string[]
): RouteComponent | undefined {
  if (route.meta?.frameSrc) {
    return IFrame;
  }
  const index = route?.component
    ? modulesRoutesKeys.findIndex(ev => ev.includes(route.component as any))
    : modulesRoutesKeys.findIndex(
        ev =>
          ev.includes(route.path + ".vue") || ev.includes(route.path + ".tsx")
      );
  return index !== -1 ? modulesRoutes[modulesRoutesKeys[index]] : undefined;
}

/**
 * 为每个 Tab 容器路由生成与容器路由 name 一致的容器组件包装，并记忆化异步 Promise。
 * 记忆化保证同一容器的根路由与全部子 Tab 路由（/<container>/<slug>）解析出严格相同的组件构造对象（===），
 * 配合 lay-content 按 tabContainerPath 稳定 :key，在子 Tab 间切换时零卸载、零闪烁、完整保留 KeepAlive 状态。
 */
function createTabPageComponent(routeName: string): RouteComponent {
  let cached: Promise<ReturnType<typeof defineComponent>> | null = null;
  return () => {
    if (!cached) {
      cached = TabPage().then(mod =>
        defineComponent({
          name: routeName,
          render() {
            return h(mod.default);
          }
        })
      );
    }
    return cached;
  };
}

/**
 * 规整 Tab 容器路径前缀，去除末尾斜杠及冗余的 /index 后缀，
 * 确保子 Tab 拼装出的标准路径始终形如 /sysmgr/sysset/access/sysadmin（避免出现 .../index/<slug>）。
 */
function normalizeTabBasePath(containerPath: string): string {
  const trimmed = (containerPath || "").trim().replace(/\/+$/, "");
  const withoutIndex = trimmed.replace(/\/index$/i, "");
  return withoutIndex || trimmed || "/";
}

/**
 * 为 Tab 子菜单生成标准 URL 子段：
 *  - 优先去掉后端菜单 name 的统一前缀 m_（如 m_sysadmin -> sysadmin），保证路由简洁语义化；
 *  - 若 name 为空或含斜杠，则退回取菜单原始 path 去尾 /index 后的末段；
 *  - 同容器内若发生重名则自动追加 -2/-3 后缀，杜绝子路径碰撞。
 */
function deriveTabSlug(
  tabName: string,
  tabPath: string,
  usedSlugs: Set<string>
): string {
  const rawName = (tabName || "").trim();
  let slug = rawName.replace(/^m_/i, "");
  if (!slug || slug.includes("/")) {
    const cleanPath = (tabPath || "")
      .trim()
      .replace(/\/+$/, "")
      .replace(/\/index$/i, "");
    const segs = cleanPath.split("/").filter(Boolean);
    slug = segs[segs.length - 1] || rawName.replace(/\//g, "-") || "tab";
  }
  const encoded = encodeURIComponent(slug);
  if (!usedSlugs.has(encoded)) {
    usedSlugs.add(encoded);
    return encoded;
  }
  let suffix = 2;
  while (usedSlugs.has(`${encoded}-${suffix}`)) {
    suffix += 1;
  }
  const uniqueSlug = `${encoded}-${suffix}`;
  usedSlugs.add(uniqueSlug);
  return uniqueSlug;
}

// 记录当前会话各已打开 Tab 容器的最后激活页签（键为 containerPath），
// 用于从其他页面点左侧菜单或顶部多标签返回同一容器时无损恢复上次停留的子 Tab；
// 关闭该容器标签页或退出登录 resetRouter() 时清理，防止跨会话或重开污染。
const tabContainerActiveMap = new Map<string, string>();

/** 记录 Tab 容器当前激活的子 Tab 路由名 */
function rememberTabContainerActive(containerPath: string, tabName: string) {
  if (containerPath && tabName) {
    tabContainerActiveMap.set(containerPath, tabName);
  }
}

/** 清理指定（或全部）Tab 容器的最后激活页签记忆 */
function clearTabContainerActive(containerPath?: string) {
  if (containerPath) {
    tabContainerActiveMap.delete(containerPath);
  } else {
    tabContainerActiveMap.clear();
  }
}

/** 超级管理员判定（仅管理员通道 usertype != 2 且 userid === "superadmin"，与后端 token.IsSuperAdmin 对齐） */
function isSuperAdminSession(): boolean {
  const info = storageLocal().getItem<DataInfo<number>>(userKey);
  return info?.userid === "superadmin" && !isUserLogin();
}

/** 判断 Tab 容器是否具备当前登录主体有权访问的自身主页面 Tab（混合容器模式） */
function hasOwnContainerTab(meta?: CustomizeRouteMeta): boolean {
  if (!meta?.ownComponent) return false;
  const ownAuths = Array.isArray(meta.ownAuths) ? meta.ownAuths : [];
  return ownAuths.length > 0 || isSuperAdminSession();
}

/**
 * 判断指定业务页面（菜单 name，如 "m_sysadmin"）在当前路由下是否处于前台激活态：
 *  - 位于 Tab 容器内时，按标准子路径 /<container>/<slug> 精确匹配，兼容历史 ?tab= 与混合容器；
 *  - 独立菜单页（menu_type=0）时，按 route.name 精确判定。
 * 供 KeepAlive 缓存的业务子页安全消费路由 query，杜绝兄弟 Tab 或其他页面误触发。
 */
function isTabPageActive(
  route: Pick<ToRouteType, "name" | "path" | "query" | "meta">,
  pageName: string
): boolean {
  const tabChildren = route.meta?.tabChildren;
  if (tabChildren?.length) {
    const containerName =
      route.meta?.tabContainerName || String(route.name || "");
    const byPath = tabChildren.find(tab => tab.tabPath === route.path);
    if (byPath) return byPath.name === pageName;

    const rawTab = Array.isArray(route.query?.tab)
      ? route.query.tab[0]
      : route.query?.tab;
    const requested = typeof rawTab === "string" ? rawTab.trim() : "";
    if (requested) {
      if (
        hasOwnContainerTab(route.meta) &&
        (requested === containerName ||
          requested === containerName.replace(/^m_/i, ""))
      ) {
        return containerName === pageName;
      }
      const byQuery = tabChildren.find(
        tab => tab.name === requested || tab.slug === requested
      );
      if (byQuery) return byQuery.name === pageName;
    }

    if (hasOwnContainerTab(route.meta)) {
      return containerName === pageName;
    }
    return tabChildren[0]?.name === pageName;
  }

  return route.name === pageName;
}

/**
 * 在路由前置守卫中统一规范 Tab 容器访问地址：
 *  1. 历史书签携带 ?tab=<name|slug> 时，剥离 tab 参数并重定向到标准路径 /<container>/<slug>（保留其余业务 query）；
 *  2. 访问纯 Tab 容器根路径（如 /sysmgr/sysset/access）时，自动落至上次激活（或首个可见）子 Tab 标准路径；
 *  3. 若目标路径与当前所在路径/参数完全一致（如已在子 Tab 时重点击左侧容器菜单），返回 false 中止无意义重复跳转；
 *  4. 站内切入保留 push 历史（确保浏览器返回键回上一页），首次直达/刷新或纯清洗 ?tab= 使用 replace。
 */
function resolveTabContainerRedirect(
  to: ToRouteType,
  from?: Pick<ToRouteType, "path" | "name" | "query" | "hash">
):
  | false
  | {
      path: string;
      query: Record<string, any>;
      hash: string;
      replace: boolean;
    }
  | undefined {
  const tabChildren = to.meta?.tabChildren;
  const containerPath = to.meta?.tabContainerPath;
  if (!tabChildren?.length || !containerPath) return undefined;

  const hasOwnTab = hasOwnContainerTab(to.meta);
  const containerName =
    to.meta?.tabContainerName || (to.name as string) || containerPath;
  const hasLegacyTabQuery = "tab" in (to.query || {});
  const rawQueryTab = Array.isArray(to.query?.tab)
    ? to.query.tab[0]
    : to.query?.tab;
  const requestedQueryTab =
    typeof rawQueryTab === "string" ? rawQueryTab.trim() : "";

  let targetPath = to.path;
  let activeTabName = "";

  if (requestedQueryTab) {
    if (
      hasOwnTab &&
      (requestedQueryTab === containerName ||
        requestedQueryTab === containerName.replace(/^m_/i, ""))
    ) {
      targetPath = containerPath;
      activeTabName = containerName;
    } else {
      const matched =
        tabChildren.find(
          tab =>
            tab.name === requestedQueryTab || tab.slug === requestedQueryTab
        ) || tabChildren[0];
      targetPath = matched.tabPath;
      activeTabName = matched.name;
    }
  } else {
    const matchedByPath = tabChildren.find(tab => tab.tabPath === to.path);
    if (matchedByPath) {
      targetPath = matchedByPath.tabPath;
      activeTabName = matchedByPath.name;
    } else if (to.path === containerPath) {
      if (hasOwnTab) {
        targetPath = containerPath;
        activeTabName = containerName;
      } else {
        const remembered = tabContainerActiveMap.get(containerPath);
        const target =
          (remembered && tabChildren.find(tab => tab.name === remembered)) ||
          tabChildren[0];
        targetPath = target.tabPath;
        activeTabName = target.name;
      }
    }
  }

  if (activeTabName) {
    rememberTabContainerActive(containerPath, activeTabName);
  }

  if (targetPath === to.path && !hasLegacyTabQuery) {
    return undefined;
  }

  const nextQuery: Record<string, any> = { ...(to.query || {}) };
  if (hasLegacyTabQuery) {
    delete nextQuery.tab;
  }

  if (
    from &&
    from.path === targetPath &&
    (from.hash || "") === (to.hash || "") &&
    isEqual(from.query || {}, nextQuery)
  ) {
    return false;
  }

  return {
    path: targetPath,
    query: nextQuery,
    hash: to.hash || "",
    replace: !from?.name || (hasLegacyTabQuery && from.path === targetPath)
  };
}

/** 过滤后端传来的动态路由 重新生成规范路由 */
function addAsyncRoutes(
  arrRoutes: Array<RouteRecordRaw>,
  tabRedirectRoutes: Array<RouteRecordRaw> = []
) {
  if (!arrRoutes || !arrRoutes.length) return;
  const modulesRoutesKeys = Object.keys(modulesRoutes);
  arrRoutes.forEach((v: RouteRecordRaw) => {
    // 将backstage属性加入meta，标识此路由为后端返回路由
    v.meta.backstage = true;

    // 先按现有规则解析当前节点自身组件（纯目录或纯 Tab 容器未命中视图文件时为 undefined）
    const ownComponent = resolveViewComponent(v, modulesRoutesKeys);
    v.component = ownComponent;

    if (v?.children && v.children.length) {
      const rawTabChildren = v.children.filter(c => c.meta?.menuType === 4);
      const normalChildren = v.children.filter(c => c.meta?.menuType !== 4);

      if (rawTabChildren.length > 0) {
        const parentPath = v.path;
        const tabBasePath = normalizeTabBasePath(parentPath);
        const usedSlugs = new Set<string>();

        // Tab菜单不进入左侧导航栏；过滤 showLink === false 后按 rank 升序排列存入 meta.tabChildren，
        // 并为每个子 Tab 生成标准嵌套子路径 /<containerBase>/<slug>（如 /sysmgr/sysset/access/sysadmin）
        const visibleTabChildren: Array<TabChildRoute> = ascending(
          rawTabChildren.filter(c => c.meta?.showLink !== false)
        ).map(tab => {
          const tabName = (tab.name as string) || tab.path;
          const slug = deriveTabSlug(tabName, tab.path, usedSlugs);
          const tabPath = `${tabBasePath === "/" ? "" : tabBasePath}/${slug}`;
          return {
            name: tabName,
            slug,
            tabPath,
            path: tab.path,
            component: resolveViewComponent(tab, modulesRoutesKeys),
            meta: {
              ...tab.meta,
              backstage: true
            }
          };
        });

        if (visibleTabChildren.length > 0) {
          const ownAuths = Array.isArray(v.meta.auths) ? [...v.meta.auths] : [];
          const containerName = (v.name as string) || "LayTabPage";
          v.meta.ownComponent = ownComponent;
          v.meta.ownAuths = ownAuths;
          v.meta.tabContainerPath = parentPath;
          v.meta.tabContainerName = containerName;
          v.meta.tabChildren = visibleTabChildren;

          // 去重合并父节点与全部可见子 Tab 的按钮权限，保障子页面内原有 hasAuth(...) 原生命中
          const mergedAuths = new Set<string>(ownAuths);
          visibleTabChildren.forEach(tab => {
            (tab.meta?.auths ?? []).forEach(a => mergedAuths.add(a));
          });
          v.meta.auths = Array.from(mergedAuths);

          // 生成记忆化通用 Tab 页面容器包装，使容器根路由与各子 Tab 路由共享同一组件实例
          const tabPageComp = createTabPageComponent(containerName);
          v.component = tabPageComp;

          // 为每个可见子 Tab 注册独立标准子路径路由（/<container>/<slug>，如 /sysmgr/sysset/access/sysadmin），
          // 规避 vue-router 静态 alias 同名无参被判为重复导航（NavigationFailureType.duplicated）的问题；
          // 同时保留原菜单路径（如 /sysmgr/sysset/sysadmin/index）作为隐藏重定向路由与 router.hasRoute(tab.name) 探测入口。
          visibleTabChildren.forEach(tab => {
            if (tab.tabPath && tab.tabPath !== parentPath) {
              tabRedirectRoutes.push({
                path: tab.tabPath,
                name: `${containerName}__tab__${tab.slug}`,
                component: tabPageComp,
                meta: {
                  ...v.meta,
                  showLink: false,
                  hiddenTag: true
                }
              });
            }
            if (
              !tab.path ||
              tab.path === parentPath ||
              tab.path === tab.tabPath
            ) {
              return;
            }
            tabRedirectRoutes.push({
              path: tab.path,
              name: tab.name,
              redirect: to => ({
                path: tab.tabPath,
                query: to.query,
                hash: to.hash
              }),
              meta: {
                ...tab.meta,
                showLink: false,
                hiddenTag: true
              }
            });
          });

          // 若父节点原有 redirect 恰好指向已转为 Tab 的子路径，清除该 redirect 以防形成重定向死循环
          if (
            v.redirect &&
            visibleTabChildren.some(
              tab => tab.path === v.redirect || tab.tabPath === v.redirect
            )
          ) {
            delete v.redirect;
          }
        }

        if (normalChildren.length > 0) {
          v.children = normalChildren;
          if (!v.name) v.name = (normalChildren[0].name as string) + "Parent";
          if (!v.redirect && visibleTabChildren.length === 0) {
            v.redirect = normalChildren[0].path;
          }
          addAsyncRoutes(v.children, tabRedirectRoutes);
        } else {
          // 全部子项皆为 Tab菜单时移除 children，使父节点在左侧栏呈现为一级可点叶菜单（无多余折叠箭头）
          delete v.children;
        }
      } else {
        // 父级的redirect属性取值：如果子级存在且父级的redirect属性不存在，默认取第一个子级的path；如果子级存在且父级的redirect属性存在，取存在的redirect属性，会覆盖默认值
        if (!v.redirect) v.redirect = v.children[0].path;
        // 父级的name属性取值：如果子级存在且父级的name属性不存在，默认取第一个子级的name；如果子级存在且父级的name属性存在，取存在的name属性，会覆盖默认值（注意：测试中发现父级的name不能和子级name重复，如果重复会造成重定向无效（跳转404），所以这里给父级的name起名的时候后面会自动加上`Parent`，避免重复）
        if (!v.name) v.name = (v.children[0].name as string) + "Parent";
        addAsyncRoutes(v.children, tabRedirectRoutes);
      }
    }
  });
  return arrRoutes;
}

/** 获取路由历史模式 https://next.router.vuejs.org/zh/guide/essentials/history-mode.html */
function getHistoryMode(routerHistory): RouterHistory {
  // len为1 代表只有历史模式 为2 代表历史模式中存在base参数 https://next.router.vuejs.org/zh/api/#%E5%8F%82%E6%95%B0-1
  const historyMode = routerHistory.split(",");
  const leftMode = historyMode[0];
  const rightMode = historyMode[1];
  // no param
  if (historyMode.length === 1) {
    if (leftMode === "hash") {
      return createWebHashHistory("");
    } else if (leftMode === "h5") {
      return createWebHistory("");
    }
  } //has param
  else if (historyMode.length === 2) {
    if (leftMode === "hash") {
      return createWebHashHistory(rightMode);
    } else if (leftMode === "h5") {
      return createWebHistory(rightMode);
    }
  }
}

/** 获取当前页面按钮级别的权限 */
function getAuths(): Array<string> {
  return (router.currentRoute.value.meta.auths as Array<string>) ?? [];
}

/** 是否有按钮级别的权限（根据路由`meta`中的`auths`字段进行判断）*/
function hasAuth(value: string | Array<string>): boolean {
  if (!value) return false;
  /** 从当前路由的`meta`字段里获取按钮级别的所有自定义`code`值 */
  const metaAuths = getAuths();
  if (!metaAuths) return false;
  const isAuths = isString(value)
    ? metaAuths.includes(value)
    : isIncludeAllChildren(value, metaAuths);
  return isAuths ? true : false;
}

function handleTopMenu(route) {
  if (route?.children && route.children.length > 1) {
    if (route.redirect) {
      return route.children.filter(cur => cur.path === route.redirect)[0];
    } else {
      return route.children[0];
    }
  } else {
    return route;
  }
}

/** 获取所有菜单中的第一个菜单（顶级菜单）*/
function getTopMenu(tag = false): menuType {
  const topMenu = handleTopMenu(
    usePermissionStoreHook().wholeMenus[0]?.children[0]
  );
  tag && useMultiTagsStoreHook().handleTags("push", topMenu);
  return topMenu;
}

export {
  hasAuth,
  getAuths,
  ascending,
  filterTree,
  initRouter,
  getTopMenu,
  addPathMatch,
  isOneOfArray,
  getHistoryMode,
  addAsyncRoutes,
  getParentPaths,
  findRouteByPath,
  isTabPageActive,
  handleAliveRoute,
  hasOwnContainerTab,
  closeMainMenuNotice,
  formatTwoStageRoutes,
  formatFlatteningRoutes,
  filterNoPermissionTree,
  clearTabContainerActive,
  rememberTabContainerActive,
  resolveTabContainerRedirect
};
