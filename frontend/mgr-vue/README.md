# PnWind 管理前端（`PnWind Vue Core`）

PnWind 配套管理前端基于 Vue 3、Vite、TypeScript、Element Plus、Pinia 与 Tailwind CSS 构建（脱胎于 `vue-pure-admin` 7.0.0 并完成深度精简与底座原语化），构建产物输出至 `dist/mgr/`，部署至后端运行目录 `_bin/public/mgr/`（访问路径 `/mgr/`）。

## 环境要求

- Node.js `^20.19.0` 或 `>=22.13.0`
- pnpm `>=9`

## 常用命令

在 `frontend/mgr-vue/` 目录下执行：

```sh
pnpm install      # 安装依赖
pnpm dev          # 启动开发服务器（8848 端口，自动将 /web 与 /ws 代理到 http://127.0.0.1:9001）
pnpm typecheck    # TypeScript 与 Vue 模板类型检查
pnpm build        # 生产构建，产物输出至 dist/mgr/
```

## 目录结构

```text
src/
├── api/
│   ├── sysauth/              # 管理员登录与管理员个人中心接口
│   ├── sysmgr/               # 8 个系统管理页与工作台概览接口（地址常量见 sysmgr_define.ts）
│   └── sysuser/              # 普通用户登录与用户个人中心接口（地址常量见 sysuser_define.ts）
├── components/
│   ├── PnAuthBtn/            # 按钮级权限守卫（兼容 KeepAlive、支持 superOnly 与 popconfirm 二次确认）
│   ├── PnFilterBar/          # 筛选检索条（支持回车提交、重置与可选 URL Query 双向同步）
│   ├── PnCrudPage/           # 通用 CRUD 页面骨架
│   └── PnCommandPalette/     # 全局 Ctrl+K / Cmd+K 命令与拼音路由跳转面板
├── core/
│   └── registry.ts           # 前端插槽注册中心（工作台卡片 / 全局命令 / 基础设置扩展标签页）
├── views/
│   ├── login/                # 管理员与普通用户双通道登录页（支持本地/LDAP/OIDC/TOTP/受信浏览器）
│   ├── welcome/              # 通道隔离真实聚合工作台（KPI / 近 7 日趋势 / 最新日志 / 任务监控 / 扩展槽）
│   ├── sysauth/profile/      # 管理员个人中心（个人信息 / 偏好设置 / 安全设置与动态安全评分）
│   ├── sysuser/myprofile/    # 普通用户个人中心（与管理员端完全隔离）
│   └── sysmgr/               # 基础设置、管理员、角色、菜单、部门、在线用户、操作日志、用户
└── utils/
    ├── http/                 # Axios 封装（携带 X-Pwd-Mode: plain、全局 401 防抖强退与 ?redirect= 回跳）
    └── wsSession.ts          # 管理端 /ws 实时会话守护（收到关闭码 4001 即时弹窗退出）
```

## 业务扩展插槽（无需修改底座页面）

下游业务模块可在初始化入口（如 `src/main.ts` 或业务模块注册文件）调用 `src/core/registry.ts` 提供的注册函数：

```ts
import {
  registerDashboardWidget,
  registerCommand,
  registerSettingTab
} from "@/core/registry";

// 1. 向工作台注入业务卡片（channel 支持 "admin" | "user" | "all"）
registerDashboardWidget({
  id: "biz.summary",
  title: "业务概览",
  component: BizSummaryCard,
  span: 12,
  order: 20,
  channel: "admin"
});

// 2. 向全局 Ctrl+K 命令面板注入快捷动作
registerCommand({
  id: "biz.new-task",
  title: "新建待办",
  group: "业务操作",
  keywords: ["todo", "task", "create"],
  handler: () => router.push("/biz/demo/todo/index")
});

// 3. 向「基础设置」Schema 分组视图注入自定义扩展标签页
registerSettingTab({
  id: "biz.custom",
  title: "业务高级配置",
  component: BizCustomSettingTab,
  order: 60
});
```

## 认证与安全约定

- **双轨口令协议**：HTTP 客户端默认携带 `X-Pwd-Mode: plain` 请求头，配合 HTTPS 直接提交明文密码，由后端统一使用 Argon2id 校验存储并自动原地升级存量账号摘要。
- **双通道隔离**：管理员（`usertype = 1`）与普通用户（`usertype = 2`）分别使用独立菜单分组、独立个人中心与隔离工作台视图；`/ws` 仅在管理员通道连接。
- **KeepAlive 权限守卫**：页面内按钮权限应优先使用 `<PnAuthBtn>` 或在 `setup` 顶层一次性捕获 `hasAuth(...)`，避免切页时读取到其他路由的 `meta.auths`。

## 致谢与许可证

本前端基于 [vue-pure-admin](https://github.com/pure-admin/vue-pure-admin)（MIT License）裁剪与重构，原始许可证保留于 [LICENSE](./LICENSE)。
