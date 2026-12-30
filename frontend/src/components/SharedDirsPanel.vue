<script setup lang="ts">
/**
 * 共享目录面板（设置页里挂在「设备与配对」下面的一块）。
 *
 * 数据全部走 LanlinkService 的共享目录门面：ListSharedDirs / AddSharedDir /
 * RemoveSharedDir / SetSharedDirAccess。路径格式（~/ 开头、目录必须存在）和
 * 权限取值都由后端校验，前端把输入原样传过去，失败时把后端返回的错误文案
 * 显示出来，不静默吞掉。
 */
import { onMounted, ref } from "vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type { SharedDir } from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { useI18n } from "../i18n";

const { t, tErr } = useI18n();

/** 权限取值，与 internal/shared 的 ro / rw / modify 一一对应。 */
const accessOptions = ["ro", "rw", "modify"] as const;
type Access = (typeof accessOptions)[number];

/**
 * 把后端错误转成一句话。
 *
 * 后端约定是 `err.<域>.<名>` 或 `err.<域>.<名>|<detail>`，走 tErr 翻译；
 * 服务层会用 `%w: %w` 把两个键包在一起（`err.shared.updateFailed: err.shared.badPath：…`），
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
  if (!rest) return translated;
  // 嵌套的第二个键（err.shared.badPath）直接翻成句子，别把键名丢给用户看
  const nested = rest.match(/^(err\.[A-Za-z0-9_.]+)/);
  if (nested && t(nested[1]) !== nested[1]) {
    const tail = rest
      .slice(nested[1].length)
      .replace(/^[\s:：]+/, "");
    return tail ? `${translated}：${t(nested[1])}${tail}` : `${translated}：${t(nested[1])}`;
  }
  return `${translated}（${rest}）`;
}

// ── 列表 ──
const dirs = ref<SharedDir[]>([]);
const loading = ref(true);
const loadError = ref("");
const rowBusy = ref("");
const rowErrors = ref<Record<string, string>>({});

function setRowError(path: string, msg: string) {
  const next = { ...rowErrors.value };
  if (msg) next[path] = msg;
  else delete next[path];
  rowErrors.value = next;
}

async function load() {
  loading.value = true;
  loadError.value = "";
  try {
    const list = await LanlinkService.ListSharedDirs();
    dirs.value = Array.isArray(list) ? [...list] : [];
  } catch (e) {
    loadError.value = formatError(e);
  } finally {
    loading.value = false;
  }
}

function normalizedAccess(a: string): Access {
  return a === "ro" || a === "rw" || a === "modify" ? a : "ro";
}

async function setAccess(d: SharedDir, access: Access) {
  if (rowBusy.value || normalizedAccess(d.access) === access) return;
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

// ── 新增 ──
const newPath = ref("");
const newAccess = ref<Access>("ro");
const adding = ref(false);
const addError = ref("");

async function addDir() {
  if (adding.value) return;
  adding.value = true;
  addError.value = "";
  try {
    // 路径原样传给后端，格式与是否存在都由后端判断
    await LanlinkService.AddSharedDir(newPath.value, newAccess.value);
    newPath.value = "";
    await load();
  } catch (e) {
    addError.value = formatError(e);
  } finally {
    adding.value = false;
  }
}

onMounted(load);
</script>

<template>
  <div class="rounded-lg border border-border bg-card p-6">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="shrink-0 text-sm font-semibold">
        {{ t("settings.shared.title") }}
      </h2>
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

    <p class="mb-3 text-xs text-muted-foreground">
      {{ t("settings.shared.hint") }}
    </p>

    <div v-if="loadError" class="mb-2 text-xs text-destructive">
      {{ loadError }}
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
              :disabled="rowBusy === d.path"
              :label="t(`settings.shared.access.${a}`)"
              @click="setAccess(d, a)"
            />
          </UFieldGroup>

          <UButton
            size="xs"
            color="neutral"
            variant="outline"
            class="shrink-0 whitespace-nowrap"
            :disabled="rowBusy === d.path"
            :label="t('settings.shared.remove')"
            @click="removeDir(d)"
          />
        </div>

        <div v-if="rowErrors[d.path]" class="mt-2 text-xs text-destructive">
          {{ rowErrors[d.path] }}
        </div>
      </div>
    </div>

    <!-- 新增一行：输入路径 + 选权限 + 添加 -->
    <div class="mt-4 rounded-md border border-border/70 p-3">
      <div class="flex flex-wrap items-center gap-2">
        <input
          v-model="newPath"
          type="text"
          class="min-w-0 flex-1 rounded-md border border-border bg-background px-2 py-1 text-xs"
          :placeholder="t('settings.shared.pathPlaceholder')"
          :disabled="adding"
          @keyup.enter="addDir"
        />
        <UFieldGroup class="shrink-0">
          <UButton
            v-for="a in accessOptions"
            :key="a"
            size="xs"
            class="whitespace-nowrap shrink-0"
            :color="newAccess === a ? 'primary' : 'neutral'"
            :variant="newAccess === a ? 'solid' : 'outline'"
            :disabled="adding"
            :label="t(`settings.shared.access.${a}`)"
            @click="newAccess = a"
          />
        </UFieldGroup>
        <UButton
          size="xs"
          color="primary"
          variant="solid"
          class="shrink-0 whitespace-nowrap"
          :loading="adding"
          :label="adding ? t('settings.shared.working') : t('settings.shared.add')"
          @click="addDir"
        />
      </div>
      <div v-if="addError" class="mt-2 text-xs text-destructive">
        {{ addError }}
      </div>
    </div>
  </div>
</template>
