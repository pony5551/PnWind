import { http } from "@/utils/http";
import type { Result } from "@/api/types";

export interface DashboardStats {
  admin_count: number;
  admin_active: number;
  user_count: number;
  user_active: number;
  online_count: number;
  role_count: number;
  dept_count: number;
  today_logs: number;
  totp_enabled: number;
}

export interface DashboardTrendItem {
  date: string;
  total: number;
  auth: number;
}

export interface DashboardLogItem {
  id: number;
  user_type: number;
  user_id: string;
  type: string;
  events: string;
  details: string;
  ip: string;
  created_at: string;
}

export interface DashboardTaskInfo {
  name: string;
  spec: string;
  paused: boolean;
  running: boolean;
  prevTime: string;
  nextTime: string;
  lastError: string;
  runs: number;
  fails: number;
  skips: number;
}

export interface DashboardRuntime {
  version: string;
  go_version: string;
  os: string;
  arch: string;
  start_time: string;
  uptime_sec: number;
  goroutines: number;
}

export interface AdminDashboardOverview {
  channel: "admin";
  stats: DashboardStats;
  trend: DashboardTrendItem[];
  recent_logs: DashboardLogItem[];
  tasks: DashboardTaskInfo[];
  runtime: DashboardRuntime;
}

export interface UserDashboardOverview {
  channel: "user";
  user_id: string;
  name: string;
  last_login_ip: string;
  last_login_at: string | null;
  created_at: string;
  recent_logs: DashboardLogItem[];
}

export type DashboardOverview = AdminDashboardOverview | UserDashboardOverview;

/** 获取真实工作台概览（按登录身份自动返回管理员或普通用户视图） */
export const actDashboardOverview = () =>
  http.request<Result<DashboardOverview>>(
    "get",
    "/web/sysmgr/dashboard/overview"
  );
