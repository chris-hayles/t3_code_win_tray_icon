# Plan: T3 Code update handoff and fresh server environment

Version 5, 2026-12-12. Status: plan-review Pass (v5, 2026-12-12). Awaiting the user's explicit yes.
v2 addressed plan-review v1 findings 1–4. v3 addressed plan-review v2 findings 1–3. v4 addressed plan-review v3 findings 1–3. v5 applies the v4 review's A5 fix and drops slice 4 (Restart tray) per the user.

## Outcome

1. The user can click **Update** in T3 Code with the tray running. The install applies, and the tray brings its server back once T3 Code has relaunched.
2. Relaunching the tray after an update does not add a needless 30 s or 2 min wait.
3. **Restart server** (and every automatic restart) starts `t3 serve` with the user's current environment variables from the registry, not the tray's launch-time copy.
4. `supervisor.log` records tray start/exit, why the server was stopped, and which signal paused a restart.

## Current behavior (evidence)

T3 Code install flow (`resources/app.asar`, `installDownloadedUpdate`):
- writes `~\.t3\runtime\desktop-update-restart` (empty) and `~\.t3\runtime\desktop-update-in-progress` (`{"startedAt":ms,"expiresAt":ms}`, TTL 60 s);
- stops only its own backend pool, then `quitAndInstall({isSilent:true,isForceRunAfter:true})`, so T3 Code always relaunches after the installer, whether or not the install applied;
- removes both markers only when `quitAndInstall` itself throws (`recoverFailedInstall`). If the installer fails after the app quit, the markers stay until the TTL. With a desktop backend, the new backend removes the in-progress marker once it publishes `server-runtime.json` (`releaseUpdateMarker`). With `localEnvironmentEnabled: false` (the user's setting) nothing removes it.

Other facts:
- `t3 serve` waits at startup while `startedAt <= now < expiresAt` (`DesktopUpdateMarker.remainingWait`, `server.asar`). Its only marker writer is the server self-update boot-service path, which a tray-started `t3 serve` never takes (needs desktop mode or a managed service launcher). Closed as a risk.
- Update timeline from `desktop.trace.ndjson*` (`desktop.lifecycle.beforeQuitForUpdate` = click) and `supervisor.log`:

  | Click (UTC) | Result | Tray server |
  |---|---|---|
  | 12-04 22:52:44 | not applied (reported 22:58:13) | tray started serve at 22:57:51 with no pause line, while the install was still running |
  | 12-04 22:58:47 | applied | installer killed serve (exited 22:58:51); tray paused until 23:00:56 |
  | 12-11 20:21:26 | not applied (reported 20:23:58) | serve had been started at 20:21:19 and was running |
  | 12-11 20:24:42 | applied | tray exited |

  Failures line up with a tray server running, or being started, during the install. On 12-04 `installerBusy` missed the installer. The exact installer mechanism of the 12-11 failure is not established.
- `supervisor.go` `waitRun` only polls the root pid. `updatebusy.Detector.Busy` runs only before a restart.
- `detect.go`: `MarkerGrace` pauses 2 min from the restart-marker mtime. `UpdatedRelaunchGrace` pauses 30 s on first sighting of a `--updated` desktop, even one running for minutes (12-11: desktop created 20:25:02, tray relaunched 20:31:29, server started 20:32:00). Only T3 Code's main process carries `--updated`. `installerBusy` scans every process's exe and command line each poll; `supervisor.log` shows a 46 s and an 11 s gap between polls.
- `job.go:51-60`: `TerminateTree` only closes the job handle; the kill completes asynchronously. Once `s.job` is nil, `IsOwnedPID` is false (`supervisor.go:90-98`). `loop` calls `foreignAfter()` right after `wait` (`:160-172`); a still-alive server pid then marks the home foreign and the loop never restarts (`:114`).
- `process.go:61` and `:171` pass a nil environment to `CreateProcess`. `CREATE_UNICODE_ENVIRONMENT` is already set.
- `main.go:21-24`: mutex `Local\T3ServeTray`. No tray start/exit log lines. No build version is stamped (`build.ps1` passes only `-H windowsgui`).
- Local toolchain: Go 1.21.3; `go.mod` needs 1.22 and the auto toolchain download fails here.

## Scope

In: `internal/updatebusy`, `internal/supervisor`, `internal/winutil`, `internal/paths` (test instance name), `cmd/t3tray/main.go`, README, AGENTS.md, tests.

Out: driving the installer from the tray (no supported entry point); an "Update ready" hint; graceful server shutdown; changes to T3 Code; changing behavior when `localEnvironmentEnabled` is true. In that case the desktop's own backend takes the home after every update and the tray shows its existing "start failed, backoff" loop (`supervisor.go:254-257`). Unchanged and documented in README.

Constraints (AGENTS.md): no tray/serve/pair runs against the live `~\.t3` in tests; never close/kill T3 Code processes; exit stops only the tray's own server; no `--lan`; tests use temp dirs only.

## Decisions

- **The in-progress marker opens an update window.** A valid marker (`startedAt <= now < expiresAt`, finite, `0 < expiresAt - startedAt <= 5 min`) whose `startedAt` the tray has not handled yet opens the window, wherever it is first seen: `waitRun`'s `updateStarting()` (server running, so it also stops the server) or `Busy()` (no server running: fresh tray, backoff, or a pause). The tray records that `startedAt` as handled, so the same marker never stops the server twice. A fresh tray starts with nothing handled; the 5 min validity bound and 10 min cap keep that from stalling it for long. The 5 s installer-quiet period starts no earlier than window open. The window closes when a T3 Code main process created at or after `startedAt` has been seen **and** no installer process has been seen for 5 s. The marker's own expiry is not required: with the local environment off, nothing removes it, and it would add up to ~40 s after the relaunch. A 10 min cap from `startedAt` closes the window regardless, with a log line. T3 Code relaunches after its installer whether or not the install applied (`isForceRunAfter`); the cap covers the case where it doesn't. A restarted `t3 serve` waits out any remaining marker TTL itself (`remainingWait`), which is T3 Code's own guard.
- **"T3 Code main process"** means:
  - the exe path equals the desktop exe named in `t3.cmd`, compared case-insensitively and re-read from `t3.cmd` on every poll, as `cliTargetMissing` does;
  - the command line contains neither `.asar` (excludes `t3 serve`'s `server.asar\apps\server\dist\bin.mjs` and the desktop's `app.asar\apps\desktop\dist-electron\snapShot\*Worker.cjs` pool workers) nor `--type=` (Electron helpers).

  No parent-pid rule: the Playwright `run-driver` fork runs `cli.js` from inside `app.asar`, so `.asar` already excludes it, and a parent check would misfire on pid reuse. `CreateTime` is read only for processes whose exe matches.
- **The restart-marker mtime is only a fallback** when no in-progress file exists (older T3 Code). Its grace is 60 s, replacing the 2 min `MarkerGrace`.
- **The `--updated` grace is a fallback only.** It applies when no in-progress marker file exists (older T3 Code), like the restart-marker fallback, and only to a main process created less than 30 s ago. With a marker present, the update window alone decides; the relaunched main process carries `--updated` for its lifetime and must not add 30 s after the window closes. Unknown create time means no grace.
- **Stopping the server is single-flight and waits for the job to empty.** One stop runs at a time:
  1. Under `s.mu`, the stop helper sets `stopping` (a channel) and `stopReason` (`update`, `restart`, `exit`, `exited`). It leaves `s.job` and `rootPID` set, so `IsOwnedPID` stays true and status does not show "Another server owns this home".
  2. Without the lock, it calls `TerminateJobObject`, then polls `ActiveProcesses` (`JobObjectBasicAccountingInformation`) every 100 ms until 0 or 5 s.
  3. Under the lock, it closes the handle, clears `job`/`rootPID`, and closes the `stopping` channel.

  `RestartOwned`, `StopOwned`, `startOnce`, and the loop wait on an in-progress `stopping` channel before acting; a second stop request joins the running one. The loop skips `foreignAfter` and backoff for exits the tray caused, and logs when the 5 s drain timed out. The natural-exit path in `waitRun` (root died by itself) also drains before `foreignAfter`; if it joins a stop already running, it keeps that stop's `stopReason`. `startOnce` checks `stopped` and `stopping` under the lock before storing a new job; if Exit raced it, it drains the new job itself and returns false. `IsOwnedPID` holds `s.mu` while querying the job, so step 3 cannot close the handle mid-query. Rule (add as a code comment): never call `IsOwnedPID` or `ownership.ClassifyFile` while holding `s.mu`; Go mutexes are not reentrant. When `onExit` runs `StopOwned` first (e.g. session end), the UI thread may block for up to 5 s; accepted.
- **The fresh environment** comes from `Token.Environ(false)` on a token opened with `OpenProcessToken(CurrentProcess(), TOKEN_QUERY|TOKEN_DUPLICATE)`, closed after use. The pseudo token from `GetCurrentProcessToken` drops `USERNAME`/`USERDOMAIN`. Overlay from the tray's own environment: `USERPROFILE`, and `T3CODE_HOME` if the tray's environment defines it, so the tray and server agree on the home. On error, fall back to the inherited environment and log `serve env: inherited (<error>)`. Never log names or values.
- **A test instance override.** If `T3TRAY_INSTANCE` is set (test only, documented in AGENTS.md), the mutex name and `TrayDataDir` get that suffix. A test tray can then run beside the user's tray. It must also use a temp `USERPROFILE`, `LOCALAPPDATA` and a stub `t3.cmd`.
- **Restart tray is dropped** (user decision, 2026-12-12): slice 2 makes **Restart server** pick up new environment variables, which was its purpose.

## Slices

### Slice 0 (prerequisite): toolchain

Go ≥ 1.22 must be on PATH to run `go test ./...` and `build.ps1`. Installing it (e.g. `winget install GoLang.Go`) changes the user's machine: the orchestrator asks the user first. No code change.

### Slice 1: stop-and-wait primitive, update window, faster post-update start

Order inside the slice: stop-and-wait first (also fixes **Restart server**), then detection.

Changes:
- `winutil.Job`: `TerminateAndWait(timeout) (drained bool, err error)` using `windows.TerminateJobObject` + `windows.QueryInformationJobObject(…, windows.JobObjectBasicAccountingInformation, …)`. x/sys v0.25.0 has no struct for that class: declare `jobBasicAccounting` locally with named fields (`TotalUserTime`, `TotalKernelTime`, `ThisPeriodTotalUserTime`, `ThisPeriodTotalKernelTime` as `int64`; `TotalPageFaultCount`, `TotalProcesses`, `ActiveProcesses`, `TotalTerminatedProcesses` as `uint32`) and tests for `Sizeof == 48` and `Offsetof(ActiveProcesses) == 40`. Closing the handle stays separate.
- `supervisor`: replace `cleanupJobLocked` with the single-flight stop helper from Decisions, used by `RestartOwned`, `StopOwned`, the update stop and the natural-exit path. `waitRun` polls every 500 ms: root alive, and `updateStarting()` (cheap marker read, no process scan; returns true only for an unhandled `startedAt`). On true it logs `stopping serve: T3 Code update started`, stops, returns. `loop` skips `foreignAfter` and backoff when `stopReason` is a tray-caused reason, resets `attempt`, and clears `stopReason`.
- `updatebusy`: add `UpdateStarting()`; replace `markerBusy`/`installerBusy` grace logic with the update window above. `Busy()` order: `t3.cmd` target missing → unhandled valid marker (opens the window) → update window open → installer process running → restart-marker fallback (no in-progress file) → fresh `--updated` fallback (no in-progress file, < 30 s). Every busy result names the signal and, for installer matches, the process name. Expose the list/scan duration to the log when > 2 s. Note for A10: a slow scan can push `started serve` past 10 s; the log line distinguishes that from a logic failure.
- Delete: `MarkerGrace` (2 min), first-sighting `--updated` logic and `seenUpdated`, `SettleAfterInstaller` (replaced by the window's 5 s installer-quiet rule). Rewrite `TestBusy_MarkerChangeThenSettle` and `TestBusy_UpdatedRelaunchClearsWhileDesktopStaysAlive`.

Acceptance (unit tests with injected `Now`, `Stat`, `ReadFile`, `List` incl. create time, temp dirs):
- A1. Valid marker while serving: `waitRun` returns via the stop helper; the log names the reason; `foreignAfter` is not consulted. Test: `foreignAfter` stub that would return true right after the kill; the loop still restarts later.
- A2. Window open (fixture main process carries `--updated`): no start before a main process with `CreateTime >= startedAt` is listed, or while an installer was listed in the last 5 s, even after the marker expires. Start on the first poll once both clear, even if the marker is still valid. That same marker does not stop the restarted server again. No backoff delay.
- A2b. Fresh detector, valid unhandled marker, no server running: `Busy()` opens the window; no start until a main process created at or after `startedAt` is listed and 5 s pass with no installer; then start, and `waitRun` does not stop the restarted server for that marker.
- A3. Stale, malformed, future-dated, or over-long (`expiresAt - startedAt > 5 min`) marker: no stop, no window.
- A4. Cap: window closes 10 min after `startedAt` with a log line, even with no relaunch.
- A5. Main process detection excludes: command lines containing `.asar` (fixtures: `server.asar\apps\server\dist\bin.mjs` and `app.asar\apps\desktop\dist-electron\snapShot\RegionWorker.cjs`), the Playwright fork (fixture: `app.asar\node_modules\playwright-core\cli.js run-driver`), command lines containing `--type=`, and other exe paths. A `t3.cmd` rewritten to a new exe path between polls is picked up.
- A6. No in-progress file: `--updated` main process created 6 min before tray start, no pause; created 5 s before, pause until 30 s after creation. In-progress file present: no `--updated` pause at all.
- A7. **Restart server** with a fake job whose processes take 2 s to exit: still restarts, no foreign state, no "start failed" line; `CurrentStatus` never reports foreign during the drain.
- A7b. `StopOwned` called while a loop-side update drain is running: it waits for that drain and returns only after the job is empty.
- A7c. `StopOwned` racing `startOnce`: no job is left stored after `StopOwned` returns, and the new tree is drained.
- A7d. Real job (no fake): `TerminateAndWait` on a job holding a `ping -n 30 127.0.0.1` child reports drained within 5 s; `Offsetof` test passes.
- A8. Restart-marker fallback only when the in-progress file is absent; 60 s.

Runtime acceptance (manual, Windows, isolated):
- A9. Isolated tray (`T3TRAY_INSTANCE=test`, temp `USERPROFILE`/`LOCALAPPDATA`). The stub `t3.cmd` names, as a quoted `.exe`, a copy of a harmless exe in the temp dir, and runs a script that writes a fake `server-runtime.json` and sleeps. Writing a valid marker into the temp home stops the stub tree within 1 s. Starting the copied exe (the stand-in "main process") then restarts the stub within 6 s, while the marker is still valid.
- A10. Real update with the user's tray running (user's machine, user's go-ahead; the orchestrator asks first): T3 Code version changes; no "did not apply" event; no `started serve` line in `supervisor.log` between the click and the relaunch; `started serve` within 10 s of the relaunch (the server itself may then wait out the marker TTL before listening).

### Slice 2: fresh environment on every server start

Changes:
- Preparatory refactor: one helper for the `StartupInfo`/stdio setup shared by `StartHiddenCmdWithJob` and `RunHiddenCapture`, taking an env block.
- `winutil.FreshUserEnvironment(overlay map[string]string) ([]string, error)` per the decision; converted to a UTF-16 double-NUL block for `CreateProcess`.
- `supervisor.startOnce` and the `t3 pair` capture use it. Log `serve env: fresh` or the fallback line.

Acceptance:
- B1. Unit: block builder produces sorted `NAME=value\0…\0\0`; overlay replaces `USERPROFILE`, sets `T3CODE_HOME` only when given; failure returns the inherited environment and an error the caller logs.
- B2. Runtime (isolated tray as A9): stub `t3.cmd` writes only `defined`/`undefined` for `T3TRAY_ENV_PROBE` to a temp file. `setx T3TRAY_ENV_PROBE 1`, **Restart server** → `defined`. `reg delete HKCU\Environment /v T3TRAY_ENV_PROBE /f`, **Restart server** → `undefined`. The stub also reports `USERNAME`, `USERDOMAIN`, `PATH`, `COMSPEC`, `LOCALAPPDATA`, `APPDATA` as defined, and `USERPROFILE` equal to the temp profile.
- B3. `pair --label "This PC"` stays one argument (existing `cmdquote` tests pass).

### Slice 3: tray lifecycle logging

- `tray start pid=<pid> exe=<path>` (version from `debug.ReadBuildInfo` main module if set, else omitted) and `tray exit (<reason>)`.
- C1: lines present in an isolated run; no tokens, env names or values.

## Verification

- Prerequisite: slice 0. Then `go test ./...` and `.\build.ps1`.
- Unit tests cover A1–A8, B1 with fakes only.
- Runtime checks A9, B2, C1 use the isolated instance only: `T3TRAY_INSTANCE=test`, temp `USERPROFILE` and `LOCALAPPDATA`, and a stub `t3.cmd` that never invokes the real T3 Code exe. A copied real `t3.cmd` is not allowed (it hardcodes the live `T3CODE_HOME`). In isolated runs, do not click **Open T3 Code**, **Use this server in T3 Code…**, or **Run at startup**: they reach the real app, the real desktop settings, and the real `%APPDATA%` Startup folder.
- A10 is the only check against the real install and needs the user's go-ahead.

## Risks

- **Install mechanism:** the 12-11 failure mechanism is unproven. A10 is the check; if it fails, capture the installer's process list and `supervisor.log` around the click before changing design.
- **Process-scan cost** may delay a poll; slice 1 logs slow scans. The marker check in `waitRun` is a file read and doesn't scan.
- **Hard-killing the server stops in-flight agent turns.** T3 Code does the same to its own backends.
- **Fresh env drops variables only the tray's launcher injected.** Documented in README.
- **Rollback:** one commit per slice; revert restores prior behavior.

## Superseded

- `MarkerGrace` (2 min), `SettleAfterInstaller`, first-sighting `--updated` grace and `seenUpdated` → update window plus create-time check; deleted in slice 1.
- `cleanupJobLocked` (fire-and-forget close, used by every stop and by natural exit) → single-flight stop-and-drain helper; `cleanupJobLocked` deleted.
- Inherited server environment → fresh environment with logged fallback.
- README "Restarts pause while…" paragraph and AGENTS.md update-detection bullet rewritten; AGENTS.md gains the `T3TRAY_INSTANCE` test rule.

## Next

Plan-review v4 returned Requested changes with one fix (the A5 parent-pid clause) and said no other change was needed; that fix is applied. After plan-review of v5 and the user's yes (slice 0 Go install already approved): slice 1 on a feature branch.
