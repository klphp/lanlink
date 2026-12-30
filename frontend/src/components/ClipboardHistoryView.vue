<script setup lang="ts">
/**
 * 剪贴板历史窗口（?view=clipboard）。
 *
 * 数据走 LanlinkService 的剪贴板门面：ListClipboard / RemoveClipboard /
 * ClearClipboard / SetClipboardLocked；上限从 GetSettings 的 clipboardLimit 取。
 *
 * 规则（DESIGN-BRIEF 规则三）：
 *   · 顶部统计「共 N 条（已锁定 M 条，上限 99）」，右上角「清空」
 *   · 清空只清未锁定的条目，锁定条目保留并提示保留了多少条
 *   · 锁定条目永久保留，不参与上限的淘汰
 *
 * 所有错误按 tErr / formatError 显示出来，不静默吞掉；每次操作后重拉列表。
 */
import { computed, onMounted, ref } from "vue";
import { Lock, LockOpen, Trash2, AlertCircle } from "@lucide/vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { Entry } from "../../bindings/github.com/klphp/lanlink/internal/clipboard/models.js";
import { useI18n } from "../i18n";

const { t, tErr } = useI18n();

/**
 * 把后端错误转成一句话。
 *
 * 后端约定是 `err.<域>.<名>` 或 `err.<域>.<名>|<detail>`，走 tErr 翻译；
 * 有一类错误会把两个键包在一起（`err.clipboard.deleteFailed: err.xxx`），
 * 这时 tErr 查不到整串会原样显示键名 —— 这里拆出第一个键查词条，余下部分
 * 当补充说明附在括号里。
 */
function formatError(e: unknown): string {
  const raw =
    typeof e === "string" ? e : ((e as any)?.message ?? String(e ?? ""));
  const text = tErr(e);
  if (!text.startsWith("err.")) return text;
  const m = raw.match(/err\.[A-Za-z0-9_.]+/);
  if (!m) return text;
  const key = m[0];
  const translated = t(key);
  if (translated === key) return text;
  const rest = raw
    .slice(raw.indexOf(key) + key.length)
    .replace(/^[\s:：]+/, "");
  return rest ? `${translated}（${rest}）` : translated;
}

// ── 列表数据 ──
const entries = ref<Entry[]>([]);
const limit = ref<number | null>(null);
const loading = ref(true);
const loadError = ref("");
const listBusy = ref(false);

// 清空的二次确认态
const confirmingClear = ref(false);
// 清空后「已保留 N 条已锁定」的提示
const keptNotice = ref("");
const clearError = ref("");

// 单行级别的忙碌与错误
const rowBusy = ref("");
const rowErrors = ref<Record<string, string>>({});

const lockedCount = computed(
  () => entries.value.filter((e) => e.locked).length,
);

const limitText = computed(() =>
  limit.value == null ? "—" : String(limit.value),
);

function setRowError(id: string, msg: string) {
  const next = { ...rowErrors.value };
  if (msg) next[id] = msg;
  else delete next[id];
  rowErrors.value = next;
}

async function loadLimit() {
  try {
    const s = await LanlinkService.GetSettings();
    const v = Number(s?.clipboardLimit ?? 0);
    limit.value = v > 0 ? v : null;
  } catch (e) {
    // 读不到上限不挡住列表，但要把原因显示出来
    loadError.value = formatError(e);
  }
}

async function loadList() {
  try {
    const list = await LanlinkService.ListClipboard();
    entries.value = Array.isArray(list) ? [...list] : [];
  } catch (e) {
    loadError.value = formatError(e);
  }
}

async function reload() {
  loading.value = true;
  loadError.value = "";
  await loadList();
  loading.value = false;
}

// ── 单条操作 ──
async function toggleLock(e: Entry) {
  if (rowBusy.value) return;
  rowBusy.value = e.id;
  setRowError(e.id, "");
  keptNotice.value = "";
  try {
    await LanlinkService.SetClipboardLocked(e.id, !e.locked);
    await loadList();
  } catch (err) {
    setRowError(e.id, formatError(err));
  } finally {
    rowBusy.value = "";
  }
}

async function removeEntry(e: Entry) {
  if (rowBusy.value) return;
  rowBusy.value = e.id;
  setRowError(e.id, "");
  keptNotice.value = "";
  try {
    await LanlinkService.RemoveClipboard(e.id);
    await loadList();
  } catch (err) {
    setRowError(e.id, formatError(err));
  } finally {
    rowBusy.value = "";
  }
}

// ── 清空（二次确认；锁定条目保留） ──
function askClear() {
  if (listBusy.value || entries.value.length === 0) return;
  clearError.value = "";
  keptNotice.value = "";
  confirmingClear.value = true;
}

function cancelClear() {
  confirmingClear.value = false;
}

async function confirmClear() {
  if (listBusy.value) return;
  listBusy.value = true;
  clearError.value = "";
  keptNotice.value = "";
  try {
    await LanlinkService.ClearClipboard();
    confirmingClear.value = false;
    await loadList();
    const kept = entries.value.filter((e) => e.locked).length;
    keptNotice.value = t("clipboard.keptNotice").replace("{n}", String(kept));
  } catch (err) {
    clearError.value = formatError(err);
  } finally {
    listBusy.value = false;
  }
}

// ── 展示辅助 ──
/** 图片条目：Data 在 JSON 里是 base64，拼成 data URL 显示缩略图。 */
function imageSrc(e: Entry): string {
  const d = e.data;
  if (typeof d !== "string" || !d) return "";
  return `data:image/png;base64,${d}`;
}

function formatTime(iso: string): string {
  if (!iso) return "";
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return iso;
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${d.getMonth() + 1}-${pad(d.getDate())} ${pad(d.getHours())}:${pad(
    d.getMinutes(),
  )}`;
}

function formatSize(bytes: number): string {
  if (!bytes || bytes < 0) return "";
  if (bytes < 1024) return `${bytes} B`;
  if (bytes < 1024 * 1024) return `${(bytes / 1024).toFixed(1)} KB`;
  return `${(bytes / 1024 / 1024).toFixed(1)} MB`;
}

onMounted(async () => {
  loading.value = true;
  await Promise.all([loadLimit(), loadList()]);
  loading.value = false;
});
</script>

<template>
  <div class="mx-auto max-w-3xl space-y-4 p-4">
    <!-- 顶部统计行 + 清空 -->
    <div class="flex flex-wrap items-center justify-between gap-2">
      <span class="min-w-0 truncate text-sm text-muted-foreground">
        {{
          t("clipboard.stats")
            .replace("{n}", String(entries.length))
            .replace("{m}", String(lockedCount))
            .replace("{limit}", limitText)
        }}
      </span>

      <div class="flex shrink-0 flex-wrap items-center gap-2">
        <template v-if="confirmingClear">
          <span class="shrink-0 whitespace-nowrap text-xs text-muted-foreground">
            {{ t("clipboard.clearConfirmHint") }}
          </span>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-destructive px-3 py-1 text-xs text-destructive transition-colors hover:bg-destructive hover:text-white disabled:opacity-50"
            :disabled="listBusy"
            @click="confirmClear"
          >
            {{
              listBusy ? t("clipboard.clearing") : t("clipboard.clearConfirm")
            }}
          </button>
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
            :disabled="listBusy"
            @click="cancelClear"
          >
            {{ t("clipboard.cancel") }}
          </button>
        </template>
        <button
          v-else
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="loading || entries.length === 0"
          @click="askClear"
        >
          {{ t("clipboard.clear") }}
        </button>
      </div>
    </div>

    <!-- 清空后的保留提示 / 错误 -->
    <div
      v-if="keptNotice"
      class="rounded-md border border-border bg-muted/50 px-3 py-2 text-xs text-muted-foreground"
    >
      {{ keptNotice }}
    </div>
    <div
      v-if="clearError"
      class="flex items-start gap-2 rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-xs text-destructive"
    >
      <AlertCircle class="mt-0.5 size-4 shrink-0" />
      <span class="min-w-0 break-words">{{ clearError }}</span>
    </div>

    <!-- 加载/读取错误 -->
    <div
      v-if="loadError"
      class="flex flex-wrap items-start gap-2 rounded-md border border-destructive/50 bg-destructive/10 px-3 py-2 text-xs text-destructive"
    >
      <AlertCircle class="mt-0.5 size-4 shrink-0" />
      <span class="min-w-0 flex-1 break-words">{{ loadError }}</span>
      <button
        type="button"
        class="shrink-0 whitespace-nowrap rounded-md border border-border px-2 py-0.5 text-xs transition-colors hover:bg-accent"
        @click="reload"
      >
        {{ t("clipboard.retry") }}
      </button>
    </div>

    <!-- 空状态 -->
    <div
      v-if="!loading && entries.length === 0 && !loadError"
      class="rounded-lg border border-dashed border-border px-4 py-8 text-center text-sm text-muted-foreground"
    >
      {{ t("clipboard.empty") }}
    </div>

    <!-- 列表 -->
    <div v-if="entries.length > 0" class="space-y-2">
      <div
        v-for="e in entries"
        :key="e.id"
        class="rounded-lg border border-border bg-card p-3"
      >
        <div class="flex flex-wrap items-start gap-3">
          <!-- 锁定开关 -->
          <button
            type="button"
            class="shrink-0 rounded-md border p-1.5 transition-colors disabled:opacity-50"
            :class="
              e.locked
                ? 'border-primary bg-primary/10 text-primary'
                : 'border-border text-muted-foreground hover:bg-accent hover:text-accent-foreground'
            "
            :title="e.locked ? t('clipboard.unlock') : t('clipboard.lock')"
            :aria-label="e.locked ? t('clipboard.unlock') : t('clipboard.lock')"
            :aria-pressed="e.locked"
            :disabled="rowBusy === e.id"
            @click="toggleLock(e)"
          >
            <Lock v-if="e.locked" class="size-4" />
            <LockOpen v-else class="size-4" />
          </button>

          <!-- 内容 -->
          <div class="min-w-0 flex-1">
            <template v-if="e.kind === 'image'">
              <img
                v-if="imageSrc(e)"
                :src="imageSrc(e)"
                :alt="t('clipboard.imageAlt')"
                class="max-h-32 max-w-full rounded-md border border-border object-contain"
              />
              <span v-else class="text-xs text-muted-foreground">
                {{ t("clipboard.imageUnavailable") }}
              </span>
            </template>
            <p
              v-else
              class="line-clamp-4 break-words text-sm whitespace-pre-wrap"
              :title="e.text ?? ''"
            >
              {{ e.text || t("clipboard.emptyText") }}
            </p>

            <div
              class="mt-1 flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted-foreground"
            >
              <span class="shrink-0 whitespace-nowrap">
                {{
                  e.kind === "image"
                    ? t("clipboard.kindImage")
                    : t("clipboard.kindText")
                }}
              </span>
              <span v-if="formatSize(e.size)" class="shrink-0 whitespace-nowrap">
                {{ formatSize(e.size) }}
              </span>
              <span v-if="e.createdAt" class="shrink-0 whitespace-nowrap">
                {{ formatTime(e.createdAt) }}
              </span>
              <span
                v-if="e.locked"
                class="shrink-0 whitespace-nowrap rounded bg-primary/10 px-1.5 py-0.5 text-primary"
              >
                {{ t("clipboard.lockedTag") }}
              </span>
            </div>
          </div>

          <!-- 删除 -->
          <button
            type="button"
            class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
            :disabled="rowBusy === e.id"
            @click="removeEntry(e)"
          >
            <span class="inline-flex items-center gap-1">
              <Trash2 class="size-3.5 shrink-0" />
              {{ t("clipboard.remove") }}
            </span>
          </button>
        </div>

        <div
          v-if="rowErrors[e.id]"
          class="mt-2 flex items-start gap-2 break-words text-xs text-destructive"
        >
          <AlertCircle class="mt-0.5 size-4 shrink-0" />
          <span class="min-w-0">{{ rowErrors[e.id] }}</span>
        </div>
      </div>
    </div>
  </div>
</template>
