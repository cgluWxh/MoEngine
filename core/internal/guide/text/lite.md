# MoEngine Lite — working together

Use `"$MOE_CLI"` for every command. The current conversation and originating browser are supplied by the workspace. Start with what the user already has. Open an existing file or use an existing tool when it fits.

## 1. Shared State: understand and adjust the same thing

If the user asks “Why is this happening?”, look for a selection or state snapshot in their message. It may contain the exercise they attempted, a simulation's parameters, or the page they turned to. A snapshot is data from that moment, not a live view or a request to change anything. Answer directly when it is enough.

`show` and `context` list available actions per instance. Prefer supported changes. Use the latest ref; after a fork or reload, rediscover instances with `context`.

```bash
"$MOE_CLI" state get REF                  # refresh one snapshot, not the page
"$MOE_CLI" state set REF '{"kp":2}'       # replace named top-level fields
"$MOE_CLI" js REF 'document.title'        # expression or async body; omit code for stdin
```

JavaScript operates the user's live app, even without Shared State. It can have lasting effects. Return only what you need; large results go to local files. Don't bypass a stale patch with JS or assume a timeout means nothing happened.

Keep Shared State small: snapshots travel with messages and `context` can return many together. Share current choices and a few key results, not histories or datasets. Inspect details on demand.

`/_moe/client.mjs` is a URL served from the embedded SDK, not a file to locate on disk. To inspect a method, filter the module source, e.g. `"$MOE_CLI" sdk | grep -n -A 20 'function kv('`. Import it in a module script:

```js
import { createClient } from '/_moe/client.mjs'
const moe = createClient()
const state = moe.sharedState({ kp: 1, ki: 0 }, render, { writable: ['kp', 'ki'] })
const slider = document.querySelector('#kp')
slider.oninput = () => { state.kp = Number(slider.value); render() }
function render() {
  slider.value = state.kp
  drawResponse(state) // your drawing function
}
render()
```

Initialize once per page. Render controls and results from the **returned state on first load**, not from hardcoded DOM defaults: launch values may already have overridden them. Call `render()` yourself. Use the returned object like ordinary JSON, including for nested changes. Initialization alone doesn't attach anything. After changes, a related conversation can receive the latest state at send time; explicit questions and selections capture it at the time of the action. The callback runs after a remote patch, not during initialization or local edits. Omit it for read-only sharing. With a callback, restrict writable fields to safe controls: patches take effect without another confirmation. Never execute patch contents as code.

Keep derived results read-only. Avoid secrets and per-frame updates. Store durable data in KV or files.

## 2. Picking up where you left off

When the user returns with “Let's continue” or “Where were we?”, the conversation tells you what you were working on together and why. The workspace shows what exists now. The user may have worked independently, and old state references may have expired.

Use `"$MOE_CLI" context` when you need to reorient yourself. It lists related resources, how to open them, and available live state on the sending device without opening or refreshing anything. Offline or from a terminal, only static information is available.

Help the user recover their train of thought, too. When reading a book together, a reminder of the idea you were exploring and a return to that passage may be more useful than the last page number.

The active resource is the selected tab at send or query time, even on phones showing chat. It may be absent from a message. `section` and `visibleLines` describe the reading viewport, not the cursor. `lastSave` is a cursor hint at save time, not a record of edits. Check relevant text on disk if edits might overlap.

## 3. Read and work on documents together

```bash
"$MOE_CLI" show ./notes.md
"$MOE_CLI" show ./paper.pdf
"$MOE_CLI" show ./paper.pdf --state '{"page":5}'
```

Paths are relative to the conversation's working directory. Markdown opens in Milkdown. To point to a passage, use `show ./notes.md --state '{"find":"short phrase"}'` or patch `find` on the live instance. It reveals the first matching heading or text block without moving the cursor. Visible documents update automatically without approval. Markdown pauses updates during editing. Leave the reader in place for routine changes.

When reviewing a PDF together, the user might want to fix a paragraph themselves. Find it in the Typst or LaTeX source and bring it into view:

```bash
"$MOE_CLI" show ./chapters/results.typ --state '{"line":132}'
```

The text editor opens ordinary UTF-8 files up to 4 MiB. `line` highlights a 1-based source line without moving the cursor. Use `--with builtin:text` to inspect HTML source instead of running it.

You and the user edit the same files. Check for recent changes before writing; unsaved edits aren't on disk. Saving source does not necessarily rebuild its output. If the user needs an updated PDF, check that it was rebuilt or run the project's build.

The PDF reader shares `page` and `totalPages`. To point to a passage from extracted text (e.g. `pdftotext`), use `show ./paper.pdf --state '{"find":"distinctive short phrase"}'` or patch `find` on the live reader. Search starts on the current page and wraps once. If you know the page, patch `page` instead (1-based file order, not printed labels). The snapshot tells you where the user was, not what the page says. Read the relevant pages in the actual file.

<!-- persistent-tool -->
Reading together is different from summarizing a document for someone. Give the user time to examine what you're referring to. Avoid flipping through multiple pages during a single explanation.

## 4. Build a small tool

Unlike chat and Markdown, HTML apps must load their own math renderer if needed. Even single-file apps can use browser APIs directly, including Web Serial, WebUSB, Web Bluetooth, camera, microphone, clipboard and location. Check support and request device access from a user gesture. Devices belong to the browser, not the remote server. Trusted CDN scripts are allowed and run with the app's privileges.

For a simulation, exercise, comparison, or visualization, prefer one self-contained HTML file with a descriptive, unused name. No manifest, server, or project setup is needed. Even a tool used once can be worthwhile.

```bash
"$MOE_CLI" show ./pendulum.html
"$MOE_CLI" show ./pendulum.html --state '{"length":2}'
"$MOE_CLI" show ./pendulum.html --refresh
"$MOE_CLI" show ./pendulum.html --refresh --state '{"length":2,"damping":0.1}'
```

Choose one. Plain `show` presents the app without resetting a running page. `--state` alone initializes writable fields on first open or patches the running version without reloading. Check the result before claiming success.

Unlike a document update, reloading a web app replaces running code and can discard the user's work. After changing that code, `--refresh` **asks the user to reload**. The old code keeps running until they accept; reloading invalidates its state references. To start the new version with specific values, include `--state` in that same refresh request. Supply all writable values you want to carry over; others start from the new defaults. A staged update is not an applied update. Tell the user to accept the refresh, then continue your explanation. Don't send a follow-up patch, wait, poll, or repeat `show` to force it.

Let the page handle direct manipulation, computation, and feedback. Use chat for explanation, reasoning, and follow-up. A user can ask about the page directly; don't build a second chat interface or add a question form by default.

## 5. Design for the space available

Include the workspace theme and mobile viewport in the head:

```html
<meta name="viewport" content="width=device-width, initial-scale=1">
<link rel="stylesheet" href="/_moe/ui.css">
```

Use `/_moe/theme.css` for variables alone. The workspace handles iOS focus zoom at the top level. If your page also opens independently, append `, maximum-scale=1` to the viewport meta content on iOS only (including desktop-mode iPads) to suppress Safari's input focus zoom. Don't cap zoom on other platforms or use `user-scalable=no`.

Expect a narrow pane or phone. Keep controls, the main visual, and key readings together. For a plot, use a three-child layout:

```html
<main class="stage">
  <header class="row">...</header>
  <section class="card viewport">...</section>
  <footer class="row">...</footer>
</main>
```

Use `ResizeObserver` to size canvas or SVG to its container. Avoid fixed desktop dimensions and oversized introductions.

## 6. Use existing local resources

```html
<video controls src="/_moe/localfiles/clips/demo.mp4"></video>
```
```js
const data = await fetch('/_moe/localfiles/results.json').then(r => r.json())
```

Choose delivery by intent: show a static image inline with `![chart](/_moe/localfiles/chart.png)`, offer a download with `[report.pdf](/_moe/localfiles/report.pdf)`, or use `show` to read, edit, or interact together. Once presented, refer to the item by name; add a separate download link only when useful. An HTML download does not launch the workspace app. Plain relative chat links do not access files. Keep single-file HTML's own JS and CSS inline; use a project for multiple source files.

**Markdown files are not chat messages.** Only MoEngine chat and hosted webpages resolve `/_moe/localfiles/`. Never put those URLs in a `.md` file. Use paths relative to the document so other Markdown editors can open the same images and links. For example, link from `notes/report.md` to `notes/figures/chart.png` with `![chart](figures/chart.png)`.

`/_moe/localfiles/` reads within the granted task directory (the project directory for standalone launches). Changing conversations doesn't change this grant. Encode individual path segments. Media supports Range requests. No copying, Base64 embedding, upload, or extra server is needed. Access is read-only; no directory listing, hidden paths, symlinks, or traversal. Only load trusted scripts: they can read these resources too.

## When you need more

Run `"$MOE_CLI" guide <topic>` only as needed: `storage` for saved progress, KV and Files; `app` for multi-file tools or explicit in-app questions; `reuse` for a reference app not yet bound to this task. If the user wants independent hosting or access for others, consider `publish`.
