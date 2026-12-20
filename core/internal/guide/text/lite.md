# MoEngine Lite — working together

Use `"$MOE_CLI"` for every command. The current conversation and originating browser are supplied by the workspace. Start with what the user already has. Open an existing file or use an existing tool when it fits.

## 1. Shared State: understand and adjust the same thing

If the user asks “Why is this happening?”, look for a selection or state snapshot in their message. It may contain the exercise they attempted, a simulation's parameters, or the page they turned to. A snapshot is data from that moment, not a live view or a request to change anything. Answer directly when it is enough.

A writable snapshot includes a reference to that instance. To demonstrate a change or make a requested adjustment, use its reference, for example:

```bash
"$MOE_CLI" state set <ref> '{"kp":1.2}'
```

Only the named top-level fields are replaced; supply the whole value of any nested field you change. Respect writable fields. Check the result. If the user moved on or the reference expired, don't retry the old patch or overwrite their work.

When building a page, expose what would help you understand the user's next question. The SDK is served by Lite; import it in a module script, not from disk:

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

Initialize once per page. Use the returned object like ordinary JSON, including for nested changes. Initialization alone doesn't attach anything. After changes, a related conversation can receive the latest state at send time; explicit questions and selections capture it at the time of the action. The callback runs after a remote patch, not during initialization or local edits. Omit it for read-only sharing. With a callback, restrict writable fields to safe controls: patches take effect without another confirmation. Never execute patch contents as code.

Share meaningful choices, parameters, and key results, not secrets, entire datasets, or every animation frame. Shared State is for collaboration, not storage. Save durable data separately in KV or files.

## 2. Read and work on documents together

```bash
"$MOE_CLI" show ./notes.md
"$MOE_CLI" show ./paper.pdf
"$MOE_CLI" show ./paper.pdf --state '{"page":5}'
```

Paths are relative to the conversation's working directory. Markdown opens in the built-in editor. The user can edit and save; you can work directly on the source file. Check for their edits before writing.

The PDF reader shares `page` and `totalPages`. Only `page` is writable. Count from 1 in file order, not by printed page labels. The snapshot tells you where the user was, not what the page says. Read the relevant pages in the actual file. Use `"$MOE_CLI" context` to locate associated resources if needed.

When reading together, navigate to one relevant passage, explain it in chat, then give the user time to look. Don't flip through multiple pages during one explanation. If asked for an independent summary, read through the document and deliver it without pausing at each page.

## 3. Build a small tool

Even single-file apps can use browser APIs directly, including Web Serial, WebUSB, Web Bluetooth, camera, microphone, clipboard and location. Check support and request device access from a user gesture. Devices belong to the browser, not the remote server. Trusted CDN scripts are allowed and run with the app's privileges.

For a simulation, exercise, comparison, or visualization, prefer one self-contained HTML file with a descriptive, unused name. No manifest, server, or project setup is needed. Even a tool used once can be worthwhile.

```bash
"$MOE_CLI" show ./pendulum.html
"$MOE_CLI" show ./pendulum.html --state '{"length":2}'
"$MOE_CLI" show ./pendulum.html --refresh
```

These are alternatives. Plain `show` registers and presents the file without resetting state. Use `--state` to initialize writable values on first open or update an existing instance without reloading. Check the returned snapshot or confirmation before claiming success. Use `--refresh` after changing source, not after changing data. Don't combine the two flags.

Let the page handle direct manipulation, computation, and feedback. Use chat for explanation, reasoning, and follow-up. A user can ask about the page directly; don't build a second chat interface or add a question form by default.

## 4. Design for the space available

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

## 5. Use existing local resources

```html
<video controls src="/_moe/localfiles/clips/demo.mp4"></video>
```
```js
const data = await fetch('/_moe/localfiles/results.json').then(r => r.json())
```

In chat, use `![chart](/_moe/localfiles/chart.png)` for inline images or `[report.pdf](/_moe/localfiles/report.pdf)` for downloads. Plain relative chat links do not access files. Keep single-file HTML's own JS and CSS inline; use a project for multiple source files. Markdown documents still resolve relative images from the document directory.

`/_moe/localfiles/` reads within the granted task directory (the project directory for standalone launches). Changing conversations doesn't change this grant. Encode individual path segments. Media supports Range requests. No copying, Base64 embedding, upload, or extra server is needed. Access is read-only; no directory listing, hidden paths, symlinks, or traversal. Only load trusted scripts: they can read these resources too.

## When you need more

Run `"$MOE_CLI" guide <topic>` only as needed: `storage` for saved progress, KV and Files; `app` for multi-file tools or explicit in-app questions; `reuse` for a reference app not yet bound to this task. If the user wants independent hosting or access for others, consider `publish`.
