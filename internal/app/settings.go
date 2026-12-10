package app

// settings.ini: the short template, the full help file, and the parser.

import "strings"

// parseSettings reads "key = value" lines.
//   - Whole-line comments start with # or ;
//   - [Section] lines are only for grouping and are skipped
//   - A comment may follow a value: "player = winamp   # or foobar2000".
//     It must have a space or tab before the #, so values like "abc#def" stay whole.
func parseSettings(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(line, string(rune(0xFEFF))))
		if line == "" || line[0] == '#' || line[0] == ';' || line[0] == '[' {
			continue
		}
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(line[:i]))
		val := strings.TrimSpace(line[i+1:])
		if strings.HasPrefix(val, "#") {
			val = "" // empty value followed by a comment
		} else if j := strings.IndexAny(val, " \t"); j >= 0 {
			for k := j; k < len(val); k++ {
				if val[k] == '#' && (val[k-1] == ' ' || val[k-1] == '\t') {
					val = strings.TrimSpace(val[:k])
					break
				}
			}
		}
		out[key] = val
	}
	return out
}

// settingsTemplate is written as settings.ini when there is none yet.
func settingsTemplate(e Edition) string { return renderText(settingsTemplateText, e, mircEnabled) }

// settingsHelp is written as settings-help.txt next to the program on every start.
func settingsHelp(e Edition) string { return renderText(settingsHelpText, e, mircEnabled) }

// The texts behind settingsTemplate and settingsHelp, with the edition markers that
// renderText fills in (see edition.go).
const settingsTemplateText = `# {{name}} settings. Full explanation: settings-help.txt
# Easier: right-click the tray icon > Settings… (it edits this file for you).
# After a change by hand: right-click the tray icon > Restart.

[Discord]
client_id      =                   # your Discord Application ID
member_list    = artist_and_title  # app_name, artist or artist_and_title

@both|[Music player]
@both|player         = winamp            # winamp or foobar2000
@both|
[Album covers]
album_covers   = off               # off, all, or a list: discogs, musicbrainz, deezer, itunes
discogs_token  =                   # needed for discogs (keep it private)

[Browser]
browser        = off               # on: YouTube, SoundCloud, Mixcloud through the Edge extension
browser_key    =                   # your own password (12+ characters), same as in the extension
browser_port   = 47863             # same port as in the extension

@mirc|[mIRC /np]
@nomirc|[/np]
np             = off               # on: keep nowplaying.txt up to date for /np
np_file        =                   # where to write it (empty = next to this program)
@mirc|np_server_file =                   # the other PC's np_file, so /np can show that music too
@nomirc|np_server_file =                   # the other PC's np_file, so the copy shortcut can show that music too
@mirc|np_prefer      = this_pc           # this_pc or server: which one /np shows when both play
np_format      =                   # the /np line (empty = the standard line), see settings-help.txt
np_copy_hotkey = ctrl+alt+n        # copies the now-playing line to the clipboard (off = no shortcut)
np_copy_format =                   # the copied line (empty = the same as np_format)
`

const settingsHelpText = `{{name}} - settings explained
===================================
By FractalSauce.
@wonly|Shows what Winamp plays as your Discord status.
@fonly|Shows what foobar2000 plays as your Discord status.

All settings are in settings.ini, next to {{name}}.exe.

The easy way: right-click the tray icon > Settings…. The settings window shows
every setting, checks the values, and Save writes them into settings.ini (your
comments stay) and restarts {{name}}. On first start the window opens by itself.

You can also edit settings.ini by hand, e.g. in Notepad. After changing it:
right-click the tray icon > Restart.

Writing settings.ini
--------------------
  key = value
  # a comment line (; also works)
  [Section]         only for grouping, ignored by the program
  key = value   # a comment after a value needs a space before the #


[Discord]
---------
client_id
  Your Discord Application ID.
  Discord Developer Portal > your application > General Information > Application ID.
  The name of that application is what Discord shows in "Listening to ...".

member_list
  What the member list shows after "Listening to":
    app_name          the name of your Discord application (default)
                      profile card: artist on line 1, song title on line 2
    artist            the artist, e.g. "Listening to Hux Flux"
                      profile card: artist on line 1, song title on line 2
    artist_and_title  e.g. "Listening to Hux Flux - Circuit Breaker"
                      profile card: "Artist - Title" on one line
                      (Discord shortens long names with ...)


@both|[Music player]
@both|--------------
@both|player
@both|    winamp      Winamp (default)
@both|    foobar2000  foobar2000. Set its window title in Preferences > Display >
@both|                Default User Interface > Window title, for example:
@both|                  $if(%ispaused%,'[paused] ',)%artist% - %title% // %album% // %length% // %bitrate% // %codec%
@both|                - '[paused] ' hides the status while paused
@both|                - // %album% is needed for album covers
@both|                - // %length% gives the total time for /np
@both|                - // %bitrate% and // %codec% give {bitrate} and {type} for np_format
@both|                  (only after // %length%, in this order)
@both|                Elapsed time counts from when the song started or from when the
@both|                program first saw it, so it doesn't follow skipping inside a song.
@fonly|[foobar2000]
@fonly|------------
@fonly|  Set foobar2000's window title in Preferences > Display >
@fonly|  Default User Interface > Window title, for example:
@fonly|    $if(%ispaused%,'[paused] ',)%artist% - %title% // %album% // %length% // %bitrate% // %codec%
@fonly|  - '[paused] ' hides the status while paused
@fonly|  - // %album% is needed for album covers
@fonly|  - // %length% gives the total time for /np
@fonly|  - // %bitrate% and // %codec% give {bitrate} and {type} for np_format
@fonly|    (only after // %length%, in this order)
@fonly|  Elapsed time counts from when the song started or from when the
@fonly|  program first saw it, so it doesn't follow skipping inside a song.


[Album covers]
--------------
album_covers
    off          no covers (default)
    all          discogs, musicbrainz, deezer, itunes, in that order
    or a list in your own order, e.g.  musicbrainz, deezer
  The sources:
    discogs      Discogs (needs discogs_token)
    musicbrainz  MusicBrainz / Cover Art Archive (no account needed)
    deezer       Deezer (no account needed)
    itunes       Apple / iTunes (no account needed)
  It stops at the first source with a matching cover. A cover is only used when the
  album name and the artist match. For albums by "Various" (or without an album
  artist) the track artist and a remixer in the title, like "(Dr. Peacock Remix)",
  count as well.
  If no source has the album (e.g. a chart or radio compilation), the song itself is
  looked up in the same order: the single, or the release the song is on. Here too the
  artist and the song title (without "(Original Mix)" and such) must match.
  When an exact search finds nothing, a plain search like "Safri Duo Played a live" is
  tried too, which is forgiving about dashes and apostrophes ("Played-A-Live").
  When several releases match, the original wins over remix packages, live versions and
  such; on Discogs the main cover (the "master") comes before covers of single editions.
@both|  Winamp reads the album from the tags; foobar2000 needs // %album% in its window title.
@wonly|  The album comes from the tags.
@fonly|  foobar2000 needs // %album% in its window title.
  Only the song playing now is looked up: when you skip to another song, the lookup for
  the previous one stops. The log shows each lookup, and when a saved result is used.
  Covers found are remembered in {{name}}-covers.txt (safe to delete: they are
  then looked up again). "No cover" is remembered for 7 days, a cover for 30 days.

discogs_token
  Your Discogs personal access token (discogs.com > Settings > Developers).
  Needed when the list includes discogs (or all). Keep it private.


[Browser]
---------
browser
    off  (default)
    on   also show what plays on YouTube, SoundCloud or Mixcloud in Edge or Chrome,
         through the WinFooPresence Connector extension. Only while {{players/}}
         isn't playing. The channel or uploader is shown as the artist.

  Installing the extension (once per PC):
    1. Copy the WinFooPresence-Connector folder (next to {{name}}.exe) to a
       place you'll keep, e.g. C:\WinFooPresence\WinFooPresence-Connector.
       The browser runs the extension from that folder, so don't delete or move it.
    2. Open edge://extensions (Edge) or chrome://extensions (Chrome), switch on
       Developer mode, click Load unpacked and pick that folder.
    3. In the extension's settings page that opens (or click its icon): enter the
       same browser_key and browser_port as here, click Test connection, then Save.
    4. Reload YouTube, SoundCloud or Mixcloud tabs that were already open.
  Updating it: replace the files in that folder, then click the reload arrow on the
  extension in edge://extensions or chrome://extensions.
  Off switch: right-click the extension's icon and untick "Share to Discord". The icon
  then shows OFF and nothing from the browser is shared until you tick it again.
  If a site doesn't show up: the extension's settings page has a "Recent activity" list
  that shows what it sees per tab and whether {{name}} accepted it.

browser_key
  A password you make up (at least 12 characters). Enter the same one in the
  extension's settings. It stops websites from sending fake data to this program.

browser_port
  The port the extension uses to reach this program (default 47863). Only reachable
  from this PC. Change it only if the default gives an error, and set the same port
  in the extension.


@mirc|[mIRC /np]
@mirc|----------
@nomirc|[/np]
@nomirc|-----
np
    off  (default)
@mirc|    on   keep nowplaying.txt up to date for the /np command in mIRC. It shows the same
@nomirc|    on   keep nowplaying.txt up to date: line 1 is the /np line, line 2 the time it was
@nomirc|         written (unix time), lines 3 and 4 the song (Artist - Title) and where
@nomirc|         it plays. It shows the same
         as Discord: the music player first, otherwise the browser, e.g.
           Now playing through {{lastplayer}}: Artist - Song title [Album] - 3:21/7:45
           Now playing through YouTube: Channel - Video title - 12:03/1:58:20 - link
@mirc|         The program also writes {{name}}-np.mrc next to itself. Load it once in
@mirc|         mIRC (the 1 puts it first, so it wins over other scripts with an /np command):
@mirc|           /load -rs1 "<folder of this program>\{{name}}-np.mrc"
@mirc|         After changing an np_ setting: Restart from the tray icon, then reload the
@mirc|         script in mIRC with /unload -rs "<same path>" and the /load line above.

np_file
  Where to write the /np line. Empty = nowplaying.txt next to this program.
@mirc|  On a PC without mIRC (e.g. a music server), point it to a shared folder, e.g.
@mirc|    np_file = M:\np.txt
@mirc|
np_server_file
@mirc|  On the PC with mIRC: the other PC's np_file, so /np can show that music too.
@mirc|  The copy shortcut (np_copy_hotkey) uses it as well, when nothing plays on this PC.
@nomirc|  The other PC's np_file, so the copy shortcut (np_copy_hotkey) can show that
@nomirc|  music when nothing plays on this PC.
  While nothing plays on this PC, the tray menu (right-click the music note) shows
  that PC's song too, e.g. "Other PC: Artist - Song title ({{lastplayer}})". It is read
  again each time the other PC rewrites the file, and disappears when that PC stops
  playing or stops writing for a minute. The other PC needs np = on and version 1.1.0
  or newer for the short "Artist - Song title"; an older version shows its /np line.
  Empty = only this PC.
@mirc|
@mirc|np_prefer
@mirc|  When both PCs play something, which one /np shows:
@mirc|    this_pc  (default)
@mirc|    server

np_format
  How the /np line looks. Empty = the standard line:
    Now playing through {{player}}: Artist - Title [Album] - 3:21/7:45
  Write your own line with these parts:
    {source}   {{players,}}, YouTube, SoundCloud or Mixcloud
    {artist}   {title}   {album}
    {bitrate}  the bitrate as a number, e.g. 1411 (add "kbps" yourself if you like)
@both|    {type}     the file type: FLAC, MP3, ... (foobar2000: its %codec%)
@wonly|    {type}     the file type: FLAC, MP3, ...
@fonly|    {type}     the file type from foobar2000's %codec%: FLAC, MP3, ...
    {elapsed}  time played, e.g. 0:04
    {length}   total time, e.g. 2:08
    {link}     the YouTube / SoundCloud / Mixcloud link
  A part in ( ) or [ ] is left out when something inside it has no value,
  e.g. [{album}] for a song without an album, or ({bitrate} kbps/{type}) on YouTube.
  < > work the same, but are not shown themselves: < - {link}> adds " - link" only
  when there is a link.
  Example:
    np_format = Now playing through {source}: <{artist} - >{title} [{album}] ({bitrate} kbps/{type}) - {elapsed}</{length}>< - {link}>
  gives:
    Now playing through {{player}}: Artist - Song Title [Album] (bitrate/codec) - Elapsed Time/Total Time
@mirc|  For the other PC's music, /np shows the line that PC writes, so set np_format there too.
@winamp|  Winamp: with VBR files the bitrate can change while the song plays.

np_copy_hotkey
  A shortcut that copies the now-playing line to the clipboard as plain text, so you
  can paste it anywhere: a Discord chat, WhatsApp, a forum. It works in any program,
  also when np = off. "Copy now playing" in the tray menu does the same.
    ctrl+alt+n  (default; also used when the line is missing from settings.ini)
    off         no shortcut
  Write it as modifiers and a key joined with +, e.g. ctrl+shift+c or win+alt+p.
    modifiers  ctrl, alt, shift, win
    keys       a-z, 0-9, f1-f24, space, insert, delete, home, end, pageup,
               pagedown, up, down, left, right, pause, scrolllock
  A letter, digit or named key needs ctrl, alt or win; f1-f24 may be used alone.
  When nothing plays on this PC, it copies the other PC's line from np_server_file
  (if set). When nothing plays at all, you hear a short beep and the clipboard is
  left alone. If another program already uses the shortcut, you get a message and
  can pick another one.

np_copy_format
  How the copied line looks, with the same parts as np_format.
  Empty = the same as np_format. E.g. to copy a line without the times:
    np_copy_format = <{artist} - >{title} [{album}]< - {link}>
  The other PC's music is copied as that PC wrote it (its own np_format).
`

// windowsLines turns \n into \r\n, so Notepad shows the lines properly everywhere.
func windowsLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\n", "\r\n")
}
