import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "ARTEX-IoV",
  version: packageJson.version,
  copyright: `© ${currentYear}, ARTEX-IoV.`,
  // 站点 logo：换图后把 V 值加一，浏览器就不会继续用旧缓存。
  // logo 是完整标识（含 ARTEX-IoV 字标，用于登录/初始化页）；
  // logoMark 只有图形部分（侧边栏 40px 处用，字标在那种尺寸下不可读）。
  logo: "/logo.png?v=3",
  logoMark: "/logo-mark.png?v=3",
  meta: {
    title: "ARTEX-IoV — 车联网与固件漏洞挖掘控制台",
    description: "LLM 多 agent 驱动的自主渗透与固件漏洞挖掘控制台",
  },
};
