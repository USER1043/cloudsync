# Issue log

Problems found while building and running CloudSync, and how each was
solved. Add an entry when an issue is found and update it when it is
solved; don't delete solved entries. This repo is public, so use generic
examples, never real file names or paths from the synced folder.

Earlier gotchas (Drive's millisecond `modifiedTime`, `go-api` buffering
small uploads, Windows locking the running `.exe`) are recorded in
`CLAUDE.md` under "Gotchas".

## Next steps

In this order. Discuss the design with the owner before coding.

1. **First release (#13):** push a tag, install `cloudsync-setup.exe` on
   Windows, then turn on `cloudsync start` for the real root from a normal
   terminal (see #9).
2. **Check by eye on Windows,** since these can't be tested from a script:
   - the tray icon: its menu (every item), colours and tooltip (#14), and
     its notifications, including a click on one (#22);
   - the CloudSync window with the real sync: a conflict made on purpose (#24);
   - the shutdown screen ("CloudSync is preventing shutdown") with an
     upload in progress, and "shut down anyway";
   - that CloudSync starts after signing out and in again.
3. **Still untested on Windows:** `update` going back to the previous
   version when the new build doesn't start; behaviour when offline; the
   Recycle Bin refusing a file.
4. **Check on Fedora** the Linux side of the Windows-session changes, now
   running there but not yet tried: the tray-manager controls in
   `control.go` (sync now, pause, resume) and the changes to `run.go`,
   `setup.go` and `setup_linux.go`; and, after the first release, the
   Linux tarball with `installer/install.sh`, both a fresh install and
   one over a running CloudSync (it should run `update`).
5. **Decide about folders kept in Drive** (#12). The fix for kept folders
   (#31) is installed on both systems since 2026-12-29.
6. **Try the whole tray menu on Windows** (see 2). The Linux tray icon passed
   live tests on Fedora against `CloudSync-Test`, but the code Windows shares
   with it (`tray.go`) was only compiled for Windows then. The build with it,
   rename detection (#6), start-up reminders (#17) and the CloudSync window
   (#24) is installed on both systems.
7. **`client_secret.json` permissions** (#4).
8. **Adaptive big-delete guard:** tune the threshold from the delete log
   once there is data. It must never loosen the guard silently.
9. **Install the build with #32, #33, the shorter waits and the one-minute
   Drive check** on Windows (on Fedora since 2026-12-31), and check
   that a phone edit arrives.

## Issues

| # | Issue | Status |
|---|---|---|
| 1 | Names that Windows can't store are skipped | fixed; verified on Windows |
| 2 | Names that differ only in case are skipped | fixed; verified on Windows |
| 3 | Fedora's Go is older than `go.mod` requires | fixed |
| 4 | `client_secret.json` can be world-readable after copying | open |
| 5 | Uploads slower than the connection allows | fixed |
| 6 | A moved file is re-uploaded and its old copy trashed | fixed; verified live on Fedora |
| 7 | An expired or revoked sign-in was retried like a network outage | fixed |
| 8 | A computer took another's shutdown list for its own and deleted it | fixed |
| 9 | On Windows, commands run by the Claude desktop app use a different state folder | worked around |
| 10 | The Windows watcher could miss a change made right after it started | fixed |
| 11 | Two tests fail on Windows because they create names Windows can't store | fixed |
| 12 | A folder kept because it holds unsynced files is listed for removal in every plan | fixed for folders kept here (installed on both systems); open for folders kept in Drive |
| 17 | Conflicts were notified once, and items that can't sync never | fixed; verified live on Fedora |
| 18 | Stopping mid-upload could leave a duplicate file in Drive | fixed; tested with the fake Drive |
| 19 | Start-up took 2 to 3 minutes | fixed; measured on Fedora |
| 20 | The last upload at a stop or shutdown failed when the sign-in needed renewing | fixed; unit-tested, not yet seen live |
| 21 | Google won't let a file it flags as malware or spam be downloaded | open; the owner decides about the file |
| 22 | Clicking a notification does nothing | fixed; the click itself not yet seen on Windows |
| 23 | The icon was green while files waited for the owner | fixed; Windows shares the code |
| 24 | The CloudSync window and choosing a version from a notification are Linux only | fixed; tried on Windows with a scratch folder |
| 25 | An edit here to a file that was replaced in Drive uploaded a second file of the same name | fixed; tested with the fake Drive |
| 26 | A download that failed at the start is forgotten by `status` seconds later | fixed with #23 |
| 27 | Tray menu items were not greyed out when they could do nothing | fixed; not yet seen on Windows |
| 28 | `status` says a file is waiting to upload, but the running sync leaves it for the next full sync | fixed for failed downloads; otherwise open |
| 29 | Hovering over the Windows tray icon showed nothing | fixed; confirmed by the owner |
| 30 | A first sync keeps two copies of a file that has a different name or folder on each computer | fixed: reported before the first sync; tested with made-up files, not yet on a real first sync |
| 31 | A kept folder's old record can point at a folder that was moved in Drive | fixed; verified live on Windows; installed on both systems |
| 32 | The Linux tray icon stays green while files upload | fixed; confirmed by the owner on Fedora |
| 33 | An edit saved while a newer version downloads was overwritten | fixed; tested with the fake Drive; installed on Fedora |
| 34 | `TestInterruptedAsUploadFinishes` fails now and then | open |

## 1. Names that Windows can't store are skipped

- **Found:** 2026-10-27, `cloudsync plan` on Fedora.
- **Symptom:** the plan lists them under "Cannot sync until renamed or
  fixed", e.g. `paper Title:Subtitle.pdf` (contains `:`) or a folder named
  `Hackathon ` (trailing space). A skipped folder takes everything inside
  it along. These items exist only on Linux and never reach Drive, the
  phone or Windows.
- **Cause:** `filter.CheckName` rejects any name that is invalid on Windows
  (`< > : " / \ | ? *`, control characters, trailing dot or space, reserved
  device names such as `CON` and `aux.txt`), and `localfs.Scan` and the
  Drive tree skip those entries. That was the original "skip and report"
  decision.
- **Decision (2026-10-27, agreed with the owner):** translate names on
  Windows only, the way Git for Windows, Cygwin and WSL do. Rejected
  alternatives: keep skipping (files silently miss Windows and the phone)
  and auto-renaming on Linux (CloudSync would rename the owner's files
  behind their back and break paths that scripts use).
  - Linux and Drive keep the true name (Drive accepts all of these, and the
    iPhone app shows it as is).
  - The Windows copy gets a stand-in: full-width lookalikes for forbidden
    characters (`:` → `：`, `?` → `？`, …), a visible marker for a trailing
    dot or space, and a suffix for reserved names (`CON.txt` → `CON＿.txt`).
  - The Windows state DB stores each mapping (Drive name ↔ local name), so
    decoding never guesses, even when a real name already contains `：`.
    Editing or renaming the stand-in on Windows uploads under the true name.
  - Plan and status output lists mapped names, so it never happens
    silently.
  - Linux stops skipping these names.
  - Pure mapping functions, with table tests for round-trips, clashes with
    real full-width names, reserved names and case clashes (#2).
- **Built (2026-10-27):** new package `internal/winname` (`Encode`, `Map`);
  `localfs.Scan` reports true paths through the Map; `filter.CheckName`
  now rejects only names no system can hold; `ListTree` keeps case-only
  siblings and skips only exact duplicates; `findChild` compares names
  exactly instead of trusting Drive's query; the planner matches paths
  exactly; the engine resolves local paths through the Map, picks all new
  stand-ins before transfers start, and saves each in `items.local_name`
  (state schema v2, migrates v1) once the file exists; `plan` lists the
  stand-ins.
- **Bugs caught on the way:** the planner's hash function joined the local
  folder with the true path, which on Windows would look for `a:b.pdf`
  instead of `a：b.pdf`; and `Assign` gave a second stand-in to a folder a
  scan had already found under its true name.
- **Verified:** table tests in `winname`, `localfs`, `state` (including a
  v1 → v2 upgrade) and `engine` (Windows mode on Linux: fresh sync, re-run
  in sync, new file in a stand-in folder). Live on Fedora against
  `CloudSync-Test/NamesFedora`: Drive kept `Trail `, `a:b.txt`,
  `what?.txt`, `etc.`, `con.txt`, and `Docs` and `docs` as two folders,
  exactly; a re-plan matched all 8 files as in sync.
- **Verified on Windows (2026-11-10):** live against a scratch Drive
  folder, `a:b.txt`, `con.txt` and `A.TXT` (next to `a.txt`) arrived as
  `a：b.txt`, `con＿.txt` and `A (case 2).TXT`; `plan` listed the stand-ins
  first.
- **Known edge:** if Drive has both `a:b` and a real `a：b` in one folder,
  whichever sorts first gets `a：b` on Windows and the other gets
  `(case 2)`, although it isn't a case clash.
- **Still skipped after the fix:** names no system can hold: Drive names
  containing `/`, `.` or `..`, two Drive items with exactly the same name
  in one folder, and Linux names that aren't valid UTF-8.

## 2. Names that differ only in case are skipped

- **Found:** 2026-10-27, while reviewing `CheckName` for #1.
- **Symptom:** `Notes.txt` and `notes.txt` in the same Linux folder (or
  Drive folder) are fine on Linux and Drive, but Windows' case-insensitive
  file system can hold only one. `localfs.Scan` and `ListTree` skip the
  second one ("differs only by letter case"), and the first-sync planner
  treats a case-only difference between local and Drive as a conflict.
- **Decision:** part of #1. Both names sync to Drive and Linux unchanged;
  on Windows, the second one gets a stand-in such as `notes (case 2).txt`,
  recorded in the state DB. The planner matches paths exactly.
- **Fixed** with #1, which lists what was built and how it was tested.
  Folders clash too: `Docs` and `docs` become `Docs` and `docs (case 2)`
  on Windows.

## 3. Fedora's Go is older than `go.mod` requires

- **Found:** 2026-10-27, first build on Fedora.
- **Symptom:** `go: go.mod requires go >= 1.27.3 (running go 1.26.10;
  GOTOOLCHAIN=local)`.
- **Cause:** `go.mod` was created with Go 1.27.3 on Windows. Fedora's
  `golang` package is 1.26.10 and sets `GOTOOLCHAIN=local`, which stops Go
  from fetching the newer toolchain itself.
- **Workaround:** prefix commands with `GOTOOLCHAIN=go1.27.3` (Go downloads
  the official, checksum-verified toolchain into its cache), or run
  `go env -w GOTOOLCHAIN=auto` once. All tests pass with 1.27.3 on Linux.
- **Fix (2026-11-05):** ran `go env -w GOTOOLCHAIN=auto` once. Fedora's Go
  now switches to the version `go.mod` asks for (1.27.3, also the latest
  release), so plain `go build` and `go test` work with no prefix. On a
  fresh Fedora machine, run the same command before the first build.

## 4. `client_secret.json` can be world-readable after copying

- **Found:** 2026-10-27, Fedora setup.
- **Symptom:** after a manual copy the file had mode `644`; it was fixed by
  hand with `chmod 600`.
- **Cause:** CloudSync never checks the file's permissions.
- **Possible fix:** on Unix, have `login` warn about (or tighten) a
  `client_secret.json` that group or others can read.

## 5. Uploads slower than the connection allows

- **Found:** 2026-10-28, after the Fedora first sync (1.6 GB up) felt slow.
- **Measured** with a throwaway benchmark against `CloudSync-Test`: large
  files are bound by the uplink (~18 Mbit/s for one transfer, ~21 for four
  at once; chunk size made no measurable difference). Small files take
  about 2 s per request (0.5 files/s one at a time, 2.5 with four, 3.65
  with sixteen, apparently near Google's per-user write limit).
- **Cause:** besides the uplink, which nothing can fix: folders were
  created one at a time before any transfer, each with a lookup and a
  create (two ~2 s requests); only four transfers ran at once, too few to
  hide per-request latency; and files ran in plan order, so a big file
  could end up running alone at the end.
- **Fix (2026-11-03):**
  - `gdrive.CreateFolder`: creates without the lookup, for a parent made
    in the same run (it must be empty). A retry still looks first, so a
    create whose reply was lost isn't made twice.
  - The engine creates folders a depth at a time, each depth in parallel,
    using `CreateFolder` under folders it just made.
  - 8 parallel transfers by default instead of 4.
  - Largest files first.
- **Verified:** tests with the fake Drive (lookups skipped only under new
  folders, no duplicates, largest-first order) and with a fake Drive HTTP
  server (a lost create reply is retried without a duplicate); race
  detector clean. Live against `CloudSync-Test`, the same tree of 52
  folders and 73 files (72 × 4 KB, 1 × 16 MB) took **122 s with the old
  build and 33 s with the new one**; a re-plan found all 73 in sync and no
  duplicate folders.

## 6. A moved file is re-uploaded and its old copy trashed

- **Found:** 2026-11-10, first dry run of a later sync on the real root.
- **Symptom:** after folders are reorganized locally, the plan shows each
  moved file twice: an upload at the new path and a trash in Drive at the
  old one. On the real root about 30 of 37 Drive deletes were moves.
- **Cause:** the reconciler compares paths only; it has no idea a file at a
  new path is the same file as one gone from an old path.
- **Impact:** correct end result (Drive matches the folder; old copies sit in
  Drive's trash for 30 days), but moved files are uploaded again, and a big
  reorganization trips the big-delete guard. The other OS then downloads the
  new paths and trashes the old copies locally.
- **Idea:** rename detection, planned as a Phase 3 follow-up: match a deleted path with a new one of the same size and MD5
  (locally) or the same Drive file ID (remotely), and move instead of
  upload + trash (`files.update` with new parents in Drive, a rename here).
- **Also in live mode (2026-11-10):** `cloudsync run` uploads the moved
  files and trashes the old copies a few seconds after a folder is renamed.
  Renaming a folder of more than 50 files (or 10% of the root) trips the
  guard, which then waits for `cloudsync deletes approve`.
- **Fix (2026-12-23):** `reconcile.findMoves` turns a rename into a move of
  the file or whole folder (rules in `DECISIONS.md`, "Renames and moves"),
  `gdrive.Move` and `engine/moves.go` carry it out, and live mode, `plan`
  and the shutdown list know about moves.
  - Drive is only changed if the item still has its old name, folder and
    content. If it was renamed, moved or deleted there meanwhile, the old
    path is forgotten and the next run uploads the new name.
  - When a move fails, everything planned at its new path waits for the
    next run.
  - A folder holding a delete that waits for the owner moves file by file,
    so the held delete stays held.
- **Verified live (2026-12-23)** with two scratch computers on
  `CloudSync-Test`: files and folders moved both ways keeping their Drive
  IDs, with nothing uploaded again, by `sync` and by `run`.
- **Tested** with the fake Drive: both directions, nested moves, edits
  and renames on the other side mid-run, a taken name, and a run cut off
  before the state DB was updated.
- **Still upload + trash:** a file renamed and edited before CloudSync looks,
  and identical files (empty ones, say) that can't be told apart.
- **Known limit:** renaming, on Windows, a folder that holds stand-in names
  (#1) sends those files to Drive under the stand-in name.

## 7. An expired or revoked sign-in was retried like a network outage

- **Found:** 2026-11-10, while building `cloudsync run`'s error handling.
- **Symptom (by code review):** when Google refuses the stored refresh
  token, each Drive call is retried 6 times over about 30 s before failing,
  and a long-running sync would keep retrying a sign-in that can't work.
- **Cause:** the oauth2 transport returns the refusal
  (`*oauth2.RetrieveError`) inside a `*url.Error`, and `*url.Error` is a
  `net.Error`, which `gdrive.Retry` treats as a network problem.
- **Fix:** `gdrive.SignInRejected` recognizes the refusal (any token-endpoint
  answer below 500) and `Retry` gives up on it at once; `cloudsync run` stops
  and says to run `cloudsync login`. `gdrive.Temporary` exposes the
  remaining "retry later" cases. Tested with wrapped errors in
  `retry_test.go`.

## 8. A computer took another's shutdown list for its own and deleted it

- **Found:** 2026-11-10, real shutdown test with two scratch computers on
  one Fedora machine.
- **Symptom:** computer A shut down with a file not uploaded and saved its
  unsynced-files list to Drive, but B gave no warning at its next start,
  and the list was gone afterwards.
- **Cause:** the list was named by OS (`pending-linux-<root>.json`). B is
  Linux too, so it took A's list for its own: it skipped it when looking
  for other computers' lists and, after a clean catch-up, removed it. The
  owner's Fedora + Windows pair wouldn't hit this, but two computers with
  the same OS would.
- **Fix:** each computer gets a random ID, kept in its state DB
  (`computer_id`), and lists are named `pending-<os>-<id>-<root>.json`. A
  reader looks at every `pending-*.json` in the `.cloudsync` folder, skips
  its own, and checks the root named inside the list. Re-tested live: B
  warned, A's next start uploaded the file and removed the list, and B
  then gave no warning.

## 9. On Windows, commands run by the Claude desktop app use a different state folder

- **Found:** 2026-11-10, Windows catch-up.
- **Symptom:** `cloudsync plan` run by Claude showed a normal later sync,
  but `cloudsync sync` in a terminal offered a *first* sync that would have
  uploaded the old-layout files again. It was cancelled at the prompt.
- **Cause:** the Claude desktop app is a packaged Windows app. For commands
  Claude runs through its own tools, Windows redirects writes under
  `%LocalAppData%` to
  `%LocalAppData%\Packages\<Claude package>\LocalCache\Local\`. The first
  Windows sync had been run that way, so the state DB existed only in the
  redirected folder. A terminal, and anything started at login, sees the
  real `%LocalAppData%\cloudsync`, which was empty. `%AppData%` (the
  config) and the keyring are not affected.
- **Worked around:** copied `state.db` into the real folder from a
  terminal; `plan` there then matched, and the catch-up ran from the
  terminal.
- **Rule:** on Windows, run every `cloudsync` command that touches state
  from a real terminal, never through the Claude app's own tools.
- **Possible fix:** none needed in CloudSync; a warning when the state
  folder is redirected would be possible but is not planned.

## 10. The Windows watcher could miss a change made right after it started

- **Found:** 2026-11-10, `TestWatch` failing once in a full test run on
  Windows.
- **Cause:** `Watch` opened the folder and returned, and a goroutine made
  the first `ReadDirectoryChangesW` call later. Windows records changes
  only from that first call, so a change in between was lost until the
  hourly rescan.
- **Fix:** the handle is opened for overlapped I/O and the first read is
  issued before `Watch` returns; the goroutine collects results and
  listens again. Each reader closes its own handle after its cancelled
  read returns.
- **Verified:** `TestWatch` passed 30 runs in a row; live under
  `cloudsync run`, a new file, an edit, a folder rename and a delete were
  each picked up within seconds.

## 11. Two tests fail on Windows because they create names Windows can't store

- **Found:** 2026-11-10, first `go test ./...` on Windows since #1.
- **Cause:** `TestScanKeepsWindowsOnlyNames` and
  `TestUploadsNamesWindowsCannotStore` write files such as `Paper:1.pdf`
  to check what Linux does with them.
- **Fix:** both skip on Windows. The Windows behaviour is covered by
  `TestWindowsStandIns` and `TestScanTranslatesStandIns`.

## 12. A folder kept because it holds unsynced files is listed for removal in every plan

- **Found:** 2026-11-10, after approving the Windows catch-up's held
  deletes.
- **Symptom:** a folder that was deleted on the other side but still holds
  files CloudSync doesn't sync here (a git repo, ignored files) is rightly
  kept (`kept  Old/ (deleted on the other side, but still holds files
  CloudSync doesn't sync here)`). But every later `plan` and `sync`
  lists it again under "Trash here", and keeps it again.
- **Cause:** `engine.removeFolders` leaves the folder's record in the
  state DB when it keeps the folder, so the reconciler sees "in the base,
  gone from Drive, still here" each time and plans the removal again.
- **Impact:** nothing is lost, but the plan is misleading, and the folders
  count as changes on every run.
- **Fix (kept here):** the kept folder's record loses its Drive ID (#31),
  which the reconciler reads as "only here, nothing to do".
- **Still open (kept in Drive):** a folder deleted here but kept in Drive for
  the Google Docs in it is still listed under "Trash in Drive" each time.

## 13. No installer: the program was only copied by `cloudsync start`, and wasn't on the Windows PATH

- **Found:** 2026-11-11, while turning on `cloudsync start` on Windows.
- **Symptom:** the program sits in `%LocalAppData%\Programs\CloudSync`,
  which isn't on the PATH, so every command had to be typed as
  `& "$env:LOCALAPPDATA\Programs\CloudSync\cloudsync.exe" stop`. Installing
  was also hidden inside `start`, and there was nothing to release on
  GitHub.
- **Solved (written, not yet tried):** a release workflow builds
  `cloudsync-setup.exe` (Inno Setup, adds the PATH entry) and a Linux
  tarball with `install.sh` (see `DECISIONS.md`, "Running in the
  background"). `start` stays as it was, with no PATH change.
- **To check:** push a first tag, then run the setup on Windows: PATH works
  in a new terminal, updating over a running CloudSync stops and restarts
  it, and uninstalling removes the PATH entry. The Inno script has never
  been compiled; CI is its first build.

## 14. The Windows tray icon had no menu and vanished with the sync

- **Found:** 2026-11-12.
- **Symptom:** the taskbar icon only carried balloons. It lived inside `cloudsync run`, so stopping the sync removed it, and there was no way to see
  the status, pause, or start the sync from it.
- **Solved (written and smoke-tested, not yet tried by eye):** the icon is now
  its own process, `cloudsync tray` (see `DECISIONS.md`), with a menu and a
  colour and tooltip that follow the status. The sync gained Sync now / Pause /
  Resume, driven by named events. `start` brings back a missing tray or sync;
  `stop` and `update` close both.
- **Checked:** unit tests for the menu, status mapping, warning diff and
  lock; the tray starts, holds its lock, a second copy exits, and `stop`
  closes it. **To check by eye:** the menu items, icon colours (the icons are
  drawn at runtime with `CreateIconFromResourceEx`; if one shows as the
  default application icon, that call failed), balloons from the tray, Exit
  then `start`, and the Start Menu shortcut after a release build.

## 15. The installed program said `cloudsync dev`, and the installer changed PATH without telling

- **Found:** 2026-11-12, trying `cloudsync-setup.exe` on Windows.
- **Symptom:** `cloudsync version` printed `cloudsync dev`. The installer
  also added its folder to the PATH with no mention, unlike most installers.
- **Cause:** Go records the git commit in a build only if `git` is on the
  PATH when it builds; it wasn't, so the version fell back to `dev`. The
  release workflow never passed a version either. The PATH entry was an
  unconditional `[Registry]` line.
- **Solved:** the release workflow now builds with `-X main.version=<tag>`,
  so `cloudsync version` shows e.g. `0.1.0` (the Inno `AppVersion` was
  already the tag). The installer has an *Add CloudSync to my PATH* task on
  its *Select Additional Tasks* page, ticked by default. Compiles on Inno
  Setup 6.7.3; the new page was not yet seen running.

## 16. A renamed sync folder was reported as "disappeared while syncing"

- **Found:** 2026-11-24, on Fedora, after the owner renamed the synced
  folder (`~/My_Files` → `~/MyFiles`) on 2026-11-23.
- **Symptom:** `cloudsync run` failed every catch-up and live pass for over
  a day with "`<folder>` disappeared while syncing (moved or deleted
  meanwhile); the next pass catches up", and after 10 minutes notified
  "CloudSync keeps failing". The message suggested a passing hiccup, so it
  didn't say what to do. Nothing was deleted (a missing root is an error,
  not an empty scan), but nothing synced either.
- **Cause:** `localfs.Scan` returned the root's `stat` error as a plain
  `*fs.PathError`, which `describe` reads as a single file vanishing mid-sync.
- **Fix:** `Scan` returns a `*localfs.RootMissingError` (still
  `fs.ErrNotExist` for `errors.Is`). `describe` says the folder doesn't
  exist and to change `path` in `config.toml` and restart, or connect the
  drive it's on; `cloudsync run` notifies at once ("CloudSync can't find
  your synced folder") and keeps retrying, so a drive plugged back in still
  recovers on its own. Tested in `errors_test.go` and `scan_test.go`.

## 17. Conflicts were notified once, and items that can't sync never

- **Found:** 2026-12-23, when the owner asked for issues to show at every
  boot until decided.
- **Symptom:** a missed conflict notification never came back. Duplicate
  names in Drive and file/folder clashes were only in `plan`.
- **Fix:** `reminders.go` shows them at every start (rules in
  `DECISIONS.md`, "Notifications and errors") before the catch-up, so also
  when Drive can't be reached, and `cloudsync status` lists them.
- **Known limits:** files renamed in two places are remembered only on the
  computer that found it, and not when the phone's rename lands in the
  moments between CloudSync's check and its move (both names are still kept).

## 18. Stopping mid-upload could leave a duplicate file in Drive

- **Found:** 2026-12-23, by reading the code while making *Pause* stop
  uploads at once.
- **Cause:** an upload that finished just as the run was cancelled was not
  written to the state DB (the write was cancelled too), or its reply was
  lost. A live pass doesn't list Drive, so the next one, such as the flush at
  a stop, would upload the file again under the same name.
- **Fix:** the engine records finished work even when cancelled (`dbCtx`),
  and after a pass that didn't finish, new uploads first look for the file in
  Drive (`Options.LookFirst`).
- **Known limit:** if the lost upload's file is edited before the next pass,
  the two versions become a conflict and both are kept.

## 19. Start-up took 2 to 3 minutes

- **Found:** 2026-12-23, timing `cloudsync plan` on the real folder (about
  1,700 files in 340 folders): 140 s, nearly all of it waiting for Drive.
- **Cause:** `ListTree` asked Drive about one folder at a time.
- **Fix:** it asks about up to 16 folders at once (`listParallel`): 13 to
  16 s, with the same plan. It returns the whole tree or an error, never part
  of one, since a missing file would look deleted.
- **Not done:** the change feed would make this shorter still, but needs a
  stored copy of Drive's tree that can go wrong.

## 20. The last upload at a stop failed when the sign-in needed renewing

- **Found:** 2026-12-23, in Fedora's log: 14 of 26 stops said "Not uploading:
  can't reach Google Drive (refreshing Google sign-in ... terminated signal
  received)".
- **Cause:** Google's access token lasts an hour, and renewing it used the
  context that the stop signal had just cancelled. Changes made shortly before
  the stop stayed on the computer until its next start.
- **Fix:** renewing ignores that cancellation and has a 20 s limit of its own
  (`auth.Client`).

## 21. Google won't let a flagged file be downloaded

- **Found:** 2026-12-23. A PDF in Drive fails with 403
  `cannotDownloadAbusiveFile`. Everything else syncs; the file is tried again
  at every start and stays missing on the computer.
- **Next:** the owner looks at the file in Drive and removes or replaces it.
  Drive's API can download such a file when told the risk is accepted
  (`acknowledgeAbuse`); CloudSync doesn't do that on its own.

## 22. Clicking a notification does nothing

- **Found:** 2026-12-23, by the owner: a click on a reminder was expected to
  open the folder and show the problem.
- **Cause:** notifications were sent without any action.
- **Fix (Linux):** a click, or the notification's button, opens what it is
  about: the files selected in the file manager, the list of held deletes, or
  the log (`show.go`, `Message.Open`). With several files it shows all
  that are still a problem, a tab per folder in KDE. Reminders stay on screen after a click.
  "CloudSync stopped syncing" is shown by the tray, since the sync has exited.
- **Fix (Windows):** the warning in `status.json` says what it is about
  (`subject`), and the tray opens that: Explorer with the files selected, the
  list, or the log. Windows reports a click without saying which notification it
  was on, so while several are live a click opens the CloudSync window.
- **Checked on Windows** with a scratch folder, by sending the icon the message
  Windows sends for a click. **To check by eye:** a real click, also on an older
  notification in the notification centre.

## 23. The icon was green while files waited for the owner

- **Found:** 2026-12-23, by the owner.
- **Cause:** the icon followed only the sync's own state. Also, the warning
  about a file that couldn't be downloaded (#21) was cleared by the first live
  pass, which doesn't see Drive and so found nothing wrong.
- **Fix:** the icon is amber and its tooltip says what waits (`waiting`).
  Failed downloads are remembered (`stuckFile`) and keep their warning until
  the next start, or until a pass sees that the file was deleted in Drive.
  Reminders also count down as files are dealt with.
- **Known limit:** a file replaced in Drive is only fetched, and its warning
  cleared, at the next start.

## 24. The window and version buttons are Linux only

- **Built for Linux 2026-12-23:** a window from the tray icon, and buttons on
  the notification for a new conflict. Windows keeps the menu and reminders.
- **Built for Windows 2026-12-23:** the same page in WebView2, opened by a left
  click on the icon. Choices go to `run` through a named pipe. A new conflict's
  notification says "Click to choose" and opens the window. Files with stand-in
  names are found through `folder.go`; before, these places used the true name.
- **Found on the way:** `go-webview2` v1.0.23 passes the address of the display
  scale instead of its value, so `window_windows.go` makes that call itself; and
  a page whose window was hidden at the start stays blank until `Show`.
- **Checked on Windows** with a scratch folder and a stand-in for the sync:
  keeping one version, keeping both, pause, show in folder, a second window, and
  `stop` closing it. **Not yet checked:** with the real sync and Drive.
- **Known limit:** "Keep both" for a file with a stand-in name gives the copy a
  name with the lookalike characters, in Drive too.

## 25. An edit to a file replaced in Drive made a duplicate

- **Found:** 2026-12-23, by the owner: they fetched a file Google blocks (#21)
  from Drive's website and put it in place, and Drive then had it twice.
- **Cause:** the file had been deleted and added again in Drive, so the state
  DB still had the old ID. The live pass found that one in the trash and
  uploaded the file as new without looking for another of its name.
- **Fix:** it looks first (`uploadNew`): the same content is just recorded,
  different content becomes a conflict. A blocked file put in place by hand
  is now recognised without a restart, and its warning goes (`recheckStuck`).
- **Also:** duplicates that get into Drive some other way are now cleaned up
  when all items of that name in the folder have the same content: the sync
  uses the copy it knows and moves the others to Drive's trash
  (`trashDuplicates`), after checking both again. Different content is still
  only reported. A first sync leaves them, as it never deletes.

## 26. A download that failed at the start is forgotten by `status` seconds later

- **Found:** 2026-12-22, checking the background sync on Windows.
- **Symptom:** Google refused to download one PDF (`403
  cannotDownloadAbusiveFile`: flagged as malware or spam). The log has the
  failure, but `cloudsync status` shows no warning for it.
- **Cause (by code review):** the catch-up records a `failed:<root>` warning.
  The first live pass then compares only local changes, finds nothing to do,
  and `passRoot` calls `afterSync` with an empty result, which clears that
  warning although the file is still missing here.
- **Also:** the warning says "CloudSync keeps trying", but failed downloads
  are retried only at the next start or by `cloudsync sync`; and Google's
  raw error is shown instead of a plain explanation.
- **Fixed** with #23, which found the same thing on Fedora.

## 27. Tray menu items were not greyed out when they could do nothing

- **Found:** 2026-11-12, trying the tray.
- **Symptom:** Sync now stayed clickable when everything was already
  uploaded, and other items were greyed only for "not running".
- **Cause:** the menu knew only whether the sync was running, not what it was
  doing.
- **Solved:** the menu now gets the sync's phase (idle, change waiting,
  uploading, retrying, starting, stopping) and greys each item by it, with the
  reason in brackets, e.g. `Sync now (already up to date)`. The sync reports a
  new state, `changes waiting to upload`, for the few seconds between a change
  and its upload, so Sync now is clickable then. Open folder, Open log and
  Start at login also grey when their target is missing. Unit-tested for every
  phase; not yet seen in the real menu.

## 28. `status` says a file is waiting to upload, but the running sync leaves it for the next full sync

- **Found:** 2026-12-22, on Windows, after a file whose download had failed
  (#26) was deleted in Drive and a fresh copy was saved in its place here.
- **Symptom:** `cloudsync status` said "in sync" and also listed the file
  under "Waiting to upload", but it wasn't uploaded and the log said nothing.
- **Cause (by code review):** the catch-up puts paths it couldn't sync in
  `session.unsynced`, and live passes skip those until the next full sync, so
  they never upload over something they can't see. `status` plans with a new
  session that has no such list, so it counts the file as waiting. A full
  sync run separately doesn't update the running session's list either.
- **Fixed for failed downloads** (2026-12-23): once the file is gone from
  Drive, or the copy here is the same, a live pass takes the path up again
  (`recheckStuck`). Other unsynced paths still wait for a full sync.
- **Workaround:** `cloudsync sync`, or the next start.
- **Possible fix:** share the list with `status` and say "needs a full sync",
  or look the path up in Drive before skipping it. Decide with the owner.

## 29. Hovering over the Windows tray icon showed nothing

- **Found:** 2026-12-23, by the owner.
- **Cause:** the tooltip ("CloudSync: in sync") was set, but Windows hides it
  for an icon that uses notify version 4 unless `NIF_SHOWTIP` is given too.
- **Fix:** every change to the icon now passes that flag.

## 30. A first sync keeps two copies of a file that has a different name or folder on each computer

- **Found:** 2026-12-28, by the owner, who suspected duplicates in the
  synced folder.
- **Symptom:** the same file was there twice under different names or in
  different folders (`Report.pdf` and `ReportV2.pdf`), and some folders
  were split in two under similar names (`Maths & Stats` and `Maths&Stats`),
  each holding part of the files. Drive's upload times showed one copy from
  each computer's first sync.
- **Cause:** `plan.FirstSync` matches exact paths only and never deletes, so
  a file at another path counts as a different file and both are kept.
  Rename detection (#6) doesn't help: it needs the state DB, which is empty
  at a first sync. Later syncs see two ordinary files and leave them, and
  `trashDuplicates` (#25) only handles copies with the same name in the same
  folder.
- **Impact:** nothing is lost, but any computer added with a different
  layout does this again.
- **Cleaned up** (2026-12-28): a one-off script on Fedora trashed the copies
  that were byte-for-byte identical and merged the split folders into
  Fedora's names. The running sync carried this to Drive as moves.
- **Fix (2026-12-29):** the first `plan` and `sync` list, before anything is
  copied, files that are only here and only in Drive but have the same size
  and MD5, and folders whose names differ only in case, spaces or punctuation
  (`internal/plan/elsewhere.go`). Report only: a first sync still never
  deletes, and copies can be deliberate. Folders are listed too because most
  files in the split folders had no identical copy, so comparing content
  alone would have missed them.
- **Not found:** a file renamed and edited; folders with really different
  names, unless files inside are identical; and pairs an interrupted first
  sync had already copied. Empty files are left out.
- **Also fixed:** cut-off lists in `sync` said "use --all", which only `plan`
  has.

## 31. A kept folder's old record can point at a folder that was moved in Drive

- **Found:** 2026-12-29, after a kept folder was deleted by hand on Windows.
- **Symptom:** `Old/` had been moved to `General/Old/` in Drive, but was kept
  here because it held an ignored file (#12). Once it was deleted here, the
  log said `kept  Old/ (deleted on the other side, but still holds files
  CloudSync doesn't sync in Drive)`, though Drive had no `Old/` any more.
- **Cause:** keeping the folder leaves its record in the state DB, with its
  Drive ID, and that ID now belongs to `General/Old/`. The live sync
  after the local delete planned `TrashRemote` for `Old/` with that ID.
  (Seen in the log, Drive and an older copy of the state DB, then
  reproduced in tests.)
- **Impact:** `removeFolders` only trashes a Drive folder that is empty, so
  nothing was lost. But an empty moved folder would have been trashed, and
  anything new in the kept `Old/` went to `General/Old/` in Drive (seen once,
  with an empty folder).
- **Fix:** a folder kept here is recorded without its Drive ID. The live sync
  then doesn't count it as being in Drive: deleting it here only forgets it,
  and a new file in it makes a new `Old/` in Drive. The record itself stays,
  or the folder would look new and be created in Drive again. Records from
  before the fix are corrected by the next start-up sync.
  Tests: `internal/engine/kept_test.go`. Live on Windows against
  `CloudSync-Test`, the build before the fix trashed the wrong folder and
  misplaced the new file; the fixed one did neither, and corrected the old
  build's records in one sync.

## 32. The Linux tray icon stays green while files upload

- **Found:** 2026-12-30, by the owner on Fedora.
- **Symptom:** the tooltip and menu follow the sync, but the icon stays green
  during an upload instead of turning blue. After an amber icon it stays
  amber.
- **Cause:** `newTrayItem` gives the D-Bus library the stored blue icon
  itself, not a copy. The library writes each later icon into that same
  slice, so the stored blue icon turns into whatever was shown last.
  Reproduced on a private bus. Only blue is affected, as it is the icon the
  tray starts with. Windows draws its icon with other code.
- **Fix (2026-12-30):** the library gets a copy, and `TestTrayItem` goes
  through a sequence of states. Confirmed by the owner on the real panel
  (2026-12-31): blue during an upload, then green.

## 33. An edit saved while a newer version downloads was overwritten

- **Found:** 2026-12-30, by reading the engine before adding the Drive check
  every minute, which makes downloads during work common.
- **Cause:** `download` checked that the local file was as scanned before
  fetching, but not again before putting the new version in its place. An edit
  saved during a long download was lost.
- **Fix:** it checks again just before (`replaceable`). The edit stays, and the
  next sync sees both edits and keeps both.
- **Known limit:** a program that has the file open and saves its old version
  after the download makes an ordinary new edit, which replaces Drive's.

## 34. `TestInterruptedAsUploadFinishes` fails now and then

- **Found:** 2026-12-30: about 1 run in 150, also before that day's changes.
- **Symptom:** "another upload started after the interruption".
- **Likely cause:** with the run cancelled and a job waiting, the worker can
  still take the job, as Go picks between the two at random. Harmless in use:
  one more upload starts and is recorded.
