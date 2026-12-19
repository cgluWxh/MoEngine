// public/js/markdown.js 的类型（页面和服务器共用的 Markdown 排版）
export function esc(s: unknown): string;

/** 单独成行的嵌入（![](…) 或 [x.md](…)）的解析结果 */
export interface MediaInfo {
  /** doc = 本机 md/txt/csv 的文件卡片；其余只出现在 ![](…) 写法里 */
  kind: 'doc' | 'img' | 'aud' | 'vid' | 'web';
  /** 作者写的地址原样（含 ?query / #hash） */
  src: string;
  /** 去掉 ?query / #hash */
  bare: string;
  /** 网上的地址（http / https） */
  web: boolean;
  alt: string;
  /** 显示用的名字：alt，没有就用文件名 */
  name: string;
}

export interface MarkdownHooks {
  image?(alt: string, href: string): string;
  /** 句子里的链接。textHtml 已转义；href 是原样写法（https://、/路径、~/…），放进属性前要 esc()。只会收到 http(s)、file:// 和路径写法 */
  link?(textHtml: string, href: string): string;
  /** 单独成行的嵌入。返回 null = 按普通段落处理 */
  media?(line: string, info: MediaInfo): string | null;
  /** 代码块外壳。escapedText 已转义 */
  code?(escapedText: string, lang: string): string;
  /** 标题；默认 `<h4>…</h4>` */
  heading?(level: number, textHtml: string): string;
}

export function createMarkdown(hooks?: MarkdownHooks): { render(src: string): string };
/** 回复末尾 ```choices 块里的选项（最多 4 条）；没有 → null */
export function choicesOf(text: string): string[] | null;
/** 一行是不是单独成行的嵌入；纯解析，不碰文件 */
export function mediaOf(line: string): MediaInfo | null;
export const RE: {
  img: RegExp; aud: RegExp; vid: RegExp; web: RegExp; doc: RegExp;
  /** 用户消息末尾的「📎 /绝对路径」，捕获组 1 是路径 */
  att: RegExp;
};
