import { defineStore } from "pinia";
import {
  type userType,
  store,
  router,
  resetRouter,
  routerArrays,
  storageLocal
} from "../utils";
import {
  type UserResult,
  getLogin,
  getLogout,
  getOidcTicket
} from "@/api/user";
import { getUserLogin } from "@/api/sysuser/auth";
import { useMultiTagsStoreHook } from "./multiTags";
import { type DataInfo, setToken, removeToken, userKey } from "@/utils/auth";
import { message } from "@/utils/message";
import { stopWsSession } from "@/utils/wsSession";

/** 全局会话失效跳转防抖锁：避免并发多接口同时 401 弹出多条重复提示 */
let expiringSession = false;
const PUBLIC_NO_REDIRECT_PATHS = [
  "/login",
  "/sysauth/verify-email",
  "/sysuser/verify-email"
];

export const useUserStore = defineStore("pure-user", {
  state: (): userType => ({
    // 头像
    avatar: storageLocal().getItem<DataInfo<number>>(userKey)?.avatar ?? "",
    // 用户id
    userid: storageLocal().getItem<DataInfo<number>>(userKey)?.userid ?? "",
    // 用户名
    username: storageLocal().getItem<DataInfo<number>>(userKey)?.username ?? "",
    // 昵称
    nickname: storageLocal().getItem<DataInfo<number>>(userKey)?.nickname ?? "",
    // 页面级别权限
    roles: storageLocal().getItem<DataInfo<number>>(userKey)?.roles ?? [],
    // 按钮级别权限
    permissions:
      storageLocal().getItem<DataInfo<number>>(userKey)?.permissions ?? [],
    // 前端生成的验证码（按实际需求替换）
    verifyCode: "",
    // 判断登录页面显示哪个组件（0：登录（默认）、1：手机登录、2：二维码登录、3：注册、4：忘记密码）
    currentPage: 0,
    // 是否勾选了登录页的免登录
    isRemembered: false,
    // 登录页的免登录存储几天，默认7天
    loginDay: 7
  }),
  actions: {
    /** 存储头像 */
    SET_AVATAR(avatar: string) {
      this.avatar = avatar;
    },
    /** 存储用户id */
    SET_USERID(userid: string) {
      this.userid = userid;
    },
    /** 存储用户名 */
    SET_USERNAME(username: string) {
      this.username = username;
    },
    /** 存储昵称 */
    SET_NICKNAME(nickname: string) {
      this.nickname = nickname;
    },
    /** 存储角色 */
    SET_ROLES(roles: Array<string>) {
      this.roles = roles;
    },
    /** 存储按钮级别权限 */
    SET_PERMS(permissions: Array<string>) {
      this.permissions = permissions;
    },
    /** 存储前端生成的验证码 */
    SET_VERIFYCODE(verifyCode: string) {
      this.verifyCode = verifyCode;
    },
    /** 存储登录页面显示哪个组件 */
    SET_CURRENTPAGE(value: number) {
      this.currentPage = value;
    },
    /** 存储是否勾选了登录页的免登录 */
    SET_ISREMEMBERED(bool: boolean) {
      this.isRemembered = bool;
    },
    /** 设置登录页的免登录存储几天 */
    SET_LOGINDAY(value: number) {
      this.loginDay = Number(value);
    },
    /** 登入。后端没让登录时把它的响应（code、message）reject 出去：登录页要按 code 区分"已在别处登录" */
    async loginByUsername(data) {
      return new Promise<UserResult>((resolve, reject) => {
        getLogin(data)
          .then(data => {
            if (data.code === 0) {
              setToken(data.data);
              resolve(data);
            } else {
              reject(data);
            }
          })
          .catch(error => {
            reject(error);
          });
      });
    },
    /** 用户（「用户管理」里的用户）登入：{account, password}。和 loginByUsername 一样：成功存令牌，否则把后端的响应 reject 出去 */
    async loginByUser(data: { account: string; password: string }) {
      return new Promise<UserResult>((resolve, reject) => {
        getUserLogin(data)
          .then(data => {
            if (data.code === 0) {
              setToken(data.data);
              resolve(data);
            } else {
              reject(data);
            }
          })
          .catch(error => {
            reject(error);
          });
      });
    },
    /** 单点登录回来后用一次性票登入。和 loginByUsername 一样：成功存令牌，否则把后端的响应 reject 出去 */
    async loginByTicket(data: { ticket: string }) {
      return new Promise<UserResult>((resolve, reject) => {
        getOidcTicket(data)
          .then(data => {
            if (data.code === 0) {
              setToken(data.data);
              resolve(data);
            } else {
              reject(data);
            }
          })
          .catch(error => {
            reject(error);
          });
      });
    },
    /** 主动登出（关闭实时通道并通知后端删除在线 Token 后清理本地状态；接口失败不阻塞本地登出） */
    logOut() {
      stopWsSession();
      getLogout().catch(() => {});
      this.username = "";
      this.userid = "";
      this.roles = [];
      this.permissions = [];
      removeToken();
      useMultiTagsStoreHook().handleTags("equal", [...routerArrays]);
      resetRouter();
      router.push("/login");
    },
    /** 被动会话失效处理（HTTP 401 / WS 4001 踢线 / 本地令牌过期）：去重提示一次并携 redirect 回跳登录页 */
    forceExpireLogout(tip = "登录状态已失效，请重新登录") {
      if (expiringSession) return;
      expiringSession = true;
      stopWsSession();
      const curPath = router.currentRoute.value?.fullPath || "";
      const onPublic = PUBLIC_NO_REDIRECT_PATHS.some(p =>
        curPath.startsWith(p)
      );
      this.username = "";
      this.userid = "";
      this.roles = [];
      this.permissions = [];
      removeToken();
      useMultiTagsStoreHook().handleTags("equal", [...routerArrays]);
      resetRouter();
      if (!onPublic) {
        message(tip, { type: "warning" });
        const query =
          curPath && curPath !== "/" && curPath !== "/welcome"
            ? { redirect: curPath }
            : undefined;
        router.replace({ path: "/login", query }).finally(() => {
          setTimeout(() => {
            expiringSession = false;
          }, 1500);
        });
      } else {
        setTimeout(() => {
          expiringSession = false;
        }, 1500);
      }
    }
  }
});

export function useUserStoreHook() {
  return useUserStore(store);
}
