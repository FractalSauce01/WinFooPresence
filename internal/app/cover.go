package app

// Album covers: look up by album artist + album on Discogs or MusicBrainz, cache the result.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

// userAgent tells the cover sources which program asks, with a contact link
// (MusicBrainz asks every program to do this).
func userAgent() string {
	return appName + "/1.0.0 ( https://github.com/FractalSauce01/WinFooPresence )"
}

const (
	maxImageURLLen   = 256 // Discord's limit for an image link
	coverFoundTTL    = 30 * 24 * time.Hour
	coverNotFoundTTL = 7 * 24 * time.Hour
)

// coverSource is one place to look up covers.
type coverSource interface {
	name() string // also the cache key prefix; change it to drop old cache entries
	find(q coverQuery) (string, error)
}

// coverQuery is what we look for: the album artist (may be "Various"), the album, and the
// track artist. Compilations tagged "Various" are sometimes credited to one artist in the
// databases (e.g. "Dr. Peacock - The Doc's Experiment - Proof 2"), so for "Various" the
// track artist is used too.
type coverQuery struct {
	Artist string // album artist; "" = not known (no tag, or foobar2000)
	Album  string
	Track  string // track artist
	Title  string // song title, for the remixer in "(Dr. Peacock Remix)"

	ctx context.Context // stops the lookup when another song starts (nil = never)
}

// context: the lookup's context; Background when none was set.
func (q coverQuery) context() context.Context {
	if q.ctx == nil {
		return context.Background()
	}
	return q.ctx
}

// sleepCtx waits, but stops early when the lookup is stopped.
func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

var (
	reRemix = regexp.MustCompile(`(?i)[\(\[]\s*([^\(\)\[\]]+?)\s+(?:remix|rmx|mix|edit|re-?edit|rework|bootleg|vip|remake|flip)\s*[\)\]]`)
	// words that come before "Mix"/"Edit" but are not names
	notRemixer = map[string]bool{"original": true, "extended": true, "radio": true, "club": true, "dub": true,
		"album": true, "short": true, "long": true, "vocal": true, "instrumental": true, "main": true, "full": true,
		"single": true, "clean": true, "dirty": true, "explicit": true, "live": true, "acoustic": true, "special": true,
		"original extended": true, "extended original": true, "continuous": true, "mixed": true, "dj": true}
)

// remixers finds names like "Dr. Peacock" in "The Sky On Fire (Dr. Peacock Remix)".
func remixers(title string) []string {
	var out []string
	for _, m := range reRemix.FindAllStringSubmatch(title, -1) {
		name := strings.TrimSpace(m[1])
		if name == "" || notRemixer[strings.ToLower(name)] {
			continue
		}
		if _, err := strconv.Atoi(name); err == nil { // "(2024 Remix)"
			continue
		}
		out = append(out, name)
	}
	return out
}

// mainName: the first name of a shared credit: "Dr. Peacock & Sefa" -> "Dr. Peacock".
func mainName(s string) string {
	s = searchArtist(reBrackets.ReplaceAllString(s, " "))
	if parts := reArtistSplit.Split(s, -1); len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
		return strings.TrimSpace(parts[0])
	}
	return strings.TrimSpace(s)
}

// variousNames: for a "Various" album, the other artists the release may be credited to:
// the track artist and any remixer in the title.
func (q coverQuery) variousNames() []string {
	var out []string
	for _, n := range append([]string{q.Track}, remixers(q.Title)...) {
		if strings.TrimSpace(n) != "" && !isVarious(n) {
			out = append(out, n)
		}
	}
	return out
}

// openCredit: the album artist is "Various" or not known, so the release may be credited to
// the track artist, a remixer in the title, or "Various".
func (q coverQuery) openCredit() bool {
	return isVarious(q.Artist) || strings.TrimSpace(q.Artist) == ""
}

// searchArtists: the artists to put in the search, in order (none = search by album only).
func (q coverQuery) searchArtists() []string {
	if !q.openCredit() {
		return []string{searchArtist(q.Artist)}
	}
	// the track artist and remixers, each as given and as main name:
	// "Dr. Peacock & Sefa" -> "Dr. Peacock & Sefa", then "Dr. Peacock"
	var out []string
	seen := map[string]bool{}
	add := func(n string) {
		if n = strings.TrimSpace(n); n != "" && !isVarious(n) && !seen[normalize(n)] {
			seen[normalize(n)] = true
			out = append(out, n)
		}
	}
	for _, n := range q.variousNames() {
		add(searchArtist(n))
		add(mainName(n))
	}
	return out
}

// accepts: may a result credited to resultArtist be used? albumOnly: the search used only
// the album name. Better no cover than the cover of another artist's album.
func (q coverQuery) accepts(resultArtist string, albumOnly bool) bool {
	if q.openCredit() {
		if isVarious(resultArtist) {
			return true
		}
		for _, n := range q.variousNames() {
			if sameArtist(resultArtist, n) {
				return true
			}
		}
		return false
	}
	return sameArtist(resultArtist, q.Artist) || (albumOnly && isVarious(resultArtist))
}

// songArtist: whose song it is: the track artist, or the album artist when there is none.
func (q coverQuery) songArtist() string {
	if strings.TrimSpace(q.Track) != "" {
		return q.Track
	}
	if !isVarious(q.Artist) {
		return q.Artist
	}
	return ""
}

// songTitle: the song title without "(Original Mix)", "(Dream Version)" and such.
func (q coverQuery) songTitle() string { return searchAlbum(q.Title) }

func (q coverQuery) canSearchSong() bool {
	return strings.TrimSpace(q.songArtist()) != "" && strings.TrimSpace(q.songTitle()) != ""
}

// songArtists: the song artist as given, then its main name ("A & B" -> "A & B", "A").
func (q coverQuery) songArtists() []string {
	a := searchArtist(q.songArtist())
	out := []string{a}
	if m := mainName(q.songArtist()); m != "" && normalize(m) != normalize(a) {
		out = append(out, m)
	}
	return out
}

// songOK: a song result must be by the song artist and have the same title.
func (q coverQuery) songOK(resultArtist, resultTitle string) bool {
	return sameArtist(resultArtist, q.songArtist()) && sameAlbum(resultTitle, q.songTitle())
}

// songSource is a source that can also look up a song when the album isn't found.
type songSource interface {
	findSong(q coverQuery) (string, error)
}

// coverTry is one search: with an artist, or by album name only. loose: a plain-text
// search, like typing in a search box ("Safri Duo Played a live"), which is forgiving
// about dashes, apostrophes and extra words; the strict check still decides what counts.
type coverTry struct {
	artist    string // "" = album only
	album     string // album name, or the song title for a song search
	albumOnly bool
	loose     bool
}

// text is the plain search text for a loose search.
func (t coverTry) text() string {
	return strings.TrimSpace(t.artist + " " + t.album)
}

// plainWords removes characters that search engines treat as commands.
func plainWords(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '\'' {
			return r
		}
		return ' '
	}, s)), " ")
}

// tries lists the album searches in order: per album name (cleaned, then full), first with
// the artist, then by album name only; at the end one loose search.
func (q coverQuery) tries() []coverTry {
	var out []coverTry
	for _, name := range albumNames(q.Album) {
		for _, a := range q.searchArtists() {
			out = append(out, coverTry{artist: a, album: name})
		}
		out = append(out, coverTry{album: name, albumOnly: true})
	}
	loose := coverTry{album: searchAlbum(q.Album), albumOnly: true, loose: true}
	if a := q.searchArtists(); len(a) > 0 {
		loose.artist, loose.albumOnly = a[0], false
	}
	return append(out, loose)
}

// songTries lists the song searches: per song artist, then one loose search.
func (q coverQuery) songTries() []coverTry {
	var out []coverTry
	for _, a := range q.songArtists() {
		out = append(out, coverTry{artist: a, album: q.songTitle()})
	}
	return append(out, coverTry{artist: q.songArtists()[0], album: q.songTitle(), loose: true})
}

type coverEntry struct {
	url  string // "" = no matching cover
	when time.Time
}

// coverFinder looks up covers in the background; the update loop just asks Get().
type coverFinder struct {
	src       coverSource
	cacheFile string

	mu       sync.Mutex
	cache    map[string]coverEntry
	disabled string // set after a fatal error such as a wrong token

	// Only the song playing now is looked up: a new song stops the lookup before it.
	running    string             // song of the lookup running now ("" = none)
	runningGen int                // counts lookups, so an old one can't clear a newer one
	runWhat    string             // for the log
	stop       context.CancelFunc // stops the running lookup
	logged     string             // song whose cached result was logged last
	failed     string             // song whose lookup failed last...
	failedAt   time.Time          // ...and when: it is tried again after retryWait
	retryWait  time.Duration
}

func newCoverFinder(src coverSource, cacheFile string) *coverFinder {
	f := &coverFinder{src: src, cacheFile: cacheFile, cache: map[string]coverEntry{}, retryWait: time.Minute}
	f.loadCache()
	return f
}

// cacheVersion changes when the search gets better, so old "no cover" results are retried.
const cacheVersion = "9"

func (f *coverFinder) prefix() string { return f.src.name() + "/" + cacheVersion + "|" }

func (f *coverFinder) key(q coverQuery) string {
	k := f.prefix() + normalize(q.Artist) + "|" + normalize(q.Album)
	if q.openCredit() {
		for _, n := range q.variousNames() { // other tracks of a compilation may find it
			k += "|" + normalize(mainName(n))
		}
	}
	return k
}

// normalize keeps only letters and digits, lowercased, for loose matching.
func normalize(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func isVarious(artist string) bool {
	switch normalize(artist) {
	case "various", "variousartists", "va":
		return true
	}
	return false
}

// albumCore drops bracketed parts like "(Remastered)" or "[EP]" and a trailing EP/LP,
// then normalizes.
func albumCore(s string) string {
	s = reBrackets.ReplaceAllString(s, " ")
	s = reEPLP.ReplaceAllString(strings.TrimSpace(s), "")
	return normalize(s)
}

var (
	reBrackets = regexp.MustCompile(`\([^)]*\)|\[[^\]]*\]|\{[^}]*\}`)
	reEPLP     = regexp.MustCompile(`(?i)[\s-]+(EP|LP)$`)
)

// searchAlbum is the album name to search for: without bracketed parts and a trailing
// EP/LP ("Rejects LP" -> "Rejects"), which the databases often leave out.
func searchAlbum(album string) string {
	s := reBrackets.ReplaceAllString(album, " ")
	s = strings.Join(strings.Fields(reEPLP.ReplaceAllString(strings.TrimSpace(s), "")), " ")
	if s == "" {
		return strings.TrimSpace(album)
	}
	return s
}

var reFeat = regexp.MustCompile(`(?i)\s*[\(\[]?\s*\b(ft|feat|featuring)\b\.?\s.*$`)

// searchArtist is the artist to search for: without "Ft. Someone" / "feat. Someone".
func searchArtist(artist string) string {
	s := strings.TrimSpace(reFeat.ReplaceAllString(artist, ""))
	if s == "" {
		return strings.TrimSpace(artist)
	}
	return s
}

// albumNames: the cleaned name first, then the full name if that is different.
func albumNames(album string) []string {
	clean := searchAlbum(album)
	if clean == strings.TrimSpace(album) {
		return []string{clean}
	}
	return []string{clean, strings.TrimSpace(album)}
}

// sameAlbum: equal after dropping brackets/EP/LP and normalizing. Strict on purpose:
// "Album Remixes" is a different album than "Album".
func sameAlbum(a, b string) bool {
	a, b = albumCore(a), albumCore(b)
	return a != "" && a == b
}

var reArtistSplit = regexp.MustCompile(`(?i)\s*(?:&|,|/|\+|\band\b|\bx\b|\bvs\.?|\bversus\b)\s*`)

// artistNames: the whole name plus each name in a shared credit ("A & B" -> A&B, A, B),
// without brackets like Discogs' "(2)" and without "ft. Someone".
func artistNames(s string) []string {
	s = searchArtist(reBrackets.ReplaceAllString(s, " "))
	out := []string{normalize(s)}
	for _, part := range reArtistSplit.Split(s, -1) {
		if n := normalize(part); n != "" {
			out = append(out, n)
		}
	}
	return out
}

// reRemixish: extras in brackets that mean a remix package or other version, not the original.
var reRemixish = regexp.MustCompile(`(?i)\b(remix(es)?|rmx|mixes|mix|edits?|rework|bootleg|vip|live|karaoke|instrumental|tribute|cover|acoustic|unplugged|re-?recorded)\b`)

// titleRank: how well a found title fits the wanted one. -1 = no match;
// 0 = exactly the same title; 1 = same apart from brackets/EP/LP, without remix-type
// extras; 2 = same apart from remix-type extras like "(Remixes)" or "(Live)".
// Lower is better, so the original release wins over remix packages.
func titleRank(found, wanted string) int {
	if !sameAlbum(found, wanted) {
		return -1
	}
	if normalize(found) == normalize(wanted) {
		return 0
	}
	// only the bracket parts count: "Played a live" itself is not a live version
	wantedExtras := strings.Join(reBrackets.FindAllString(wanted, -1), " ")
	for _, b := range reBrackets.FindAllString(found, -1) {
		if reRemixish.MatchString(b) && !reRemixish.MatchString(wantedExtras) {
			return 2
		}
	}
	return 1
}

// bestPick collects candidates and keeps the best-ranked one (first one wins a tie).
type bestPick struct {
	url  string
	rank int
}

func (b *bestPick) offer(rank int, urls ...string) {
	if rank < 0 || (b.url != "" && rank >= b.rank) {
		return
	}
	for _, u := range urls {
		if usableImage(u) && !strings.Contains(u, "/cover//") { // Deezer: "/cover//" = no cover
			b.url, b.rank = u, rank
			return
		}
	}
}

// sameArtist: the names are equal, or share one exact name in a shared credit.
// Strict on purpose: "Other Hallucinator Tribute" is not "Hallucinator".
func sameArtist(a, b string) bool {
	an, bn := artistNames(a), artistNames(b)
	if an[0] == "" || bn[0] == "" {
		return false
	}
	for _, x := range an {
		for _, y := range bn {
			if x != "" && x == y {
				return true
			}
		}
	}
	return false
}

// songKey: the cache key for the song fallback.
func (f *coverFinder) songKey(q coverQuery) string {
	return f.prefix() + "song|" + normalize(mainName(q.songArtist())) + "|" + normalize(q.songTitle())
}

// fresh: a cached result that is still recent enough. Caller holds f.mu.
func (f *coverFinder) fresh(key string) (coverEntry, bool) {
	e, ok := f.cache[key]
	if !ok {
		return e, false
	}
	ttl := coverFoundTTL
	if e.url == "" {
		ttl = coverNotFoundTTL
	}
	return e, time.Since(e.when) < ttl
}

// Get returns the cover URL if known (ready=true). If not known yet, it starts a
// background lookup and returns ready=false; ask again on the next round.
// First the album; if no source has the album, the song itself.
func (f *coverFinder) Get(q coverQuery) (string, bool) {
	hasAlbum := strings.TrimSpace(q.Album) != ""
	hasSong := q.canSearchSong()
	if !hasAlbum && !hasSong {
		return "", true
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.disabled != "" {
		return "", true
	}
	song := f.key(q) + "\x00" + f.songKey(q)
	if hasAlbum {
		e, ok := f.fresh(f.key(q))
		if !ok {
			f.start(song, q, false, "album "+f.describe(q))
			return "", false
		}
		if e.url != "" || !hasSong {
			f.logCached(song, "album "+f.describe(q), e)
			return e.url, true
		}
	}
	e, ok := f.fresh(f.songKey(q))
	if !ok {
		f.start(song, q, true, f.songWhat(q))
		return "", false
	}
	f.logCached(song, f.songWhat(q), e)
	return e.url, true
}

func (f *coverFinder) songWhat(q coverQuery) string {
	return "song " + q.songArtist() + " - " + q.Title
}

// start begins a lookup for this song, and stops the one for an earlier song.
// Caller holds f.mu.
func (f *coverFinder) start(song string, q coverQuery, songOnly bool, what string) {
	if f.running == song {
		return // already looking
	}
	if f.failed == song && time.Since(f.failedAt) < f.retryWait {
		return // failed a moment ago: wait a bit before asking again
	}
	if f.stop != nil {
		f.stop()
		log.Printf("Stopped the cover lookup for the %s (another song started)", f.runWhat)
	}
	ctx, stop := context.WithCancel(context.Background())
	q.ctx = ctx
	f.runningGen++
	f.running, f.runWhat, f.stop, f.logged = song, what, stop, song
	log.Printf("Looking up cover for the %s", what)
	go f.lookup(f.runningGen, song, q, songOnly)
}

// logCached logs a result from the cache once per song. Caller holds f.mu.
func (f *coverFinder) logCached(song, what string, e coverEntry) {
	if f.logged == song {
		return
	}
	f.logged = song
	if e.url != "" {
		log.Printf("Cover from the cache for the %s: %s", what, e.url)
		return
	}
	days := int((coverNotFoundTTL-time.Since(e.when)).Hours()/24) + 1
	log.Printf("No cover for the %s (from the cache: none found earlier, searching again in %d day(s))", what, days)
}

// finish clears the running lookup, unless a newer one took its place.
func (f *coverFinder) finish(gen int, song string, ok bool) {
	if f.runningGen != gen {
		return
	}
	f.stop()
	f.running, f.stop = "", nil
	if !ok {
		f.failed, f.failedAt = song, time.Now()
	}
}

func (f *coverFinder) describe(q coverQuery) string {
	artist := q.Artist
	if artist == "" {
		artist = "(no album artist)"
	}
	if q.openCredit() {
		if n := q.variousNames(); len(n) > 0 {
			artist += " (also tried " + strings.Join(n, ", ") + ")"
		}
	}
	return artist + " - " + q.Album
}

// lookup runs in the background. song=false: the album, then (if nothing found) the song.
func (f *coverFinder) lookup(gen int, song string, q coverQuery, songOnly bool) {
	stopped := func() bool { return q.context().Err() != nil }
	if !songOnly {
		u, err := f.src.find(q)
		f.mu.Lock()
		if stopped() {
			f.mu.Unlock()
			return
		}
		ok := f.record(f.key(q), u, err, "album "+f.describe(q))
		if !ok || u != "" || !q.canSearchSong() {
			f.finish(gen, song, ok)
			f.mu.Unlock()
			return
		}
		// no album cover: go on with the song, unless that is known already
		if _, known := f.fresh(f.songKey(q)); known {
			f.finish(gen, song, true)
			f.mu.Unlock()
			return
		}
		f.runWhat = f.songWhat(q)
		f.mu.Unlock()
	}
	u, err := "", error(nil)
	if ss, ok := f.src.(songSource); ok {
		u, err = ss.findSong(q)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if stopped() {
		return
	}
	f.finish(gen, song, f.record(f.songKey(q), u, err, f.songWhat(q)))
}

// record stores a result and logs it. Returns false if there was an error (nothing stored).
// Caller holds f.mu.
func (f *coverFinder) record(key, u string, err error, what string) bool {
	var errAuth *authError
	switch {
	case errors.As(err, &errAuth):
		f.disabled = err.Error()
		log.Println("Covers switched off:", err)
		return false
	case err != nil:
		log.Printf("Cover lookup failed for %s: %v (will retry later)", what, err)
		return false
	}
	f.cache[key] = coverEntry{url: u, when: time.Now()}
	if u == "" {
		log.Printf("No matching cover on %s for the %s", f.src.name(), what)
	} else {
		log.Printf("Cover found on %s for the %s: %s", f.src.name(), what, u)
	}
	f.saveCacheLocked()
	return true
}

// errBusy: the service asks to slow down (HTTP 429/503).
var errBusy = errors.New("rate limit reached")

type authError struct{ msg string }

func (e *authError) Error() string { return e.msg }

func getJSON(ctx context.Context, client *http.Client, u string, headers map[string]string, out interface{}) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		return &authError{"the cover service refused access (" + resp.Status + ")"}
	case resp.StatusCode == 429 || resp.StatusCode == 503:
		return errBusy
	case resp.StatusCode != 200:
		return fmt.Errorf("answered %s", resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// imageScheme is the only link type Discord gets (tests may change it).
var imageScheme = "https://"

func usableImage(u string) bool {
	return strings.HasPrefix(u, imageScheme) && !strings.Contains(u, "spacer.gif") && len(u) <= maxImageURLLen
}

// ---------- Discogs ----------

type discogsSource struct {
	token   string
	baseURL string
	client  *http.Client
}

func newDiscogsSource(token string) *discogsSource {
	return &discogsSource{token: strings.TrimSpace(token), baseURL: "https://api.discogs.com",
		client: &http.Client{Timeout: 15 * time.Second}}
}

func (d *discogsSource) name() string { return "discogs" }

type discogsResult struct {
	Title      string `json:"title"`
	CoverImage string `json:"cover_image"`
	Thumb      string `json:"thumb"`
}

// find tries artist + album first, then album alone (only accepted for compilations).
func (d *discogsSource) find(q coverQuery) (string, error) {
	for _, t := range q.tries() {
		for _, kind := range discogsKinds {
			results, err := d.search(q.context(), discogsValues(t, kind))
			if err != nil {
				return "", err
			}
			if u := pickDiscogs(results, q, t.albumOnly); u != "" {
				return u, nil
			}
		}
	}
	return "", nil
}

// search asks Discogs and turns its answers into errors the finder understands.
func (d *discogsSource) search(ctx context.Context, v url.Values) ([]discogsResult, error) {
	var body struct {
		Results []discogsResult `json:"results"`
	}
	err := getJSON(ctx, d.client, d.baseURL+"/database/search?"+v.Encode(),
		map[string]string{"Authorization": "Discogs token=" + d.token}, &body)
	var errAuth *authError
	if errors.As(err, &errAuth) {
		return nil, &authError{"Discogs did not accept the token (check discogs_token in settings.ini)"}
	}
	if err != nil {
		return nil, fmt.Errorf("Discogs %v", err)
	}
	return body.Results, nil
}

// discogsKinds: masters first (they show the main cover of all versions), then single releases.
var discogsKinds = []string{"master", "release"}

// discogsValues: field search (artist + release_title), or a plain search for loose tries.
func discogsValues(t coverTry, kind string) url.Values {
	v := url.Values{"type": {kind}, "per_page": {"15"}}
	if t.loose {
		v.Set("q", t.text())
		return v
	}
	v.Set("release_title", t.album)
	if t.artist != "" {
		v.Set("artist", t.artist)
	}
	return v
}

// pickDiscogs takes the first result where the album matches and the artist is accepted.
func pickDiscogs(results []discogsResult, q coverQuery, albumOnly bool) string {
	var best bestPick
	for _, r := range results {
		rArtist, rTitle := splitDiscogsTitle(r.Title)
		if q.accepts(rArtist, albumOnly) {
			best.offer(titleRank(rTitle, q.Album), r.CoverImage, r.Thumb)
		}
	}
	return best.url
}

// splitDiscogsTitle: Discogs titles look like "Artist - Release Title".
func splitDiscogsTitle(t string) (artist, title string) {
	if i := strings.Index(t, " - "); i >= 0 {
		return t[:i], t[i+3:]
	}
	return "", t
}

// ---------- MusicBrainz + Cover Art Archive ----------

type musicbrainzSource struct {
	baseURL string // https://musicbrainz.org
	caaURL  string // https://coverartarchive.org
	client  *http.Client
	minGap  time.Duration // MusicBrainz allows 1 request per second
	retry   time.Duration // wait before trying again when MusicBrainz is busy (then twice as long)

	mu   sync.Mutex
	last time.Time
}

func newMusicBrainzSource() *musicbrainzSource {
	return &musicbrainzSource{baseURL: "https://musicbrainz.org", caaURL: "https://coverartarchive.org",
		client: &http.Client{Timeout: 20 * time.Second}, minGap: 1100 * time.Millisecond, retry: 2 * time.Second}
}

func (m *musicbrainzSource) name() string { return "musicbrainz" }

func (m *musicbrainzSource) wait(ctx context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d := m.minGap - time.Since(m.last); d > 0 {
		if err := sleepCtx(ctx, d); err != nil {
			return err
		}
	}
	m.last = time.Now()
	return nil
}

// luceneQuote makes a quoted search phrase safe.
func luceneQuote(s string) string {
	s = strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
	return `"` + s + `"`
}

type mbReleaseGroup struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	ArtistCredit []struct {
		Name       string `json:"name"`
		JoinPhrase string `json:"joinphrase"`
	} `json:"artist-credit"`
}

func (g mbReleaseGroup) artist() string {
	var b strings.Builder
	for _, c := range g.ArtistCredit {
		b.WriteString(c.Name + c.JoinPhrase)
	}
	return b.String()
}

// get asks MusicBrainz, keeping to its speed limit. When it is busy (often because two
// PCs on the same internet connection ask at once) it waits 2 s, then 4 s, and tries again.
func (m *musicbrainzSource) get(ctx context.Context, u string, out interface{}) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := sleepCtx(ctx, m.retry<<(attempt-1)); err != nil {
				return err
			}
		}
		if err := m.wait(ctx); err != nil {
			return err
		}
		if err = getJSON(ctx, m.client, u, nil, out); !errors.Is(err, errBusy) {
			return err
		}
	}
	return err
}

// mbQuery: exact phrases for normal tries, plain words for loose ones.
func mbQuery(t coverTry) string {
	if t.loose {
		return plainWords(t.text())
	}
	query := "releasegroup:" + luceneQuote(t.album)
	if t.artist != "" {
		query += " AND artist:" + luceneQuote(t.artist)
	}
	return query
}

func (m *musicbrainzSource) find(q coverQuery) (string, error) {
	for _, t := range q.tries() {
		query := mbQuery(t)
		var body struct {
			ReleaseGroups []mbReleaseGroup `json:"release-groups"`
		}
		v := url.Values{"query": {query}, "fmt": {"json"}, "limit": {"10"}}
		if err := m.get(q.context(), m.baseURL+"/ws/2/release-group/?"+v.Encode(), &body); err != nil {
			return "", fmt.Errorf("MusicBrainz %v", err)
		}
		var groups []mbReleaseGroup
		for _, g := range body.ReleaseGroups {
			if q.accepts(g.artist(), t.albumOnly) {
				groups = append(groups, g)
			}
		}
		if u, err := m.bestCover(q.context(), groups, q.Album); err != nil || u != "" {
			return u, err
		}
	}
	return "", nil
}

// bestCover asks covers for the matching release groups, best-ranked title first.
func (m *musicbrainzSource) bestCover(ctx context.Context, groups []mbReleaseGroup, wanted string) (string, error) {
	type cand struct {
		id   string
		rank int
	}
	var cands []cand
	for _, g := range groups {
		if r := titleRank(g.Title, wanted); r >= 0 {
			cands = append(cands, cand{g.ID, r})
		}
	}
	sort.SliceStable(cands, func(a, b int) bool { return cands[a].rank < cands[b].rank })
	for _, c := range cands {
		if u, err := m.coverFor(ctx, c.id); err != nil || u != "" {
			return u, err
		}
	}
	return "", nil
}

// coverFor asks the Cover Art Archive for the front cover of a release group.
// The 500 px version can be missing while thumbnails are being made, so it falls back
// to the original image. Returns a link that Discord can load directly.
func (m *musicbrainzSource) coverFor(ctx context.Context, groupID string) (string, error) {
	for _, size := range []string{"front-500", "front"} {
		start := m.caaURL + "/release-group/" + groupID + "/" + size
		var chain []*url.URL
		client := *m.client
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) > 10 {
				return errors.New("too many redirects")
			}
			chain = append(chain, req.URL)
			return nil
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", start, nil)
		req.Header.Set("User-Agent", userAgent())
		resp, err := client.Do(req)
		if err != nil {
			return "", fmt.Errorf("Cover Art Archive %v", err)
		}
		resp.Body.Close()
		if resp.StatusCode == 404 {
			continue
		}
		if resp.StatusCode != 200 {
			return "", fmt.Errorf("Cover Art Archive answered %s", resp.Status)
		}
		u := stableImageURL(start, chain)
		if usableImage(u) {
			return u, nil
		}
	}
	return "", nil
}

// stableImageURL picks the archive.org/download link from the redirect chain: it keeps
// working, unlike the storage-server link at the end of the chain.
func stableImageURL(start string, chain []*url.URL) string {
	best := ""
	for _, u := range chain {
		if u.Host == "archive.org" && strings.HasPrefix(u.Path, "/download/") {
			best = u.String()
		}
	}
	if best != "" {
		return best
	}
	if len(chain) > 0 {
		return chain[len(chain)-1].String()
	}
	return start
}

// ---------- cache file ----------

// One line per album: key <TAB> unix time <TAB> url (empty url = not found).
// Lines from other sources or older versions are dropped on load.
func (f *coverFinder) loadCache() {
	if f.cacheFile == "" {
		return
	}
	file, err := os.Open(f.cacheFile)
	if err != nil {
		return
	}
	defer file.Close()
	prefix := f.prefix()
	sc := bufio.NewScanner(file)
	for sc.Scan() {
		parts := strings.SplitN(strings.TrimRight(sc.Text(), "\r"), "\t", 3)
		if len(parts) != 3 || !strings.HasPrefix(parts[0], prefix) {
			continue
		}
		ts, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			continue
		}
		f.cache[parts[0]] = coverEntry{url: parts[2], when: time.Unix(ts, 0)}
	}
}

func (f *coverFinder) saveCacheLocked() {
	if f.cacheFile == "" {
		return
	}
	var b strings.Builder
	b.WriteString("# " + appName + " cover cache. Safe to delete: covers are then looked up again.\r\n")
	for k, e := range f.cache {
		fmt.Fprintf(&b, "%s\t%d\t%s\r\n", k, e.when.Unix(), e.url)
	}
	tmp := f.cacheFile + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0644); err == nil {
		os.Rename(tmp, f.cacheFile)
	}
}

// ---------- both: Discogs first, then MusicBrainz ----------

type multiSource struct {
	sources []coverSource
	mu      sync.Mutex
	dead    map[string]bool // sources that refused access (e.g. wrong token)
}

func newMultiSource(sources ...coverSource) *multiSource {
	return &multiSource{sources: sources, dead: map[string]bool{}}
}

func (m *multiSource) name() string {
	var n []string
	for _, s := range m.sources {
		n = append(n, s.name())
	}
	return strings.Join(n, "+")
}

// find asks each source in turn. A source that refuses access is skipped from then on.
// If nothing was found but a source had a temporary error, the error is returned so the
// album is tried again later instead of being remembered as "no cover".
func (m *multiSource) find(q coverQuery) (string, error) {
	return m.each(q.context(), func(s coverSource) (string, error) { return s.find(q) })
}

// findSong: the song in each source in turn (only sources that can search songs).
func (m *multiSource) findSong(q coverQuery) (string, error) {
	return m.each(q.context(), func(s coverSource) (string, error) {
		if ss, ok := s.(songSource); ok {
			return ss.findSong(q)
		}
		return "", nil
	})
}

// each asks each source in turn. A source that refuses access is skipped from then on.
// If nothing was found but a source had a temporary error, the error is returned so it
// is tried again later instead of being remembered as "no cover".
func (m *multiSource) each(ctx context.Context, ask func(coverSource) (string, error)) (string, error) {
	var lastErr error
	alive := 0
	for _, s := range m.sources {
		if err := ctx.Err(); err != nil {
			return "", err // another song started
		}
		m.mu.Lock()
		dead := m.dead[s.name()]
		m.mu.Unlock()
		if dead {
			continue
		}
		alive++
		u, err := ask(s)
		var errAuth *authError
		switch {
		case errors.As(err, &errAuth):
			m.mu.Lock()
			m.dead[s.name()] = true
			m.mu.Unlock()
			log.Printf("Skipping %s from now on: %v", s.name(), err)
			alive--
		case err != nil:
			lastErr = err
		case u != "":
			return u, nil
		}
	}
	if alive == 0 {
		return "", &authError{"no cover source accepted the request"}
	}
	return "", lastErr
}

// ---------- Deezer (public search, no key) ----------

type deezerSource struct {
	baseURL string // https://api.deezer.com
	client  *http.Client
}

func newDeezerSource() *deezerSource {
	return &deezerSource{baseURL: "https://api.deezer.com", client: &http.Client{Timeout: 15 * time.Second}}
}

func (d *deezerSource) name() string { return "deezer" }

type deezerAlbum struct {
	Title    string `json:"title"`
	CoverXL  string `json:"cover_xl"`
	CoverBig string `json:"cover_big"`
	Artist   struct {
		Name string `json:"name"`
	} `json:"artist"`
}

// deezerSearch: field search ("artist:… album:…" or "track:…"), or plain words for loose tries.
func deezerSearch(t coverTry, field string) string {
	if t.loose {
		return plainWords(t.text())
	}
	search := field + ":" + luceneQuote(t.album)
	if t.artist != "" {
		search = "artist:" + luceneQuote(t.artist) + " " + search
	}
	return search
}

func (d *deezerSource) find(q coverQuery) (string, error) {
	for _, t := range q.tries() {
		search := deezerSearch(t, "album")
		var body struct {
			Data  []deezerAlbum `json:"data"`
			Error *struct {
				Message string `json:"message"`
				Code    int    `json:"code"`
			} `json:"error"`
		}
		v := url.Values{"q": {search}, "limit": {"10"}}
		if err := getJSON(q.context(), d.client, d.baseURL+"/search/album?"+v.Encode(), nil, &body); err != nil {
			return "", fmt.Errorf("Deezer %v", err)
		}
		if body.Error != nil {
			return "", fmt.Errorf("Deezer: %s", body.Error.Message) // e.g. too many requests: try later
		}
		var best bestPick
		for _, a := range body.Data {
			if q.accepts(a.Artist.Name, t.albumOnly) {
				best.offer(titleRank(a.Title, q.Album), a.CoverXL, a.CoverBig)
			}
		}
		if best.url != "" {
			return best.url, nil
		}
	}
	return "", nil
}

// ---------- Apple / iTunes (public search, no key, ~20 searches a minute) ----------

type itunesSource struct {
	baseURL string // https://itunes.apple.com
	client  *http.Client
	minGap  time.Duration

	mu   sync.Mutex
	last time.Time
}

func newItunesSource() *itunesSource {
	return &itunesSource{baseURL: "https://itunes.apple.com", client: &http.Client{Timeout: 15 * time.Second},
		minGap: 3100 * time.Millisecond}
}

func (s *itunesSource) name() string { return "itunes" }

func (s *itunesSource) wait(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d := s.minGap - time.Since(s.last); d > 0 {
		if err := sleepCtx(ctx, d); err != nil {
			return err
		}
	}
	s.last = time.Now()
	return nil
}

var reItunesArt = regexp.MustCompile(`/\d+x\d+(bb)?\.(jpg|png|webp)$`)

// itunesTerm: iTunes only has plain-text search; the loose try leaves out punctuation.
func itunesTerm(t coverTry) string {
	if t.loose {
		return plainWords(t.text())
	}
	return t.text()
}

func (s *itunesSource) find(q coverQuery) (string, error) {
	for _, t := range q.tries() {
		term := itunesTerm(t)
		if t.loose && term == strings.TrimSpace(t.artist+" "+t.album) {
			continue // the same search as before: no need to ask again
		}
		if err := s.wait(q.context()); err != nil {
			return "", err
		}
		var body struct {
			Results []struct {
				CollectionName string `json:"collectionName"`
				ArtistName     string `json:"artistName"`
				Artwork100     string `json:"artworkUrl100"`
			} `json:"results"`
		}
		v := url.Values{"term": {term}, "entity": {"album"}, "media": {"music"}, "limit": {"10"}}
		if err := getJSON(q.context(), s.client, s.baseURL+"/search?"+v.Encode(), nil, &body); err != nil {
			var errAuth *authError
			if errors.As(err, &errAuth) { // Apple answers 403 when searching too fast: not a fatal error
				return "", fmt.Errorf("iTunes is busy, try later")
			}
			return "", fmt.Errorf("iTunes %v", err)
		}
		var best bestPick
		for _, r := range body.Results {
			if q.accepts(r.ArtistName, t.albumOnly) {
				// the search gives a 100x100 picture; the same link gives 600x600
				best.offer(titleRank(r.CollectionName, q.Album), reItunesArt.ReplaceAllString(r.Artwork100, "/600x600bb.$2"))
			}
		}
		if best.url != "" {
			return best.url, nil
		}
	}
	return "", nil
}

// parseCoverSources reads "discogs, musicbrainz, deezer, itunes" (any order; "all" = all four
// in that order; the older "both" = discogs, musicbrainz). Returns the names in order, and any
// unknown words.
func parseCoverSources(v string) (names []string, unknown []string) {
	seen := map[string]bool{}
	add := func(n string) {
		if !seen[n] {
			seen[n] = true
			names = append(names, n)
		}
	}
	for _, part := range strings.FieldsFunc(strings.ToLower(v), func(r rune) bool { return r == ',' || r == ' ' || r == ';' }) {
		switch part {
		case "off":
		case "all":
			for _, n := range []string{"discogs", "musicbrainz", "deezer", "itunes"} {
				add(n)
			}
		case "both":
			add("discogs")
			add("musicbrainz")
		case "discogs", "musicbrainz", "deezer", "itunes":
			add(part)
		default:
			unknown = append(unknown, part)
		}
	}
	return names, unknown
}

// ---------- song lookups (used when the album isn't found) ----------

// Discogs: a release named after the song, usually the single.
func (d *discogsSource) findSong(q coverQuery) (string, error) {
	for _, t := range q.songTries() {
		for _, kind := range discogsKinds {
			results, err := d.search(q.context(), discogsValues(t, kind))
			if err != nil {
				return "", err
			}
			var best bestPick
			for _, r := range results {
				rArtist, rTitle := splitDiscogsTitle(r.Title)
				if q.songOK(rArtist, rTitle) {
					best.offer(titleRank(rTitle, q.Title), r.CoverImage, r.Thumb)
				}
			}
			if best.url != "" {
				return best.url, nil
			}
		}
	}
	return "", nil
}

// MusicBrainz: a release group named after the song, usually the single.
func (m *musicbrainzSource) findSong(q coverQuery) (string, error) {
	for _, t := range q.songTries() {
		query := mbQuery(t)
		var body struct {
			ReleaseGroups []mbReleaseGroup `json:"release-groups"`
		}
		v := url.Values{"query": {query}, "fmt": {"json"}, "limit": {"10"}}
		if err := m.get(q.context(), m.baseURL+"/ws/2/release-group/?"+v.Encode(), &body); err != nil {
			return "", fmt.Errorf("MusicBrainz %v", err)
		}
		var groups []mbReleaseGroup
		for _, g := range body.ReleaseGroups {
			if q.songOK(g.artist(), g.Title) {
				groups = append(groups, g)
			}
		}
		if u, err := m.bestCover(q.context(), groups, q.Title); err != nil || u != "" {
			return u, err
		}
	}
	return "", nil
}

// Deezer: the song itself; the cover of the release it is on.
func (d *deezerSource) findSong(q coverQuery) (string, error) {
	for _, t := range q.songTries() {
		var body struct {
			Data []struct {
				Title  string `json:"title"`
				Artist struct {
					Name string `json:"name"`
				} `json:"artist"`
				Album struct {
					CoverXL  string `json:"cover_xl"`
					CoverBig string `json:"cover_big"`
				} `json:"album"`
			} `json:"data"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		v := url.Values{"q": {deezerSearch(t, "track")}, "limit": {"10"}}
		if err := getJSON(q.context(), d.client, d.baseURL+"/search/track?"+v.Encode(), nil, &body); err != nil {
			return "", fmt.Errorf("Deezer %v", err)
		}
		if body.Error != nil {
			return "", fmt.Errorf("Deezer: %s", body.Error.Message)
		}
		var best bestPick
		for _, t := range body.Data {
			if q.songOK(t.Artist.Name, t.Title) {
				best.offer(titleRank(t.Title, q.Title), t.Album.CoverXL, t.Album.CoverBig)
			}
		}
		if best.url != "" {
			return best.url, nil
		}
	}
	return "", nil
}

// iTunes: the song itself; the cover of the release it is on.
func (s *itunesSource) findSong(q coverQuery) (string, error) {
	for _, t := range q.songTries() {
		term := itunesTerm(t)
		if t.loose && term == t.text() {
			continue // the same search as before: no need to ask again
		}
		if err := s.wait(q.context()); err != nil {
			return "", err
		}
		var body struct {
			Results []struct {
				TrackName  string `json:"trackName"`
				ArtistName string `json:"artistName"`
				Artwork100 string `json:"artworkUrl100"`
			} `json:"results"`
		}
		v := url.Values{"term": {term}, "entity": {"song"}, "media": {"music"}, "limit": {"10"}}
		if err := getJSON(q.context(), s.client, s.baseURL+"/search?"+v.Encode(), nil, &body); err != nil {
			var errAuth *authError
			if errors.As(err, &errAuth) {
				return "", fmt.Errorf("iTunes is busy, try later")
			}
			return "", fmt.Errorf("iTunes %v", err)
		}
		var best bestPick
		for _, r := range body.Results {
			if q.songOK(r.ArtistName, r.TrackName) {
				best.offer(titleRank(r.TrackName, q.Title), reItunesArt.ReplaceAllString(r.Artwork100, "/600x600bb.$2"))
			}
		}
		if best.url != "" {
			return best.url, nil
		}
	}
	return "", nil
}
