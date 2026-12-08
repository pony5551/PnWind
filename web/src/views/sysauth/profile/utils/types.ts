/** 开启两步验证的弹窗：密钥、otpauth 地址（画成二维码）和用户输入的验证码 */
interface TotpFormItem {
  secret: string;
  url: string;
  code: string;
}
interface TotpFormProps {
  formInline: TotpFormItem;
}

export type { TotpFormItem, TotpFormProps };
