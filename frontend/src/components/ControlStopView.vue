<script setup lang="ts">
/**
 * 受控端「停止控制」浮窗（/?view=control-stop）。
 *
 * 本机正在被远程控制时由 Go 侧自动弹出（窗口名 control-stop，钉在主屏
 * 右下角、不抢焦点、不进任务栏/Dock）。浮窗按控制会话保持——控制方
 * session.start / session.stop 决定它何时出现与关闭；只有走旧的空闲
 * 规则时才按 ControlIdleAfter（internal/input/control.go，15 秒无事件）
 * 自动关闭。
 *
 * 整块只有一个按钮，谁都能点：点它 → 调 Go 绑定
 * InputControlService.StopInputControl()，进入暂停态（后续 input.event 返回
 * err.input.stopped），浮窗立即隐藏。暂停 10 秒后自动解除，不让用户被永久锁死。
 * 浮窗里不放任何说明文字，点失败也不显示文案（保持纯按钮）。
 */
import { ref } from "vue";
import { useI18n } from "../i18n";

const { t } = useI18n();

const stopping = ref(false);

async function stopControl() {
  if (stopping.value) return;
  stopping.value = true;
  try {
    const { InputControlService } = await import(
      "../../bindings/github.com/klphp/lanlink/internal/services"
    );
    await InputControlService.StopInputControl();
  } catch {
    /* 浮窗只放一个按钮，不显示错误文案；停止失败用户再点一次即可 */
  } finally {
    stopping.value = false;
  }
}
</script>

<template>
  <div class="flex h-full w-full min-w-0 items-center justify-center p-2">
    <button
      type="button"
      :disabled="stopping"
      class="h-full w-full min-w-0 whitespace-nowrap rounded-md bg-destructive px-3 text-sm font-medium text-white transition-opacity hover:opacity-90 disabled:opacity-60"
      @click="stopControl"
    >
      {{ t("controlStop.stopButton") }}
    </button>
  </div>
</template>
