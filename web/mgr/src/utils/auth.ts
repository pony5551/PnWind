import Cookies from "js-cookie";
import { useUserStoreHook } from "@/store/modules/user";
import { storageLocal, isString, isIncludeAllChildren } from "@pureadmin/utils";

export interface DataInfo<T> {
  /** token */
  accessToken: string;
  /** `accessToken`的过期时间（时间戳） */
  expires: T;
  /** 用于调用刷新accessToken的接口时所需的token */
  refreshToken: string;
  /** 头像 */
  avatar?: string;
  /** 用户id */
  userid?: string;
  /** 用户名 */
  username?: string;
  /** 昵称 */
  nickname?: string;
  /** 当前登录用户的角色 */
  roles?: Array<string>;
  /** 当前登录用户的按钮级别权限 */
  permissions?: Array<string>;
  /** 登录的是哪一种人：1 管理员（db_sys_admin），2 用户（db_sys_users）。管理员登录的结果里没有这一项，当 1 */
  usertype?: number;
}

/** 登录的人的种类：管理员、用户（「用户管理」里的用户） */
export const USERTYPE_ADMIN = 1;
export const USERTYPE_USER = 2;

export const userKey = "user-info";
export const TokenKey = "authorized-token";
/**
 * 通过`multiple-tabs`是否在`cookie`中，判断用户是否已经登录系统，
 * 从而支持多标签页打开已经登录的系统后无需再登录。
 * 浏览器完全关闭后`multiple-tabs`将自动从`cookie`中销毁，
 * 再次打开浏览器需要重新登录系统
 * */
export const multipleTabsKey = "multiple-tabs";

/**
 * 获取`token`
 *
 * 令牌放在 localStorage 里，不放 cookie：cookie 不分端口，同一主机名下若部署有其他端口的服务，
 * 其页面脚本读得到同一主机名下的 cookie；localStorage 按"协议 + 主机 + 端口"隔离，不会跨端口共享。
 */
export function getToken(): DataInfo<number> {
  const token = storageLocal().getItem<DataInfo<number>>(TokenKey);
  // 过期的令牌当作没有，退回`user-info`（与放在 cookie 里到期由浏览器自动删掉效果相同）
  if (token && !(token.expires > 0 && token.expires <= Date.now())) {
    return token;
  }
  return storageLocal().getItem(userKey);
}

/**
 * @description 设置`token`以及一些必要信息并采用无感刷新`token`方案
 * 无感刷新：后端返回`accessToken`（访问接口使用的`token`）、`refreshToken`（用于调用刷新`accessToken`的接口时所需的`token`，`refreshToken`的过期时间（比如30天）应大于`accessToken`的过期时间（比如2小时））、`expires`（`accessToken`的过期时间）
 * 将`accessToken`、`expires`、`refreshToken`这三条信息放在key值为authorized-token的localStorage里（不放cookie，原因见`getToken`；过期由`getToken`判断）
 * 将`avatar`、`username`、`nickname`、`roles`、`permissions`、`refreshToken`、`expires`这七条信息放在key值为`user-info`的localStorage里（利用`multipleTabsKey`当浏览器完全关闭后自动销毁）
 */
export function setToken(data: DataInfo<Date>) {
  let expires = 0;
  const { accessToken, refreshToken } = data;
  const { isRemembered, loginDay } = useUserStoreHook();
  expires = new Date(data.expires).getTime(); // 如果后端直接设置时间戳，将此处代码改为expires = data.expires，然后把上面的DataInfo<Date>改成DataInfo<number>即可
  storageLocal().setItem(TokenKey, { accessToken, expires, refreshToken });

  Cookies.set(
    multipleTabsKey,
    "true",
    isRemembered
      ? {
          expires: loginDay
        }
      : {}
  );

  function setUserKey({
    avatar,
    userid,
    username,
    nickname,
    roles,
    permissions,
    usertype
  }) {
    useUserStoreHook().SET_AVATAR(avatar);
    useUserStoreHook().SET_USERID(userid);
    useUserStoreHook().SET_USERNAME(username);
    useUserStoreHook().SET_NICKNAME(nickname);
    useUserStoreHook().SET_ROLES(roles);
    useUserStoreHook().SET_PERMS(permissions);
    storageLocal().setItem(userKey, {
      refreshToken,
      expires,
      avatar,
      userid,
      username,
      nickname,
      roles,
      permissions,
      usertype
    });
  }

  if (data.username && data.roles) {
    const { userid, username, roles } = data;
    setUserKey({
      avatar: data?.avatar ?? "",
      userid: userid ?? "",
      username,
      nickname: data?.nickname ?? "",
      roles,
      permissions: data?.permissions ?? [],
      // 管理员登录的结果里没有 usertype，当 1
      usertype: data?.usertype ?? USERTYPE_ADMIN
    });
  } else {
    const avatar =
      storageLocal().getItem<DataInfo<number>>(userKey)?.avatar ?? "";
    const userid =
      storageLocal().getItem<DataInfo<number>>(userKey)?.userid ?? "";
    const username =
      storageLocal().getItem<DataInfo<number>>(userKey)?.username ?? "";
    const nickname =
      storageLocal().getItem<DataInfo<number>>(userKey)?.nickname ?? "";
    const roles =
      storageLocal().getItem<DataInfo<number>>(userKey)?.roles ?? [];
    const permissions =
      storageLocal().getItem<DataInfo<number>>(userKey)?.permissions ?? [];
    // 刷新令牌的结果里没有这些，留着原来存的
    const usertype =
      storageLocal().getItem<DataInfo<number>>(userKey)?.usertype ??
      USERTYPE_ADMIN;
    setUserKey({
      avatar,
      userid,
      username,
      nickname,
      roles,
      permissions,
      usertype
    });
  }
}

/** 当前登录的是不是用户（「用户管理」里的用户，不是管理员）：看 `user-info` 里存的 usertype，没有的当管理员 */
export function isUserLogin(): boolean {
  return (
    storageLocal().getItem<DataInfo<number>>(userKey)?.usertype ===
    USERTYPE_USER
  );
}

/** 局部更新当前登录人的头像/昵称/用户名（同步写 Pinia 与 localStorage，刷新页面后仍保持一致） */
export function patchUserInfo(
  patch: Partial<Pick<DataInfo<number>, "avatar" | "nickname" | "username">>
) {
  const store = useUserStoreHook();
  if (patch.avatar !== undefined) store.SET_AVATAR(patch.avatar);
  if (patch.nickname !== undefined) store.SET_NICKNAME(patch.nickname);
  if (patch.username !== undefined) store.SET_USERNAME(patch.username);
  const saved = storageLocal().getItem<DataInfo<number>>(userKey);
  if (saved) {
    storageLocal().setItem(userKey, { ...saved, ...patch });
  }
}

/** 删除`token`以及key值为`user-info`的localStorage信息 */
export function removeToken() {
  storageLocal().removeItem(TokenKey);
  Cookies.remove(TokenKey); // 早期版本把令牌放在 cookie 里：留着的一并清掉
  Cookies.remove(multipleTabsKey);
  storageLocal().removeItem(userKey);
}

/** 格式化token（jwt格式） */
export const formatToken = (token: string): string => {
  return "Bearer " + token;
};

/** 是否有按钮级别的权限（根据登录接口返回的`permissions`字段进行判断）*/
export const hasPerms = (value: string | Array<string>): boolean => {
  if (!value) return false;
  const allPerms = "*:*:*";
  const { permissions } = useUserStoreHook();
  if (!permissions) return false;
  if (permissions.length === 1 && permissions[0] === allPerms) return true;
  const isAuths = isString(value)
    ? permissions.includes(value)
    : isIncludeAllChildren(value, permissions);
  return isAuths ? true : false;
};
