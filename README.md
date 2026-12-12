# T3 Serve Tray

Per-user Windows tray app that keeps a loopback `t3 serve` process running at `127.0.0.1` using your installed T3 CLI (`%USERPROFILE%\.t3\bin\t3.cmd`). It does **not** pass `--lan`. Quitting the tray stops only the server tree it started (via a Windows Job Object); it does not kill unrelated T3 servers.

## What it does

- **Restart server**, the first start, and each automatic restart pass `t3 serve` the current user and system environment variables from the registry. The server also receives the tray process's own `USERPROFILE`, and its `T3CODE_HOME` when that variable is set on the tray process. Other variables injected only into the tray's launch environment stay with the tray.
- On startup, runs `t3.cmd serve --host 127.0.0.1` under hidden `cmd.exe`, with automatic restart and exponential backoff. Restarts pause for a T3 Code update. A valid `~\.t3\runtime\desktop-update-in-progress` marker opens an update window. The tray stops its server, then starts it again after a T3 Code main process created at or after that marker's start time has shown up and 5 seconds have passed with no installer process. The window closes 10 minutes after the marker's start time. When that file is absent, a `desktop-update-restart` marker touched within the last 60 seconds pauses restarts, and so does a T3 Code main process created less than 30 seconds ago that carries `--updated`. A running updater or installer, or a `t3.cmd` that points at a missing desktop exe, also pauses restarts. Open T3 Code once to refresh the shim.
- Tray menu: status, **Open T3 Code**, **Copy pairing link**, **Use this server in T3 Code…** (shown only while the desktop local environment is on; this is the only action that edits desktop settings), restart (when this tray owns the server), open logs, **Run at startup**, and **Exit**.
- Logs live in `%LOCALAPPDATA%\T3ServeTray\` (`t3-serve.log` rolls at 5 MiB; supervisor log is separate). Pairing tokens/URLs are not written to logs.

### Copy pairing link

Copies a one-time `http://127.0.0.1/pair#token=…` link for the running tray server. In T3 Code, open **Settings → Environments → Add environment** and paste it. The dialog can also open that link in T3 Code. The link expires after a few minutes; run the command again for a new one.

### Use this server in T3 Code…

After you confirm the dialog:

- T3 Code will close and reopen.
- Local environment is turned off in `desktop-settings.json` so the desktop stops running its own server.
- A pairing prompt opens for the `127.0.0.1` server.
- **Folder drag-and-drop into the composer is unavailable** while using the tray-managed loopback server.

To go back to the desktop's own server, set `localEnvironmentEnabled` to `true` (or remove the key) in T3 Code's `desktop-settings.json` and restart T3 Code. A missing file, a missing key, or `null` all count as enabled.

The NSIS installer does **not** change T3 Code settings. The tray icon is the T3 Code icon, stored at `internal/assets/tray.ico`.

## Install

Build `dist\T3ServeTray-setup.exe`, then run it. The setup is per-user and does not ask for administrator rights. It installs to `%LOCALAPPDATA%\Programs\T3ServeTray`, adds a Startup shortcut, and leaves `%LOCALAPPDATA%\T3ServeTray` logs and `~\.t3` in place on uninstall. To upgrade, run the new setup with the tray still running. Setup closes the tray installed in that folder, which stops the server it started, replaces the exe, and starts the tray again. Uninstall also closes the tray first.

## Build

```powershell
.\build.ps1
```

`build.ps1` stops at the first failing step. It runs `go mod tidy`, `go vet ./...`, and `go test ./...`, generates `cmd\t3tray\rsrc.syso` from the icon (that file is not committed), builds `dist\t3tray.exe` with `-H windowsgui`, and runs `makensis` on `installer\T3ServeTray.nsi` when `makensis` is on `PATH`.

Manual steps:

```powershell
go vet ./...
go test ./...
go build -ldflags "-H windowsgui" -o dist\t3tray.exe ./cmd/t3tray
makensis installer\T3ServeTray.nsi
```

## Release

Pushes to `main` and pull requests build the installer and upload it as an Actions artifact. Pushing a tag such as `v1.0.0` also publishes `T3ServeTray-setup.exe` on that GitHub release.

## Tests

```powershell
go vet ./...
go test ./...
```

Unit tests use temporary directories only.

## Requirements

- Windows 10+
- Go 1.22+
- T3 CLI installed by T3 Code at `%USERPROFILE%\.t3\bin\t3.cmd`
- Optional: NSIS 3 for the installer

## License

MIT, see `LICENSE`. `internal/assets/tray.ico` is the T3 Code product icon and is not covered by that license; see `NOTICE`.
