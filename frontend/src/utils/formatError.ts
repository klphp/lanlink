/**
 * 把后端返回的错误转成一句给用户看的话（设置页各面板共用一份）。
 *
 * 后端约定是 `err.<域>.<名>` 或 `err.<域>.<名>|<detail>`，走 tErr 翻译；
 * 服务层会用 `%w: %w` 把两层（甚至三层）错误拼在一起，中间还可能夹着系统原文：
 *   `err.settings.updateFailed: launchctl bootstrap 失败：err.autostart.enableFailed：…`
 * 所以这里不是只拆第一个键，而是扫整串，把每一段已识别的 `err.*` 逐个翻成句子；
 * 认不出的段原样保留一段（只露一次，不重复）。段间连接冒号按当前语言取。
 */
import { t, tErr, useI18n } from "../i18n";

const { locale } = useI18n();

const KEY_RE = /err\.[A-Za-z0-9_.]+/g;

function isZh(): boolean {
  return locale.value.startsWith("zh");
}

/** 两层错误拼接用的冒号：中文用全角，其它语言用半角加空格，别让全角冒号露在英文里。 */
function joiner(): string {
  return isZh() ? "：" : ": ";
}

/** 已经拼出一句之后，再接下一段该用什么间隔（句子已收尾就不再补冒号）。 */
function sepAfter(out: string): string {
  if (!out) return "";
  if (/[。.!！?？]$/.test(out)) return isZh() ? "" : " ";
  return joiner();
}

/** 词条里没有 {detail} 占位时把 detail 附在句末，别把后端给的细节丢掉。 */
function withDetail(sentence: string, detail: string): string {
  if (!detail) return sentence;
  return isZh() ? `${sentence}（${detail}）` : `${sentence} (${detail})`;
}

function trimJoin(s: string): string {
  return s.replace(/^[\s:：,，]+/, "").replace(/[\s:：,，]+$/, "");
}

export function formatError(e: unknown): string {
  const raw =
    typeof e === "string" ? e : ((e as any)?.message ?? String(e ?? ""));
  if (!raw.includes("err.")) return tErr(e);

  let out = "";
  let cursor = 0;
  let hits = 0;
  KEY_RE.lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = KEY_RE.exec(raw))) {
    const key = m[0];
    const start = m.index;
    let end = start + key.length;
    let detail = "";
    if (raw[end] === "|") {
      // detail 到下一个 err. 键或串尾为止，尾部用来分隔下一段的白空间掉
      const next = raw.indexOf("err.", end + 1);
      const segEnd = next >= 0 ? next : raw.length;
      detail = raw.slice(end + 1, segEnd).replace(/[\s:：]+$/, "");
      end = segEnd;
    }
    const before = trimJoin(raw.slice(cursor, start));
    if (before) out += sepAfter(out) + before;

    const dict = t(key);
    if (dict === key) {
      // 认不出的键：原样保留这一段，不要再翻第二遍
      out += sepAfter(out) + raw.slice(start, end);
    } else {
      const text =
        detail && !dict.includes("{detail}")
          ? withDetail(dict, detail)
          : tErr(detail ? `${key}|${detail}` : key);
      out += sepAfter(out) + text;
      hits++;
    }
    cursor = end;
    KEY_RE.lastIndex = end;
  }
  if (!hits) return tErr(e);
  const tail = trimJoin(raw.slice(cursor));
  if (tail) out += sepAfter(out) + tail;
  return out;
}
