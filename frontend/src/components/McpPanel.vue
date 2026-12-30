<script setup lang="ts">
/**
 * MCP 接口面板（设置页最后一块）。
 *
 * 数据全部走 LanlinkService 的 MCP 门面：McpStatus / SetMcpEnabled / McpTools。
 * 开关切换后重拉状态行（真实监听地址由后端决定，前端不猜）；错误按
 * formatError 显示出来，不静默吞掉。
 */
import { computed, onMounted, ref } from "vue";
import * as LanlinkService from "../../bindings/github.com/klphp/lanlink/internal/services/lanlinkservice.js";
import type {
  McpStatus,
  McpTool,
} from "../../bindings/github.com/klphp/lanlink/internal/services/models.js";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

const status = ref<McpStatus | null>(null);
const tools = ref<McpTool[]>([]);
const loading = ref(true);
const toggling = ref(false);
const errorMsg = ref("");
const toolsError = ref("");

const enabled = computed(() => status.value?.enabled ?? false);

const statusText = computed(() => {
  // 还没读到状态时给空串，别先闪一帧「未启用」的假状态
  const s = status.value;
  if (!s) return "";
  if (!s.enabled) return t("settings.mcp.disabled");
  return t("settings.mcp.status")
    .replace("{addr}", s.addr || "—")
    .replace("{clients}", String(s.clients ?? 0))
    .replace("{tools}", String(s.toolCount ?? tools.value.length));
});

async function loadStatus() {
  try {
    status.value = await LanlinkService.McpStatus();
  } catch (e) {
    errorMsg.value = formatError(e);
  }
}

async function loadTools() {
  try {
    const list = await LanlinkService.McpTools();
    tools.value = Array.isArray(list) ? [...list] : [];
    toolsError.value = "";
  } catch (e) {
    toolsError.value = formatError(e);
  }
}

async function load() {
  loading.value = true;
  errorMsg.value = "";
  await Promise.all([loadStatus(), loadTools()]);
  loading.value = false;
}

async function toggle() {
  if (toggling.value || !status.value) return;
  toggling.value = true;
  errorMsg.value = "";
  try {
    await LanlinkService.SetMcpEnabled(!enabled.value);
  } catch (e) {
    errorMsg.value = formatError(e);
  } finally {
    // 成功与否都以真实状态为准：重读一次状态行。
    // 开关失败时别让状态行的错误把刚才那条覆盖掉。
    if (!errorMsg.value) await loadStatus();
    toggling.value = false;
  }
}

onMounted(load);
</script>

<template>
  <div class="rounded-lg border border-border bg-card p-6">
    <div class="mb-3 flex flex-wrap items-center justify-between gap-2">
      <h2 class="shrink-0 text-sm font-semibold">{{ t("settings.mcp.title") }}</h2>
      <div class="flex shrink-0 items-center gap-2">
        <span class="whitespace-nowrap text-xs text-muted-foreground">
          {{ enabled ? t("settings.mcp.on") : t("settings.mcp.off") }}
        </span>
        <button
          type="button"
          role="switch"
          :aria-checked="enabled"
          :aria-label="t('settings.mcp.toggle')"
          class="relative h-5 w-9 shrink-0 rounded-full transition-colors disabled:opacity-50"
          :class="enabled ? 'bg-primary' : 'bg-muted'"
          :disabled="loading || toggling || !status"
          @click="toggle"
        >
          <span
            class="absolute top-0.5 h-4 w-4 rounded-full bg-white transition-all"
            :class="enabled ? 'left-[18px]' : 'left-0.5'"
          />
        </button>
      </div>
    </div>

    <p class="mb-3 text-xs text-muted-foreground">{{ t("settings.mcp.hint") }}</p>

    <!-- 状态行 -->
    <div class="mb-3 flex flex-wrap items-center gap-2">
      <span
        class="min-w-0 break-all text-xs"
        :class="enabled ? 'font-mono text-foreground' : 'text-muted-foreground'"
      >
        {{ statusText }}
      </span>
      <UButton
        size="xs"
        color="neutral"
        variant="outline"
        class="shrink-0 whitespace-nowrap"
        :loading="loading"
        :disabled="toggling"
        :label="loading ? t('settings.mcp.refreshing') : t('settings.mcp.refresh')"
        @click="load"
      />
    </div>

    <div v-if="errorMsg" class="mb-2 text-xs text-destructive">{{ errorMsg }}</div>

    <!-- 工具清单 -->
    <div class="mb-1 text-xs font-medium text-muted-foreground">
      {{ t("settings.mcp.tools") }}
    </div>
    <div v-if="toolsError" class="mb-2 text-xs text-destructive">{{ toolsError }}</div>
    <div
      v-else-if="!loading && tools.length === 0"
      class="text-xs text-muted-foreground"
    >
      {{ t("settings.mcp.toolsEmpty") }}
    </div>
    <div v-else class="space-y-1">
      <div
        v-for="tool in tools"
        :key="tool.name"
        class="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 rounded-md border border-border/70 px-2 py-1"
      >
        <span class="shrink-0 font-mono text-xs">{{ tool.name }}</span>
        <span class="shrink-0 text-xs text-muted-foreground">—</span>
        <span
          class="min-w-0 flex-1 truncate text-xs text-muted-foreground"
          :title="tool.description"
        >
          {{ tool.description }}
        </span>
      </div>
    </div>

    <p class="mt-3 text-xs text-muted-foreground">{{ t("settings.mcp.opNote") }}</p>
  </div>
</template>
