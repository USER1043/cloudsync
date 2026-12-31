# Decisions

Design decisions agreed with the owner. They are settled: don't re-ask,
and change one only after discussing it. Problems and open work are in
`ISSUES.md`; how the code is laid out is in `docs/ARCHITECTURE.md`.

## Backend

- **Google Drive.** The owner's 1 TB OneDrive is a college account whose
  admins block app registration and third-party consent, and it expires
  after graduation. iCloud has no public Drive API. Google Drive has an
  official API with a change feed.
- **Design for the free tier: 15 GB, shared with Gmail and Photos,**
  including quota checks before uploads.
- **Each user brings their own Google OAuth client** (Desktop app type). An
  app with full `drive` scope can't be offered publicly without Google's
  paid review. The owner's app is published (status "In production",
  unverified), with homepage and privacy policy served from `docs/` on
  GitHub Pages.
- **Phone:** the Google Drive iOS app. Native Google Docs/Sheets/Slides are
  skipped (there is no file behind them).

## What syncs

- **Mirror semantics.** Creating, editing, renaming or deleting a file
  syncs; reading does not. Change detection uses size, mtime and MD5, never
  access events.
- **Files only:** no symlinks (or Drive shortcuts), no permissions. Links
  are skipped quietly, without a reminder.
- **Git repos are skipped entirely** (any folder with `.git`); code goes
  through GitHub. Dependency and cache folders are ignored by default.
- **Names Windows can't store are translated on Windows only.** Drive and
  Linux keep the true name; Windows stores a lookalike stand-in (`a:b` →
  `a：b`, trailing space → `␣`, `con.txt` → `con＿.txt`, a case clash →
  `notes (case 2).txt`), recorded per item in the state DB. Plans, the
  state DB and Drive always use true paths; only `abs()` on Windows sees
  stand-ins. Names no system can hold (`/`, `.`, `..`, exact Drive
  duplicates, invalid UTF-8) are skipped and reported.

## First sync

- **The first sync on each computer is a union merge:** copy files that
  exist on one side only, leave identical files alone (by checksum), and
  **keep both** copies when content differs
  (`name (conflict Linux 2026-10-27 1432).ext`). It never deletes anything.
- **It reports possible doubles before copying anything** (owner,
  2026-12-29, `ISSUES.md` #30): files with the same content under another
  path, and folders whose names differ only in case, spaces or punctuation.
  Report only: copies can be deliberate, so the owner renames them or lets
  both be kept. `sync --yes` prints the report and carries on.
- **Fedora's folder layout is the final one.**

## Deletes

- **Deletes propagate,** but always to the OS trash or Drive's trash, never
  a hard delete.
- **Big-delete guard:** hold all deletes of a run, and ask, when it would
  trash **more than 50 files or more than 10% of the root's files**. The
  numbers are a starting guess: the guard is a pluggable policy, and every
  run's delete count, the root's size and the owner's answer are logged in
  the state DB, so the threshold can be tuned from real use. An adaptive
  policy must be designed with the owner and must never loosen the guard
  silently.
- **An edit beats a delete.** A conflict keeps both copies.
- **Assume the user is naive.** When the two sides disagree, never resolve
  it by letting the latest change or a delete silently win: an important
  file could be lost. Keep both copies as a conflict for the user to
  resolve. Only trash a file when one side deleted it and the other left
  it untouched.
- **A folder deleted in Drive but kept here** for its unsynced files (ignored
  files, git repos) stays only here. It goes back to Drive when something in it
  needs syncing (`ISSUES.md` #31).

## Renames and moves (`ISSUES.md` #6)

- **Renames and moves sync as moves**, for files and for whole folders: a
  move in Drive or a rename on disk, never re-upload + trash.
- **Detection:** in Drive by file ID (a rename keeps it); locally by size
  and MD5 of a vanished path matched to a new one, only when the match is
  one-to-one. Anything ambiguous falls back to upload + trash.
- **A folder whose synced files all reappear** under a new folder at the
  same relative paths is one folder move; otherwise its files move one by
  one.
- **Moves are not deletes:** the big-delete guard doesn't count them.
- **Renamed on one side, deleted on the other:** the rename wins (as an
  edit beats a delete); the file stays under its new name.
- **Renamed differently on both sides:** keep both names as a conflict.
- **A move never overwrites:** a target name already taken is a conflict
  and both copies are kept.

## When syncing happens

- **Drive is checked at start, then every minute** while `cloudsync run`
  runs (owner, 2026-12-30; before, only at start). Each check is one small
  request to Drive's change feed. Only if an entry concerns a synced folder
  is that folder compared in full, as at start, with the same rules for
  conflicts and deletes. No copy of Drive's tree is kept, and the position in
  the feed is kept only in memory.
- **Local changes go first:** a check waits for a pass that is due, none runs
  while paused, and a shutdown stops one in progress. A failed check is only
  logged, once: working offline isn't a problem to report.
- **Local edits upload live:** a watcher signal, then about 1 s of quiet
  (30 s at most), then a full local rescan compared with the state DB;
  files changed in the last second wait for the next pass (owner,
  2026-12-30; before, 3 s and 2 s). A program that pauses longer than that
  while saving gets a half-written file uploaded, and the full one right after. Also an hourly
  rescan and one on watcher overflow.

## Shutdown

- The moment shutdown starts, upload a small *unsynced-files list* so the
  other OS warns at its next start which files are stale; then keep
  uploading until the system stops CloudSync. Unsent edits stay on disk and
  upload at that OS's next start (nothing to queue: a local change is
  whatever differs from the state DB).
- **Fedora never blocks shutdown.** With a logind "block" inhibitor held,
  KDE's Shut Down silently does nothing (no message, no "shut down
  anyway"). Instead a logind **delay** inhibitor (max 5 s) gives time to
  upload the list, then the SIGTERM flush gets the user unit's stop time
  (about 40 s; skipped at once when offline). Keep the flush under 45 s:
  that's how long Fedora waits for a user service to stop before killing
  it.
- **Windows blocks** ("CloudSync is preventing shutdown: uploading N
  files"), **but not when offline**: waiting can't help.
- **Sleep is never blocked** (a laptop in a bag must sleep).
- **Unsynced-files list:**
  `<root's parent>/.cloudsync/pending-<os>-<computer id>-<root>.json` in
  Drive, outside the root folder. The computer ID is random and kept in the
  state DB, so two computers with the same OS don't mix up their lists.
  Each entry records path, size and modified time (or "deleted"), so the
  reader warns only about files whose Drive copy still differs. Not sent
  when nothing is pending or when offline. The writer deletes it after its
  next clean catch-up or a complete flush.

## Running in the background

- **Commands:** `start` installs the program once, registers it to start at
  login and starts it; it is idempotent and never replaces the installed
  copy. `stop` stops after the flush and removes the login entry, keeping
  the program file. `update` is run from the new build: it refuses if not
  installed or if run from the installed copy, says "already up to date" if
  identical, and otherwise stops, keeps `.previous`, starts and checks it
  runs, else restores the previous one. Versions come from git; release
  builds are stamped with the tag instead (`-X main.version`), since a build
  made without git on the PATH has no commit to record and says `dev`.
- **Linux:** `~/.local/bin/cloudsync` and a systemd **user** unit tied to
  `graphical-session.target`, `Restart=on-failure`; exit status 3 (needs
  the owner) is not restarted.
- **Windows:** a per-user **Startup entry** (HKCU Run), not Task Scheduler
  (no admin needed) and not a Session-0 service (it can't reach the user's
  keyring or show notifications). It runs a windowless copy of the program,
  logs to a file, and stops through a named event.
- **Windows tray is its own process** (`cloudsync tray`, the windowless copy
  again), and it is what the Startup entry runs. It owns the taskbar icon, so
  the icon survives stopping the sync and can start it again; the sync
  (`cloudsync run`) is a child it launches. It reads `status.json` and the
  run lock to show state, and asks the sync to sync now, pause or resume
  through named events (like the stop event). Menu: status, Sync now,
  Pause/Resume, Stop/Start sync, Open folder, Open log, Start at login, Exit.
  *Pause* keeps the process but stops uploads at once (owner, 2026-12-23),
  also one in progress, which starts over on resume (a shutdown or stop still
  uploads); *Stop sync* ends the process after its flush but keeps the tray
  and login entry; *Exit* stops the sync, then the tray, but keeps start at
  login. Items grey out when they can't do anything, and say why in
  brackets: Sync now only for changes waiting, a retry waiting out its delay, a
  problem that waits for the owner,
  or one pass while paused (the sync reports `changes waiting to upload` for
  the few seconds before an upload starts); Pause not while
  stopping; Stop not while stopping; Open folder / Open log only if they
  exist. `cloudsync start` brings back whichever is missing; `stop` and
  `update` close both, since both hold the program file. A second tray
  exits at once (a lock file). At login the tray starts the sync, so Stop
  sync lasts until the next login.
- **Linux has the same tray icon** (owner, 2026-12-23), with the same menu,
  as a second systemd user service (`cloudsync-tray.service`). Unlike on
  Windows, systemd starts the sync by itself and `run` shows the
  notifications, so both work on a desktop without tray icons (GNOME needs
  its AppIndicator extension). *Start at login* switches both services;
  *Exit* stops both until the next login or `cloudsync start`.
- **Scratch configs** get their own unit or entry name and program copy,
  so testing never touches the real setup.
- **Installing is separate from `start`.** Releases are built by GitHub
  Actions when a `v*` tag is pushed: a Windows installer
  (`cloudsync-setup.exe`, Inno Setup, per-user, no admin) and a Linux
  tarball with `install.sh`. The installer puts the program in the same
  place `start` uses, adds it to the PATH (Windows, as an *Additional tasks*
  tick-box that is on by default; `~/.local/bin` is
  already on it on Linux), and offers to run `start` on its last page,
  unchecked by default because `start` needs the sign-in and first sync.
  `start` still installs the program itself when it isn't installed (a
  build from source), but never touches the PATH. The Windows build ships
  the windowless background copy as a second build (`-H=windowsgui`).
  The installers are not code-signed, so Windows SmartScreen warns on first
  run.

## Notifications and errors

- **Notify only for what needs the owner or that they'd want to know:**
  stale files from another computer, held deletes, conflicts, files failing
  for a local reason, Drive full, sign-in, root folder, offline 30+ min,
  Google failing 10+ min. Never for routine syncs, retries or rate limits.
  The same message at most once an hour; a resolved problem takes its
  notification down.
- **Issues that need a decision are shown at every start until it is made**
  (owner, 2026-12-23), even when offline: conflicts, files renamed in two
  places, held deletes, and items that can't sync until renamed or fixed.
  The decision is read from the files, so there is nothing to tick off: a
  conflict is over once the file or its copy is deleted or renamed; an item
  that can't sync, once it is fixed or in `.cloudsyncignore`. Links, and
  files in git repos, over the size limit or ignored, are not issues.
- **Notifications are short** (owner, 2026-12-23): what happened and what to
  do, without how CloudSync works or which command lists more. Several files
  are only counted when their names get long (`named`, 80 characters).
- **Identical duplicates in Drive are cleaned up without asking** (owner,
  2026-12-23): same folder, name and content; the extra goes to Drive's trash.
- **Conflicts can be decided in a window or on the notification** (owner,
  2026-12-23). Both versions are still saved first. The version not kept goes
  to the trash; "keep both" gives the copy an ordinary name, `notes (from
  Linux).docx`. A choice is carried out only if the files are exactly the
  ones that were shown. Up to 3 new conflicts are asked about one by one;
  older ones stay in the reminder and the window.
- **The window is one web page built into the program** (owner, 2026-12-23),
  and both systems show the same page. Windows uses WebView2
  (`wailsapp/go-webview2`, no C compiler needed). Linux shows it with GTK 3 and
  WebKitGTK through `purego` (no C compiler needed), in a process of its own
  that ends when it is closed. No network port. Wayland doesn't let it choose
  its place, so it can't sit above the icon as OneDrive's does. `purego` makes
  the Linux program need glibc.
- **The tray icon is green only when nothing waits for the owner** (owner,
  2026-12-23): amber with "!" while syncing works but files need a decision.
- **A click on a notification opens what it is about** (owner, 2026-12-23):
  the files, the held deletes or the log. That click only shows things; only
  a button that says so picks a version.
- **On Windows** (owner, 2026-12-23): balloons have no buttons, so a new conflict
  says "Click to choose" and opens the window, which never opens by itself.
  Windows doesn't say which balloon was clicked, so while several are live a
  click opens the window. A left click on the icon opens the window, a right
  click the menu. Choices reach `run` through a named pipe that only the owner's
  account can open. A program or script is never opened from the window, only
  shown in its folder.
- **Linux:** freedesktop notifications on the session bus, from `run`; the
  tray shows only why the sync stopped, as `run` is gone by then.
  **Windows:** the tray process shows balloons for the warnings `run` keeps
  in `status.json` (it has no icon of its own), and takes them down when
  the warning is gone.
- **Errors explain themselves,** each with its cause and fix. Offline:
  changes wait and retry when the network is back. Sign-in expired or
  revoked: "run `cloudsync login`". Drive full: pause uploads and say which
  services share the 15 GB. Root folder trashed or missing in Drive: stop
  and say so, never re-upload blindly. Rate limits: silent backoff.
  Repeated Google server errors: say "Google Drive is having problems, not
  your setup", link Google's status page, and retry later.
- If the Secret Service or keyring is unavailable, report it; never add a
  plaintext token fallback.
