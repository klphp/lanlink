<script setup lang="ts">
/**
 * 共享目录面板（设置页里挂在「设备与配对」下面的一块）。
 *
 * 数据全部走 LanlinkService 的共享目录门面：ListSharedDirs / AddSharedDir /
 * RemoveSharedDir / SetSharedDirAccess。路径格式（~/ 开头、目录必须存在）和
 * 权限取值都由后端校验，前端把输入原样传过去，失败时把后端返回的错误文案
 * 显示出来，不静默吞掉。
 */
import { computed, onMounted, onUnmounted, ref } from "vue";
import { Events } from "@wailsio/runtime";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { SharedDir } from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

/** 权限取值，与 internal/shared 的 ro / rw / modify 一一对应。 */
const accessOptions = ["ro", "rw", "modify"] as const;
type Access = (typeof accessOptions)[number];

// ── 列表 ──
const dirs = ref<SharedDir[]>([]);
const loading = ref(true);
const loadError = ref("");
const rowBusy = ref("");
const rowErrors = ref<Record<string, string>>({});

/** 任意写操作（添加 / 权限切换 / 移除）进行中：行内按钮全部禁用，不并行写。 */
const busy = computed(() => !!rowBusy.value || adding.value);

/** 请求序号：load() 与事件触发的 reloadFromEvent() 共用，晚到的旧响应一律丢弃。 */
let loadSeq = 0;

function setRowError(path: string, msg: string) {
  const next = { ...rowErrors.value };
  if (msg) next[path] = msg;
  else delete next[path];
  rowErrors.value = next;
}

async function load() {
  const seq = ++loadSeq;
  loading.value = true;
  loadError.value = "";
  addError.value = "";
  try {
    const list = await LanlinkService.ListSharedDirs();
    if (seq !== loadSeq) return;
    dirs.value = Array.isArray(list) ? [...list] : [];
    // 重拉成功后清掉上一轮的逐行错误，免得别的行残留旧提示
    rowErrors.value = {};
  } catch (e) {
    if (seq !== loadSeq) return;
    loadError.value = formatError(e);
  } finally {
    if (seq === loadSeq) loading.value = false;
  }
}

/**
 * 权限值归一：只认后端约定的 ro / rw / modify。
 * 未知值返回空串 —— 三档都不高亮，而不是假装成 ro。
 */
function normalizedAccess(a: string | null | undefined): Access | "" {
  return a === "ro" || a === "rw" || a === "modify" ? a : "";
}

async function setAccess(d: SharedDir, access: Access) {
  if (rowBusy.value) return;
  // 只有该行当前值合法且与目标相同才跳过；值不认识时点了要发给后端去判
  const cur = normalizedAccess(d.access);
  if (cur && cur === access) return;
  rowBusy.value = d.path;
  setRowError(d.path, "");
  try {
    // 取值原样交给后端校验
    await LanlinkService.SetSharedDirAccess(d.path, access);
    await load();
  } catch (e) {
    setRowError(d.path, formatError(e));
  } finally {
    rowBusy.value = "";
  }
}

async function removeDir(d: SharedDir) {
  if (rowBusy.value) return;
  rowBusy.value = d.path;
  setRowError(d.path, "");
  try {
    await LanlinkService.RemoveSharedDir(d.path);
    await load();
  } catch (e) {
    setRowError(d.path, formatError(e));
  } finally {
    rowBusy.value = "";
  }
}

// ── 添加 ──
const adding = ref(false);
const addError = ref("");

// 添加：弹系统目录选择框，选到后按默认权限 ro（只读）直接添加；取消（空串）什么都不做
async function addDir() {
  if (adding.value) return;
  adding.value = true;
  addError.value = "";
  try {
    const picked = await LanlinkService.PickSharedDir();
    if (!picked) return;
    await LanlinkService.AddSharedDir(picked, "ro");
    await load();
  } catch (e) {
    addError.value = formatError(e);
  } finally {
    adding.value = false;
  }
}

/**
 * 响应 lanlink:settings-changed：本机共享目录可能被托盘、MCP 或另一台设备改了，
 * 静默重拉一次列表。不闪加载态、不弹提示；正在写的时候跳过，等写完自己会 load。
 * 与 load() 共用 loadSeq：并发的两次事件里晚到的旧响应直接丢弃，不覆盖新列表。
 */
async function reloadFromEvent() {
  if (busy.value) return;
  // 自己那次 load() 还在飞：让它的 finally 负责收尾 loading，别抢走 loadSeq
  if (loading.value) return;
  const seq = ++loadSeq;
  try {
    const list = await LanlinkService.ListSharedDirs();
    if (seq !== loadSeq) return;
    if (busy.value) return;
    dirs.value = Array.isArray(list) ? [...list] : [];
    rowErrors.value = {};
    loadError.value = "";
    addError.value = "";
  } catch (e) {
    if (seq !== loadSeq) return;
    // 后台同步失败只记日志、不点亮 loadError（与 LocalSettingsPanel 同口径）：
    // 用户没点任何按钮，不该在面板上冒出红字。
    console.warn("settings-changed 重拉共享目录失败", e);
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
  <div class="rounded-lg border border-border bg-card p-6">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="shrink-0 text-sm font-semibold">
        {{ t("settings.shared.title") }}
      </h2>
      <div class="flex shrink-0 items-center gap-2">
        <UButton
          size="xs"
          color="primary"
          variant="solid"
          class="shrink-0 whitespace-nowrap"
          :loading="adding"
          :label="t('settings.shared.add')"
          @click="addDir"
        />
        <UButton
          size="xs"
          color="neutral"
          variant="outline"
          class="shrink-0 whitespace-nowrap"
          :loading="loading"
          :label="loading ? t('settings.shared.refreshing') : t('settings.shared.refresh')"
          @click="load"
        />
      </div>
    </div>

    <div v-if="loadError" class="mb-2 text-xs text-destructive">
      {{ loadError }}
    </div>

    <div v-if="addError" class="mb-2 text-xs text-destructive">
      {{ addError }}
    </div>

    <div
      v-if="!loading && dirs.length === 0 && !loadError"
      class="text-xs text-muted-foreground"
    >
      {{ t("settings.shared.empty") }}
    </div>

    <!-- 目录列表 -->
    <div class="space-y-2">
      <div
        v-for="d in dirs"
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

          <UFieldGroup class="shrink-0">
            <UButton
              v-for="a in accessOptions"
              :key="a"
              size="xs"
              class="whitespace-nowrap shrink-0"
              :color="normalizedAccess(d.access) === a ? 'primary' : 'neutral'"
              :variant="normalizedAccess(d.access) === a ? 'solid' : 'outline'"
              :disabled="busy"
              :label="t(`settings.shared.access.${a}`)"
              @click="setAccess(d, a)"
            />
          </UFieldGroup>

          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            class="shrink-0 whitespace-nowrap"
            :disabled="busy"
            :label="t('settings.shared.remove')"
            @click="removeDir(d)"
          />
        </div>

        <div v-if="rowErrors[d.path]" class="mt-2 text-xs text-destructive">
          {{ rowErrors[d.path] }}
        </div>
      </div>
    </div>
  </div>
</template>
