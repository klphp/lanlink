<script setup lang="ts">
/**
 * 其它设备的共享目录（设置页里挂在「共享目录」下面的一块）。
 *
 * 链路：选一台已配对的设备 → RemoteSharedDirs 列出它开放的共享目录
 * → 点其中一条 → RemoteListDir 逐级浏览 → 文件可预览 / 下载。
 * 写与删只在本机看得到的权限够时出现（读写可写、全部可删），真正的拒绝
 * 由后端判定，错误文案原样经 formatError 显示，不静默吞掉。
 *
 * 字节口径：Wails 绑定里 Go 的 []byte 走 JSON base64 字符串，所以读回来的
 * 是 base64、写回去的也必须是 base64（不做任何截断）。
 */
import { computed, onMounted, onUnmounted, ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Device } from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import type {
  Entry,
  FileEntry,
} from "../../bindings/github.com/klphp/lanlink/internal/shared/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

/** 预览上限：超过这个大小不往页面里塞，只提示去下载。 */
const PREVIEW_LIMIT = 256 * 1024;

// ── ① 设备 ──
const devices = ref<Device[]>([]);
const devicesLoading = ref(true);
const devicesError = ref("");
const selectedDevice = ref<Device | null>(null);
/** 托盘指定、但设备列表还没回来时的待选设备 ID（列表到了补选一次）。 */
const pendingDeviceId = ref("");

// ── ② 共享目录 ──
const dirs = ref<Entry[]>([]);
const dirsLoading = ref(false);
const dirsError = ref("");
const selectedDir = ref<Entry | null>(null);

// ── ③ 目录项 ──
const relPath = ref("");
const entries = ref<FileEntry[]>([]);
const listLoading = ref(false);
const listError = ref("");
const busy = ref("");

// ── 文件操作反馈 ──
const preview = ref<{ name: string; text: string } | null>(null);
const fileError = ref("");
const notice = ref("");
const pendingDelete = ref("");

const fileInput = ref<HTMLInputElement | null>(null);

const pairedDevices = computed(() =>
  [...devices.value]
    .filter((d) => d.paired)
    .sort((a, b) => {
      if (a.online !== b.online) return a.online ? -1 : 1;
      return (a.name || "").localeCompare(b.name || "");
    }),
);

/** 当前共享目录的权限档位；未知值按只读看待，写删入口不出现。 */
const access = computed(() => selectedDir.value?.access ?? "ro");
const canWrite = computed(() => access.value === "rw" || access.value === "modify");
const canDelete = computed(() => access.value === "modify");

function accessLabel(a: string): string {
  return a === "ro" || a === "rw" || a === "modify"
    ? t(`settings.shared.access.${a}`)
    : a;
}

function sortedEntries(list: FileEntry[]): FileEntry[] {
  return [...list].sort((a, b) => {
    if (a.isDir !== b.isDir) return a.isDir ? -1 : 1;
    return (a.name || "").localeCompare(b.name || "");
  });
}

function formatSize(n: number): string {
  if (!Number.isFinite(n) || n < 0) return "";
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KB`;
  if (n < 1024 * 1024 * 1024) return `${(n / 1024 / 1024).toFixed(1)} MB`;
  return `${(n / 1024 / 1024 / 1024).toFixed(2)} GB`;
}

function formatTime(s: string): string {
  if (!s) return "";
  const d = new Date(s);
  return Number.isNaN(d.getTime()) ? s : d.toLocaleString();
}

function joinRel(rel: string, name: string): string {
  return rel ? `${rel}/${name}` : name;
}

function parentRel(rel: string): string {
  const cut = rel.lastIndexOf("/");
  return cut < 0 ? "" : rel.slice(0, cut);
}

function b64ToBytes(b64: string): Uint8Array<ArrayBuffer> {
  const bin = atob(b64);
  const out = new Uint8Array(new ArrayBuffer(bin.length));
  for (let i = 0; i < bin.length; i++) out[i] = bin.charCodeAt(i);
  return out;
}

function bytesToB64(bytes: Uint8Array): string {
  let bin = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    bin += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(bin);
}

/** 前若干字节里出现 NUL 就按二进制处理，不去当文本预览。 */
function looksBinary(bytes: Uint8Array): boolean {
  const n = Math.min(bytes.length, 2048);
  for (let i = 0; i < n; i++) {
    if (bytes[i] === 0) return true;
  }
  return false;
}

function clearFileFeedback() {
  fileError.value = "";
  notice.value = "";
  pendingDelete.value = "";
  preview.value = null;
}

// ── 拉数据 ──
async function loadDevices() {
  devicesLoading.value = true;
  devicesError.value = "";
  try {
    const list = await LanlinkService.ListDevices();
    devices.value = Array.isArray(list) ? [...list] : [];
  } catch (e) {
    devicesError.value = formatError(e);
  } finally {
    devicesLoading.value = false;
  }
  // 托盘先点了设备、设备列表后到：补选一次（只补一次，找不到就放下）
  const want = pendingDeviceId.value;
  if (want) {
    pendingDeviceId.value = "";
    const hit = devices.value.find((x) => x.id === want && x.paired);
    if (hit) await pickDevice(hit);
  }
}

async function loadDirs(d: Device) {
  dirsLoading.value = true;
  dirsError.value = "";
  dirs.value = [];
  selectedDir.value = null;
  entries.value = [];
  listError.value = "";
  relPath.value = "";
  clearFileFeedback();
  try {
    const list = await LanlinkService.RemoteSharedDirs(d.id);
    dirs.value = Array.isArray(list) ? [...list] : [];
  } catch (e) {
    dirsError.value = formatError(e);
  } finally {
    dirsLoading.value = false;
  }
}

async function pickDevice(d: Device) {
  selectedDevice.value = d;
  preview.value = null;
  clearFileFeedback();
  if (!d.online) {
    // 离线不发请求：直接提示，等设备上线再点一次
    dirs.value = [];
    dirsError.value = "";
    dirsLoading.value = false;
    selectedDir.value = null;
    entries.value = [];
    listError.value = "";
    relPath.value = "";
    return;
  }
  await loadDirs(d);
}

async function loadDir(rel: string) {
  const dev = selectedDevice.value;
  const dir = selectedDir.value;
  if (!dev || !dir) return;
  listLoading.value = true;
  listError.value = "";
  clearFileFeedback();
  try {
    const list = await LanlinkService.RemoteListDir(dev.id, dir.path, rel);
    entries.value = sortedEntries(Array.isArray(list) ? list : []);
    relPath.value = rel;
  } catch (e) {
    listError.value = formatError(e);
  } finally {
    listLoading.value = false;
  }
}

async function pickDir(d: Entry) {
  selectedDir.value = d;
  clearFileFeedback();
  listError.value = "";
  await loadDir("");
}

async function enterDir(fe: FileEntry) {
  if (!fe.isDir) return;
  await loadDir(joinRel(relPath.value, fe.name));
}

async function goUp() {
  if (!relPath.value) return;
  await loadDir(parentRel(relPath.value));
}

async function jumpTo(segments: number) {
  const parts = relPath.value ? relPath.value.split("/") : [];
  await loadDir(parts.slice(0, segments).join("/"));
}

// ── 文件：预览 / 下载 / 上传 / 删除 ──
async function readFile(fe: FileEntry) {
  const dev = selectedDevice.value;
  const dir = selectedDir.value;
  if (!dev || !dir || fe.isDir) return;
  const rel = joinRel(relPath.value, fe.name);
  fileError.value = "";
  notice.value = "";
  preview.value = null;
  // 先按列表里报的大小挡掉大文件，不把整份内容拉进内存
  if (typeof fe.size === "number" && fe.size > PREVIEW_LIMIT) {
    notice.value = `${t("settings.remote.tooLarge")} ${formatSize(fe.size)}`;
    return;
  }
  busy.value = `read:${rel}`;
  try {
    const b64 = await LanlinkService.RemoteReadFile(dev.id, dir.path, rel);
    const bytes = b64ToBytes(b64 ?? "");
    if (bytes.length > PREVIEW_LIMIT) {
      notice.value = `${t("settings.remote.tooLarge")} ${formatSize(bytes.length)}`;
      return;
    }
    if (looksBinary(bytes)) {
      notice.value = t("settings.remote.notText");
      return;
    }
    const text = new TextDecoder("utf-8", { fatal: false }).decode(bytes);
    preview.value = { name: fe.name, text };
  } catch (e) {
    fileError.value = formatError(e);
  } finally {
    busy.value = "";
  }
}

async function downloadFile(fe: FileEntry) {
  const dev = selectedDevice.value;
  const dir = selectedDir.value;
  if (!dev || !dir || fe.isDir) return;
  const rel = joinRel(relPath.value, fe.name);
  busy.value = `read:${rel}`;
  fileError.value = "";
  notice.value = "";
  try {
    const b64 = await LanlinkService.RemoteReadFile(dev.id, dir.path, rel);
    const bytes = b64ToBytes(b64 ?? "");
    const blob = new Blob([bytes]);
    const url = URL.createObjectURL(blob);
    const a = document.createElement("a");
    a.href = url;
    a.download = fe.name;
    a.style.display = "none";
    document.body.appendChild(a);
    a.click();
    a.remove();
    setTimeout(() => URL.revokeObjectURL(url), 10_000);
    notice.value = `${t("settings.remote.downloadStarted")} ${fe.name}（${formatSize(bytes.length)}）`;
  } catch (e) {
    fileError.value = formatError(e);
  } finally {
    busy.value = "";
  }
}

function pickUpload() {
  if (busy.value) return;
  fileError.value = "";
  notice.value = "";
  fileInput.value?.click();
}

async function onFilePicked(ev: Event) {
  const input = ev.target as HTMLInputElement;
  const file = input.files?.[0];
  // 选完就清空，同一个文件还能再选一次
  input.value = "";
  if (!file) return;
  const dev = selectedDevice.value;
  const dir = selectedDir.value;
  if (!dev || !dir) return;
  const rel = joinRel(relPath.value, file.name);
  busy.value = `write:${rel}`;
  fileError.value = "";
  notice.value = "";
  try {
    const buf = await file.arrayBuffer();
    const b64 = bytesToB64(new Uint8Array(buf));
    // 原样整份传，不截断
    await LanlinkService.RemoteWriteFile(dev.id, dir.path, rel, b64);
    await loadDir(relPath.value);
    notice.value = `${t("settings.remote.uploaded")} ${file.name}`;
  } catch (e) {
    fileError.value = formatError(e);
  } finally {
    busy.value = "";
  }
}

function askDelete(fe: FileEntry) {
  pendingDelete.value = joinRel(relPath.value, fe.name);
}

function cancelDelete() {
  pendingDelete.value = "";
}

async function removeFile(fe: FileEntry) {
  const dev = selectedDevice.value;
  const dir = selectedDir.value;
  if (!dev || !dir) return;
  const rel = joinRel(relPath.value, fe.name);
  busy.value = `delete:${rel}`;
  fileError.value = "";
  notice.value = "";
  try {
    await LanlinkService.RemoteDelete(dev.id, dir.path, rel);
    await loadDir(relPath.value);
    notice.value = `${t("settings.remote.deleted")} ${fe.name}`;
  } catch (e) {
    fileError.value = formatError(e);
  } finally {
    busy.value = "";
    pendingDelete.value = "";
  }
}

/** 打开某台设备的共享目录（托盘入口 / SettingsView 调）。 */
function openForDevice(id: string) {
  const target = (id ?? "").trim();
  if (!target) return;
  const hit = devices.value.find((x) => x.id === target && x.paired);
  if (hit) {
    void pickDevice(hit);
    return;
  }
  // 列表还没回来（或这台刚被移除）：记下来，等 loadDevices 完成后补选一次
  pendingDeviceId.value = target;
  if (!devicesLoading.value) void loadDevices();
}

/** 取托盘指定的目标设备（后端读后清空）；取到了就切过去。 */
async function pullSharedTarget(): Promise<boolean> {
  try {
    const id = await LanlinkService.RemoteSharedTarget();
    if (typeof id === "string" && id.trim()) {
      openForDevice(id);
      return true;
    }
  } catch (e) {
    devicesError.value = formatError(e);
  }
  return false;
}

let offSharedEvent: (() => void) | undefined;

onMounted(async () => {
  await loadDevices();
  await pullSharedTarget();
  // 窗口已经开着时托盘再点：事件只是通知，设备 ID 以 RemoteSharedTarget() 取走的为准
  offSharedEvent = Events.On("lanlink:remote-shared", async (ev: any) => {
    if (await pullSharedTarget()) return;
    const d = ev?.data;
    const id = typeof d === "string" ? d : (d?.deviceID ?? d?.deviceId ?? d?.id ?? "");
    if (typeof id === "string" && id.trim()) openForDevice(id);
  });
});

onUnmounted(() => {
  offSharedEvent?.();
});

defineExpose({ openForDevice });
</script>

<template>
  <div class="rounded-lg border border-border bg-card p-6">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="min-w-0 shrink-0 text-sm font-semibold">
        {{ t("settings.remote.title") }}
      </h2>
      <UButton
        size="xs"
        color="neutral"
        variant="outline"
        class="shrink-0 whitespace-nowrap"
        :loading="devicesLoading"
        :label="devicesLoading ? t('settings.remote.refreshing') : t('settings.remote.refresh')"
        @click="loadDevices"
      />
    </div>

    <div v-if="devicesError" class="mb-2 text-xs text-destructive">
      {{ devicesError }}
    </div>

    <!-- ① 设备 -->
    <div v-if="devicesLoading && pairedDevices.length === 0" class="text-xs text-muted-foreground">
      {{ t("settings.remote.loading") }}
    </div>
    <div
      v-else-if="!devicesLoading && pairedDevices.length === 0 && !devicesError"
      class="text-xs text-muted-foreground"
    >
      {{ t("settings.remote.noDevices") }}
    </div>
    <div v-else class="flex flex-wrap gap-2">
      <UButton
        v-for="d in pairedDevices"
        :key="d.id"
        size="xs"
        class="shrink-0 whitespace-nowrap"
        :color="selectedDevice?.id === d.id ? 'primary' : 'neutral'"
        :variant="selectedDevice?.id === d.id ? 'solid' : 'outline'"
        :label="`${d.name || d.id} · ${d.online ? t('settings.pairing.online') : t('settings.pairing.offline')}`"
        @click="pickDevice(d)"
      />
    </div>

    <!-- 选了离线设备 -->
    <div
      v-if="selectedDevice && !selectedDevice.online"
      class="mt-3 text-xs text-muted-foreground"
    >
      {{ t("settings.remote.offlineHint") }}
    </div>

    <!-- ② 这台设备开放的共享目录 -->
    <template v-if="selectedDevice && selectedDevice.online">
      <div class="mt-4 mb-2 flex flex-wrap items-center gap-2">
        <span class="min-w-0 truncate text-xs font-semibold">
          {{ t("settings.remote.dirsTitle") }} · {{ selectedDevice.name || selectedDevice.id }}
        </span>
      </div>

      <div v-if="dirsError" class="mb-2 text-xs text-destructive">
        {{ dirsError }}
      </div>
      <div v-if="dirsLoading" class="text-xs text-muted-foreground">
        {{ t("settings.remote.loading") }}
      </div>
      <div
        v-else-if="!dirsLoading && dirs.length === 0 && !dirsError"
        class="text-xs text-muted-foreground"
      >
        {{ t("settings.remote.dirsEmpty") }}
      </div>
      <div v-else class="flex flex-wrap gap-2">
        <button
          v-for="d in dirs"
          :key="d.path"
          type="button"
          class="flex min-w-0 max-w-full flex-wrap items-center gap-2 rounded-md border px-3 py-2 text-left text-xs transition-colors"
          :class="
            selectedDir?.path === d.path
              ? 'border-primary bg-primary text-primary-foreground'
              : 'border-border hover:bg-accent hover:text-accent-foreground'
          "
          :title="d.path"
          @click="pickDir(d)"
        >
          <span class="min-w-0 flex-1 truncate text-sm">{{ d.path }}</span>
          <span
            class="shrink-0 whitespace-nowrap rounded-full border border-current px-1.5 py-0.5 text-xs"
          >{{ accessLabel(d.access) }}</span>
        </button>
      </div>
    </template>

    <!-- ③ 目录浏览 -->
    <template v-if="selectedDir">
      <div class="mt-4 flex flex-wrap items-center gap-2">
        <UButton
          v-if="relPath"
          size="xs"
          color="neutral"
          variant="outline"
          class="shrink-0 whitespace-nowrap"
          :label="t('settings.remote.up')"
          :disabled="listLoading"
          @click="goUp"
        />
        <div class="flex min-w-0 flex-1 flex-wrap items-center gap-x-1 gap-y-1 text-xs">
          <button
            type="button"
            class="min-w-0 max-w-full truncate font-medium text-primary hover:underline"
            :title="selectedDir.path"
            @click="jumpTo(0)"
          >{{ selectedDir.path }}</button>
          <template v-for="(seg, i) in relPath ? relPath.split('/') : []" :key="i">
            <span class="shrink-0 text-muted-foreground">/</span>
            <button
              type="button"
              class="min-w-0 max-w-full truncate text-primary hover:underline"
              @click="jumpTo(i + 1)"
            >{{ seg }}</button>
          </template>
        </div>
        <span
          class="shrink-0 whitespace-nowrap rounded-full border border-current px-1.5 py-0.5 text-xs"
        >{{ accessLabel(selectedDir.access) }}</span>
        <UButton
          v-if="canWrite"
          size="xs"
          color="primary"
          variant="solid"
          class="shrink-0 whitespace-nowrap"
          :disabled="!!busy || listLoading"
          :loading="busy.startsWith('write:')"
          :label="t('settings.remote.upload')"
          @click="pickUpload"
        />
        <input ref="fileInput" type="file" class="hidden" @change="onFilePicked" />
      </div>

      <div v-if="listError" class="mt-2 text-xs text-destructive">
        {{ listError }}
      </div>
      <div v-if="fileError" class="mt-2 text-xs text-destructive">
        {{ fileError }}
      </div>
      <div v-if="notice" class="mt-2 text-xs text-muted-foreground">
        {{ notice }}
      </div>

      <div v-if="listLoading" class="mt-2 text-xs text-muted-foreground">
        {{ t("settings.remote.loading") }}
      </div>
      <div
        v-else-if="entries.length === 0 && !listError"
        class="mt-2 text-xs text-muted-foreground"
      >
        {{ t("settings.remote.filesEmpty") }}
      </div>
      <div v-else class="mt-2 max-h-72 space-y-1 overflow-y-auto pr-1">
        <div
          v-for="fe in entries"
          :key="fe.name"
          class="rounded-md border border-border/70 px-2.5 py-2"
        >
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
            <button
              type="button"
              class="flex min-w-0 flex-1 items-center gap-2 text-left"
              :title="fe.name"
              @click="enterDir(fe)"
            >
              <span class="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
                {{ fe.isDir ? t("settings.remote.folder") : t("settings.remote.file") }}
              </span>
              <span class="min-w-0 flex-1 truncate text-sm font-medium">{{ fe.name }}</span>
            </button>
            <span class="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
              {{ fe.isDir ? "" : formatSize(fe.size) }}
            </span>
            <span class="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
              {{ formatTime(fe.modTime) }}
            </span>

            <template v-if="!fe.isDir">
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                class="shrink-0 whitespace-nowrap"
                :disabled="!!busy"
                :label="t('settings.remote.preview')"
                @click="readFile(fe)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                class="shrink-0 whitespace-nowrap"
                :disabled="!!busy"
                :label="t('settings.remote.download')"
                @click="downloadFile(fe)"
              />
            </template>

            <template v-if="canDelete && pendingDelete !== joinRel(relPath, fe.name)">
              <UButton
                size="xs"
                color="error"
                variant="outline"
                class="shrink-0 whitespace-nowrap"
                :disabled="!!busy"
                :label="t('settings.remote.delete')"
                @click="askDelete(fe)"
              />
            </template>
            <template v-if="canDelete && pendingDelete === joinRel(relPath, fe.name)">
              <span class="shrink-0 whitespace-nowrap text-xs text-destructive">
                {{ t("settings.remote.deleteConfirmHint") }}
              </span>
              <UButton
                size="xs"
                color="error"
                variant="solid"
                class="shrink-0 whitespace-nowrap"
                :loading="busy === `delete:${joinRel(relPath, fe.name)}`"
                :disabled="!!busy && busy !== `delete:${joinRel(relPath, fe.name)}`"
                :label="t('settings.remote.deleteConfirm')"
                @click="removeFile(fe)"
              />
              <UButton
                size="xs"
                color="neutral"
                variant="outline"
                class="shrink-0 whitespace-nowrap"
                :disabled="!!busy"
                :label="t('settings.remote.cancel')"
                @click="cancelDelete"
              />
            </template>
          </div>
        </div>
      </div>

      <!-- 文件预览 -->
      <div v-if="preview" class="mt-3 rounded-md border border-border/70">
        <div
          class="flex flex-wrap items-center justify-between gap-2 border-b border-border/70 px-3 py-2"
        >
          <span class="min-w-0 truncate text-xs font-semibold">
            {{ t("settings.remote.previewTitle") }} {{ preview.name }}
          </span>
          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            class="shrink-0 whitespace-nowrap"
            :label="t('settings.remote.close')"
            @click="preview = null"
          />
        </div>
        <pre
          class="max-h-64 overflow-auto whitespace-pre-wrap break-all px-3 py-2 font-mono text-xs"
        >{{ preview.text }}</pre>
      </div>
    </template>
  </div>
</template>
