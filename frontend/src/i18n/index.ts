/**
 * 轻量多语言。
 *
 * 为什么不用 vue-i18n：模板默认关闭多语言，而 vue-i18n 打包要 20KB+，
 * 为了一个可能永远不开的功能常驻在包里不划算。这里只做了两件事 ——
 * 查表 + 响应式语言状态，够用且零依赖。
 *
 * 默认关闭时（config/app.yaml 的 i18n.enabled = false）：
 *   只加载 defaultLocale 的词条，语言切换入口不显示，行为和没有 i18n 一样。
 *
 * 开启后：
 *   设置窗口出现语言选择，切换立即生效并写入 localStorage，重启保持。
 *
 * 词条加载是动态 import 的（Vite 会按语言切 chunk），所以加语言不会
 * 让首屏变大。
 */
import { reactive, ref } from "vue";
import { zhCN } from "./locales/zh-CN";

const STORAGE_KEY = "lanlink-locale";

/** 已加载的词条表。用 reactive 是为了动态加载完成后模板能立刻刷新。 */
const messages = reactive<Record<string, Record<string, string>>>({
  // 中文始终预加载：它既是默认语言，也是兜底语言
  "zh-CN": zhCN,
});

const locale = ref("zh-CN");
/** 最近一次成功推给后端的语言（同一语言不重复推，避免多窗口各写一次 locale.json）。 */
let pushedLocale = "";
const enabled = ref(false);
const available = ref<string[]>(["zh-CN"]);
let fallback = "zh-CN";

/** 语言文件按需加载。加新语言就在这里加一行。 */
const loaders: Record<string, () => Promise<Record<string, string>>> = {
  "zh-CN": async () => zhCN,
  "en-US": async () => (await import("./locales/en-US")).enUS,
};

async function loadLocale(l: string): Promise<void> {
  if (messages[l]) return;
  const loader = loaders[l];
  if (!loader) return;
  try {
    messages[l] = await loader();
  } catch (e) {
    // 语言文件缺失不该让界面挂掉 —— 查表时会回退到兜底语言
    console.warn(`[i18n] 加载语言包失败: ${l}`, e);
  }
}

export interface I18nConfig {
  enabled: boolean;
  locale: string;
  fallback: string;
  /** Go 的 slice 映射到 TS 是 string[] | null，别写成 string[] */
  locales: string[] | null;
}

/**
 * 初始化。由 App.vue 在拿到 AppService.GetInfo() 之后调用。
 *
 * 可以重复调用（多窗口、热重载），内部幂等。
 */
export async function initI18n(cfg: I18nConfig | undefined): Promise<void> {
  if (!cfg) return;

  enabled.value = cfg.enabled;
  fallback = cfg.fallback || cfg.locale || "zh-CN";
  available.value = cfg.locales?.length ? cfg.locales : ["zh-CN"];

  let target = cfg.locale || "zh-CN";

  // 只有开启时才尊重用户之前的选择；关着就固定用默认语言
  if (cfg.enabled) {
    const saved = localStorage.getItem(STORAGE_KEY);
    if (saved && available.value.includes(saved)) {
      target = saved;
    }
  }

  if (!available.value.includes(target)) {
    target = cfg.locale || "zh-CN";
  }

  await loadLocale(target);
  locale.value = target;

  document.documentElement.lang = target;

  // 初始化拿到生效语言后同步一次：首次启动就把语言落盘，下次开机托盘
  // 在窗口挂载之前也能按这个语言渲染。
  await pushLocaleToBackend();
}

/** 切换语言。未启用多语言时不做任何事。 */
export async function setLocale(l: string): Promise<void> {
  if (!enabled.value) return;
  if (!available.value.includes(l)) return;
  await loadLocale(l);
  locale.value = l;
  localStorage.setItem(STORAGE_KEY, l);
  document.documentElement.lang = l;
  await pushLocaleToBackend();
}

/**
 * 把当前语言 + 该语言下的 tray.* 译文推给后端。
 *
 * 为什么：托盘文案在 Go 侧渲染，界面语言却只在前端（localStorage）。
 * 后端按项目规则不内置翻译表，所以由前端整段推过去、后端落 locale.json；
 * 下次启动在窗口挂载之前，后端就能按上次的语言把托盘画对。
 * 失败只告警：托盘退回中文默认文案，不该挡住界面。
 */
async function pushLocaleToBackend(): Promise<void> {
  // 多个窗口挂载都会走初始化：语言没变就不必再写一次 locale.json、重建托盘。
  if (pushedLocale === locale.value) return;
  const dict = messages[locale.value] ?? {};
  const labels: Record<string, string> = {};
  for (const [k, v] of Object.entries(dict)) {
    if (k.startsWith("tray.")) labels[k] = v;
  }
  try {
    const { AppService } = await import(
      "../../bindings/github.com/klphp/lanlink/internal/services"
    );
    await AppService.SetLocale(locale.value, labels);
    pushedLocale = locale.value;
  } catch (e) {
    console.warn("[i18n] 同步语言到后端失败（托盘将用默认文案）", e);
  }
}

/**
 * 取词条。
 *
 * 查找顺序：当前语言 → 兜底语言 → 中文 → key 本身。
 * 最后那一步是有意的：漏翻时页面上出现 key（比如 settings.update）比
 * 出现空白更容易定位问题。
 */
export function t(key: string): string {
  return (
    messages[locale.value]?.[key] ??
    messages[fallback]?.[key] ??
    messages["zh-CN"]?.[key] ??
    key
  );
}

/**
 * 翻译**后端返回的错误**。
 *
 * 约定（见 internal/i18n）：后端只发键，不发句子 ——
 *   err.<域>.<名字>            直接查词条
 *   err.<域>.<名字>|<detail>   右边填进词条里的 {detail}
 * 还有一类是稳定短代码（network / rate_limited / no_release / check_failed），
 * 查 err.code.<代码>。
 *
 * 查不到就原样返回 —— 外部服务（模型供应商、GitHub）的报错本来就没有词条，
 * 原样显示比换成一句「出错了」有用得多。
 */
export function tErr(e: unknown): string {
  const raw =
    typeof e === "string" ? e : ((e as any)?.message ?? String(e ?? ""));
  const cut = raw.indexOf("|");
  const head = cut >= 0 ? raw.slice(0, cut) : raw;
  const detail = cut >= 0 ? raw.slice(cut + 1) : "";

  let text = t(head);
  if (text === head) {
    // 不是已知的词条键，可能是 update 包发出的短代码
    const byCode = t(`err.code.${head}`);
    if (byCode !== `err.code.${head}`) text = byCode;
  }
  return detail ? text.replace("{detail}", detail) : text;
}

/** 组件里用这个拿到响应式的 t。 */
export function useI18n() {
  return {
    t,
    tErr,
    locale,
    enabled,
    available,
    setLocale,
  };
}
