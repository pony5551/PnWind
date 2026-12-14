interface FormItemProps {
  id: number;
  /** 菜单分组（0 后台的管理菜单，1 用户菜单）；有上级菜单的跟着上级走，后端以上级的为准 */
  menuClass: number;
  /** 菜单类型（0代表菜单、1代表iframe、2代表外链、3代表按钮、4代表Tab菜单）*/
  menuType: number;
  higherMenuOptions: Record<string, unknown>[];
  parentId: number;
  title: string;
  name: string;
  path: string;
  component: string;
  rank: number;
  redirect: string;
  icon: string;
  extraIcon: string;
  enterTransition: string;
  leaveTransition: string;
  activePath: string;
  auths: string;
  frameSrc: string;
  frameLoading: boolean;
  keepAlive: boolean;
  hiddenTag: boolean;
  fixedTag: boolean;
  showLink: boolean;
  showParent: boolean;
  loged: boolean;
}
interface FormProps {
  formInline: FormItemProps;
}

export type { FormItemProps, FormProps };
