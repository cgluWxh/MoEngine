# Publishing an application

Publishing is optional. Saving work, using an app again, or accessing a connected machine from a phone through Remote does not require deployment. Publish only when the user wants independent hosting or access for others. Confirm audience, data placement and permission to deploy first. A workspace app's local files, state and data do not automatically follow it to a server.

Inside Lite use `"$MOE_CLI"` in place of `moe` in terminal examples. Consult `moe guide <topic>` as needed:

1. `talk`: discuss consequential choices. Check the target with `moe whoami`; if needed, use `moe login <platform-url>` and ask the user to confirm in their browser. `moe logout` revokes this device's token.
2. `platform`: review the project layout, build and runtime contract. Start a new project with `moe init <name>` in an empty directory only if needed. Prefer static hosting unless a backend is necessary. See `recipes` for examples.
3. `auth`, `data`, `background`: use platform identity, persistent storage, notifications and jobs. Store secrets with `moe env set`, never in source or manifests. Backend processes share a system account; this is not a sandbox.
4. `check`: test with `moe dev`, validate with `moe check`, and review access before release. `deploy`: publish with `moe deploy`, then verify with `moe status`, `moe logs` and `moe deploys`.
5. `admin`: server management. Obtain explicit permission before changing ownership, access or production data, or running `moe delete` (irreversible).

Use `moe version` and `moe update --check` to diagnose version differences. Don't update the installation without authorization.
