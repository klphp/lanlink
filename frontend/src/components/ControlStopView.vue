<script setup lang="ts">
/**
 * 受控端「停止控制」浮窗（/?view=control-stop）。
 *
 * 本机正在被远程控制时由 Go 侧自动弹出（窗口名 control-stop，钉在主屏
 * 右下角、不抢焦点、不进任务栏/Dock）。3 秒没有新的远程事件就自动关闭。
 *
 * 点按钮 → 调 Go 绑定 InputControlService.StopInputControl()，进入暂停态
 * （后续 input.event 返回 err.input.stopped），浮窗立即隐藏。暂停 10 秒
 * 后自动解除，不让用户被永久锁死。
 */
import { ref } from "vue";
import { useI18n } from "../i18n";
import { formatError } from "../utils/formatError";

const { t } = useI18n();

const stopping = ref(false);
const error = ref("");

async function stopControl() {
  if (stopping.value) return;
  stopping.value = true;
  error.value = "";
  try {
    const { InputControlService } = await import(
      "../../bindings/github.com/klphp/lanlink/internal/services"
    );
    await InputControlService.StopInputControl();
  } catch (e) {
    error.value = formatError(e);
  } finally {
    stopping.value = false;
  }
}
</script>

<template>
  <div class="flex h-full w-full flex-col justify-center gap-2 px-4 py-2">
    <div class="flex items-center gap-2">
      <span class="h-2 w-2 shrink-0 rounded-full bg-destructive" aria-hidden="true" />
      <span class="min-w-0 truncate text-sm font-medium">
        {{ t("controlStop.beingControlled") }}
      </span>
    </div>
    <button
      type="button"
      :disabled="stopping"
      class="w-full shrink-0 whitespace-nowrap rounded-md bg-destructive px-3 py-1.5 text-sm font-medium text-destructive-foreground transition-opacity hover:opacity-90 disabled:opacity-60"
      @click="stopControl"
    >
      {{ t("controlStop.stopButton") }}
    </button>
    <p v-if="error" class="min-w-0 truncate text-xs text-destructive">{{ error }}</p>
  </div>
</template>
