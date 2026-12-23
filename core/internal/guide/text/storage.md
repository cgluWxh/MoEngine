# Persistent workspace data

Use Shared State for live interaction. Save progress, records and preferences in KV; use Files for uploaded bytes or an explicitly chosen local file for a document. Don't rely on browser storage for durable work. Existing local media can be read directly (see `"$MOE_CLI" guide lite`).

For earlier work, use the supplied context and resource notes (`"$MOE_CLI" describe <resourceId>` for the full text). Inspect the relevant keys or file metadata as needed. Don't ask the user to re-enter available information. Avoid unrelated records. For large results, inspect the format, then pipe or redirect into a script and return only relevant samples or summaries.

```js
import { createClient } from '/_moe/client.mjs'
const moe = createClient()
const kv = moe.kv('user')
await kv.set('progress', { completed: 3 })
const progress = await kv.get('progress') // undefined if absent
const uploaded = await moe.files.upload(file)
image.src = moe.files.url(uploaded.id)
```

For workspace data always include `--local`, even in Remote. Replace the example app with the registered name or actual path. Browser default is private `user`; CLI default is shared `app`. Add `--current-user` for private data, not a hardcoded identity.

```bash
"$MOE_CLI" kv ls --local --app ./quiz.html --current-user
"$MOE_CLI" kv get progress --local --app ./quiz.html --current-user
"$MOE_CLI" files ls --local --app ./quiz.html --current-user
```

Values are JSON up to 1 MiB each. Split large collections by record; debounce and serialize saves, surface errors, and use version checks for concurrent edits. `kv.list({updatedAfter: ms})` or `kv ls --updated-after MS` filters existing records, not a reliable changelog.

If saved values can change elsewhere, subscribe and re-read: `const stop = kv.subscribe(async () => render(await kv.get('progress')), {key:'progress'})`. Initial connection and reconnects can trigger reads. Do not overwrite unsaved edits. For non-KV changes, use `moe.subscribe('analysis', reload)` with `"$MOE_CLI" invalidate analysis --local --app ./quiz.html --current-user` after commit. No page refresh needed.
