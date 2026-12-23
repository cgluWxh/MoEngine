# Using an existing app for another task

The user chose a reference, not a storage mode. Identify what they want to keep. Ask about consequential choices in their terms, not CLI flags. `"$MOE_CLI" describe <resourceId|usageId>` reads the shared description and, for a usage, its directory and data identity.

References are passive. Plain `show`, `kv` and `files` use this workspace's binding, or the app's default data when there is none. Run `"$MOE_CLI" context` to see bindings. To look at a referenced use without binding it, name it for that one read:

```bash
"$MOE_CLI" kv ls --local --app quiz --from <usageId> --values
```

`--from` never writes, and only accepts a use referenced in this conversation. See `"$MOE_CLI" guide storage` for data inspection.

To work with the same code, choose **one** command with the actual source path:

```bash
"$MOE_CLI" use ./quiz.html --fresh                   # empty space; initialize required data
"$MOE_CLI" use ./quiz.html --share --from <usageId>  # continue editing the same records
"$MOE_CLI" use ./quiz.html --copy --from <usageId>   # independent copy, preserving file IDs
```

This binds and presents the app once; do not show it first. `show` alone binds the default data. A binding cannot be replaced. Both user and app scopes follow the binding; ordinary files in the working directory are not copied. Code remains shared, so protect existing uses and data. Refresh after code changes, not data changes.

For independent code, copy to a new path and show that HTML, or use a distinct manifest name and host the new project. Do not bind the original. Migration changes the original address for all tasks; it is not a fork. Unused references can remain unbound.
