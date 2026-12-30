<script setup lang="ts">
/**
 * 设备与配对面板（设置页里与本机设置并列的一块）。
 *
 * 数据全部走 LanlinkService 的配对门面：MyDevice / ListDevices / StartPairing /
 * PairWith / Unpair。配对码的格式与校验归后端，前端只把码原样传过去，
 * 失败时显示后端返回的错误文案（tErr），不静默吞掉。
 */
import { computed, onMounted, onUnmounted, ref } from "vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type {
  Device,
  MyDevice,
} from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { useI18n } from "../i18n";

const { t, tErr } = useI18n();

/**
 * 把后端错误转成一句话。
 *
 * 后端约定是 `err.<域>.<名>` 或 `err.<域>.<名>|<detail>`，走 tErr 翻译；
 * 有一类错误会把两个键包在一起（`err.pair.unavailable: err.pair.x`），
 * 这时 tErr 查不到整串会原样显示键名 —— 这里拆出第一个键查词条，
 * 余下的部分当补充说明附在括号里。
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

// ── 本机配对码（给对方输入） ──
const pairCode = ref("");
const expiresAtMs = ref(0);
const now = ref(Date.now());
const codeBusy = ref(false);
const codeError = ref("");
let ticker: ReturnType<typeof setInterval> | undefined;

const remainingSec = computed(() =>
  expiresAtMs.value
    ? Math.max(0, Math.floor((expiresAtMs.value - now.value) / 1000))
    : 0,
);
const codeExpired = computed(() => !!pairCode.value && remainingSec.value <= 0);
const remainingText = computed(() => {
  const s = remainingSec.value;
  if (s <= 0) return "";
  const mm = Math.floor(s / 60);
  const ss = String(s % 60).padStart(2, "0");
  return `${mm}:${ss}`;
});

function ensureTicker() {
  if (ticker) return;
  ticker = setInterval(() => {
    now.value = Date.now();
  }, 1000);
}

async function startPairing() {
  if (codeBusy.value) return;
  codeBusy.value = true;
  codeError.value = "";
  try {
    const [code, exp] = await LanlinkService.StartPairing();
    pairCode.value = code;
    const ms = Date.parse(exp);
    expiresAtMs.value = Number.isNaN(ms) ? Date.now() + 5 * 60 * 1000 : ms;
    now.value = Date.now();
    ensureTicker();
  } catch (e) {
    codeError.value = formatError(e);
  } finally {
    codeBusy.value = false;
  }
}

// ── 设备列表 ──
const devices = ref<Device[]>([]);
const loading = ref(true);
const loadError = ref("");
const rowBusy = ref("");
const rowErrors = ref<Record<string, string>>({});
const activePairId = ref("");
const codeInput = ref("");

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

function canPair(d: Device): boolean {
  return !d.paired && d.online && !!d.id && rowBusy.value !== d.id;
}

function beginPair(d: Device) {
  activePairId.value = d.id;
  codeInput.value = "";
  setRowError(d.id, "");
}

function cancelPair() {
  activePairId.value = "";
  codeInput.value = "";
}

async function confirmPair(d: Device) {
  if (rowBusy.value) return;
  rowBusy.value = d.id;
  setRowError(d.id, "");
  try {
    // 码原样传给后端，格式与对错由后端判断
    await LanlinkService.PairWith(codeInput.value, d.id);
    activePairId.value = "";
    codeInput.value = "";
    await loadDevices();
  } catch (e) {
    setRowError(d.id, formatError(e));
  } finally {
    rowBusy.value = "";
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
  if (ticker) clearInterval(ticker);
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

    <!-- 本机配对码 -->
    <div class="mt-4 rounded-md border border-border/70 p-3">
      <div class="mb-2 flex flex-wrap items-center justify-between gap-2">
        <div class="min-w-0">
          <div class="text-xs font-medium text-muted-foreground">
            {{ t("settings.pairing.myCodeTitle") }}
          </div>
          <div class="text-xs text-muted-foreground">
            {{ t("settings.pairing.myCodeHint") }}
          </div>
        </div>
        <button
          type="button"
          class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground disabled:opacity-50"
          :disabled="codeBusy"
          @click="startPairing"
        >
          {{
            codeBusy
              ? t("settings.pairing.working")
              : pairCode
                ? t("settings.pairing.regenerate")
                : t("settings.pairing.showCode")
          }}
        </button>
      </div>

      <div v-if="pairCode" class="flex flex-wrap items-end gap-x-4 gap-y-1">
        <span
          class="font-mono text-3xl font-semibold tabular-nums"
          :class="codeExpired ? 'text-muted-foreground line-through' : ''"
          style="letter-spacing: 0.15em"
        >
          {{ pairCode }}
        </span>
        <span v-if="!codeExpired" class="shrink-0 text-xs text-muted-foreground">
          {{ t("settings.pairing.expiresIn") }} {{ remainingText }}
        </span>
        <span v-else class="shrink-0 text-xs text-destructive">
          {{ t("settings.pairing.codeExpiredNotice") }}
        </span>
      </div>
      <div v-if="codeError" class="mt-2 text-xs text-destructive">
        {{ codeError }}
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
            <button
              v-else-if="canPair(d) && activePairId !== d.id"
              type="button"
              class="shrink-0 whitespace-nowrap rounded-md border border-primary px-3 py-1 text-xs text-primary transition-colors hover:bg-primary hover:text-primary-foreground disabled:opacity-50"
              :disabled="rowBusy === d.id"
              @click="beginPair(d)"
            >
              {{ t("settings.pairing.pair") }}
            </button>
          </div>

          <!-- 配对码输入：点「配对」后展开 -->
          <div
            v-if="activePairId === d.id && !d.paired"
            class="mt-2 flex flex-wrap items-center gap-2"
          >
            <input
              v-model="codeInput"
              type="text"
              inputmode="numeric"
              autocomplete="off"
              maxlength="6"
              class="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 font-mono text-xs"
              :placeholder="t('settings.pairing.codePlaceholder')"
              :aria-label="t('settings.pairing.codePlaceholder')"
              @keydown.enter="confirmPair(d)"
              @keydown.esc="cancelPair"
            />
            <button
              type="button"
              class="shrink-0 whitespace-nowrap rounded-md bg-primary px-3 py-1 text-xs text-primary-foreground transition-colors disabled:opacity-50"
              :disabled="rowBusy === d.id"
              @click="confirmPair(d)"
            >
              {{
                rowBusy === d.id
                  ? t("settings.pairing.working")
                  : t("settings.pairing.confirmPair")
              }}
            </button>
            <button
              type="button"
              class="shrink-0 whitespace-nowrap rounded-md border border-border px-3 py-1 text-xs text-muted-foreground transition-colors hover:bg-accent hover:text-accent-foreground"
              @click="cancelPair"
            >
              {{ t("settings.pairing.cancel") }}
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
