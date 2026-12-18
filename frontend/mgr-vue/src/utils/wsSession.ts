import { getToken, isUserLogin } from "@/utils/auth";
import { useUserStoreHook } from "@/store/modules/user";

/** 服务端主动踢线 / 吊销会话时的 RFC 6455 应用关闭码（与 syscore/PnWebSocket/PnWsChat.go 保持一致） */
const WS_CLOSE_SESSION_REVOKED = 4001;

const INITIAL_RETRY_MS = 2000;
const MAX_RETRY_MS = 30000;

let ws: WebSocket | null = null;
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let retryDelay = INITIAL_RETRY_MS;
let manualStop = false;

function buildWsUrl(): string {
  const proto = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${proto}//${window.location.host}/ws`;
}

function clearRetryTimer() {
  if (retryTimer !== null) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
}

function scheduleReconnect() {
  if (manualStop) return;
  clearRetryTimer();
  const delay = retryDelay;
  retryDelay = Math.min(retryDelay * 2, MAX_RETRY_MS);
  retryTimer = setTimeout(() => {
    retryTimer = null;
    connect();
  }, delay);
}

function connect() {
  if (manualStop || isUserLogin()) return;
  const token = getToken()?.accessToken;
  if (!token) return;

  if (
    ws &&
    (ws.readyState === WebSocket.CONNECTING || ws.readyState === WebSocket.OPEN)
  ) {
    return;
  }

  try {
    // 浏览器 WebSocket 握手无法附带自定义 Authorization 头，按后端约定通过子协议传递令牌
    const sock = new WebSocket(buildWsUrl(), [token]);
    ws = sock;

    sock.onopen = () => {
      retryDelay = INITIAL_RETRY_MS;
    };

    sock.onclose = ev => {
      if (ws === sock) {
        ws = null;
      }
      if (manualStop) return;
      if (ev.code === WS_CLOSE_SESSION_REVOKED) {
        useUserStoreHook().forceExpireLogout(
          "您的登录状态已失效（账号已在别处登录、权限变更或被强制下线），请重新登录"
        );
        return;
      }
      // 网络抖动或服务重启时指数退避重连
      scheduleReconnect();
    };

    sock.onerror = () => {
      // 交由 onclose 统一触发退避重连，避免重复调度
    };
  } catch {
    scheduleReconnect();
  }
}

/** 启动管理员实时会话守护 WebSocket（普通用户通道 /ws 不可接入，自动跳过） */
export function startWsSession() {
  if (isUserLogin()) return;
  manualStop = false;
  retryDelay = INITIAL_RETRY_MS;
  connect();
}

/** 主动关闭实时会话 WebSocket 并取消重连（退出登录、401 熔断或卸载布局时调用） */
export function stopWsSession() {
  manualStop = true;
  clearRetryTimer();
  if (ws) {
    const cur = ws;
    ws = null;
    try {
      cur.onclose = null;
      cur.onerror = null;
      cur.close(1000, "client_logout");
    } catch {
      // 忽略已关闭套接字抛错
    }
  }
}
