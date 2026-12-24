// Markdown 排版（够用就行）：页面和服务器共用这一份。
// 无 DOM、无 Node API、零依赖：浏览器和 Node 都能 import。
//
// 两边原来各抄了一份，差别只在「本机文件怎么给」「代码块要不要复制按钮」「链接带不带 target」，
// 这些全部由 hooks 表达，排版本身（块、行内、表格、列表、引用）只此一份：
//   link(textHtml, href)     句子里的链接。href 是作者写的原样（https://…、/绝对路径、~/…、相对路径），
//                            textHtml 已转义；放进属性时 href 必须再 esc()。默认：只有 http(s) 才出链接，其余只留文字
//   media(line, info)        单独成行的 ![](…) / [x.md](…)；返回 null 就按普通段落处理。info 是 mediaOf(line) 的结果
//   code(escapedText, lang)  代码块外壳（页面要放复制按钮，分享页不要）
//   heading(level, textHtml) 标题。默认都是 <h4>（聊天里标题不要大）；文档页要 h1/h2 大一点，自己加 class
// 语言为 choices 的代码块不输出（那是给页面做快捷选项按钮的，见 choicesOf）。
//
// 转义的原则：整段文字先 esc()，再在转义后的文字上做行内替换，所以输出里只会有这里自己拼的标签。
// 占位符（\u0000 = 行内代码、\u0001 = 反斜杠转义的字符、\u0002 = 已生成的链接、\u0003 = 表格里的 \|）用控制字符，render() 一进门就把正文里的控制字符删掉，正文伪造不了。

const ESC = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
const UNESC = { amp: '&', lt: '<', gt: '>', quot: '"', '#39': "'" };
export const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ESC[c]);
// 只还原 esc() 做的这五种；一次替换不会把 &amp;lt; 还原两遍
const unesc = (s) => s.replace(/&(amp|lt|gt|quot|#39);/g, (m, k) => UNESC[k]);

// 文件类型：页面（嵌图 / 音视频 / 网页预览 / 文件卡片）和分享页（哪些文件能带走）都按这套分
export const RE = {
  img: /\.(png|jpe?g|gif|webp|avif|svg|bmp|ico)$/i,
  aud: /\.(mp3|m4a|aac|wav|ogg|oga|opus|flac)$/i,
  vid: /\.(mp4|m4v|mov|webm)$/i,
  web: /(\.html?|\/)$|^https?:\/\/[^/]+$/i,
  doc: /\.(md|txt|csv)$/i,
  // 用户消息末尾一行行的「📎 /绝对路径」= 上传的附件
  att: /^📎 (\/.+)$/,
};

// ---------- 单独成行的 ![](路径) / [x.md](路径)：图 / 音频 / 视频 / 网页 / 文档卡片 ----------
// 句子里的链接不走这里。尖括号写法 ![](<带空格的路径>) 也认
const RE_MEDIA = /^\s*!\[([^\]\n]*)\]\(\s*(?:<([^>\n]+)>|([^)\s]+))\s*\)\s*$/;
const RE_LINK1 = /^\s*\[([^\]\n]+)\]\(\s*(?:<([^>\n]+)>|([^)\s]+))\s*\)\s*$/;
const KINDS = [['img', RE.img], ['aud', RE.aud], ['vid', RE.vid], ['web', RE.web]];
const isWeb = (p) => /^https?:\/\//i.test(p);
// 本机路径的几种写法：/绝对、~、~/…、file:///…；相对路径不算（页面上没法知道相对谁）
const isPath = (p) => { p = p.replace(/^file:\/\//, ''); return p === '~' || p.startsWith('~/') || p.startsWith('/'); };
const baseName = (p) => p.replace(/\/$/, '').split('/').pop();
/** 一行是不是「单独成行的嵌入」。纯解析，不碰文件。不是 → null
 *  kind: doc = [x.md](路径) 文件卡片（本机的 md/txt/csv）；img / aud / vid / web = ![](…)（web 含 .html 和以 / 结尾的目录） */
export function mediaOf(line) {
  const m = RE_MEDIA.exec(line) || RE_LINK1.exec(line);
  if (!m) return null;
  const src = (m[2] || m[3]).trim(), web = isWeb(src);
  if (!web && !isPath(src)) return null;
  const q = src.search(/[?#]/), bare = q < 0 ? src : src.slice(0, q);
  if (!web && RE.doc.test(bare)) return { kind: 'doc', src, bare, web, alt: m[1], name: bare.split('/').pop() };
  if (!/^\s*!/.test(line)) return null;
  const k = KINDS.find(([, re]) => re.test(bare));
  return k ? { kind: k[0], src, bare, web, alt: m[1], name: m[1] || baseName(bare) } : null;
}

// ---------- 行内 ----------
// ![alt](地址) / [文字](地址) 的扫描。文字最长 1000、地址最长 4096，相当于正则
//   !?\[([^\]\n]{0,1000})\]\(([^)\s]{1,4096})\)
// 但手写成线性：一行里成千上万个「[」「![」时，正则每个起点都往后扫上千个字符，20 万字要 0.7 秒以上；
// 无上限时更是平方级（10 万个要几十秒）。渲染在服务器上跑（分享页），整个服务都会卡住；
// 页面里流式回复每 60ms 整段重排一次，也不能慢。
// 两个「下一个终止符」的位置只往后走（k 只增不减），所以各自缓存，整行总共只扫一遍。
// image = true 只认 ![…](…)（文字可以空），否则认 […](…)；fn 返回 null = 这处不算，接着往后找
const RE_END = /[)\s]/g;
function mapLinks(s, image, fn) {
  let out = '', pos = 0, rb = -1, re = -1;
  const next = (from) => (image ? s.indexOf('![', from) + 1 || -1 : s.indexOf('[', from));   // 「[」的位置
  let k = next(0);
  while (k >= 0) {
    if (rb < k + 1) { rb = s.indexOf(']', k + 1); if (rb < 0) rb = Infinity; }
    if (rb === Infinity) break;
    if (rb - k - 1 <= 1000 && s.charCodeAt(rb + 1) === 40) {
      const q = rb + 2;
      if (re < q) { RE_END.lastIndex = q; const m = RE_END.exec(s); re = m ? m.index : Infinity; }
      if (re - q >= 1 && re - q <= 4096 && s[re] === ')') {
        const r = fn(s.slice(k + 1, rb), s.slice(q, re));
        if (r !== null) {
          out += s.slice(pos, image ? k - 1 : k) + r;
          pos = re + 1; k = next(pos); continue;
        }
      }
    }
    k = next(image ? k : k + 1);
  }
  return pos ? out + s.slice(pos) : s;
}
// 第一个 / ? 之前出现冒号 = 协议。只放 http(s) 和 file://；javascript: data: vbscript: 一律只留文字。
// 同一段里出现 & 的也拦：「java&#115;cript:」「java&colon;script」靠 HTML 实体拼出协议，钩子要是忘了 esc() 就中招
const safeHref = (h) => !/^[^/?]*[:&]/.test(h) || /^(https?|file):/i.test(h);
// 自动成链：前面得是行首 / 空白 / 左括号。\u0000 \u0002 是占位符，不能被网址吞进去
const RE_AUTO = /(^|[\s(（]|<br>)(https?:\/\/[^\s<)）\u0000\u0002]+)/g;
const emph = (s) => s.replace(/\*\*([^*\n]+)\*\*/g, '<b>$1</b>').replace(/(^|[^*\w])\*([^*\n]+)\*(?!\w)/g, '$1<i>$2</i>');

// 反斜杠转义：\* \_ \| 等 ASCII 标点原样显示。和行内代码一趟扫完：代码里的反斜杠不动，\` 也不会开始一段代码
const RE_LITERAL = /\\(&(?:amp|lt|gt|quot|#39);|[!-\/:-@[-`{-~])|`([^`\n]+)`/g;
// 作者直接写的 HTML：只认下面这些纯排版标签，不能带任何属性，开合必须在同一行里配对（<br> 除外）。
// 其余一律当普通文字显示，不会消失
const RE_TAG = /&lt;(\/?)(br|b|strong|i|em|u|s|del|mark|sub|sup|kbd)\s*(\/?)&gt;/gi;
function tags(s) {
  if (!s.includes('&lt;')) return s;
  const found = [...s.matchAll(RE_TAG)], keep = new Map(), open = [];
  found.forEach((m, i) => {
    const name = m[2].toLowerCase();
    if (name === 'br') { if (!m[1]) keep.set(i, '<br>'); }
    else if (m[3]) return;
    else if (!m[1]) open.push([name, i]);
    else if (open.length && open[open.length - 1][0] === name) {
      keep.set(open.pop()[1], `<${name}>`); keep.set(i, `</${name}>`);
    }
  });
  let i = 0;
  return s.replace(RE_TAG, (m) => keep.get(i++) ?? m);
}

const REL = 'rel="noopener noreferrer nofollow"';
// 默认：只有网上的地址出链接；本机路径这里没法给（要看是页面还是分享页），只留文字。
// 不带 target：分享页的 sandbox 不许弹窗，加了点不开
const defaultLink = (t, href) => (isWeb(href) ? `<a href="${esc(href)}" ${REL}>${t}</a>` : t);
const defaultCode = (t) => `<div class="cb"><pre><code>${t}</code></pre></div>`;
const defaultHeading = (n, t) => `<h4>${t}</h4>`;

const RE_LI = /^(\s*)([-*+]|\d+[.)])\s+/;
const RE_FENCE = /^\s*```\s*([\w+-]*)/;
const isTableStart = (L, i) => /^\s*\|.*\|\s*$/.test(L[i]) && i + 1 < L.length && /^\s*(?:\|\s*)?:?-{2,}/.test(L[i + 1]);   // 竖线和空白之间别写成两个 \s*：全是空格的行会平方级回溯
// 引用最多嵌几层：「>>>>…」一行 10 万个会把递归栈撑爆。再往里的 > 当普通字符
const MAX_QUOTE = 6;
// 正文里的控制字符（占位符用的就是它们）；制表符和换行留着
const RE_CTRL = /[\0-\x08\x0b\x0c\x0e-\x1f]/g;

export function createMarkdown(hooks = {}) {
  const link = hooks.link ?? defaultLink, code = hooks.code ?? defaultCode;
  const heading = hooks.heading ?? defaultHeading, media = hooks.media ?? null;

  function inline(s) {   // s 已 esc
    const codes = [], held = [], literals = [];
    const hold = (h) => '\u0002' + (held.push(h) - 1) + '\u0002';
    const plain = (t) => t.replace(/\u0001(\d+)\u0001/g, (m, i) => literals[+i]);
    const back = (t) => plain(t).replace(/\u0000(\d+)\u0000/g, (m, i) => '<code>' + codes[+i] + '</code>');
    s = s.replace(RE_LITERAL, (m, c, code) => c
      ? '\u0001' + (literals.push(c) - 1) + '\u0001'
      : '\u0000' + (codes.push(code) - 1) + '\u0000');
    // 先 ![alt](地址)，再 [文字](地址)（和原来的顺序一样：[![徽章](图)](链接) 里面的图先成链）。
    // 都先生成、先占位：地址里的 * 不会被当成强调，网址也不会在链接文字里再被自动成链
    const mk = (image) => (t, p) => {
      if (!image && !t) return null;   // [](x) 不是链接；![](x) 是（文字用文件名）
      const href = unesc(plain(p).replace(/\u0000(\d+)\u0000/g, (_, i) => '`' + codes[+i] + '`'));   // 地址里的反引号还原成作者写的样子
      const text = t || esc(baseName(href));
      if (!safeHref(href)) return text;
      if (image && hooks.image) return hold(hooks.image(unesc(plain(t)), href));
      return hold(link(back(tags(emph(text.replace(/\u0002(\d+)\u0002/g, (m, i) => held[+i])))), href));
    };
    // Document images may use angle-bracket destinations with spaces or parentheses.
    if (hooks.image) s = s.replace(/(!\[[^\]\n]{0,1000}\]\()&lt;(.{1,4096}?)&gt;\)/g,
      (_, start, path) => start + path.replace(/ /g, '%20').replace(/\(/g, '%28').replace(/\)/g, '%29') + ')');
    s = mapLinks(s, true, mk(true));
    s = mapLinks(s, false, mk(false));
    s = tags(emph(s));
    s = s.replace(RE_AUTO, (m, pre, u) => { u = plain(u); return pre + hold(link(u, unesc(u))); });
    return back(s.replace(/\u0002(\d+)\u0002/g, (m, i) => held[+i]));
  }

  function block(src, depth) {
    const L = src.split('\n'), out = [];
    let i = 0, m;
    const quoteOK = depth < MAX_QUOTE;
    // 段落到哪行为止：下一行是围栏 / 标题 / 引用 / 列表 / 表格 / 单独成行的嵌入
    const stop = quoteOK ? /^\s*(```|#{1,6}\s|>)/ : /^\s*(```|#{1,6}\s)/;
    while (i < L.length) {
      const l = L[i];
      if ((m = RE_FENCE.exec(l))) {
        const lang = m[1], buf = []; i++;
        while (i < L.length && !/^\s*```/.test(L[i])) buf.push(L[i++]);
        i++;
        if (lang !== 'choices') out.push(code(esc(buf.join('\n')), lang));
        continue;
      }
      if (isTableStart(L, i)) {
        const rows = []; while (i < L.length && /^\s*\|/.test(L[i])) rows.push(L[i++]);
        const cells = (r) => r.trim().replace(/\\\|/g, '\u0003').replace(/^\||\|$/g, '').split('|').map((c) => inline(esc(c.trim().replace(/\u0003/g, '|'))));
        out.push('<div class="tw"><table><tr>' + cells(rows[0]).map((c) => '<th>' + c + '</th>').join('') + '</tr>' +
          rows.slice(2).map((r) => '<tr>' + cells(r).map((c) => '<td>' + c + '</td>').join('') + '</tr>').join('') + '</table></div>');
        continue;
      }
      if ((m = /^(#{1,6})\s+(.*)/.exec(l))) { out.push(heading(m[1].length, inline(esc(m[2])))); i++; continue; }
      if (quoteOK && /^\s*>/.test(l)) {
        const buf = []; while (i < L.length && /^\s*>/.test(L[i])) buf.push(L[i++].replace(/^\s*>\s?/, ''));
        out.push('<blockquote>' + block(buf.join('\n'), depth + 1) + '</blockquote>');
        continue;
      }
      if (RE_LI.test(l)) {
        // 缩进的续行并进上一条。用数组攒：直接在输出字符串末尾做正则替换，列表一长就成了平方级
        const lis = [];
        while (i < L.length && (RE_LI.test(L[i]) || (/^\s{2,}\S/.test(L[i]) && !/^\s*```/.test(L[i])))) {
          const mm = RE_LI.exec(L[i]);
          if (mm) {
            lis.push({ lvl: Math.min(4, Math.floor(mm[1].length / 2)), mark: /\d/.test(mm[2]) ? mm[2] : '•', t: [inline(esc(L[i].slice(mm[0].length)))] });
          }
          else lis[lis.length - 1].t.push(inline(esc(L[i].trim())));
          i++;
        }
        for (const x of lis) out.push(`<div class="li" style="margin-left:${x.lvl * 1.2}em"><b>${esc(x.mark)}</b><span>${x.t.join('<br>')}</span></div>`);
        continue;
      }
      if (/^\s*(---+|\*\*\*+)\s*$/.test(l)) { out.push('<hr>'); i++; continue; }
      if (!l.trim()) { i++; continue; }
      if (media && (m = mediaOf(l))) {
        const h = media(l, m);
        if (h != null) { out.push(h); i++; continue; }
      }
      const buf = [];
      while (i < L.length && L[i].trim() && !stop.test(L[i]) && !RE_LI.test(L[i]) && !isTableStart(L, i)) {
        if (buf.length && media && mediaOf(L[i])) break;
        buf.push(L[i++]);
      }
      if (!buf.length) buf.push(L[i++]);   // 段落第一行被上面的分支都漏掉（如缩进的「  # 标题」）也要吃掉，不然死循环
      out.push('<p>' + buf.map((x) => inline(esc(x))).join('<br>') + '</p>');
    }
    return out.join('');
  }

  return { render: (src) => block(String(src ?? '').replace(RE_CTRL, '').replace(/\r/g, ''), 0) };
}

/** 回复末尾的 ```choices 块 = 快捷选项（最多 4 条）。没有 → null。
 *  从后往前找，不用「```choices[\s\S]*?```\s*$」：文字里 choices 开头出现很多次时，那条正则每次都要扫到结尾 */
export function choicesOf(text) {
  text = String(text ?? '');
  const t = text.trimEnd();
  if (!t.endsWith('```')) return null;
  const open = /```choices\s*\n/.exec(t);
  if (!open || open.index + open[0].length > t.length - 3) return null;
  return t.slice(open.index + open[0].length, t.length - 3).split('\n').map((s) => s.trim()).filter(Boolean).slice(0, 4);
}
