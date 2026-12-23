# Using an existing app for another task

The user chose a reference, not a storage mode. Identify what they want to keep. Ask about consequential choices in their terms, not CLI flags. `"$MOE_CLI" describe <resourceId|usageId>` reads the shared description and, for a usage, its directory and data identity.

Run `"$MOE_CLI" context`. A tool reference alone selects no source data. An existing workspace binding takes precedence. With one specific source and no binding, its KV and Files are read-only. For multiple sources, add `--from <usageId>` to `use`; do not guess. Stay in this conversation; don't bypass this boundary. See `"$MOE_CLI" guide storage` for data inspection.

To keep the same code, choose **one** command with the actual source path:

```bash
"$MOE_CLI" use ./quiz.html --fresh  # empty space; initialize required data
"$MOE_CLI" use ./quiz.html --share  # continue editing the same records
"$MOE_CLI" use ./quiz.html --copy   # independent copy, preserving file IDs
```

This binds and presents the app once. Do not show the reference first. Both user and app scopes follow the binding; ordinary files in the working directory are not copied. Code remains shared, so protect existing uses and data. Refresh after code changes, not data changes.

For independent code, copy to a new path and show that HTML, or use a distinct manifest name and host the new project. Do not bind the original. Migration changes the original address for all tasks; it is not a fork. Unused references can remain unbound.
