import { $t } from "@/plugins/i18n";
const Layout = () => import("@/layout/index.vue");

export default [
  {
    path: "/login",
    name: "Login",
    component: () => import("@/views/login/index.vue"),
    meta: {
      title: $t("menus.pureLogin"),
      showLink: false
    }
  },
  // 全屏403（无权访问）页面
  {
    path: "/access-denied",
    name: "AccessDenied",
    component: () => import("@/views/error/403.vue"),
    meta: {
      title: $t("menus.pureAccessDenied"),
      showLink: false
    }
  },
  // 全屏500（服务器出错）页面
  {
    path: "/server-error",
    name: "ServerError",
    component: () => import("@/views/error/500.vue"),
    meta: {
      title: $t("menus.pureServerError"),
      showLink: false
    }
  },
  {
    path: "/redirect",
    component: Layout,
    meta: {
      title: $t("status.pureLoad"),
      showLink: false
    },
    children: [
      {
        path: "/redirect/:path(.*)",
        name: "Redirect",
        component: () => import("@/layout/redirect.vue")
      }
    ]
  },
  // 管理员新邮箱链接确认页（免登录访问）
  {
    path: "/sysauth/verify-email",
    name: "AdminVerifyEmail",
    component: () => import("@/views/sysauth/profile/verifyEmail.vue"),
    meta: {
      title: "管理员邮箱验证",
      showLink: false
    }
  },
  // 普通用户新邮箱链接确认页（免登录访问）
  {
    path: "/sysuser/verify-email",
    name: "UserVerifyEmail",
    component: () => import("@/views/sysuser/myprofile/verifyEmail.vue"),
    meta: {
      title: "用户邮箱验证",
      showLink: false
    }
  }
] satisfies Array<RouteConfigsTable>;
