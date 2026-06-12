# Build Info Uiblock

The build info uiblock exposes stamped build metadata from a running Go binary
and provides reusable frontend helpers for frontend/backend version checks.

The uiblock is layered:

- `proto`: `BuildInfoService.GetBuildInfo`.
- `backend`: Go service registration backed by `lib/stamp`.
- `frontend`: framework-neutral TypeScript client, generated frontend metadata,
  formatting, reload helpers, and a rate-limited build-info loader.
- `frontend:react`: React hook for polling build metadata without any UI
  toolkit dependency.
- `frontend:mantine`: optional Mantine components. `BuildInfoBlock` is an
  app-shell notifier and renders only when the frontend/backend builds differ.
  `BuildInfoPanel` renders full build metadata for admin and settings pages.
- `cli`: command-line inspection of running binaries.

## Workspace Status

The canonical status command is `bazel/workspace_status.sh`. Consumers should
copy it or wrap it locally:

```text
source: bazel/workspace_status.sh
copy to: scripts/workspace_status.sh
```

Then configure the consuming workspace's `.bazelrc`:

```text
build --workspace_status_command=scripts/workspace_status.sh
build --stamp
```

Do not point `.bazelrc` at a developer-local absolute path such as
`/opt/projects/.../bazel/workspace_status.sh`; that breaks remote execution and
makes fetched enkit modules behave differently from local checkouts.

The buildinfo uiblock consumes these enkit-native keys:

```text
COMMIT_SHA
GIT_BRANCH
STABLE_GIT_CHANGES
STABLE_GIT_DIRTY_FILES
STABLE_GIT_MASTER_SHA
STABLE_GIT_MASTER_DISTANCE
STABLE_ENKIT_USER
BUILD_TIMESTAMP
```

Do not add duplicate aliases such as `STABLE_GIT_COMMIT` when an existing key
already carries the same meaning. Add a new key only when no existing key
represents the value.

## Timestamp Discipline

Version freshness checks compare `COMMIT_SHA`. `BUILD_TIMESTAMP` is volatile and
therefore dirties stamped binaries, frontend bundles, and OCI app layers on every
build. Enkit keeps it because existing version and metrics surfaces expose build
time, and the buildinfo block should report the same metadata end to end.

Bazel provides `BUILD_TIMESTAMP` in the volatile status file. The Go backend
gets it through `lib/stamp`, and the frontend `build_info_ts` rule embeds it in
the generated TypeScript metadata.
