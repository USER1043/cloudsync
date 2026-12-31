# Architecture

Go 1.27.3 (`go.mod`), no CGO, so it cross-compiles (`GOOS=linux`,
`GOOS=windows`). The design decisions behind this layout are in
`DECISIONS.md`.

## How a sync works

1. `localfs.Scan` walks the local folder and the Drive folder is listed
   (`gdrive`), both filtered by the same rules (`filter`).
2. A planner turns the two listings into actions. A root's first sync uses
   `plan.FirstSync` (union merge). Every later sync uses
   `reconcile.Reconcile`, a three-way comparison of the scan, the Drive
   tree and the base (what the state DB recorded at the last sync).
3. `engine` carries the actions out and records each result in the state
   DB (`state`).

**The root name is the state DB key; never rename a root.** The Drive
change-feed start token is saved before the first sync touches anything.

## Packages

### `cmd/cloudsync`: the command line

Commands: `login`, `logout`, `whoami`, `init`, `plan`, `sync`, `deletes`,
`run`, `status`, `start`, `stop`, `update`, `version`.

| File | Role |
|---|---|
| `plan.go`, `sync.go` | `plan` and `sync`. They use `plan.FirstSync` until a root's first sync is done, then `twoway.go`. `openState` takes the sync lock and waits for another process's lock; `peekState` reads without it |
| `twoway.go` | Later syncs: `planLater` (root-folder checks, `reconcile.Reconcile` with `Skips`, `Gate`), `syncLater`/`runLater` (delete log, held deletes, `engine.Sync`) |
| `folder.go` | `folder`: a synced folder's path plus its stand-in names, for code that touches files directly (`decide.go`, `show.go`, `window.go`). Use `abs`/`absNew`, never `filepath.Join` with a true path |
| `show.go` | What a click on a notification opens: a `subject` (files, log, held deletes, choice), kept in `status.json` so the Windows tray can open it. `show_linux.go` uses D-Bus and `xdg-open`, `show_windows.go` the shell (`SHOpenFolderAndSelectItems`, `ShellExecute`) |
| `deletes.go` | `deletes`, `deletes approve`, `deletes cancel`. Approve and cancel run a full sync with that answer, so held deletes are re-checked first |
| `run.go` | `cloudsync run`: catch-up per root with retries, then a loop: `internal/watch` signal → `schedule` (1 s quiet, 30 s cap) → live pass; hourly rescan; flush at exit; `fatal` vs retried errors. Also `alert`/`resolve`, `trouble`/`recovered` (quiet until offline 30 min or failing 10 min), `afterSync` (held deletes, conflicts, failing files), `shutdownStarting`, `holding`, `flush` (40 s, skipped at once if `Ping` fails) |
| `live.go` | `planLive` rescans and reconciles against the state DB standing in for Drive (`treeFromBase`), so a live pass only uploads, moves or trashes in Drive. It skips held deletes, files changed in the last second and the `session`'s unsynced Drive paths; its held deletes join the pending question (`later.live`) |
| `drivecheck.go` | `checkDrive`, every minute from the live loop: `readFeed` reads Drive's change feed, `concerns` compares its entries with the state DB (so CloudSync's own uploads don't count) and marks a session `behind`; `catchUp` then makes a new session. `endChecks` stops it at shutdown |
| `reminders.go` | Issues shown at every start until the owner decides: `findOpen` works them out from the scan (conflict copies by name, `engine.ConflictOriginal`) and the state DB (files renamed in two places, `renamed_twice:<root>`); `remind` shows them, or takes them down when over |
| `pending.go` | The unsynced-files list saved at shutdown; `catchUp` warns about other computers' stale lists (`warnStale`) and removes this computer's own |
| `errors.go` | `classify`/`describe` turn errors into plain words with a fix (offline, Google failing, rate limit, sign-in, Drive full, root folder, local file problems). Used for logs, `main`'s errors and `engine.Options.Explain` |
| `status.go` | `statusKeeper` writes `status.json` in the state folder (state, detail, recent warnings); `run.lock` marks `run` as running (one instance); `cloudsync status` |
| `setup.go` | `start`/`stop`/`update`, `place` (usual vs scratch placement), the `service` interface |
| `setup_linux.go` | Two systemd user units: the sync and the tray icon |
| `setup_windows.go` | Startup entry (runs `tray`), windowless copy, named events (stop, trayexit, syncnow, pause, resume, window, windowexit), `launchTray/launchRun/haltRun`, `run --log-file` and `tray` with `--config/--state-dir` |
| `tray.go` | `cloudsync tray`: the icon's process. Takes `tray.lock`, polls `status.json` every second for the icon state, builds the menu's `Controls`, and acts through a `traySystem`. On Windows it also starts `run` and shows new warnings (balloons) |
| `tray_windows.go`, `tray_linux.go` | The `traySystem` of each: named events and Explorer; systemctl, `xdg-open`, the journal, and a session-bus object in `run` for sync now, pause and resume |
| `control.go` | Tray helpers that need no Windows: `trayState`, `statusLine`, `warningDiff`, `tray.lock`, `readStatus`, and `ctlOp` (sync now / pause / resume) that `run`'s live loop (and `waitPaused` during the catch-up) handles; `interruptible` lets a pause cancel the work in progress |
| `pe.go` | `makeWindowless`: patches the PE subsystem, like `editbin` |
| `logfile.go` | Rotating log, 5 MB + 1 old |
| `version.go` | Git commit as the version (`buildVersion`) |
| `progress.go` | Terminal progress bar |

### `installer/` and `.github/workflows/release.yml`: releases

Pushing a tag like `v0.1.0` builds and publishes a GitHub release with
`cloudsync-setup.exe` and `cloudsync-linux-amd64.tar.gz`.

| File | Role |
|---|---|
| `installer/cloudsync.iss` | Inno Setup script for the Windows installer: per-user, to `%LocalAppData%\Programs\CloudSync`, adds that folder to the user PATH, stops a running CloudSync before replacing it (and restarts it afterwards), offers `cloudsync start` on the last page, uninstalls cleanly |
| `installer/install.sh` | Ships in the Linux archive: copies `cloudsync` to `~/.local/bin` and warns if that isn't on the PATH; if already installed it runs `cloudsync update` instead |
| `.github/workflows/release.yml` | Windows job (checks, console + `-H=windowsgui` builds, ISCC), Linux job (checks, static build, tarball), then a release job |

### `internal/config`

`config.toml` load/write/validate, `ParseSize`, per-OS dirs. No built-in
default root: a missing config returns `ErrNoConfig`. `CLOUDSYNC_CONFIG`
and `CLOUDSYNC_STATE_DIR` override the config file and state folder.

### `internal/auth`

OAuth loopback + PKCE, token in the OS keyring (`go-keyring`), refreshed
tokens saved back.

### `internal/gdrive`

Drive v3:

- Folders: `EnsureFolder` looks first; `CreateFolder` skips the lookup and
  looks only on a retry.
- Listing: `ListTree`, `Tree.Filter`, `HasChildren`, `Stat`.
- Change feed: `StartPageToken`, `Changes` (one page, no retries), `TokenExpired`.
- Transfers: chunked resumable uploads (8 MiB chunks), downloads, `Update`
  in place (refuses with `ErrChanged` if Drive's copy isn't the last-synced
  checksum), `Move` (same check, plus name and parent), `Trash`. `countingTransport` counts upload progress.
- `Retry`: backoff on 429, 5xx, rate-limit 403 and network errors; never
  on a refused sign-in. `Temporary` and `SignInRejected` classify errors.
- `small.go`: `ReadSmall`, `WriteSmall`, `RemoveSmall`, `Ping`.

### `internal/filter`

gitignore-style `Matcher` (last match wins, `!`, anchored `/x/`, `**`,
case-insensitive), `.cloudsyncignore`, size limit, and `CheckName` for
names no system can sync.

### `internal/winname`

Windows stand-in names: `Encode` (pure), and `Map` (true path ↔ local
name, case-insensitive taken names, `Found` for scans, `Assign` for new
entries, `Move` for renames). A nil `*Map` is the identity, used on Linux.

### `internal/localfs`

`Scan` walks a root, skips repos, applies rules, flags issues, and reports
true paths through a `winname.Map`. `MD5File`.

### `internal/plan`

`FirstSync`: the pure union-merge planner. Exact path matching.
`elsewhere.go` finds what a first sync may be about to keep twice:
`SameContent` (same size and MD5 at another path) and `SimilarFolders` (names
that differ only in case, spaces or punctuation). `plan` and `sync` print
both; they never change the plan.

### `internal/reconcile`

The planner for later syncs.

- `Reconcile`: a pure three-way comparison of scan, Drive tree and base
  into actions (upload, download, trash here or in Drive, conflict,
  folders, record, forget, wait).
- `findMoves` (`moves.go`) runs first: it finds renamed files and folders
  and applies them to its view, so the other actions use the paths as they
  are after the moves.
- `Skip` keeps paths that are missing for other reasons from being
  trashed. `Skips` builds it from the scan and Drive tree (repos, too
  large, unreadable, Drive duplicates, Google Docs, Drive-side filtered).
- `Guard` interface with `DefaultGuard` (more than 50 files or 10%).
  `Gate` applies it with the owner's answer to earlier held deletes
  (approve runs them, cancel `Undo`es them).

### `internal/engine`

Carries out a plan: `FirstSync` from `plan`, `Sync` from `reconcile`; both
run the same actions.

- Moves first (`moves.go`): folders outermost first, then, once new folders
  exist, files. After a failed move, actions at its new path are left for
  the next run.
- Folders a depth at a time, each depth in parallel.
- Then 8 parallel transfers, largest first, MD5-verified.
- Atomic downloads (`.name.cloudsync-partial`, then rename), keep-both
  conflicts, progress callbacks.
- `Sync` checks every change against what the plan saw: a local file saved
  after the scan is never overwritten or trashed, and an update that finds
  a newer Drive edit becomes a conflict.
- Trashes go to `Options.Trash` (default `trash.Move`) or Drive's trash;
  folders are removed only when empty.

### `internal/trash`

`Move` to the OS trash. Linux: freedesktop.org Trash (home trash, or the
file system's `.Trash-$uid` across devices/subvolumes). Windows: Recycle
Bin via `SHFileOperationW` (asks before deleting outright what the Recycle
Bin can't take).

### `internal/state`

SQLite (`modernc.org/sqlite`), schema v2 (migrates v1).

| Table | Holds |
|---|---|
| `items` | Per root/rel: drive_id, size, md5, local_mtime, local_name (Windows stand-in) |
| `meta` | Drive changes token, `first_sync_done:<root>`, `root_folder_id:<root>`, `renamed_twice:<root>`, `computer_id` |
| `delete_log` | Each run's deletes, root size, whether the guard held them and the owner's answer (auto, pending, approved, cancelled, superseded) |
| `held_deletes` | The pending event's deletes; one pending event per root |

### `internal/watch`

Signals "something changed" under a root, never what: callers rescan, so a
lost or merged event can't lose an edit. Linux: fsnotify (inotify) per
folder, with the folder list refreshed after each pass. Windows: one
recursive `ReadDirectoryChangesW` on the root, so subfolders stay
renamable.

### `internal/shutdown`

Hears a shutdown as early as the system allows. `Hooks.Starting` (save the
unsynced-files list), `Holding` (Windows only: the reason to hold, or ""),
`Ending` (Windows `WM_ENDSESSION`). Linux: a logind **delay** inhibitor and
`PrepareForShutdown`, matched only from logind. Windows: a hidden top-level
window on a locked thread, answering `WM_QUERYENDSESSION` with
`ShutdownBlockReasonCreate`. Sleep is never touched.

### `internal/window` and the CloudSync window

`page.html` draws the window; `window_linux.go` shows it with WebKitGTK,
`window_windows.go` with WebView2 (its files are in `window/` in the state
folder; `window.lock` marks it as open). The
page gets data through `update(...)`/`done(...)` and reports clicks with a
script message; file names are only ever set as text. `cloudsync window`
(`cmd/cloudsync/window.go`) polls `status.json`, whose `issues` and `recent`
`run` keeps for it, and passes a choice to `run` over the session bus
(`Decide`) or, on Windows, a named pipe (`decide_windows.go`). `daemon.decide` in `decide.go` checks the files are the ones the
owner saw and then renames and trashes them like the owner would, so the
normal pass syncs the result.

### `internal/notify`

Desktop notifications with no repeats: the same key and text at most once
an hour; a new message replaces its key's last one; `Clear` when the
problem is gone; a nil `*Notifier` is a no-op. Linux:
`org.freedesktop.Notifications` on the session bus (critical ones stay
until dismissed; a click runs `Message.Open`, set in `cmd/cloudsync/show.go`), and in `tray_linux.go` a StatusNotifierItem icon with a
dbusmenu menu, tested on a private `dbus-daemon`. Windows: a tray icon (`Shell_NotifyIconW`) on a hidden
window; balloons show as notifications, and `clickOpens` decides what a click
on one opens. A left click opens the window; a right click opens the
menu (`menu.go`: `Controls`, `Snapshot`, the pure `buildMenu` and
`choose`; `menu_windows.go` draws it with `TrackPopupMenu`) and a colour
and tooltip set with `SetState` (`icon.go` draws a cloud with a symbol per state (tick, sync arrows, !, cross, pause, stop) at runtime, at the display's tray size,
no image files). Only `cloudsync tray` uses these.
