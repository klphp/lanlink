<script setup lang="ts">
/**
 * 本机设置面板（设置窗口顶部两块：只能在本机改的权限 + 常规）。
 *
 * 数据走 LanlinkService.GetSettings / UpdateSettings（整体读写）：只改本页面
 * 涉及的字段，其余字段原样回传，别把别处的设置抹掉。取值校验归后端，前端
 * 不重复校验，失败时把后端原文显示出来。
 */
import { computed, onMounted, onUnmounted, ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Settings } from "../../bindings/github.com/klphp/lanlink/internal/settings/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

const settings = ref<Settings | null>(null);
const loading = ref(true);
const saving = ref(false);
const errorMsg = ref("");

const configModes = ["local", "follow"] as const;
const opPermissions = ["allow", "deny"] as const;

const configMode = computed(() => settings.value?.configMode ?? "local");
const opPermission = computed(() => settings.value?.opPermission ?? "allow");

function showError(e: unknown) {
  errorMsg.value = formatError(e);
}

/** 请求序号：load() 与事件触发的 reloadFromEvent() 共用，晚到的旧响应一律丢弃。 */
let loadSeq = 0;

async function load() {
  const seq = ++loadSeq;
  loading.value = true;
  try {
    const s = await LanlinkService.GetSettings();
    if (seq !== loadSeq) return;
    settings.value = s;
    // 成功拿到新数据就把上一次的失败提示清掉，别让旧红字和新值并存
    errorMsg.value = "";
  } catch (e) {
    if (seq !== loadSeq) return;
    showError(e);
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

async function save() {
  if (!settings.value || saving.value) return;
  saving.value = true;
  errorMsg.value = "";
  try {
    await LanlinkService.UpdateSettings(settings.value);
  } catch (e) {
    // 先把失败原文留下来：下面的 load() 成功后会清 errorMsg（清旧红字那段逻辑），
    // 直接 showError 再 load 会把这次保存的失败提示一并抹掉。
    const msg = formatError(e);
    await load();
    errorMsg.value = msg;
  } finally {
    saving.value = false;
  }
}

function setConfigMode(mode: string) {
  if (!settings.value || settings.value.configMode === mode) return;
  settings.value = { ...settings.value, configMode: mode };
  void save();
}

function setOpPermission(mode: string) {
  if (!settings.value || settings.value.opPermission === mode) return;
  settings.value = { ...settings.value, opPermission: mode };
  void save();
}

function toggleAutoStart() {
  if (!settings.value) return;
  settings.value = { ...settings.value, autoStart: !settings.value.autoStart };
  void save();
}

// 「允许截取本机屏幕」：关掉后任何对方设备都取不到本机屏幕（后端在
// screen.capture / screen.displays 处直接回 err.screenshot.disabled）。
// 打开时若本机还没有系统「屏幕录制」授权，后端会弹系统授权框并打开
// 系统设置对应的面板，这里提示一句「授权后请重启应用」。
const screenPermNotice = ref("");

async function toggleScreenCapture() {
  if (!settings.value) return;
  const next = !settings.value.allowScreenCapture;
  settings.value = { ...settings.value, allowScreenCapture: next };
  screenPermNotice.value = "";
  await save();
  if (!next || errorMsg.value) return;
  try {
    const granted = await LanlinkService.GuideScreenPermission();
    if (!granted) screenPermNotice.value = t("settings.local.screenPermissionNotice");
  } catch {
    /* 引导失败不拦用户改设置 */
  }
}

const editingName = ref(false);
const nameDraft = ref("");

const pickingDir = ref(false);
const pickingShotDir = ref(false);

function startEditName() {
  nameDraft.value = settings.value?.deviceName ?? "";
  editingName.value = true;
}

async function commitName() {
  if (!settings.value || !editingName.value) return;
  editingName.value = false;
  const next = nameDraft.value.trim();
  if (next === settings.value.deviceName) return;
  settings.value = { ...settings.value, deviceName: next };
  await save();
}

// 选目录走 Go 绑定方法（前端没有原生目录选择 API）：用户取消返回空串，不报错。
async function pickReceiveDir() {
  if (!settings.value || pickingDir.value) return;
  pickingDir.value = true;
  errorMsg.value = "";
  try {
    const picked = await LanlinkService.PickReceiveDir();
    if (picked && picked !== settings.value.receiveDir) {
      settings.value = { ...settings.value, receiveDir: picked };
      await save();
    }
  } catch (e) {
    showError(e);
  } finally {
    pickingDir.value = false;
  }
}

// 截图保存位置：同接收目录，选到的是绝对路径，原样写进 settings.screenshotDir。
async function pickScreenshotDir() {
  if (!settings.value || pickingShotDir.value) return;
  pickingShotDir.value = true;
  errorMsg.value = "";
  try {
    const picked = await LanlinkService.PickScreenshotDir();
    if (picked && picked !== settings.value.screenshotDir) {
      settings.value = { ...settings.value, screenshotDir: picked };
      await save();
    }
  } catch (e) {
    showError(e);
  } finally {
    pickingShotDir.value = false;
  }
}

/** 用户正在改或正在存：别拿外部推过来的值覆盖输入。 */
function isUserEditing(): boolean {
  return saving.value || editingName.value || pickingDir.value || pickingShotDir.value;
}

/**
 * 响应 lanlink:settings-changed（本机设置/共享目录被改：托盘、MCP、其它窗口或
 * 另一台设备通过可信通道改了本机）。只做静默重拉，**不弹任何提示**：失败只记
 * console.warn（界面上的错误横幅归用户自己的操作，后台同步失败不该把它点亮）。
 * 用户正在编辑时跳过这一次，等他自己保存或取消后的下一次事件再同步。
 */
async function reloadFromEvent() {
  if (isUserEditing()) return;
  // 自己的 load() 还在飞：让它的 finally 负责收尾 loading，别抢走 loadSeq
  if (loading.value) return;
  const seq = ++loadSeq;
  try {
    const s = await LanlinkService.GetSettings();
    // 拉取期间用户可能又开始编辑：晚到的响应同样不覆盖输入
    if (seq !== loadSeq) return;
    if (isUserEditing()) return;
    settings.value = s;
    errorMsg.value = "";
  } catch (e) {
    console.warn("settings-changed 重拉本机设置失败", e);
  }
}

let offSettingsChanged: (() => void) | undefined;

onMounted(() => {
  void load();
  offSettingsChanged = Events.On("lanlink:settings-changed", () => {
    void reloadFromEvent();
  });
});

onUnmounted(() => {
  offSettingsChanged?.();
  offSettingsChanged = undefined;
});
</script>

<template>
  <div class="space-y-4">
    <!-- 顶部：只能在本机修改的两项 -->
    <div class="rounded-lg border border-border bg-card p-6">
      <div class="mb-3">
        <h2 class="text-sm font-semibold">{{ t("settings.local.title") }}</h2>
      </div>

      <div class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="text-sm font-medium">{{ t("settings.local.configMode") }}</div>
            <div class="text-xs text-muted-foreground">{{ t("settings.local.configModeHint") }}</div>
          </div>
          <div class="inline-flex shrink-0 rounded-md border border-border p-0.5">
            <button
              v-for="m in configModes"
              :key="m"
              type="button"
              class="whitespace-nowrap rounded px-3 py-1 text-xs transition-colors"
              :class="
                configMode === m
                  ? 'bg-primary text-primary-foreground'
                  : 'text-muted-foreground hover:bg-accent hover:text-accent-foreground'
              "
              :disabled="loading || saving || !settings"
              @click="setConfigMode(m)"
            >
              {{ t(`settings.local.configMode.${m}`) }}
            </button>
          </div>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="text-sm font-medium">{{ t("settings.local.opPermission") }}</div>
            <div class="text-xs text-muted-foreground">{{ t("settings.local.opPermissionHint") }}</div>
          </div>
          <div class="inline-flex shrink-0 rounded-md border border-border p-0.5">
            <button
              v-for="p in opPermissions"
              :key="p"
              type="button"
              class="whitespace-nowrap rounded px-3 py-1 text-xs transition-colors"
              :class="
                opPermission === p
                  ? 'bg-primary text-primary-foreground'
                  : 'text-muted-foreground hover:bg-accent hover:text-accent-foreground'
              "
              :disabled="loading || saving || !settings"
              @click="setOpPermission(p)"
            >
              {{ t(`settings.local.opPermission.${p}`) }}
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- 两条提示各自独立显示，同时成立时都显示 -->
    <div
      v-if="configMode === 'follow'"
      class="flex items-start gap-2 rounded-md border border-blue-500/40 bg-blue-500/10 px-3 py-2 text-xs text-blue-600 dark:text-blue-400"
    >
      <span class="mt-0.5 shrink-0">●</span>
      <span class="min-w-0">{{ t("settings.local.followBanner") }}</span>
    </div>
    <div
      v-if="opPermission === 'deny'"
      class="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive"
    >
      <span class="mt-0.5 shrink-0">●</span>
      <span class="min-w-0">{{ t("settings.local.denyBanner") }}</span>
    </div>

    <!-- 常规 -->
    <div class="rounded-lg border border-border bg-card p-6">
      <h2 class="mb-3 text-sm font-semibold">{{ t("settings.general.title") }}</h2>

      <div class="space-y-4">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0">
            <div class="text-sm font-medium">{{ t("settings.local.autoStart") }}</div>
          </div>
          <button
            type="button"
            role="switch"
            :aria-checked="settings?.autoStart ?? false"
            class="relative h-5 w-9 shrink-0 rounded-full transition-colors"
            :class="settings?.autoStart ? 'bg-primary' : 'bg-muted'"
            :disabled="loading || saving || !settings"
            @click="toggleAutoStart"
          >
            <span
              class="absolute top-0.5 h-4 w-4 rounded-full bg-white transition-all"
              :class="settings?.autoStart ? 'left-[18px]' : 'left-0.5'"
            />
          </button>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">{{ t("settings.local.allowScreenCapture") }}</div>
            <div class="text-xs text-muted-foreground">{{ t("settings.local.allowScreenCaptureHint") }}</div>
          </div>
          <button
            type="button"
            class="relative h-5 w-9 shrink-0 rounded-full border border-border transition-colors"
            :class="settings?.allowScreenCapture ? 'bg-primary' : 'bg-muted'"
            :aria-pressed="!!settings?.allowScreenCapture"
            :disabled="loading || saving || !settings"
            @click="toggleScreenCapture"
          >
            <span
              class="absolute top-0.5 h-4 w-4 rounded-full bg-white transition-all"
              :class="settings?.allowScreenCapture ? 'left-[18px]' : 'left-0.5'"
            />
          </button>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">{{ t("settings.local.deviceName") }}</div>
            <input
              v-if="editingName"
              v-model="nameDraft"
              type="text"
              class="mt-1 w-full rounded-md border border-border bg-background px-2 py-1 text-xs"
              :placeholder="t('settings.local.deviceName')"
              @keydown.enter="commitName"
              @keydown.esc="editingName = false"
              @blur="commitName"
            />
            <div v-else class="truncate text-xs text-muted-foreground">
              {{ settings?.deviceName || t("settings.local.deviceNameEmpty") }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="loading || saving || !settings"
            @click="startEditName"
          >
            {{ t("settings.local.edit") }}
          </button>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">{{ t("settings.local.receiveDir") }}</div>
            <div class="truncate font-mono text-xs text-muted-foreground">
              {{ settings?.receiveDir || "—" }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="loading || saving || pickingDir || !settings"
            @click="pickReceiveDir"
          >
            {{ t("settings.local.change") }}
          </button>
        </div>

        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">{{ t("settings.local.screenshotDir") }}</div>
            <div class="truncate font-mono text-xs text-muted-foreground">
              {{ settings?.screenshotDir || "—" }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="loading || saving || pickingShotDir || !settings"
            @click="pickScreenshotDir"
          >
            {{ t("settings.local.change") }}
          </button>
        </div>
      </div>
    </div>

    <div
      v-if="screenPermNotice"
      class="flex items-start gap-2 rounded-md border border-blue-500/40 bg-blue-500/10 px-3 py-2 text-xs text-blue-600 dark:text-blue-400"
    >
      <span class="mt-0.5 shrink-0">●</span>
      <span class="min-w-0">{{ screenPermNotice }}</span>
    </div>

    <div
      v-if="errorMsg"
      class="flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
    >
      <span class="select-text break-all">{{ errorMsg }}</span>
    </div>
  </div>
</template>
