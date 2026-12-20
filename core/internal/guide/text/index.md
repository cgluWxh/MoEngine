# MoEngine workspace guide

Start with the user's task. You can open a document alongside chat, use an existing tool, or build a small interactive page. Most tasks need no setup. Inside the workspace, always run `"$MOE_CLI" guide lite` rather than using a binary on PATH. From a regular terminal use `moe guide lite`.

Read only the topic needed for the next decision:

- `lite` — Shared State, reading documents together, single-file tools, workspace styling and local resources.
- `storage` — save or inspect local app data with KV and Files.
- `app` — multi-file tools, explicit questions and result handoff.
- `reuse` — choose how to use an existing app in a new task.
- `publish` — optional independent hosting and server administration.
