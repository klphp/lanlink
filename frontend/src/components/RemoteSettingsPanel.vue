<script setup lang="ts">
/**
 * 远程模式下的设置表单：改的是那台设备的设置（走可信通道 settings.get / settings.set）。
 *
 * 只放后端白名单里的五项（见 internal/settings/remote.go 的 remoteWhitelist）：
 * 接收目录、截图目录、截图格式、设备名、剪贴板条数。配置修改权限 / 操作权限 /
 * 开机自启动等只有在那台设备本机才能改，这里一概不出现。
 *
 * 读写口径：
 *   · 进面板先 RemoteGetSettings 拉一次，表单以后端返回为准，不拿本机设置顶替；
 *   · 保存时只把改动过的字段组成 patch 送 RemoteSetSettings，没碰过的字段不覆盖；
 *     成功后重新拉一次，以那台设备落盘后的值为准；
 *   · 取值校验归后端，前端不重复校验，失败原文交给 formatError 显示。
 */
import { computed, onMounted, ref, watch } from "vue";
import { AlertCircle, Check, Loader2 } from "@lucide/vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Settings } from "../../bindings/github.com/klphp/lanlink/internal/settings/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const props = defineProps<{ deviceId: string }>();

const { t } = useI18n();

const loading = ref(true);
const saving = ref(false);
const pickingDir = ref(false);
const pickingShotDir = ref(false);
const loadError = ref("");
const actionError = ref("");
const savedMsg = ref("");
/** 那台设备当前落盘的设置（patch 基线） */
const original = ref<Settings | null>(null);
/** 表单里的草稿 */
const draft = ref<Settings | null>(null);
/** 只允许远程改的五个字段。 */
type RemotePatch = {
  receiveDir?: string;
  screenshotDir?: string;
  screenshotFormat?: string;
  deviceName?: string;
  clipboardLimit?: number;
};

const formats = ["png", "jpeg"] as const;

function buildPatch(): RemotePatch {
  const o = original.value;
  const d = draft.value;
  const patch: RemotePatch = {};
  if (!o || !d) return patch;
  if (d.receiveDir !== o.receiveDir) patch.receiveDir = d.receiveDir;
  if (d.screenshotDir !== o.screenshotDir) patch.screenshotDir = d.screenshotDir;
  if (d.screenshotFormat !== o.screenshotFormat) {
    patch.screenshotFormat = d.screenshotFormat;
  }
  if (d.deviceName !== o.deviceName) patch.deviceName = d.deviceName;
  if (Number(d.clipboardLimit) !== Number(o.clipboardLimit)) {
    patch.clipboardLimit = Number(d.clipboardLimit);
  }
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

// 目录选择框只在本机弹（没有远程版本）：选到的路径原样写进 patch 送给那台设备，
// 路径在那台设备上能不能用由那台设备判。
async function pickReceiveDir() {
  if (!draft.value || pickingDir.value) return;
  pickingDir.value = true;
  actionError.value = "";
  try {
    const picked = await LanlinkService.PickReceiveDir();
    if (picked) draft.value = { ...draft.value, receiveDir: picked };
  } catch (e) {
    actionError.value = formatError(e);
  } finally {
    pickingDir.value = false;
  }
}

async function pickScreenshotDir() {
  if (!draft.value || pickingShotDir.value) return;
  pickingShotDir.value = true;
  actionError.value = "";
  try {
    const picked = await LanlinkService.PickScreenshotDir();
    if (picked) draft.value = { ...draft.value, screenshotDir: picked };
  } catch (e) {
    actionError.value = formatError(e);
  } finally {
    pickingShotDir.value = false;
  }
}

onMounted(() => void load());

// 窗口开着时托盘换设备（v-if 不重建组件，靠 deviceId 变化重拉）：旧表单和旧错误一并清掉
watch(
  () => props.deviceId,
  () => {
    original.value = null;
    draft.value = null;
    actionError.value = "";
    savedMsg.value = "";
    void load();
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
            :disabled="saving || pickingDir"
            @click="pickReceiveDir"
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
            :disabled="saving || pickingShotDir"
            @click="pickScreenshotDir"
          >
            {{ t("settings.local.change") }}
          </button>
        </div>

        <!-- 截图格式 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <div class="text-sm font-medium">
              {{ t("settings.remoteSettings.screenshotFormat") }}
            </div>
          </div>
          <div class="inline-flex shrink-0 rounded-md border border-border p-0.5">
            <button
              v-for="f in formats"
              :key="f"
              type="button"
              class="shrink-0 whitespace-nowrap rounded px-3 py-1 text-xs transition-colors disabled:opacity-50"
              :class="
                draft.screenshotFormat === f
                  ? 'bg-primary text-primary-foreground'
                  : 'text-muted-foreground hover:bg-accent hover:text-accent-foreground'
              "
              :disabled="saving"
              @click="draft.screenshotFormat = f"
            >
              {{ f.toUpperCase() }}
            </button>
          </div>
        </div>

        <!-- 剪贴板历史条数 -->
        <div class="flex flex-wrap items-center justify-between gap-3">
          <div class="min-w-0 flex-1">
            <label class="text-sm font-medium" for="remote-clipboard-limit">
              {{ t("settings.remoteSettings.clipboardLimit") }}
            </label>
          </div>
          <input
            id="remote-clipboard-limit"
            v-model.number="draft.clipboardLimit"
            type="number"
            step="1"
            class="w-24 shrink-0 rounded-md border border-border bg-background px-2 py-1 text-xs"
            :disabled="saving"
          />
        </div>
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
  </div>
</template>
