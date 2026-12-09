package app

// Platform-neutral logic: Discord IPC framing, activity building, title parsing.

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	opHandshake = 0
	opFrame     = 1
	opClose     = 2

	activityListening = 2

	// Player states (same numbers as Winamp uses).
	statePlaying  = 1
	statePaused   = 3
	stateUnknown  = -1
	maxFieldRunes = 128
)

// Track is what we know about the song Winamp is playing.
type Track struct {
	Artist string
	Title  string
}

func (t Track) Key() string { return t.Artist + "\x00" + t.Title }

func (t Track) String() string {
	if t.Artist == "" {
		return t.Title
	}
	return t.Artist + " - " + t.Title
}

// encodeFrame builds one Discord IPC frame: opcode (LE uint32), length (LE uint32), JSON body.
func encodeFrame(op uint32, payload interface{}) ([]byte, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	buf := make([]byte, 8+len(body))
	binary.LittleEndian.PutUint32(buf[0:4], op)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(body)))
	copy(buf[8:], body)
	return buf, nil
}

// decodeHeader reads opcode and body length from an 8-byte header.
func decodeHeader(h []byte) (op uint32, n uint32, err error) {
	if len(h) < 8 {
		return 0, 0, errors.New("short header")
	}
	op = binary.LittleEndian.Uint32(h[0:4])
	n = binary.LittleEndian.Uint32(h[4:8])
	if n > 1<<20 {
		return 0, 0, errors.New("frame too large")
	}
	return op, n, nil
}

// clipField makes a string fit Discord's limits (2..128 characters).
func clipField(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if utf8.RuneCountInString(s) > maxFieldRunes {
		r := []rune(s)
		s = strings.TrimSpace(string(r[:maxFieldRunes-1])) + "…"
	}
	for utf8.RuneCountInString(s) < 2 && s != "" {
		s += "⠀" // invisible padding; Discord rejects 1-character fields
	}
	return s
}

// What the member list shows after "Listening to".
const (
	memberListAppName        = "app_name"
	memberListArtist         = "artist"
	memberListArtistAndTitle = "artist_and_title"

	statusDisplayDetails = 2 // Discord: show the "details" field in the member list
)

// parseMemberList returns a valid mode (default app_name) and whether the input was valid.
func parseMemberList(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", memberListAppName:
		return memberListAppName, true
	case memberListArtist:
		return memberListArtist, true
	case memberListArtistAndTitle:
		return memberListArtistAndTitle, true
	}
	return memberListAppName, false
}

// buildActivity returns the "activity" object: Listening, artist on the first line,
// song title on the second, plus elapsed time. memberList picks what the member list shows.
func buildActivity(t Track, startMs int64, memberList string, coverURL string) map[string]interface{} {
	act := map[string]interface{}{
		"type":     activityListening,
		"instance": false,
	}
	artist, title := clipField(t.Artist), clipField(t.Title)
	if memberList == memberListArtistAndTitle && artist != "" && title != "" {
		act["details"] = clipField(t.String()) // "Artist - Title" on one line
	} else {
		switch {
		case artist != "" && title != "":
			act["details"] = artist
			act["state"] = title
		case title != "":
			act["details"] = title
		case artist != "":
			act["details"] = artist
		}
	}
	if memberList == memberListArtist || memberList == memberListArtistAndTitle {
		act["status_display_type"] = statusDisplayDetails
	}
	if coverURL != "" {
		act["assets"] = map[string]interface{}{"large_image": coverURL}
	}
	if startMs > 0 {
		act["timestamps"] = map[string]interface{}{"start": startMs}
	}
	return act
}

// withName replaces the "Listening to <app name>" text, e.g. with "YouTube".
// An empty name keeps the Discord application's own name.
func withName(act map[string]interface{}, name string) map[string]interface{} {
	if name = clipField(name); name != "" {
		act["name"] = name
	}
	return act
}

func setActivityPayload(pid int, act map[string]interface{}, nonce string) map[string]interface{} {
	args := map[string]interface{}{"pid": pid}
	if act != nil {
		args["activity"] = act // leaving it out clears the status
	}
	return map[string]interface{}{"cmd": "SET_ACTIVITY", "args": args, "nonce": nonce}
}

// splitArtistTitle splits Winamp's "Artist - Title" display string.
func splitArtistTitle(s string) Track {
	s = strings.TrimSpace(s)
	if i := strings.Index(s, " - "); i > 0 {
		return Track{Artist: strings.TrimSpace(s[:i]), Title: strings.TrimSpace(s[i+3:])}
	}
	return Track{Title: s}
}

var (
	reListNum   = regexp.MustCompile(`^\d+\.\s+`)
	reWinampEnd = regexp.MustCompile(`\s+-\s+Winamp(\s+\[[^\]]*\])?\s*$`)
)

// parseWindowTitle turns "12. Artist - Title - Winamp [Paused]" into a Track.
// Last-resort fallback only (it breaks if "scroll title in taskbar" is on).
func parseWindowTitle(s string) Track {
	s = reListNum.ReplaceAllString(strings.TrimSpace(s), "")
	s = reWinampEnd.ReplaceAllString(s, "")
	return splitArtistTitle(s)
}

// responseError extracts an error message from a Discord reply, if any.
func responseError(body []byte) string {
	var r struct {
		Evt  string `json:"evt"`
		Data struct {
			Message string `json:"message"`
		} `json:"data"`
		Message string `json:"message"`
	}
	if json.Unmarshal(body, &r) != nil {
		return ""
	}
	if r.Evt == "ERROR" {
		return r.Data.Message
	}
	return ""
}

func isReady(body []byte) bool {
	return bytes.Contains(body, []byte(`"READY"`))
}

func validClientID(id string) bool {
	if len(id) < 15 || len(id) > 25 {
		return false
	}
	for _, c := range id {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// absDiff for seek detection.
func absDiff(a, b int64) int64 {
	if a > b {
		return a - b
	}
	return b - a
}

// Which music player to read.
const (
	playerWinamp = "winamp"
	playerFoobar = "foobar2000"
)

// parsePlayer returns a valid player (default winamp) and whether the input was valid.
func parsePlayer(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", playerWinamp:
		return playerWinamp, true
	case playerFoobar, "foobar":
		return playerFoobar, true
	}
	return playerWinamp, false
}

func playerDisplayName(p string) string {
	if p == playerFoobar {
		return "foobar2000"
	}
	return "Winamp"
}
