/**
 * PnWind Vue Core 前端插槽与扩展注册中心。
 *
 * 下游业务模块可在入口文件（如 main.ts 或业务模块 init.ts）中注册：
 *   - 工作台插件卡片（registerDashboardWidget）
 *   - 全局 Ctrl+K 命令面板动作（registerCommand）
 *   - 系统基础设置扩展标签页（registerSettingTab）
 *   - 个人中心安全设置扩展项（registerSecurityAction，如绑定/换绑邮箱、硬件密钥、资金密码等）
 *   - 免登录公开确认页路径白名单（registerPublicRoute，如邮箱链接确认页）
 * 底座页面会自动发现并按 order 升序渲染，无需修改底座源码。
 */
import { shallowRef, type Component } from "vue";

export interface DashboardWidget {
  id: string;
  title: string;
  component: Component;
  /** 栅格宽度（1~24，默认 12） */
  span?: number;
  /** 排序权重（越小越靠前，默认 100） */
  order?: number;
  /** 仅向指定通道展示：admin / user / all（默认 admin） */
  channel?: "admin" | "user" | "all";
}

export interface CommandAction {
  id: string;
  title: string;
  subtitle?: string;
  group?: string;
  keywords?: string[];
  shortcut?: string;
  handler: () => void | Promise<void>;
}

export interface SettingTabExt {
  id: string;
  title: string;
  component: Component;
  order?: number;
}

export interface SecurityActionExt {
  id: string;
  component: Component;
  /** 排序权重（越小越靠前，默认 100） */
  order?: number;
  /** 目标通道：admin / user / all（默认 all） */
  channel?: "admin" | "user" | "all";
}

const dashboardWidgets = shallowRef<DashboardWidget[]>([]);
const customCommands = shallowRef<CommandAction[]>([]);
const settingTabs = shallowRef<SettingTabExt[]>([]);
const securityActions = shallowRef<SecurityActionExt[]>([]);
const publicRouteSet = new Set<string>();

function upsertById<T extends { id: string; order?: number }>(
  list: T[],
  item: T
): T[] {
  const next = list.filter(x => x.id !== item.id);
  next.push(item);
  next.sort((a, b) => (a.order ?? 100) - (b.order ?? 100));
  return next;
}

/** 注册工作台扩展卡片（同 id 幂等覆盖） */
export function registerDashboardWidget(widget: DashboardWidget) {
  dashboardWidgets.value = upsertById(dashboardWidgets.value, widget);
}

/** 获取指定通道的工作台扩展卡片列表（响应式） */
export function getDashboardWidgets(channel: "admin" | "user" = "admin") {
  return dashboardWidgets.value.filter(
    w => (w.channel ?? "admin") === "all" || (w.channel ?? "admin") === channel
  );
}

/** 注册全局 Ctrl+K 命令面板扩展动作 */
export function registerCommand(cmd: CommandAction) {
  customCommands.value = [
    ...customCommands.value.filter(c => c.id !== cmd.id),
    cmd
  ];
}

/** 获取全部业务扩展命令 */
export function getRegisteredCommands(): CommandAction[] {
  return customCommands.value;
}

/** 注册系统基础设置扩展标签页 */
export function registerSettingTab(tab: SettingTabExt) {
  settingTabs.value = upsertById(settingTabs.value, tab);
}

/** 获取全部基础设置扩展标签页 */
export function getSettingTabs(): SettingTabExt[] {
  return settingTabs.value;
}

/** 注册个人中心安全设置扩展项（组件接收 profile prop 与 updated 事件） */
export function registerSecurityAction(action: SecurityActionExt) {
  securityActions.value = upsertById(securityActions.value, action);
}

/** 获取指定通道的个人中心安全设置扩展项列表（响应式） */
export function getSecurityActions(channel: "admin" | "user") {
  return securityActions.value.filter(
    a => (a.channel ?? "all") === "all" || (a.channel ?? "all") === channel
  );
}

/** 注册免登录公开访问路由路径（如邮箱验证确认页、公开注册页） */
export function registerPublicRoute(path: string) {
  const norm = path.trim();
  if (norm) {
    publicRouteSet.add(norm);
  }
}

/** 判断目标路径是否为已注册的免登录公开路由 */
export function isPublicRoute(path: string): boolean {
  return publicRouteSet.has(path);
}
