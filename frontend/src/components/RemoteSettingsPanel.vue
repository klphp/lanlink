<script setup lang="ts">
/**
 * 远程模式下的设置表单：改的是那台设备的设置（走可信通道 settings.get / settings.set）。
 *
 * 白名单里的项（见 internal/settings/remote.go 的 remoteWhitelist）：设备名、接收目录、
 * 截图目录、MCP 开关。截图格式（固定 png）、剪贴板条数（固定 99）、配置修改权限 /
 * 操作权限 / 开机自启动等都不在这里出现。
 * 那台设备的共享目录权限单独走 share.setAccess 通道（RemoteSharedDirs /
 * RemoteSetSharedDirAccess）：点档位立即生效并重新拉取，不随下面「保存」提交。
 * 读写口径：
 *   · 进面板先 RemoteGetSettings 拉一次，表单以后端返回为准，不拿本机设置顶替；
 *   · 保存时只把改动过的字段组成 patch 送 RemoteSetSettings，没碰过的字段不覆盖；
 *     成功后重新拉一次，以那台设备落盘后的值为准；
 *   · 取值校验归后端，前端不重复校验，失败原文交给 formatError 显示。
 */
import { computed, onMounted, onUnmounted, ref, watch } from "vue";
import { Events } from "@wailsio/runtime";
import { AlertCircle, Check, Loader2 } from "@lucide/vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Settings } from "../../bindings/github.com/klphp/lanlink/internal/settings/models.js";
import type { Entry as SharedEntry } from "../../bindings/github.com/klphp/lanlink/internal/shared/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";
import RemoteDirPicker from "./RemoteDirPicker.vue";

const props = defineProps<{ deviceId: string }>();

const { t } = useI18n();

const loading = ref(true);
const saving = ref(false);
/** 当前正在给哪个字段选目录（空串 = 选择器关着） */
const pickerFor = ref<"" | "receiveDir" | "screenshotDir">("");
const loadError = ref("");
const actionError = ref("");
const savedMsg = ref("");
/** 那台设备当前落盘的设置（patch 基线） */
const original = ref<Settings | null>(null);
/** 表单里的草稿 */
const draft = ref<Settings | null>(null);
/** 只允许远程改的字段（其余字段后端一律拒绝，带上就整单失败）。 */
type RemotePatch = {
  receiveDir?: string;
  screenshotDir?: string;
  deviceName?: string;
  mcpEnabled?: boolean;
};

function buildPatch(): RemotePatch {
  const o = original.value;
  const d = draft.value;
  const patch: RemotePatch = {};
  if (!o || !d) return patch;
  if (d.receiveDir !== o.receiveDir) patch.receiveDir = d.receiveDir;
  if (d.screenshotDir !== o.screenshotDir) patch.screenshotDir = d.screenshotDir;
  if (d.deviceName !== o.deviceName) patch.deviceName = d.deviceName;
  if (d.mcpEnabled !== o.mcpEnabled) patch.mcpEnabled = d.mcpEnabled;
  return patch;
}

const dirty = computed(() => Object.keys(buildPatch()).length > 0);

let loadSeq = 0;

async function load() {
  const seq = ++loadSeq;
  loading.value = true;
  loadError.value = "";
  try {
    const s = await LanlinkService.RemoteGetSettings(props.deviceId);
    // 换设备时晚到的上一次响应直接丢掉，别把新设备的表单盖成旧值
    if (seq !== loadSeq) return;
    original.value = { ...s };
    draft.value = { ...s };
  } catch (e) {
    if (seq !== loadSeq) return;
    loadError.value = formatError(e);
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

async function save() {
  if (saving.value || !draft.value) return;
  const patch = buildPatch();
  if (Object.keys(patch).length === 0) {
    savedMsg.value = t("settings.remoteSettings.noChanges");
    return;
  }
  saving.value = true;
  actionError.value = "";
  savedMsg.value = "";
  try {
    await LanlinkService.RemoteSetSettings(props.deviceId, patch);
    // 重新拉一次：以那台设备落盘后的值为准，同时把 patch 基线对齐
    await load();
    savedMsg.value = t("settings.remoteSettings.saved");
  } catch (e) {
    actionError.value = formatError(e);
  } finally {
    saving.value = false;
  }
}

// ── 那台设备的共享目录权限（立即生效，不走上面的 patch） ──
/** 权限取值，与 internal/shared 的 ro / rw / modify 一一对应。 */
const accessOptions = ["ro", "rw", "modify"] as const;
type Access = (typeof accessOptions)[number];

const sharedDirs = ref<SharedEntry[]>([]);
const sharedLoading = ref(true);
const sharedError = ref("");
const sharedUpdated = ref("");
/** 正在改档的目录 path（空串 = 没有在改） */
const sharedBusy = ref("");
const sharedRowErrors = ref<Record<string, string>>({});

function normalizedAccess(v: string): Access | "" {
  return (accessOptions as readonly string[]).includes(v) ? (v as Access) : "";
}

let sharedSeq = 0;

async function loadShared() {
  const seq = ++sharedSeq;
  sharedLoading.value = true;
  sharedError.value = "";
  try {
    const list = await LanlinkService.RemoteSharedDirs(props.deviceId);
    // 换设备时晚到的上一次响应直接丢掉
    if (seq !== sharedSeq) return;
    sharedDirs.value = list ?? [];
  } catch (e) {
    if (seq !== sharedSeq) return;
    sharedError.value = formatError(e);
  } finally {
    if (seq === sharedSeq) sharedLoading.value = false;
  }
}

async function setSharedAccess(entry: SharedEntry, access: Access) {
  if (sharedBusy.value || saving.value) return;
  // 未知档位不高亮任何一档，也不短路：原样交给后端判
  const cur = normalizedAccess(entry.access);
  if (cur && cur === access) return;
  sharedBusy.value = entry.path;
  sharedUpdated.value = "";
  sharedRowErrors.value = { ...sharedRowErrors.value, [entry.path]: "" };
  try {
    await LanlinkService.RemoteSetSharedDirAccess(
      props.deviceId,
      entry.path,
      access,
    );
    // 以那台设备重新报回来的为准
    await loadShared();
    sharedUpdated.value = t("settings.remoteSettings.sharedUpdated").replace(
      "{access}",
      t(`settings.shared.access.${access}`),
    );
  } catch (e) {
    sharedRowErrors.value = {
      ...sharedRowErrors.value,
      [entry.path]: formatError(e),
    };
  } finally {
    sharedBusy.value = "";
  }
}

// 目录选择走「那台设备上的目录选择器」：选出来的路径是那台设备的绝对路径，
// 原样写进补丁送给它，能不能用由它自己判（前端不改写、不校验）。
function openPicker(field: "receiveDir" | "screenshotDir") {
  if (!draft.value || saving.value) return;
  actionError.value = "";
  pickerFor.value = field;
}

function closePicker() {
  pickerFor.value = "";
}

function onPickedDir(path: string) {
  const field = pickerFor.value;
  pickerFor.value = "";
  if (!field || !draft.value || !path) return;
  draft.value = { ...draft.value, [field]: path };
}

let offRemoteChanged: (() => void) | undefined;

onMounted(() => {
  void load();
  void loadShared();
  offRemoteChanged = Events.On(
    "lanlink:remote-settings-changed",
    (ev: any) => {
      void reloadFromRemoteEvent(ev);
    },
  );
});

onUnmounted(() => {
  offRemoteChanged?.();
  offRemoteChanged = undefined;
});

/** 用户正在改/正在存/正在选目录：外部推来的值不覆盖输入。 */
function isEditing(): boolean {
  return saving.value || dirty.value || pickerFor.value !== "";
}

/**
 * 响应 lanlink:remote-settings-changed（payload 是设备 ID 字符串）：
 * 只处理面板当前正显示的那台设备，别的设备直接忽略；事件不带任何字段，
 * 一切以重新调 RemoteGetSettings 的返回为准。用户正在编辑时跳过。
 */
async function reloadFromRemoteEvent(ev: any) {
  const d = ev?.data;
  const id =
    typeof d === "string"
      ? d.trim()
      : (d?.deviceID ?? d?.deviceId ?? d?.id ?? "");
  if (!id || id !== props.deviceId) return;
  if (isEditing()) return;
  // 初次 load() 还在飞时直接丢弃这次事件：loading 的收尾归 load() 的 finally 独占，
  // 免得事件抢先 ++loadSeq 让原 load() 跳过置位、界面卡在「加载中」。
  // 丢弃的这次同步会在下一次事件或保存后的重拉里补齐。
  if (loading.value) return;
  const seq = ++loadSeq;
  try {
    const s = await LanlinkService.RemoteGetSettings(props.deviceId);
    // 拉取期间用户可能又开始编辑，或又换了设备：晚到的响应丢弃
    if (seq !== loadSeq) return;
    if (isEditing()) return;
    original.value = { ...s };
    draft.value = { ...s };
    loadError.value = "";
    actionError.value = "";
    savedMsg.value = "";
  } catch (e) {
    if (seq !== loadSeq) return;
    // 后台同步失败只记日志、不点亮 loadError（与 LocalSettingsPanel 同口径）：
    // 模板里 v-else-if="loadError" 会把整块表单替换成错误页，而这次是静默重拉。
    console.warn("remote-settings-changed 重拉远程设置失败", e);
  }
  if (!sharedBusy.value && !saving.value) await loadShared();
}



// 窗口开着时托盘换设备（v-if 不重建组件，靠 deviceId 变化重拉）：旧表单和旧错误一并清掉
watch(
  () => props.deviceId,
  () => {
    pickerFor.value = "";
    original.value = null;
    draft.value = null;
    actionError.value = "";
    savedMsg.value = "";
    sharedDirs.value = [];
    sharedError.value = "";
    sharedUpdated.value = "";
    sharedRowErrors.value = {};
    sharedBusy.value = "";
    void load();
    void loadShared();
  },
);
</script>

<template>
  <div class="space-y-4">
    <!-- 读取中 -->
    <div
      v-if="loading"
      class="flex items-center gap-2 rounded-lg border border-border bg-card p-6 text-xs text-muted-foreground"
    >
      <Loader2 :size="13" class="shrink-0 animate-spin" />
      <span class="min-w-0">{{ t("settings.remoteSettings.loading") }}</span>
    </div>

    <!-- 读失败：后端原文 + 重试 -->
    <div
      v-else-if="loadError"
      class="flex flex-wrap items-center gap-2 rounded-lg border border-destructive/40 bg-destructive/10 p-4 text-xs"
    >
      <AlertCircle :size="14" class="shrink-0 text-destructive" />
      <span class="min-w-0 flex-1 select-text break-words">{{ loadError }}</span>
      <button
        type="button"
        class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
        @click="load()"
      >
        {{ t("settings.remoteSettings.retry") }}
      </button>
    </div>

    <div v-else-if="draft" class="rounded-lg border border-border bg-card p-6">
      <h2 class="mb-1 text-sm font-semibold">
        {{ t("settings.remoteSettings.title") }}
      </h2>
      <p class="mb-3 text-xs text-muted-foreground">
        {{ t("settings.remoteSettings.note") }}
      </p>

      <div class="space-y-4">
        <!-- 设备名 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <label class="text-sm font-medium" for="remote-device-name">
              {{ t("settings.local.deviceName") }}
            </label>
            <input
              id="remote-device-name"
              v-model="draft.deviceName"
              type="text"
              class="mt-1 w-full rounded-md border border-border bg-background px-2 py-1 text-xs"
              :disabled="saving"
            />
          </div>
        </div>

        <!-- 接收文件的保存位置 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">
              {{ t("settings.local.receiveDir") }}
            </div>
            <div class="truncate font-mono text-xs text-muted-foreground">
              {{ draft.receiveDir || "—" }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="saving"
            @click="openPicker('receiveDir')"
          >
            {{ t("settings.local.change") }}
          </button>
        </div>

        <!-- 截图保存位置 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">
              {{ t("settings.local.screenshotDir") }}
            </div>
            <div class="truncate font-mono text-xs text-muted-foreground">
              {{ draft.screenshotDir || "—" }}
            </div>
          </div>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="saving"
            @click="openPicker('screenshotDir')"
          >
            {{ t("settings.local.change") }}
          </button>
        </div>

        <!-- MCP 开关 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">
              {{ t("settings.remoteSettings.mcpEnabled") }}
            </div>
            <div class="text-xs text-muted-foreground">
              {{
                draft.mcpEnabled
                  ? t("settings.mcp.on")
                  : t("settings.mcp.off")
              }}
            </div>
          </div>
          <button
            type="button"
            role="switch"
            :aria-checked="!!draft.mcpEnabled"
            :aria-label="t('settings.remoteSettings.mcpEnabled')"
            class="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50"
            :class="draft.mcpEnabled ? 'bg-primary' : 'bg-muted'"
            :disabled="saving"
            @click="draft.mcpEnabled = !draft.mcpEnabled"
          >
            <span
              class="absolute top-0.5 h-4 w-4 rounded-full bg-white transition-all"
              :class="draft.mcpEnabled ? 'left-[18px]' : 'left-0.5'"
            />
          </button>
        </div>

        <!-- 目录选择器：列的是那台设备上的目录 -->
        <RemoteDirPicker
          v-if="pickerFor"
          :device-id="deviceId"
          @pick="onPickedDir"
          @cancel="closePicker"
        />
      </div>

      <!-- 保存 -->
      <div class="mt-4 flex flex-wrap items-center gap-3">
        <button
          type="button"
          class="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
          :disabled="saving || !dirty"
          @click="save"
        >
          <Loader2 v-if="saving" :size="13" class="animate-spin" />
          <Check v-else :size="13" />
          {{
            saving
              ? t("settings.remoteSettings.saving")
              : t("settings.remoteSettings.save")
          }}
        </button>
        <span v-if="savedMsg" class="min-w-0 text-xs text-muted-foreground">
          {{ savedMsg }}
        </span>
      </div>

      <!-- 保存 / 选目录失败：后端原文 -->
      <div
        v-if="actionError"
        class="mt-3 flex items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
      >
        <AlertCircle :size="14" class="mt-0.5 shrink-0 text-destructive" />
        <span class="min-w-0 select-text break-all">{{ actionError }}</span>
      </div>
    </div>

    <!-- 那台设备的共享目录权限：点档位立即生效 -->
    <div class="rounded-lg border border-border bg-card p-6">
      <h2 class="mb-3 text-sm font-semibold">
        {{ t("settings.remoteSettings.sharedTitle") }}
      </h2>

      <div
        v-if="sharedLoading"
        class="flex items-center gap-2 text-xs text-muted-foreground"
      >
        <Loader2 :size="13" class="shrink-0 animate-spin" />
        <span class="min-w-0">{{ t("settings.remoteSettings.sharedLoading") }}</span>
      </div>

      <div
        v-else-if="sharedError"
        class="flex flex-wrap items-center gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
      >
        <AlertCircle :size="14" class="shrink-0 text-destructive" />
        <span class="min-w-0 flex-1 select-text break-words">{{ sharedError }}</span>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          @click="loadShared()"
        >
          {{ t("settings.remoteSettings.retry") }}
        </button>
      </div>

      <div
        v-else-if="sharedDirs.length === 0"
        class="text-xs text-muted-foreground"
      >
        {{ t("settings.remoteSettings.sharedEmpty") }}
      </div>

      <div v-else class="space-y-2">
        <div
          v-for="d in sharedDirs"
          :key="d.path"
          class="rounded-md border border-border/70 p-3"
        >
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
            <span
              class="min-w-0 flex-1 truncate text-sm font-medium"
              :title="d.path"
            >
              {{ d.path }}
            </span>
            <div class="flex shrink-0 flex-wrap items-center gap-1.5">
              <button
                v-for="a in accessOptions"
                :key="a"
                type="button"
                class="shrink-0 whitespace-nowrap rounded-md border px-2.5 py-1 text-xs transition-colors disabled:opacity-50"
                :class="
                  normalizedAccess(d.access) === a
                    ? 'border-primary bg-primary text-primary-foreground'
                    : 'border-border text-muted-foreground hover:bg-accent hover:text-accent-foreground'
                "
                :disabled="!!sharedBusy || saving"
                @click="setSharedAccess(d, a)"
              >
                {{ t(`settings.shared.access.${a}`) }}
              </button>
            </div>
          </div>
          <div
            v-if="sharedRowErrors[d.path]"
            class="mt-2 select-text break-words text-xs text-destructive"
          >
            {{ sharedRowErrors[d.path] }}
          </div>
        </div>
        <div v-if="sharedUpdated" class="min-w-0 text-xs text-muted-foreground">
          {{ sharedUpdated }}
        </div>
      </div>
    </div>
  </div>
</template>
