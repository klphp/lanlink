<script setup lang="ts">
/**
 * 设置视图。只放两件事：主题、更新。
 *
 * 刻意保持窄：设置项越多，真正要改的东西越难找。开发辅助信息（本地接口
 * 地址、怎么加 Nuxt UI 组件）不属于用户设置，已经挪走。
 */
import { computed, nextTick, onMounted, onUnmounted, ref } from "vue";
import { Events } from "@wailsio/runtime";
import { Check, Loader2, Download, AlertCircle, CheckCircle2, Languages } from "@lucide/vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Device } from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { setTheme, useTheme, type ThemeMode } from "../composables/useTheme";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";
import LocalSettingsPanel from "./LocalSettingsPanel.vue";
import DevicePairingPanel from "./DevicePairingPanel.vue";
import SharedDirsPanel from "./SharedDirsPanel.vue";
import RemoteSharedPanel from "./RemoteSharedPanel.vue";
import RemoteSettingsPanel from "./RemoteSettingsPanel.vue";
import McpPanel from "./McpPanel.vue";

type AppInfo = {
  name: string;
  version: string;
  platform: string;
  arch: string;
  serverURL: string;
  /** 标题栏元素显隐，来自 config/windows.yaml 主窗口的配置 */
  showTitle: boolean;
  showSettingsButton: boolean;
  i18n: {
    enabled: boolean;
    locale: string;
    fallback: string;
    /** Go 的 slice 映射到 TS 是可为 null 的 */
    locales: string[] | null;
  };
};

const props = defineProps<{ info: AppInfo | null }>();

const { mode } = useTheme();
const {
  t,
  tErr,
  locale,
  enabled: i18nEnabled,
  available,
  setLocale,
} = useI18n();

// ── 语言 ──
// 只在 i18n 启用且配了多种语言时才显示这一块
const showLanguage = computed(
  () => i18nEnabled.value && (available.value?.length ?? 0) > 1,
);

/** 语言代码 → 显示名。加新语言在这里补一行，没写的就直接显示代码。 */
const localeNames: Record<string, string> = {
  "zh-CN": "简体中文",
  "en-US": "English",
  "ja-JP": "日本語",
  "zh-TW": "繁體中文",
};

// labelKey 而不是 label：语言切换时标签要跟着变，存 key 才能响应式
const themeOptions: { value: ThemeMode; labelKey: string }[] = [
  { value: "system", labelKey: "settings.theme.system" },
  { value: "light", labelKey: "settings.theme.light" },
  { value: "dark", labelKey: "settings.theme.dark" },
];

// ── 远程模式 ──
//
// 进入方式三条（Go 侧和托盘任一条到位都能用）：
//   ① 打开窗口时 URL 带 ?view=settings&remote=<deviceID>
//   ② mount 后调 RemoteSettingsTarget() 取托盘选中的设备（Go 侧正在加，
//      bindings 里可能还没有这个函数 —— 所以是可选调用，找不到就跳过）
//   ③ 本机模式下顶部内联列出的已配对设备（每 5 秒刷新在线状态），点在线那台进远程模式
// 窗口已经开着时托盘切设备走 wails 事件 lanlink:remote-settings（data 是 deviceID）。
const remoteDeviceId = ref("");
const remoteDeviceName = ref("");
const remoteDevices = ref<Device[]>([]);
const remoteDevicesLoading = ref(false);
/** 第一次拉取是否已经回来过：没回来前显示加载态，不闪「没有设备」 */
const remoteDevicesLoaded = ref(false);
const remoteEnterError = ref("");
const isRemote = computed(() => remoteDeviceId.value !== "");

function pickDeviceName(id: string): string {
  return remoteDevices.value.find((d) => d.id === id)?.name || id;
}

function enterRemote(id: string, name?: string) {
  const target = (id ?? "").trim();
  if (!target) return;
  // 远程设置与「共享目录聚焦」互斥：进远程设置就把聚焦收掉。
  sharedFocusId.value = "";
  remoteDeviceId.value = target;
  remoteDeviceName.value = name || pickDeviceName(target);
  remoteEnterError.value = "";
}

function exitRemote() {
  remoteDeviceId.value = "";
  remoteDeviceName.value = "";
  // 回到本机模式立刻刷一次设备在线状态，不用等下一轮 5 秒
  void loadRemoteDevices();
}

async function loadRemoteDevices() {
  // 远程模式下不拉设备列表（也没有入口），定时器照跑但直接跳过
  if (isRemote.value) return;
  if (remoteDevicesLoading.value) return;
  remoteDevicesLoading.value = true;
  try {
    const list = await LanlinkService.ListDevices();
    remoteDevices.value = (Array.isArray(list) ? list : []).filter((d) => d.paired);
    remoteDevicesLoaded.value = true;
    remoteEnterError.value = "";
  } catch (e) {
    remoteEnterError.value = formatError(e);
  } finally {
    remoteDevicesLoading.value = false;
  }
}

/** 在线状态会变（设备上下线、刚配对完），设置窗口常开着时要自己刷。 */
const REMOTE_POLL_MS = 5000;
let remotePollTimer: ReturnType<typeof setInterval> | undefined;

/** 托盘已选中的远程设备：后端是「读后清空」的 pending 语义，取一次少一个。 */
async function pullRemoteTarget(): Promise<boolean> {
  try {
    const id = await LanlinkService.RemoteSettingsTarget();
    if (typeof id === "string" && id.trim()) {
      enterRemote(id);
      return true;
    }
  } catch {
    /* 取不到（绑定没到位/后端未就绪）：不影响本机设置页 */
  }
  return false;
}

let offRemoteEvent: (() => void) | undefined;
let offSharedEvent: (() => void) | undefined;

// ── 共享聚焦模式 ──
//
// 托盘「共享目录 ▸ 某设备」要的是直接看到那台设备的共享目录面板，而不是被
// 本机设置那几块挡在上面（窗口高 420，首屏只露顶部）。所以 sharedFocusId 非空
// 时整页只渲染 RemoteSharedPanel，顶部一条横幅带「返回设置」。
// 托盘那个 pending 值（RemoteSharedTarget，读后清空）只由本视图消费一次，
// RemoteSharedPanel 不再自己读，免得两处抢同一个值。
const sharedFocusId = ref("");
const isSharedFocus = computed(() => sharedFocusId.value !== "");
const sharedFocusName = computed(() =>
  sharedFocusId.value ? pickDeviceName(sharedFocusId.value) : "",
);
/** 聚焦模式下的面板实例（与设置页里那块是同一个组件，但两者只挂一个）。 */
const focusSharedRef = ref<InstanceType<typeof RemoteSharedPanel> | null>(null);
/** 设置页里的那块面板实例（本机模式下由用户自己点设备用）。 */
const remoteSharedRef = ref<InstanceType<typeof RemoteSharedPanel> | null>(null);

function enterSharedFocus(id: string) {
  const target = (id ?? "").trim();
  if (!target) return;
  // 远程设置模式与共享聚焦互斥：进聚焦就把远程设置收掉，返回时回本机设置。
  remoteDeviceId.value = "";
  remoteDeviceName.value = "";
  sharedFocusId.value = target;
}

function exitSharedFocus() {
  sharedFocusId.value = "";
  void loadRemoteDevices();
}

/** 取托盘指定的共享目录目标设备（后端读后清空）；取到了返回设备 ID。 */
async function pullSharedTarget(): Promise<string> {
  try {
    const v = await LanlinkService.RemoteSharedTarget();
    if (typeof v === "string" && v.trim()) return v.trim();
  } catch (e) {
    remoteEnterError.value = formatError(e);
  }
  return "";
}

onMounted(async () => {
  // ① URL 查询参数（托盘打开窗口走这条）
  const fromUrl = new URLSearchParams(location.search).get("remote");
  if (fromUrl) enterRemote(fromUrl);

  // ③ 兜底入口的设备列表（进页面拉一次，之后每 5 秒刷新一次在线状态）
  void loadRemoteDevices();
  remotePollTimer = setInterval(() => void loadRemoteDevices(), REMOTE_POLL_MS);

  // ② 托盘指定的目标设备（后端 pending，读后清空）。URL 已经指定时不再取，
  //    免得旧 pending 把刚点开的设备顶掉。
  if (!fromUrl) await pullRemoteTarget();

  // 托盘「共享目录 ▸ 设备」：pending 值只在这里消费一次，读到就直接进聚焦模式
  // （只渲染那块面板），不再依赖面板自己订阅事件。URL 已经指定设备时同样跳过。
  const sharedId = fromUrl ? "" : await pullSharedTarget();
  if (sharedId) {
    enterSharedFocus(sharedId);
    await nextTick();
    focusSharedRef.value?.openForDevice(sharedId);
  }

  // 窗口已经开着时托盘换设备：事件只是「有变化」的通知，设备 ID 以
  // RemoteSettingsTarget() 取走的为准（读后清空），取不到再用事件带的 data。
  offRemoteEvent = Events.On("lanlink:remote-settings", async (ev: any) => {
    const taken = await pullRemoteTarget();
    if (taken) return;
    const d = ev?.data;
    const id = typeof d === "string" ? d : (d?.deviceID ?? d?.id ?? "");
    if (typeof id === "string" && id.trim()) enterRemote(id);
  });

  // 托盘「共享目录 ▸ 设备」：无论当前是本机设置、远程设置还是已在聚焦模式，
  // 都切到聚焦模式并让面板选中那台设备（远程设置随之退出，两者互斥）。
  offSharedEvent = Events.On("lanlink:remote-shared", async (ev: any) => {
    let id = await pullSharedTarget();
    if (!id) {
      const d = ev?.data;
      const raw =
        typeof d === "string" ? d : (d?.deviceID ?? d?.deviceId ?? d?.id ?? "");
      id = typeof raw === "string" ? raw.trim() : "";
    }
    if (!id) return;
    enterSharedFocus(id);
    await nextTick();
    (focusSharedRef.value ?? remoteSharedRef.value)?.openForDevice(id);
  });
});

onUnmounted(() => {
  offRemoteEvent?.();
  offSharedEvent?.();
  if (remotePollTimer !== undefined) {
    clearInterval(remotePollTimer);
    remotePollTimer = undefined;
  }
});

// ── 更新 ──
type UpdateResult = {
  available: boolean;
  version: string;
  notes: string;
  releaseUrl: string;
  autoInstall: boolean;
};

/** 更新源是否在 config/app.yaml 里配好了。
 *
 *  未配置时不隐藏这一块 —— 按钮该看见就看见，点了给明确提示，比整块
 *  消失让人怀疑「这功能到底有没有」要好。 */
const updateConfigured = ref(false);
const checking = ref(false);
const installing = ref(false);
/** idle | uptodate | available | error */
const state = ref<"idle" | "uptodate" | "available" | "error">("idle");
const result = ref<UpdateResult | null>(null);
const errorMsg = ref("");

async function getUpdateService(): Promise<any> {
  const mod: any = await import(
    "../../bindings/github.com/klphp/lanlink/internal/services"
  );
  return mod.UpdateService;
}

onMounted(async () => {
  try {
    updateConfigured.value = await (await getUpdateService()).Enabled();
  } catch {
    /* bindings 未生成 */
  }
});

async function checkUpdate() {
  if (checking.value) return;

  if (!updateConfigured.value) {
    state.value = "error";
    errorMsg.value = t("settings.updateNotConfiguredMsg");
    return;
  }

  checking.value = true;
  errorMsg.value = "";
  try {
    const svc = await getUpdateService();
    const res: UpdateResult = await svc.Check();
    result.value = res;
    state.value = res.available ? "available" : "uptodate";
  } catch (e: any) {
    // 后端只发键（见 internal/i18n），文案在这里翻；外部服务的原文原样显示
    state.value = "error";
    errorMsg.value = tErr(e);
  } finally {
    checking.value = false;
  }
}

async function installUpdate() {
  if (installing.value) return;
  installing.value = true;
  errorMsg.value = "";
  try {
    await (await getUpdateService()).Install();
    // Windows 上 Install 成功后应用会重启，走不到这里；
    // 其它平台是打开了下载页，停留在这个界面即可。
  } catch (e: any) {
    state.value = "error";
    errorMsg.value = tErr(e);
  } finally {
    installing.value = false;
  }
}
</script>

<template>
  <div class="w-full space-y-4 p-6">
    <!-- ── 共享聚焦模式：托盘「共享目录 ▸ 某设备」直接看到那台设备的面板 ── -->
    <template v-if="isSharedFocus">
      <div
        class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-blue-500/40 bg-blue-500/10 px-4 py-3"
      >
        <div class="flex min-w-0 flex-1 items-center gap-2 text-sm">
          <span class="shrink-0 text-blue-600 dark:text-blue-400">●</span>
          <span class="min-w-0 truncate">
            {{
              t("settings.remote.focusBanner").replace(
                "{device}",
                sharedFocusName || sharedFocusId,
              )
            }}
          </span>
        </div>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border bg-card px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          @click="exitSharedFocus"
        >
          {{ t("settings.remote.focusBack") }}
        </button>
      </div>
      <RemoteSharedPanel ref="focusSharedRef" />
    </template>

    <!-- ── 远程模式 ── -->
    <template v-else-if="isRemote">
      <!-- ── 远程模式横幅 ── -->
      <div
        class="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-blue-500/40 bg-blue-500/10 px-4 py-3"
      >
        <div class="flex min-w-0 flex-1 items-center gap-2 text-sm">
          <span class="shrink-0 text-blue-600 dark:text-blue-400">●</span>
          <span class="min-w-0 truncate">
            {{
              t("settings.remoteSettings.banner").replace(
                "{device}",
                remoteDeviceName || remoteDeviceId,
              )
            }}
          </span>
        </div>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border bg-card px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          @click="exitRemote"
        >
          {{ t("settings.remoteSettings.backLocal") }}
        </button>
      </div>

      <!-- ── 远程模式：只有白名单里的五项 ── -->
      <RemoteSettingsPanel :device-id="remoteDeviceId" />
    </template>

    <!-- ── 本机设置 ── -->
    <template v-else>
      <!-- 远程设置入口（兜底：托盘那条没到位也能进）。
           直接列出已配对设备（每 5 秒刷新一次在线状态）：在线才可点，
           离线照旧显示但置灰，与托盘口径一致。 -->
      <div class="space-y-2">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">{{ t("settings.remoteSettings.entry") }}</div>
            <div class="text-sm text-muted-foreground">
              {{ t("settings.remoteSettings.entryHint") }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
            :disabled="remoteDevicesLoading"
            @click="loadRemoteDevices()"
          >
            {{ remoteDevicesLoading ? t("settings.pairing.refreshing") : t("settings.remote.refresh") }}
          </button>
        </div>

        <div
          v-if="!remoteDevicesLoaded && remoteDevicesLoading"
          class="text-xs text-muted-foreground"
        >
          {{ t("settings.remote.loading") }}
        </div>
        <div
          v-else-if="remoteDevicesLoaded && remoteDevices.length === 0"
          class="text-xs text-muted-foreground"
        >
          {{ t("settings.remote.noDevices") }}
        </div>
        <div v-else class="flex flex-wrap gap-2">
          <button
            v-for="d in remoteDevices"
            :key="d.id"
            type="button"
            class="flex max-w-full shrink-0 items-center gap-2 rounded-md border border-border px-3 py-1.5 text-xs transition-colors"
            :class="
              d.online
                ? 'hover:bg-accent hover:text-accent-foreground'
                : 'cursor-not-allowed opacity-50'
            "
            :disabled="!d.online"
            :title="d.online ? undefined : t('settings.remote.offlineHint')"
            @click="enterRemote(d.id, d.name)"
          >
            <span class="min-w-0 max-w-56 truncate">{{ d.name || d.id }}</span>
            <span
              class="shrink-0 whitespace-nowrap"
              :class="d.online ? 'text-green-600 dark:text-green-400' : 'text-muted-foreground'"
            >
              {{ d.online ? t("settings.pairing.online") : t("settings.pairing.offline") }}
            </span>
          </button>
        </div>
      </div>
      <div
        v-if="remoteEnterError"
        class="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
      >
        <span class="min-w-0 select-text break-all">{{ remoteEnterError }}</span>
      </div>

      <LocalSettingsPanel />

      <!-- ── 设备与配对 ── -->
      <DevicePairingPanel />

      <!-- ── 共享目录 ── -->
      <SharedDirsPanel />

      <!-- ── 其它设备的共享目录 ── -->
      <RemoteSharedPanel ref="remoteSharedRef" />

      <!-- ── MCP 接口 ── -->
      <McpPanel />

      <!-- ── 外观 ── -->
      <div class="rounded-lg border border-border bg-card p-6">
        <h2 class="mb-3 text-sm font-semibold">{{ t("settings.appearance") }}</h2>
        <div class="flex gap-2">
          <button
            v-for="opt in themeOptions"
            :key="opt.value"
            type="button"
            class="flex-1 rounded-md border px-3 py-2 text-xs transition-colors"
            :class="
              mode === opt.value
                ? 'border-primary bg-primary text-primary-foreground'
                : 'border-border text-muted-foreground hover:bg-accent hover:text-accent-foreground'
            "
            @click="setTheme(opt.value)"
          >
            {{ t(opt.labelKey) }}
          </button>
        </div>
      </div>

      <!-- ── 语言 ──
           只有 i18n 启用、且配了两种以上语言时才出现。默认配置下这一块
           完全不存在，界面和没有多语言时一样。 -->
      <div v-if="showLanguage" class="rounded-lg border border-border bg-card p-6">
        <h2 class="mb-1 text-sm font-semibold">{{ t("settings.language") }}</h2>
        <div class="flex flex-wrap gap-2">
          <button
            v-for="l in available"
            :key="l"
            type="button"
            class="flex items-center gap-1.5 rounded-md border px-3 py-2 text-xs transition-colors"
            :class="
              locale === l
                ? 'border-primary bg-primary text-primary-foreground'
                : 'border-border text-muted-foreground hover:bg-accent hover:text-accent-foreground'
            "
            @click="setLocale(l)"
          >
            <Languages v-if="locale === l" :size="12" :stroke-width="1.75" />
            {{ localeNames[l] ?? l }}
          </button>
        </div>
      </div>

      <!-- ── 更新 ── -->
      <div class="rounded-lg border border-border bg-card p-6">
        <div class="mb-3 flex items-baseline justify-between">
          <h2 class="text-sm font-semibold">{{ t("settings.update") }}</h2>
          <span class="font-mono text-xs text-muted-foreground">v{{ props.info?.version ?? "—" }}</span>
        </div>

        <!-- 发现新版本 -->
        <div v-if="state === 'available' && result" class="space-y-3">
          <div class="flex items-center gap-2 text-xs">
            <Download :size="14" class="text-primary" />
            <span>
              {{ t("settings.updateAvailable") }}
              <strong class="font-mono">v{{ result.version }}</strong>
            </span>
          </div>
          <pre
            v-if="result.notes"
            class="max-h-40 overflow-y-auto whitespace-pre-wrap rounded-md bg-muted p-3 font-sans text-xs text-muted-foreground"
            >{{ result.notes }}</pre
          >
          <button
            type="button"
            class="flex w-full items-center justify-center gap-2 rounded-md bg-primary px-3 py-2 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
            :disabled="installing"
            @click="installUpdate"
          >
            <Loader2 v-if="installing" :size="13" class="animate-spin" />
            <Download v-else :size="13" />
            {{
              installing
                ? t("settings.processing")
                : result.autoInstall
                  ? t("settings.downloadAndInstall")
                  : t("settings.goToDownload")
            }}
          </button>
          <p v-if="!result.autoInstall" class="text-xs text-muted-foreground">
            {{ t("settings.downloadHint") }}
          </p>
        </div>

        <!-- 已是最新 -->
        <div
          v-else-if="state === 'uptodate'"
          class="flex items-center gap-2 text-xs text-muted-foreground"
        >
          <CheckCircle2 :size="14" class="text-primary" />
          <span>{{ t("settings.upToDate") }}</span>
        </div>

        <!-- 出错（含网络不通） -->
        <div
          v-else-if="state === 'error'"
          class="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
        >
          <AlertCircle :size="14" class="mt-0.5 shrink-0 text-destructive" />
          <span class="select-text">{{ errorMsg || t("settings.checkFailed") }}</span>
        </div>

        <p v-else class="mb-3 text-xs text-muted-foreground">
          {{
            updateConfigured
              ? t("settings.updateIdle")
              : t("settings.updateNotConfigured")
          }}
        </p>

        <button
          type="button"
          class="mt-3 flex w-full items-center justify-center gap-2 rounded-md border border-border px-3 py-2 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="checking"
          @click="checkUpdate"
        >
          <Loader2 v-if="checking" :size="13" class="animate-spin" />
          <Check v-else :size="13" />
          {{ checking ? t("settings.checking") : t("settings.checkUpdate") }}
        </button>
      </div>
    </template>
  </div>
</template>
