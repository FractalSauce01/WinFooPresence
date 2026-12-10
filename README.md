# WinFooPresence

A way to show what music you're playing on Discord locally through Winamp, foobar2000 or both. It's also possible to show it through mIRC or to copy it as plaintext to the clipboard.

Discord shows it Spotify-style: **"Listening to"**, not "Playing".
A small Windows tray app by FractalSauce, written in Go with only the standard library.

## Three programs

| Program | Reads |
|---|---|
| **WinFooPresence** | Winamp and foobar2000 (pick one with `player =` in settings.ini) |
| **WinampPresence** | Winamp only |
| **FoobarPresence** | foobar2000 only |

All three have the same features and share one browser extension. Only one of them can run on a PC at a time.

## Features

- Winamp (tested with 5.66 and 5.9.2) and foobar2000 (tested with v2.25.6)
- YouTube, SoundCloud and Mixcloud in Edge or Chrome, through the included **WinFooPresence Connector** extension
- Album covers from Discogs, MusicBrainz, Deezer and iTunes, with strict matching and a local cache
- `/np` for mIRC, with your own line format, including the music on another PC through a shared folder
- A settings window (tray icon > **Settings…**) that edits settings.ini for you
- A shortcut (Ctrl+Alt+N by default) that copies the now-playing line to the clipboard as plain text, to paste anywhere
- The tray menu shows what plays on your other PC (through `np_server_file` on a shared folder) while nothing plays on this one
- No tracking. The extension only talks to the program on `127.0.0.1`, and the program only talks to Discord on your PC and to the cover sources you switch on

## Install

1. Download the zip for the program you want from [Releases](https://github.com/FractalSauce01/WinFooPresence/releases) and unzip it to a folder you'll keep.
2. Create an application in the [Discord Developer Portal](https://discord.com/developers/applications). Its name is what Discord shows after "Listening to".
3. Start the .exe. It creates `settings.ini` next to itself and opens the settings window.
4. Paste the application's ID, choose your settings and click **Save and start**. A music note appears in the system tray.

Later, right-click the tray icon and choose **Settings…** to change them. settings.ini stays the only place the settings live, so you can also edit it by hand (then choose **Restart** in the tray menu). `settings-help.txt`, next to the .exe, explains every setting.

### foobar2000

Set the window title in Preferences > Display > Default User Interface > Window title, for example:

```
$if(%ispaused%,'[paused] ',)%artist% - %title% // %album% // %length% // %bitrate% // %codec%
```

### Browser extension

Copy the `WinFooPresence-Connector` folder somewhere you'll keep it. Open `edge://extensions` or `chrome://extensions`, switch on Developer mode, click **Load unpacked** and pick that folder. Then enter the same `browser_key` and `browser_port` as in settings.ini.

## Build

Needs Go 1.21 or newer. The programs are 32-bit, so they can read 32-bit Winamp's memory.

```
go test ./...
go test -tags nomirc ./...

GOOS=windows GOARCH=386 go build -trimpath -ldflags "-H windowsgui -s -w" -o WinFooPresence.exe ./cmd/WinFooPresence
GOOS=windows GOARCH=386 go build -trimpath -ldflags "-H windowsgui -s -w" -o WinampPresence.exe ./cmd/WinampPresence
GOOS=windows GOARCH=386 go build -trimpath -ldflags "-H windowsgui -s -w" -o FoobarPresence.exe ./cmd/FoobarPresence
```

On Windows, run `set GOOS=windows` and `set GOARCH=386` first, then the same `go build` lines without the prefix.

Add `-tags nomirc` to leave out the mIRC script. Its settings then drop `np_prefer`, and `nowplaying.txt` and the copy shortcut still work.

### Layout

| Path | What |
|---|---|
| `cmd/<Program>/` | One folder per program: `main.go`, `app.rc` and the compiled `rsrc_windows_386.syso` (icon and version info) |
| `internal/app/` | Everything the three programs share |
| `extension/WinFooPresence-Connector/` | The browser extension (no build step) |

If you change `note.ico`, `app.manifest` or an `app.rc`, rebuild that program's `.syso` from inside its `cmd` folder (needs LLVM):

```
llvm-rc /C 65001 /FO app.res app.rc
llvm-cvtres /machine:x86 /out:rsrc_windows_386.syso app.res
```

## License

© 2026 FractalSauce. Licensed under the GNU General Public License v3.0 only (GPL-3.0-only). See [LICENSE](LICENSE).
