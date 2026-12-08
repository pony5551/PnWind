/**
 * 管理员个人中心页逻辑 hook：负责加载账号详情、管理受信浏览器列表以及开关两步验证（TOTP）。
 */
import dayjs from "dayjs";
import totpForm from "../totp.vue";
import { message } from "@/utils/message";
import { ElMessageBox } from "element-plus";
import { addDialog } from "@/components/ReDialog";
import { deviceDetection } from "@pureadmin/utils";
import { ref, computed, onMounted, h } from "vue";
import type { TotpFormItem } from "./types";
import {
  type ProfileInfo,
  type TrustedBrowser,
  actProfileGet,
  actProfileTotpSetup,
  actProfileTotpEnable,
  actProfileTotpDisable,
  actProfileTrustedList,
  actProfileTrustedDel
} from "@/api/sysauth/profile";

/** 统一格式化 ISO 时间串为本地时间展示 */
const fmtTime = (t?: string | null) =>
  t ? dayjs(t).format("YYYY-MM-DD HH:mm:ss") : "-";

/** 账号来源的显示名：空串是本地账号 */
const authSrcNames = { "": "本地账号", ldap: "LDAP", oidc: "单点登录（OIDC）" };

/** 管理员个人中心页面状态与交互逻辑 */
export function useProfile() {
  const formRef = ref();
  const info = ref<ProfileInfo | null>(null);
  const authSrcName = computed(() => {
    const src = info.value?.auth_src ?? "";
    return authSrcNames[src] ?? src;
  });

  // ─── 受信浏览器 ─────────────────────────────────────────────────────────────
  const trusted = ref<TrustedBrowser[]>([]);
  const loading = ref(true);

  const columns: TableColumnList = [
    { label: "浏览器", prop: "name", minWidth: 160 },
    { label: "地址", prop: "ip", minWidth: 140 },
    {
      label: "登记时间",
      prop: "created_at",
      minWidth: 170,
      formatter: ({ created_at }) => fmtTime(created_at)
    },
    {
      label: "最近使用",
      prop: "last_used_at",
      minWidth: 170,
      formatter: ({ last_used_at }) => fmtTime(last_used_at)
    },
    {
      label: "过期时间",
      prop: "expires_at",
      minWidth: 170,
      formatter: ({ expires_at }) => fmtTime(expires_at)
    },
    { label: "操作", fixed: "right", width: 90, slot: "operation" }
  ];

  /** 拉取当前管理员账号档案与两步验证状态 */
  async function loadInfo() {
    const res = await actProfileGet({}).catch(() => null);
    if (res?.code === 0) {
      info.value = res.data ?? null;
    } else {
      message(res?.message || "获取账号信息失败", { type: "error" });
    }
  }

  /** 拉取当前账号名下已登记的受信浏览器列表 */
  async function loadTrusted() {
    loading.value = true;
    try {
      const res = await actProfileTrustedList({}).catch(() => null);
      if (res?.code === 0) {
        trusted.value = res.data ?? [];
      } else {
        message(res?.message || "获取受信浏览器失败", { type: "error" });
      }
    } finally {
      loading.value = false;
    }
  }

  /** 移除指定受信浏览器记录并刷新列表 */
  async function handleTrustedDel(row: TrustedBrowser) {
    const res = await actProfileTrustedDel({ ids: [row.id] }).catch(() => null);
    if (res?.code === 0) {
      message(res.message || "已移除", { type: "success" });
      loadTrusted();
    } else {
      message(res?.message || "移除失败", { type: "error" });
    }
  }

  // ─── 两步验证 ───────────────────────────────────────────────────────────────
  /** 开启：先要一个新密钥（这时还没入库），弹窗里扫码、输验证码，验过了后端才存 */
  async function openTotpEnable() {
    const res = await actProfileTotpSetup({}).catch(() => null);
    if (res?.code !== 0 || !res.data) {
      message(res?.message || "生成密钥失败", { type: "error" });
      return;
    }
    const formInline: TotpFormItem = {
      secret: res.data.secret,
      url: res.data.url,
      code: ""
    };
    addDialog({
      title: "开启两步验证",
      props: { formInline },
      width: "440px",
      draggable: true,
      fullscreen: deviceDetection(),
      closeOnClickModal: false,
      sureBtnLoading: true,
      contentRenderer: () => h(totpForm, { ref: formRef, formInline: null }),
      beforeSure: (done, { options, closeLoading }) => {
        const cur = options.props.formInline as TotpFormItem;
        formRef.value.getRef().validate(async valid => {
          if (!valid) return closeLoading();
          const r = await actProfileTotpEnable({
            secret: cur.secret,
            code: cur.code
          }).catch(() => null);
          if (r?.code === 0) {
            message(r.message || "两步验证已开启", { type: "success" });
            done();
            loadInfo();
          } else {
            message(r?.message || "开启失败", { type: "error" });
            closeLoading();
          }
        });
      }
    });
  }

  /** 关闭：要输入现在的验证码。关了以后这个账号的受信浏览器由后端一并删掉 */
  function totpDisable() {
    ElMessageBox.prompt(
      "关闭后登录只需要账号密码，受信浏览器也会全部移除。请输入验证器 App 上的 6 位验证码：",
      "关闭两步验证",
      {
        inputPattern: /^\d{6}$/,
        inputErrorMessage: "验证码是 6 位数字",
        inputPlaceholder: "6 位验证码",
        confirmButtonText: "关闭两步验证",
        cancelButtonText: "取消",
        type: "warning",
        closeOnClickModal: false
      }
    )
      .then(async ({ value }) => {
        const res = await actProfileTotpDisable({ code: value }).catch(
          () => null
        );
        if (res?.code === 0) {
          message(res.message || "两步验证已关闭", { type: "success" });
          loadInfo();
          loadTrusted();
        } else {
          message(res?.message || "关闭失败", { type: "error" });
        }
      })
      .catch(() => {});
  }

  onMounted(() => {
    loadInfo();
    loadTrusted();
  });

  return {
    info,
    authSrcName,
    loading,
    columns,
    trusted,
    loadTrusted,
    handleTrustedDel,
    openTotpEnable,
    totpDisable
  };
}
