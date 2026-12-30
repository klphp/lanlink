/**
 * 把后端返回的错误转成一句给用户看的话（设置页各面板共用一份）。
 *
 * 后端约定是 `err.<域>.<名>` 或 `err.<域>.<名>|<detail>`，走 tErr 翻译；
 * 服务层会用 `%w: %w` 把两个键包在一起（如 `err.shared.updateFailed: err.shared.badPath：…`），
 * 这时 tErr 查不到整串会原样显示键名 —— 这里拆出第一个键查词条，
 * 余下的部分如果是第二个已知键就一起翻成句子，否则当补充说明附在括号里。
 */
import { t, tErr, useI18n } from "../i18n";

const { locale } = useI18n();

/** 两层错误拼接用的冒号：中文用全角，其它语言用半角加空格，别让全角冒号露在英文里。 */
function joiner(): string {
  return locale.value.startsWith("zh") ? "：" : ": ";
}

export function formatError(e: unknown): string {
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
  // 嵌套的第二个键直接翻成句子，别把键名丢给用户看（走 tErr 才会填 {detail}）。
  // 第二键带 `|detail` 时把竖线连同 detail 一起交给 tErr（detail 里可以有空格），
  // 这样尾巴上不会露出「|」这种原文。
  const nested = rest.match(/^(err\.[A-Za-z0-9_.]+)/);
  if (nested) {
    const nestedKey = nested[1];
    const after = rest.slice(nestedKey.length);
    const hasDetail = after.startsWith("|");
    const nestedArg = hasDetail ? `${nestedKey}${after}` : nestedKey;
    const nestedText = tErr(nestedArg);
    if (nestedText !== nestedArg && nestedText !== nestedKey) {
      const tail = hasDetail ? "" : after.replace(/^[\s:：]+/, "");
      const sep = joiner();
      return tail
        ? `${translated}${sep}${nestedText}${tail}`
        : `${translated}${sep}${nestedText}`;
    }
  }
  return locale.value.startsWith("zh")
    ? `${translated}（${rest}）`
    : `${translated} (${rest})`;
}
