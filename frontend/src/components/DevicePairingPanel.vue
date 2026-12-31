<script setup lang="ts">
/**
 * 设备面板（设置页里与本机设置并列的一块）。
 *
 * 数据全部走 LanlinkService 的门面：MyDevice / ListDevices / Unpair。
 * 同一局域网里发现到设备就自动信任（TOFU，后端做），这里只列设备、显示
 * 在线/可信状态、可解除信任；失败时显示后端返回的错误文案（tErr），不静默吞掉。
 */
import { computed, onMounted, onUnmounted, ref } from "vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type {
  Device,
  MyDevice,
} from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

// ── 我的设备（本机） ──
const myDevice = ref<MyDevice | null>(null);
const myDeviceError = ref("");
const copyState = ref<"idle" | "ok" | "fail">("idle");
let copyTimer: ReturnType<typeof setTimeout> | undefined;

async function loadMyDevice() {
  try {
    myDevice.value = await LanlinkService.MyDevice();
    myDeviceError.value = "";
  } catch (e) {
    myDeviceError.value = formatError(e);
  }
}

async function copyFingerprint() {
  const fp = myDevice.value?.fingerprint;
  if (!fp) return;
  try {
    await navigator.clipboard.writeText(fp);
    copyState.value = "ok";
  } catch {
    copyState.value = "fail";
  }
  if (copyTimer) clearTimeout(copyTimer);
  copyTimer = setTimeout(() => {
    copyState.value = "idle";
  }, 2000);
}

// ── 设备列表 ──
const devices = ref<Device[]>([]);
const loading = ref(true);
const loadError = ref("");
const rowBusy = ref("");
const rowErrors = ref<Record<string, string>>({});

// 已配对的排前面，其余按在线优先
const sortedDevices = computed(() =>
  [...devices.value].sort((a, b) => {
    if (a.paired !== b.paired) return a.paired ? -1 : 1;
    if (a.online !== b.online) return a.online ? -1 : 1;
    return (a.name || "").localeCompare(b.name || "");
  }),
);

function setRowError(id: string, msg: string) {
  const next = { ...rowErrors.value };
  if (msg) next[id] = msg;
  else delete next[id];
  rowErrors.value = next;
}

async function loadDevices() {
  loading.value = true;
  try {
    const list = await LanlinkService.ListDevices();
    devices.value = Array.isArray(list) ? [...list] : [];
    loadError.value = "";
  } catch (e) {
    loadError.value = formatError(e);
  } finally {
    loading.value = false;
  }
}

async function unpair(d: Device) {
  if (rowBusy.value) return;
  rowBusy.value = d.id;
  setRowError(d.id, "");
  try {
    await LanlinkService.Unpair(d.id);
    await loadDevices();
  } catch (e) {
    setRowError(d.id, formatError(e));
  } finally {
    rowBusy.value = "";
  }
}

onMounted(() => {
  void loadMyDevice();
  void loadDevices();
});

onUnmounted(() => {
  if (copyTimer) clearTimeout(copyTimer);
});
</script>

<template>
  <div class="rounded-lg border border-border bg-card p-6">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="shrink-0 text-sm font-semibold">
        {{ t("settings.pairing.title") }}
      </h2>
      <button
        type="button"
        class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
        :disabled="loading"
        @click="loadDevices"
      >
        {{
          loading
            ? t("settings.pairing.refreshing")
            : t("settings.pairing.refresh")
        }}
      </button>
    </div>

    <!-- 我的设备 -->
    <div class="rounded-md border border-border/70 p-3">
      <div class="mb-1 text-xs font-medium text-muted-foreground">
        {{ t("settings.pairing.myDevice") }}
      </div>
      <div class="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        <span class="min-w-0 truncate text-sm font-medium">
          {{ myDevice?.name || "—" }}
        </span>
      </div>
      <div class="mt-1 flex flex-wrap items-center gap-2">
        <span class="shrink-0 text-xs text-muted-foreground">
          {{ t("settings.pairing.fingerprint") }}
        </span>
        <span
          class="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground"
          :title="myDevice?.fingerprint ?? ''"
        >
          {{ myDevice?.fingerprint || "—" }}
        </span>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border px-2 py-0.5 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="!myDevice?.fingerprint"
          @click="copyFingerprint"
        >
          {{
            copyState === "ok"
              ? t("settings.pairing.copied")
              : copyState === "fail"
                ? t("settings.pairing.copyFailed")
                : t("settings.pairing.copy")
          }}
        </button>
      </div>
      <div v-if="myDeviceError" class="mt-2 text-xs text-destructive">
        {{ myDeviceError }}
      </div>
    </div>

    <!-- 设备列表 -->
    <div class="mt-4">
      <div class="mb-2 text-xs font-medium text-muted-foreground">
        {{ t("settings.pairing.devices") }}
      </div>

      <div v-if="loadError" class="mb-2 text-xs text-destructive">
        {{ loadError }}
      </div>

      <div
        v-if="!loading && sortedDevices.length === 0 && !loadError"
        class="text-xs text-muted-foreground"
      >
        {{ t("settings.pairing.empty") }}
      </div>

      <div class="space-y-2">
        <div
          v-for="d in sortedDevices"
          :key="d.id"
          class="rounded-md border border-border/70 p-3"
        >
          <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
            <span class="min-w-0 flex-1 truncate text-sm font-medium" :title="d.name">
              {{ d.name || d.addr || d.id }}
            </span>

            <span
              class="shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-xs"
              :class="
                d.online
                  ? 'bg-primary/10 text-primary'
                  : 'bg-muted text-muted-foreground'
              "
            >
              {{
                d.online
                  ? t("settings.pairing.online")
                  : t("settings.pairing.offline")
              }}
            </span>
            <span
              class="shrink-0 whitespace-nowrap rounded px-1.5 py-0.5 text-xs"
              :class="
                d.paired
                  ? 'bg-primary/10 text-primary'
                  : 'bg-muted text-muted-foreground'
              "
            >
              {{
                d.paired
                  ? t("settings.pairing.paired")
                  : t("settings.pairing.unpaired")
              }}
            </span>

            <button
              v-if="d.paired"
              type="button"
              class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
              :disabled="rowBusy === d.id"
              @click="unpair(d)"
            >
              {{ t("settings.pairing.unpair") }}
            </button>
          </div>

          <div
            v-if="rowErrors[d.id]"
            class="mt-2 break-words text-xs text-destructive"
          >
            {{ rowErrors[d.id] }}
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
