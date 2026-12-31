<script setup lang="ts">
/**
 * 远程目录选择器：列的是**那台设备上**的目录（可信通道 settings.listDir）。
 *
 * 为什么不用系统目录选择框：系统框在本机弹，选出来的是本机路径，
 * 写到那台设备上多半不可用。这里由那台设备自己列目录，选中的是它机器上的绝对路径。
 *
 * 口径：
 *   · 打开时 path 传空串，后端从家目录开始；
 *   · 只列子目录（后端不回文件名）；进下一层由前端拼路径、后端自己 Clean/校验；
 *   · 晚到的响应按请求序号丢弃，快速连点不会把旧目录盖到新目录上；
 *   · 失败原文交给 formatError，不静默 catch。
 */
import { computed, onMounted, ref, watch } from "vue";
import {
  AlertCircle,
  ArrowUp,
  Folder,
  HardDrive,
  Home,
  Loader2,
} from "@lucide/vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { DirListing } from "../../bindings/github.com/klphp/lanlink/internal/settings/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const props = defineProps<{ deviceId: string }>();
const emit = defineEmits<{
  (e: "pick", path: string): void;
  (e: "cancel"): void;
}>();

const { t } = useI18n();

const loading = ref(true);
const errorMsg = ref("");
const listing = ref<DirListing | null>(null);
/** 当前正在看的目录（那台设备上的绝对路径） */
const current = ref("");

let seq = 0;

async function open(path: string) {
  const my = ++seq;
  loading.value = true;
  errorMsg.value = "";
  try {
    const res = await LanlinkService.RemoteListDirs(props.deviceId, path);
    if (my !== seq) return;
    listing.value = res;
    current.value = res?.path ?? "";
  } catch (e) {
    if (my !== seq) return;
    // 失败时清掉旧列表：留着上一条目录会让用户以为还在那里
    listing.value = null;
    errorMsg.value = formatError(e);
  } finally {
    if (my === seq) loading.value = false;
  }
}

/** 子目录名拼到当前路径后面；Windows 反斜杠、Unix 斜杠，按当前路径自己判。 */
function joinChild(name: string): string {
  const base = current.value;
  if (!base) return name;
  const sep = base.includes("\\") && !base.includes("/") ? "\\" : "/";
  return base.endsWith(sep) ? base + name : base + sep + name;
}

function enter(name: string) {
  if (loading.value) return;
  void open(joinChild(name));
}

function goUp() {
  const parent = listing.value?.parent ?? "";
  if (!parent || loading.value) return;
  void open(parent);
}

function goHome() {
  if (loading.value) return;
  void open("");
}

function retry() {
  void open(current.value || "");
}

function pick() {
  if (loading.value || errorMsg.value || !current.value) return;
  emit("pick", current.value);
}

function cancel() {
  emit("cancel");
}

const dirs = computed(() => listing.value?.dirs ?? []);
const roots = computed(() => listing.value?.roots ?? []);
const home = computed(() => listing.value?.home ?? "");
const atHome = computed(() => !!home.value && current.value === home.value);

onMounted(() => void open(""));

watch(
  () => props.deviceId,
  () => {
    listing.value = null;
    current.value = "";
    errorMsg.value = "";
    void open("");
  },
);
</script>

<template>
  <!-- 模态层：遮罩盖住设置页，选目录不把长列表撑进表单里 -->
  <div
    class="fixed inset-0 z-[60] flex items-center justify-center bg-black/45 p-4"
    @click.self="cancel"
  >
    <div
      class="flex max-h-[85vh] w-full min-w-0 flex-col overflow-hidden rounded-lg border border-border bg-card shadow-lg"
    >
      <!-- 标题 -->
      <div
        class="flex flex-wrap items-center justify-between gap-2 border-b border-border px-4 py-2.5"
      >
        <div class="min-w-0 flex-1 truncate text-sm font-semibold">
          {{ t("settings.remoteDirPicker.title") }}
        </div>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
          @click="cancel"
        >
          {{ t("settings.remoteDirPicker.cancel") }}
        </button>
      </div>

      <!-- 当前路径 + 上一级 + 家目录 -->
      <div class="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2">
        <button
          type="button"
          class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md border border-border px-2 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="!listing?.parent || loading"
          @click="goUp"
        >
          <ArrowUp :size="13" class="shrink-0" />
          {{ t("settings.remoteDirPicker.up") }}
        </button>
        <button
          type="button"
          class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md border border-border px-2 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="loading || atHome"
          @click="goHome"
        >
          <Home :size="13" class="shrink-0" />
          {{ t("settings.remoteDirPicker.home") }}
        </button>
        <div
          class="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground"
          :title="current"
        >
          {{ current }}
        </div>
      </div>

      <!-- 盘符（Windows 才有，其它系统为空） -->
      <div
        v-if="roots.length"
        class="flex flex-wrap items-center gap-2 border-b border-border px-4 py-2"
      >
        <span class="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
          {{ t("settings.remoteDirPicker.roots") }}
        </span>
        <button
          v-for="r in roots"
          :key="r"
          type="button"
          class="inline-flex shrink-0 items-center gap-1 whitespace-nowrap rounded-md border border-border px-2 py-1 font-mono text-xs transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :class="
            current === r
              ? 'bg-primary text-primary-foreground'
              : 'text-muted-foreground'
          "
          :disabled="loading"
          @click="open(r)"
        >
          <HardDrive :size="13" class="shrink-0" />
          {{ r }}
        </button>
      </div>

      <!-- 子目录列表（滚动区，不撑破窗口） -->
      <div class="min-h-0 flex-1 overflow-y-auto px-2 py-2">
        <div
          v-if="loading"
          class="flex items-center gap-2 px-2 py-4 text-xs text-muted-foreground"
        >
          <Loader2 :size="13" class="shrink-0 animate-spin" />
          <span class="min-w-0">{{ t("settings.remoteDirPicker.loading") }}</span>
        </div>

        <div
          v-else-if="errorMsg"
          class="mx-2 flex flex-wrap items-start gap-2 rounded-md border border-destructive/40 bg-destructive/10 p-3 text-xs"
        >
          <AlertCircle :size="14" class="mt-0.5 shrink-0 text-destructive" />
          <span class="min-w-0 flex-1 select-text break-words">{{ errorMsg }}</span>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
            @click="retry"
          >
            {{ t("settings.remoteDirPicker.retry") }}
          </button>
        </div>

        <div
          v-else-if="!dirs.length"
          class="px-2 py-4 text-xs text-muted-foreground"
        >
          {{ t("settings.remoteDirPicker.empty") }}
        </div>

        <template v-else>
          <button
            v-for="d in dirs"
            :key="d"
            type="button"
            class="flex w-full min-w-0 items-center gap-2 rounded-md px-2 py-1.5 text-left text-xs transition-colors hover:bg-accent hover:text-accent-foreground"
            :title="d"
            @click="enter(d)"
          >
            <Folder :size="14" class="shrink-0 text-muted-foreground" />
            <span class="min-w-0 flex-1 truncate">{{ d }}</span>
          </button>
        </template>
      </div>

      <!-- 底部：选中当前目录 -->
      <div
        class="flex flex-wrap items-center gap-2 border-t border-border px-4 py-2.5"
      >
        <div
          class="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground"
          :title="current"
        >
          {{ current }}
        </div>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md bg-primary px-3 py-1.5 text-xs font-medium text-primary-foreground transition-opacity hover:opacity-90 disabled:opacity-50"
          :disabled="loading || !current || !!errorMsg"
          @click="pick"
        >
          {{ t("settings.remoteDirPicker.pick") }}
        </button>
      </div>
    </div>
  </div>
</template>
