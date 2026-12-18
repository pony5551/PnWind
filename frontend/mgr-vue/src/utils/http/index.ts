import Axios, {
  type AxiosInstance,
  type AxiosRequestConfig,
  type CustomParamsSerializer
} from "axios";
import type {
  PureHttpError,
  RequestMethods,
  PureHttpResponse,
  PureHttpRequestConfig
} from "./types.d";
import { stringify } from "qs";
import { getToken, formatToken } from "@/utils/auth";
import { useUserStoreHook } from "@/store/modules/user";

const defaultConfig: AxiosRequestConfig = {
  // 请求超时时间
  timeout: 10000,
  headers: {
    Accept: "application/json, text/plain, */*",
    "Content-Type": "application/json",
    "X-Requested-With": "XMLHttpRequest",
    "X-Pwd-Mode": "plain"
  },
  // 数组格式参数序列化（https://github.com/axios/axios/issues/5142）
  paramsSerializer: {
    serialize: stringify as unknown as CustomParamsSerializer
  }
};

/** 无需附带令牌的公开接口后缀白名单 */
const AUTH_WHITELIST = [
  "/login",
  "/config",
  "/oidcticket",
  "/oidclogin",
  "/oidccallback"
];

/** 后端令牌无效/被踢的业务错误码（对应 syscore/utils/mgr_define.go） */
const TOKEN_EXPIRED_CODES = new Set([-10009, -10010]);

class PureHttp {
  constructor() {
    this.httpInterceptorsRequest();
    this.httpInterceptorsResponse();
  }

  /** 初始化配置对象 */
  private static initConfig: PureHttpRequestConfig = {};

  /** 保存当前`Axios`实例对象 */
  private static axiosInstance: AxiosInstance = Axios.create(defaultConfig);

  /** 请求拦截 */
  private httpInterceptorsRequest(): void {
    PureHttp.axiosInstance.interceptors.request.use(
      async (config: PureHttpRequestConfig): Promise<any> => {
        if (typeof config.beforeRequestCallback === "function") {
          config.beforeRequestCallback(config);
          return config;
        }
        if (PureHttp.initConfig.beforeRequestCallback) {
          PureHttp.initConfig.beforeRequestCallback(config);
          return config;
        }
        const reqUrl = config.url ?? "";
        if (AUTH_WHITELIST.some(suffix => reqUrl.endsWith(suffix))) {
          return config;
        }
        const data = getToken();
        if (data?.accessToken) {
          const expiresAt = Number(data.expires);
          if (expiresAt > 0 && expiresAt <= Date.now()) {
            useUserStoreHook().forceExpireLogout("登录已过期，请重新登录");
            return Promise.reject(new Error("token_expired"));
          }
          config.headers["Authorization"] = formatToken(data.accessToken);
        }
        return config;
      },
      error => {
        return Promise.reject(error);
      }
    );
  }

  /** 响应拦截：统一处理 HTTP 401 与后端令牌失效码（-10009/-10010） */
  private httpInterceptorsResponse(): void {
    const instance = PureHttp.axiosInstance;
    instance.interceptors.response.use(
      (response: PureHttpResponse) => {
        const $config = response.config;
        if (typeof $config.beforeResponseCallback === "function") {
          $config.beforeResponseCallback(response);
          return response.data;
        }
        if (PureHttp.initConfig.beforeResponseCallback) {
          PureHttp.initConfig.beforeResponseCallback(response);
          return response.data;
        }
        return response.data;
      },
      (error: PureHttpError) => {
        const $error = error;
        $error.isCancelRequest = Axios.isCancel($error);
        const status = $error.response?.status;
        const body = $error.response?.data as
          | { code?: number; message?: string }
          | undefined;
        const reqUrl = $error.config?.url ?? "";
        const isLogoutReq = reqUrl.endsWith("/logout");
        const isPublicReq = AUTH_WHITELIST.some(s => reqUrl.endsWith(s));
        if (
          !isLogoutReq &&
          !isPublicReq &&
          (status === 401 ||
            (typeof body?.code === "number" &&
              TOKEN_EXPIRED_CODES.has(body.code)))
        ) {
          const tip =
            body?.code === -10009
              ? "登录会话已失效（可能已在别处登录或被强制下线），请重新登录"
              : body?.message || "登录状态已失效，请重新登录";
          useUserStoreHook().forceExpireLogout(tip);
        }
        return Promise.reject($error);
      }
    );
  }

  /** 通用请求工具函数 */
  public request<T>(
    method: RequestMethods,
    url: string,
    param?: AxiosRequestConfig,
    axiosConfig?: PureHttpRequestConfig
  ): Promise<T> {
    const config = {
      method,
      url,
      ...param,
      ...axiosConfig
    } as PureHttpRequestConfig;

    return new Promise((resolve, reject) => {
      PureHttp.axiosInstance
        .request(config)
        .then((response: undefined) => {
          resolve(response);
        })
        .catch(error => {
          reject(error);
        });
    });
  }

  /** 单独抽离的`post`工具函数 */
  public post<T, P>(
    url: string,
    params?: AxiosRequestConfig<P>,
    config?: PureHttpRequestConfig
  ): Promise<T> {
    return this.request<T>("post", url, params, config);
  }

  /** 单独抽离的`get`工具函数 */
  public get<T, P>(
    url: string,
    params?: AxiosRequestConfig<P>,
    config?: PureHttpRequestConfig
  ): Promise<T> {
    return this.request<T>("get", url, params, config);
  }
}

export const http = new PureHttp();
