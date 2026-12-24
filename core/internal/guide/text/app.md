# Extending a workspace application

Use `"$MOE_CLI" guide lite` for the single-file baseline. Add only what the task needs.

## Multiple files

Use a dedicated project directory when assets, modules or a build make a single file impractical. Put only public outputs under `web/`, beginning with `web/index.html`. Do not serve the whole working directory. Example `pendulum/moe.yaml`:

```yaml moe.yaml
name: pendulum
static: web
```

```bash
"$MOE_CLI" host ./pendulum --show
"$MOE_CLI" show pendulum --refresh
```

Build first if necessary. To move an existing app or upgrade a single file, prepare an unregistered destination, then run `"$MOE_CLI" migrate ./pendulum.html ./pendulum/` before showing the new path. This preserves identity and data across tasks; it doesn't move source files. For a separate derivative see `"$MOE_CLI" guide reuse`.

Use `"$MOE_CLI" describe <app>` to read shared notes before updating them. Preserve non-obvious workflows, data keys, scopes and scripts. Keep build and verification notes in project development instructions. Never include credentials or copies of private records.

## Standalone display

The workspace handles iOS input focus zoom. If your page also opens independently, append `, maximum-scale=1` to the viewport meta content on iOS only (including desktop-mode iPads). Don't cap zoom on other platforms or use `user-scalable=no`.

## Selected text

By default, selecting text in an app offers to ask a new question through the composer, with the current state. For a document or reader, where people quote and comment on passages, hand selections to the workspace's quote and reply popup instead:

```js
moe.chat.selection('.article', (range, text) => ({ text, location: 'Section 2' }))
```

The function runs only when the user quotes the selection. `location` is a short label shown with the quote.

## Explicit questions or results

Use Shared State for ordinary discussion. For a deliberate action such as submitting a completed exercise, call `compose` from a user gesture in the workspace. The SDK is served by Lite; import it in a module script.

```js
import { createClient } from '/_moe/client.mjs'
const moe = createClient()
ask.onclick = async () => {
  const receipt = await moe.chat.compose({
    context: { question: current.text, choice: selected },
    target: 'topic', topic: `exercise:${current.id}`, title: current.title
  })
  showStatus(receipt.status)
}
```

Supply `message` (editable, up to 8000 UTF-16 units), `context` (text, JSON object or array, up to 4 MiB UTF-8), or both. Let the user write their own question when possible. Include only relevant information; don't duplicate state already captured. Large context above 16 KiB becomes a local attachment on confirmation.

When the question is about something visual, such as a plot or a drawing, add `images`: up to 4 PNG, JPEG, GIF or WebP `Blob`s (or `canvas.toDataURL()` strings), 12 MiB each. Base64 inside `context` is only text to the model. The user sees each picture and can remove it before sending.

```js
const blob = await new Promise((done) => canvas.toBlob(done))
await moe.chat.compose({ context: { frequency }, images: [blob] })
```

`target` suggests a destination: `current` (default) for the related conversation used most recently, `return` for the initiating one, `new` for a separate discussion, or `topic` to continue a stable topic within this workspace and app. Use a stable key up to 128 UTF-16 units, not a shuffled index. The user can edit, redirect or cancel before submission.

The app receives status, not the answer. `accepted` means submitted, not finished. Handle `cancelled`, `busy`, and `unknown`; don't automatically retry uncertain submissions. For `panel_required`, ask the user to open the app in the workspace. Never pass CLI credentials or conversation IDs to page scripts.
