package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const fakeCover = "https://i.discogs.com/abc/rs:fit/g:sm/q:90/h:600/w:600/R-1234.jpeg"

func fakeDiscogs(t *testing.T, calls *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Discogs token=good" {
			w.WriteHeader(401)
			return
		}
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "WinFooPresence/") {
			t.Errorf("missing User-Agent")
		}
		q := r.URL.Query()
		*calls = append(*calls, q.Get("artist")+"|"+q.Get("release_title"))
		switch {
		case q.Get("release_title") == "Entangled Everything" && q.Get("artist") == "Globular":
			fmt.Fprintf(w, `{"results":[
				{"title":"Globular - Entangled Everything Remixes","cover_image":"https://i.discogs.com/remixes.jpg"},
				{"title":"Globular (2) - Entangled Everything","cover_image":%q}]}`, fakeCover)
		case q.Get("release_title") == "Psy Compilation" && q.Get("artist") == "":
			fmt.Fprint(w, `{"results":[
				{"title":"Someone Else - Psy Compilation","cover_image":"https://i.discogs.com/wrong-artist.jpg"},
				{"title":"Various - Psy Compilation","cover_image":"https://st.discogs.com/images/spacer.gif","thumb":"https://i.discogs.com/thumb.jpg"}]}`)
		case q.Get("release_title") == "Rejects" && q.Get("artist") == "Hallucinator":
			fmt.Fprint(w, `{"results":[{"title":"Hallucinator - Rejects","cover_image":"https://i.discogs.com/rejects.jpg"}]}`)
		case q.Get("release_title") == "Lonely Album" && q.Get("artist") == "":
			// album-only search finds the same name by another artist: must NOT be used
			fmt.Fprint(w, `{"results":[{"title":"Other Band - Lonely Album","cover_image":"https://i.discogs.com/other.jpg"}]}`)
		default:
			fmt.Fprint(w, `{"results":[]}`)
		}
	}))
}

func waitCover(t *testing.T, f *coverFinder, artist, album string) string {
	return waitCoverQ(t, f, coverQuery{Artist: artist, Album: album})
}

func waitCoverQ(t *testing.T, f *coverFinder, q coverQuery) string {
	artist, album := q.Artist, q.Album
	_ = artist
	for i := 0; i < 300; i++ {
		if u, ok := f.Get(q); ok {
			return u
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("lookup for %q never finished", album)
	return ""
}

func TestDiscogsLookup(t *testing.T) {
	var calls []string
	srv := fakeDiscogs(t, &calls)
	defer srv.Close()
	cache := filepath.Join(t.TempDir(), "cache.txt")
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(src, cache)

	if u := waitCover(t, f, "Globular", "Entangled Everything"); u != fakeCover {
		t.Fatalf("got %q (should skip the Remixes release)", u)
	}
	if u := waitCover(t, f, "Various Artists", "Psy Compilation"); u != "https://i.discogs.com/thumb.jpg" {
		t.Fatalf("compilation: %q", u)
	}
	if u := waitCover(t, f, "My Band", "Lonely Album"); u != "" {
		t.Fatalf("other artist's album accepted: %q", u)
	}
	// "Rejects LP" by "Hallucinator Ft. Julia Marks" is searched as "Rejects" by "Hallucinator"
	if u := waitCover(t, f, "Hallucinator Ft. Julia Marks", "Rejects LP"); u != "https://i.discogs.com/rejects.jpg" {
		t.Fatalf("LP / ft.: %q (calls %v)", u, calls)
	}
	n := len(calls)
	waitCover(t, f, "Globular", "Entangled Everything")
	waitCover(t, f, "My Band", "Lonely Album")
	if len(calls) != n {
		t.Fatalf("cache not used: %v", calls)
	}
	if u, ok := f.Get(coverQuery{Artist: "Globular", Album: ""}); !ok || u != "" {
		t.Fatal("empty album should not look up")
	}
	// read back from the cache file
	f2 := newCoverFinder(src, cache)
	if u, ok := f2.Get(coverQuery{Artist: "globular", Album: "ENTANGLED everything!"}); !ok || u != fakeCover {
		t.Fatalf("cache file: %q %v", u, ok)
	}
	// another source does not see these entries
	f3 := newCoverFinder(newMusicBrainzSource(), cache)
	if len(f3.cache) != 0 {
		t.Fatalf("musicbrainz loaded discogs entries: %v", f3.cache)
	}
}

func TestDiscogsBadToken(t *testing.T) {
	var calls []string
	srv := fakeDiscogs(t, &calls)
	defer srv.Close()
	src := newDiscogsSource("wrong")
	src.baseURL = srv.URL
	f := newCoverFinder(src, "")
	if u := waitCover(t, f, "Globular", "Entangled Everything"); u != "" {
		t.Fatalf("got %q", u)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.disabled, "token") {
		t.Fatalf("bad token should switch covers off, got %q", f.disabled)
	}
}

func TestMatching(t *testing.T) {
	yes := [][2]string{{"Entangled Everything", "Entangled Everything"}, {"Album (Remastered)", "Album"},
		{"ALBUM!", "album"}, {"Sunrise EP", "Sunrise"}, {"Sunrise [2023 Edition]", "Sunrise - EP"}}
	no := [][2]string{{"Entangled Everything Remixes", "Entangled Everything"}, {"Entangled Everything Remixes Vol 2", "Entangled Everything"},
		{"Other", "Album"}, {"", "x"}, {"(Remastered)", "Remastered"}}
	for _, p := range yes {
		if !sameAlbum(p[0], p[1]) {
			t.Errorf("should match: %q %q", p[0], p[1])
		}
	}
	for _, p := range no {
		if sameAlbum(p[0], p[1]) {
			t.Errorf("should not match: %q %q", p[0], p[1])
		}
	}
	for _, p := range [][2]string{{"Globular (2)", "Globular"}, {"Hallucinator Ft. Julia Marks", "Hallucinator"},
		{"Hallucinator & Someone", "Hallucinator"}, {"A, B", "B"}, {"Astrix vs. Ace Ventura", "Ace Ventura"}, {"GLOBULAR", "globular"}} {
		if !sameArtist(p[0], p[1]) {
			t.Errorf("should match: %q %q", p[0], p[1])
		}
	}
	for _, p := range [][2]string{{"Other Band", "My Band"}, {"Other Hallucinator Tribute", "Hallucinator"},
		{"Hallucinators", "Hallucinator"}, {"", "x"}} {
		if sameArtist(p[0], p[1]) {
			t.Errorf("should not match: %q %q", p[0], p[1])
		}
	}
	if !isVarious("Various Artists") || !isVarious("VA") || isVarious("Vaporwave") {
		t.Error("various")
	}
	long := "https://i.discogs.com/" + strings.Repeat("x", 300)
	r := []discogsResult{{Title: "A - My Album", CoverImage: long, Thumb: "https://i.discogs.com/short.jpg"}}
	if got := pickDiscogs(r, coverQuery{Artist: "A", Album: "My Album"}, false); got != "https://i.discogs.com/short.jpg" {
		t.Fatalf("long link: %q", got)
	}
}

func fakeMusicBrainz(t *testing.T, calls *[]string) *httptest.Server {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("User-Agent"), "WinFooPresence/") || !strings.Contains(r.Header.Get("User-Agent"), "(") {
			t.Errorf("User-Agent needs app name and contact: %q", r.Header.Get("User-Agent"))
		}
		switch {
		case r.URL.Path == "/ws/2/release-group/":
			q := r.URL.Query().Get("query")
			*calls = append(*calls, q)
			if r.URL.Query().Get("fmt") != "json" {
				t.Errorf("fmt=json missing")
			}
			switch q {
			case `releasegroup:"Entangled Everything" AND artist:"Globular"`:
				fmt.Fprint(w, `{"release-groups":[
					{"id":"rg-remix","title":"Entangled Everything Remixes","artist-credit":[{"name":"Globular"}]},
					{"id":"rg-nocover","title":"Entangled Everything","artist-credit":[{"name":"Globular"}]},
					{"id":"rg-good","title":"Entangled Everything","artist-credit":[{"name":"Globular"}]}]}`)
			case `releasegroup:"Say \"Hi\""`:
				fmt.Fprint(w, `{"release-groups":[{"id":"rg-va","title":"Say \"Hi\"","artist-credit":[{"name":"Various Artists"}]}]}`)
			default:
				fmt.Fprint(w, `{"release-groups":[]}`)
			}
		case r.URL.Path == "/release-group/rg-good/front-500":
			// thumbnail missing (backlog) -> 404, original exists
			w.WriteHeader(404)
		case r.URL.Path == "/release-group/rg-good/front":
			http.Redirect(w, r, srv.URL+"/download/mbid-good/mbid-good-1.jpg", http.StatusTemporaryRedirect)
		case r.URL.Path == "/release-group/rg-va/front-500":
			http.Redirect(w, r, srv.URL+"/download/mbid-va/mbid-va-1_thumb500.jpg", http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/download/"):
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write([]byte{0xff, 0xd8})
		default:
			w.WriteHeader(404)
		}
	}))
	return srv
}

func TestMusicBrainzLookup(t *testing.T) {
	var calls []string
	srv := fakeMusicBrainz(t, &calls)
	defer srv.Close()
	imageScheme = "http://" // fake server has no https
	defer func() { imageScheme = "https://" }()
	src := newMusicBrainzSource()
	src.baseURL, src.caaURL, src.minGap = srv.URL, srv.URL, 0
	f := newCoverFinder(src, "")

	// skips "Remixes", skips the release group without a cover, takes the original
	// image because the 500 px thumbnail is missing
	if u := waitCover(t, f, "Globular", "Entangled Everything"); u != srv.URL+"/download/mbid-good/mbid-good-1.jpg" {
		t.Fatalf("got %q", u)
	}
	// compilation: album-only search, quotes escaped, Various Artists accepted
	if u := waitCover(t, f, "Various Artists", `Say "Hi"`); u != srv.URL+"/download/mbid-va/mbid-va-1_thumb500.jpg" {
		t.Fatalf("VA: %q", u)
	}
	if calls[len(calls)-1] != `releasegroup:"Say \"Hi\""` {
		t.Fatalf("query: %q", calls[len(calls)-1])
	}
	// nothing found
	if u := waitCover(t, f, "Nobody", "Nothing"); u != "" {
		t.Fatalf("unknown: %q", u)
	}
	// with https required again, the http link is refused
	imageScheme = "https://"
	if u, _ := src.find(coverQuery{Artist: "Globular", Album: "Entangled Everything"}); u != "" {
		t.Fatalf("http link accepted: %q", u)
	}
}

func TestStableImageURL(t *testing.T) {
	mk := func(s string) *url.URL { u, _ := url.Parse(s); return u }
	chain := []*url.URL{
		mk("https://archive.org/download/mbid-x/mbid-x-1_thumb500.jpg"),
		mk("https://ia800101.us.archive.org/3/items/mbid-x/mbid-x-1_thumb500.jpg"),
	}
	if got := stableImageURL("https://coverartarchive.org/release-group/x/front-500", chain); got != "https://archive.org/download/mbid-x/mbid-x-1_thumb500.jpg" {
		t.Fatalf("got %q", got)
	}
	if got := stableImageURL("https://a/b", nil); got != "https://a/b" {
		t.Fatalf("no chain: %q", got)
	}
}

func TestMusicBrainzRateLimit(t *testing.T) {
	src := newMusicBrainzSource()
	src.minGap = 200 * time.Millisecond
	start := time.Now()
	src.wait(context.Background())
	src.wait(context.Background())
	src.wait(context.Background())
	if el := time.Since(start); el < 400*time.Millisecond {
		t.Fatalf("too fast: %v", el)
	}
}

type stubSource struct {
	n     string
	url   string
	err   error
	calls int
}

func (s *stubSource) name() string { return s.n }
func (s *stubSource) find(q coverQuery) (string, error) {
	s.calls++
	return s.url, s.err
}

func TestBothSources(t *testing.T) {
	// Discogs has it: MusicBrainz is not asked
	d := &stubSource{n: "discogs", url: "https://d/1.jpg"}
	m := &stubSource{n: "musicbrainz", url: "https://m/1.jpg"}
	if u, err := newMultiSource(d, m).find(coverQuery{Artist: "A", Album: "B"}); u != "https://d/1.jpg" || err != nil || m.calls != 0 {
		t.Fatalf("discogs first: %q %v %d", u, err, m.calls)
	}
	// Discogs has nothing: MusicBrainz is used
	d, m = &stubSource{n: "discogs"}, &stubSource{n: "musicbrainz", url: "https://m/1.jpg"}
	if u, _ := newMultiSource(d, m).find(coverQuery{Artist: "A", Album: "B"}); u != "https://m/1.jpg" {
		t.Fatalf("fallback: %q", u)
	}
	// wrong Discogs token: skipped from then on, MusicBrainz keeps working
	d = &stubSource{n: "discogs", err: &authError{"bad token"}}
	m = &stubSource{n: "musicbrainz", url: "https://m/1.jpg"}
	ms := newMultiSource(d, m)
	ms.find(coverQuery{Artist: "A", Album: "B"})
	if u, err := ms.find(coverQuery{Artist: "A", Album: "C"}); u != "https://m/1.jpg" || err != nil || d.calls != 1 {
		t.Fatalf("dead discogs: %q %v calls=%d", u, err, d.calls)
	}
	// nothing found, one temporary error: error returned (try again later, don't cache)
	d = &stubSource{n: "discogs", err: fmt.Errorf("timeout")}
	m = &stubSource{n: "musicbrainz"}
	if _, err := newMultiSource(d, m).find(coverQuery{Artist: "A", Album: "B"}); err == nil {
		t.Fatal("temporary error should be returned")
	}
	// both refuse: covers switch off
	d = &stubSource{n: "discogs", err: &authError{"x"}}
	m = &stubSource{n: "musicbrainz", err: &authError{"y"}}
	if _, err := newMultiSource(d, m).find(coverQuery{Artist: "A", Album: "B"}); err == nil {
		t.Fatal("expected auth error")
	} else if _, ok := err.(*authError); !ok {
		t.Fatalf("expected authError, got %T", err)
	}
	// through the finder with the real fake servers: Discogs misses, MusicBrainz finds
	var dc, mc []string
	ds := fakeDiscogs(t, &dc)
	defer ds.Close()
	mbs := fakeMusicBrainz(t, &mc)
	defer mbs.Close()
	imageScheme = "http://"
	defer func() { imageScheme = "https://" }()
	dsrc := newDiscogsSource("good")
	dsrc.baseURL = ds.URL
	msrc := newMusicBrainzSource()
	msrc.baseURL, msrc.caaURL, msrc.minGap = mbs.URL, mbs.URL, 0
	f := newCoverFinder(newMultiSource(dsrc, msrc), "")
	// this album is not on the fake Discogs, so the cover must come from the fake MusicBrainz
	if u := waitCover(t, f, "Various Artists", `Say "Hi"`); u != mbs.URL+"/download/mbid-va/mbid-va-1_thumb500.jpg" {
		t.Fatalf("both via finder: %q", u)
	}
	if len(dc) == 0 || len(mc) == 0 {
		t.Fatalf("both sources should have been asked: discogs=%v mb=%v", dc, mc)
	}
}

func TestSearchNames(t *testing.T) {
	for in, want := range map[string]string{
		"Rejects LP": "Rejects", "Sunrise (Remastered) EP": "Sunrise", "Album [Deluxe Edition]": "Album",
		"EP": "EP", "Plain Album": "Plain Album", "Help - EP": "Help",
	} {
		if got := searchAlbum(in); got != want {
			t.Errorf("album %q: got %q want %q", in, got, want)
		}
	}
	for in, want := range map[string]string{
		"Hallucinator Ft. Julia Marks": "Hallucinator", "Artist feat. Other": "Artist", "A featuring B & C": "A",
		"Artist (feat. Other)": "Artist", "Fteam": "Fteam", "Left Feet": "Left Feet",
	} {
		if got := searchArtist(in); got != want {
			t.Errorf("artist %q: got %q want %q", in, got, want)
		}
	}
	if got := albumNames("Rejects LP"); len(got) != 2 || got[0] != "Rejects" || got[1] != "Rejects LP" {
		t.Errorf("albumNames: %v", got)
	}
}

func TestOldCacheIgnored(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "c.txt")
	// a "no cover" line written by an older version
	os.WriteFile(cache, []byte("both|hallucinator|rejectslp\t1700000000\t\r\n"), 0644)
	f := newCoverFinder(&stubSource{n: "both"}, cache)
	if len(f.cache) != 0 {
		t.Fatalf("old entry loaded: %v", f.cache)
	}
}

func TestDeezerLookup(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/search/album" {
			w.WriteHeader(404)
			return
		}
		q := r.URL.Query().Get("q")
		queries = append(queries, q)
		switch q {
		case `artist:"Hallucinator" album:"Rejects"`:
			fmt.Fprint(w, `{"data":[
				{"title":"Rejects Remixes","cover_xl":"https://cdn-images.dzcdn.net/images/cover/aaa/1000x1000-000000-80-0-0.jpg","artist":{"name":"Hallucinator"}},
				{"title":"Rejects","cover_xl":"https://cdn-images.dzcdn.net/images/cover//1000x1000-000000-80-0-0.jpg","artist":{"name":"Hallucinator"}},
				{"title":"Rejects (Deluxe)","cover_xl":"https://cdn-images.dzcdn.net/images/cover/bbb/1000x1000-000000-80-0-0.jpg","artist":{"name":"Hallucinator"}}]}`)
		case `album:"Busy"`:
			fmt.Fprint(w, `{"error":{"type":"Exception","message":"Quota limit exceeded","code":4}}`)
		default:
			fmt.Fprint(w, `{"data":[]}`)
		}
	}))
	defer srv.Close()
	d := newDeezerSource()
	d.baseURL = srv.URL
	// skips "Remixes" and the release without a cover, takes "Rejects (Deluxe)"
	u, err := d.find(coverQuery{Artist: "Hallucinator Ft. Julia Marks", Album: "Rejects LP"})
	if err != nil || u != "https://cdn-images.dzcdn.net/images/cover/bbb/1000x1000-000000-80-0-0.jpg" {
		t.Fatalf("got %q %v (queries %v)", u, err, queries)
	}
	if _, err := d.find(coverQuery{Artist: "Various Artists", Album: "Busy"}); err == nil {
		t.Fatal("quota error should be a temporary error")
	}
	if u, err := d.find(coverQuery{Artist: "Nobody", Album: "Nothing"}); u != "" || err != nil {
		t.Fatalf("unknown: %q %v", u, err)
	}
}

func TestItunesLookup(t *testing.T) {
	var terms []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/search" || q.Get("entity") != "album" {
			w.WriteHeader(404)
			return
		}
		terms = append(terms, q.Get("term"))
		switch q.Get("term") {
		case "Hallucinator Rejects":
			fmt.Fprint(w, `{"resultCount":2,"results":[
				{"collectionName":"Rejects - EP","artistName":"Other Hallucinator Tribute","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/Music/x/wrong/100x100bb.jpg"},
				{"collectionName":"Rejects - EP","artistName":"Hallucinator","artworkUrl100":"https://is1-ssl.mzstatic.com/image/thumb/Music/x/right/100x100bb.jpg"}]}`)
		case "Too Fast":
			w.WriteHeader(403)
		default:
			fmt.Fprint(w, `{"resultCount":0,"results":[]}`)
		}
	}))
	defer srv.Close()
	s := newItunesSource()
	s.baseURL, s.minGap = srv.URL, 0
	u, err := s.find(coverQuery{Artist: "Hallucinator", Album: "Rejects LP"})
	if err != nil || u != "https://is1-ssl.mzstatic.com/image/thumb/Music/x/right/600x600bb.jpg" {
		t.Fatalf("got %q %v (terms %v)", u, err, terms)
	}
	// Apple's 403 when searching too fast must not switch covers off
	_, err = s.find(coverQuery{Artist: "Various Artists", Album: "Too Fast"})
	var errAuth *authError
	if err == nil || errors.As(err, &errAuth) {
		t.Fatalf("403 should be a temporary error, got %v", err)
	}
	// waits between searches
	s.minGap = 150 * time.Millisecond
	start := time.Now()
	s.find(coverQuery{Artist: "A", Album: "B"})
	if time.Since(start) < 150*time.Millisecond {
		t.Fatal("no pause between searches")
	}
}

func TestParseCoverSources(t *testing.T) {
	cases := map[string][]string{
		"all":                    {"discogs", "musicbrainz", "deezer", "itunes"},
		"both":                   {"discogs", "musicbrainz"},
		"musicbrainz, deezer":    {"musicbrainz", "deezer"},
		"Deezer,iTunes ,discogs": {"deezer", "itunes", "discogs"},
		"off":                    nil,
		"":                       nil,
		"discogs, all":           {"discogs", "musicbrainz", "deezer", "itunes"},
	}
	for in, want := range cases {
		got, unknown := parseCoverSources(in)
		if strings.Join(got, ",") != strings.Join(want, ",") || len(unknown) != 0 {
			t.Errorf("%q: got %v unknown %v", in, got, unknown)
		}
	}
	if _, unknown := parseCoverSources("deezer, spotify"); len(unknown) != 1 || unknown[0] != "spotify" {
		t.Errorf("unknown: %v", unknown)
	}
	m := newMultiSource(newDiscogsSource("x"), newDeezerSource(), newItunesSource())
	if m.name() != "discogs+deezer+itunes" {
		t.Errorf("name: %q", m.name())
	}
}

func TestVariousWithTrackArtist(t *testing.T) {
	// Tagged as "Various", but Discogs credits it to Dr. Peacock.
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls = append(calls, q.Get("artist")+"|"+q.Get("release_title"))
		switch {
		case q.Get("artist") == "Dr. Peacock" && q.Get("release_title") == "The Doc's Experiment - Proof 2":
			fmt.Fprint(w, `{"results":[{"title":"Dr. Peacock - The Doc's Experiment - Proof 2","cover_image":"https://i.discogs.com/proof2.jpg"}]}`)
		case q.Get("artist") == "" && q.Get("release_title") == "Same Name":
			fmt.Fprint(w, `{"results":[{"title":"Unrelated Band - Same Name","cover_image":"https://i.discogs.com/wrong.jpg"}]}`)
		default:
			fmt.Fprint(w, `{"results":[]}`)
		}
	}))
	defer srv.Close()
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(src, "")

	q := coverQuery{Artist: "Various", Album: "The Doc's Experiment - Proof 2", Track: "Dr. Peacock & Sefa"}
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/proof2.jpg" {
		t.Fatalf("got %q (calls %v)", u, calls)
	}
	// order of artists searched (each one is asked as master and as release)
	var order []string
	for _, c := range calls {
		if len(order) == 0 || order[len(order)-1] != c {
			order = append(order, c)
		}
	}
	if len(order) < 2 || order[0] != "Dr. Peacock & Sefa|The Doc's Experiment - Proof 2" || order[1] != "Dr. Peacock|The Doc's Experiment - Proof 2" {
		t.Fatalf("should search the track credit as given, then its main name: %v", calls)
	}
	// a same-named album by an unrelated artist is still refused
	q = coverQuery{Artist: "Various", Album: "Same Name", Track: "Someone Else"}
	if u := waitCoverQ(t, f, q); u != "" {
		t.Fatalf("unrelated artist accepted: %q", u)
	}
	// rules in one place
	vq := coverQuery{Artist: "Various Artists", Album: "X", Track: "Dr. Peacock ft. Y"}
	if !vq.accepts("Dr. Peacock", true) || !vq.accepts("Various", false) || vq.accepts("Other", true) {
		t.Error("accepts for Various")
	}
	nq := coverQuery{Artist: "Globular", Album: "X"}
	if !nq.accepts("Globular (2)", false) || nq.accepts("Various", false) || !nq.accepts("Various", true) {
		t.Error("accepts for a normal artist")
	}
	// different track artists of one compilation are looked up separately
	if f.key(coverQuery{Artist: "Various", Album: "A", Track: "X"}) == f.key(coverQuery{Artist: "Various", Album: "A", Track: "Y"}) {
		t.Error("cache key should include the track artist for Various")
	}
	if f.key(coverQuery{Artist: "Globular", Album: "A", Track: "X"}) != f.key(coverQuery{Artist: "Globular", Album: "A", Track: "Y"}) {
		t.Error("cache key should not depend on the track artist for a normal album")
	}
}

func TestRemixerOnVariousAlbum(t *testing.T) {
	// The log case: Ophidian - The Sky On Fire (Dr. Peacock Remix), album artist "Various",
	// release credited to Dr. Peacock on Discogs.
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls = append(calls, q.Get("artist")+"|"+q.Get("release_title"))
		if q.Get("artist") == "Dr. Peacock" && q.Get("release_title") == "The Doc's Experiment - Proof 2" {
			fmt.Fprint(w, `{"results":[{"title":"Dr. Peacock - The Doc's Experiment - Proof 2","cover_image":"https://i.discogs.com/proof2.jpg"}]}`)
			return
		}
		fmt.Fprint(w, `{"results":[]}`)
	}))
	defer srv.Close()
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(src, "")
	q := coverQuery{Artist: "Various", Album: "The Doc's Experiment - Proof 2", Track: "Ophidian", Title: "The Sky On Fire (Dr. Peacock Remix)"}
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/proof2.jpg" {
		t.Fatalf("got %q (calls %v)", u, calls)
	}
}

func TestRemixers(t *testing.T) {
	cases := map[string][]string{
		"The Sky On Fire (Dr. Peacock Remix)": {"Dr. Peacock"},
		"Track [Sefa Edit]":                   {"Sefa"},
		"Track (Original Mix)":                nil,
		"Track (Extended Mix)":                nil,
		"Track (Radio Edit)":                  nil,
		"Track (2024 Remix)":                  nil,
		"Track (A & B Remix) (Extended Mix)":  {"A & B"},
		"Track (Psymind VIP)":                 {"Psymind"},
		"Empty Promises (Original Mix)":       nil,
		"No Remix Here":                       nil,
	}
	for in, want := range cases {
		got := remixers(in)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("%q: got %v want %v", in, got, want)
		}
	}
	q := coverQuery{Artist: "Various", Track: "Ophidian", Title: "X (Dr. Peacock & Sefa Remix)"}
	if got := q.searchArtists(); strings.Join(got, ",") != "Ophidian,Dr. Peacock & Sefa,Dr. Peacock" {
		t.Errorf("searchArtists: %v", got)
	}
	if !q.accepts("Dr. Peacock", true) || !q.accepts("Sefa", true) || !q.accepts("Ophidian", false) || q.accepts("Someone", true) {
		t.Error("accepts with remixers")
	}
	// normal albums ignore remixers: only the album artist counts
	n := coverQuery{Artist: "Globular", Title: "X (Dr. Peacock Remix)"}
	if n.accepts("Dr. Peacock", true) {
		t.Error("remixer accepted for a normal album")
	}
}

func TestEmptyAlbumArtist(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls = append(calls, q.Get("artist")+"|"+q.Get("release_title"))
		switch {
		case q.Get("artist") == "Dr. Peacock" && q.Get("release_title") == "The Doc's Experiment - Proof 2":
			fmt.Fprint(w, `{"results":[{"title":"Dr. Peacock - The Doc's Experiment - Proof 2","cover_image":"https://i.discogs.com/proof2.jpg"}]}`)
		case q.Get("artist") == "Globular" && q.Get("release_title") == "Entangled Everything":
			fmt.Fprint(w, `{"results":[{"title":"Globular - Entangled Everything","cover_image":"https://i.discogs.com/ee.jpg"}]}`)
		case q.Get("artist") == "" && q.Get("release_title") == "Same Name":
			fmt.Fprint(w, `{"results":[{"title":"Unrelated Band - Same Name","cover_image":"https://i.discogs.com/wrong.jpg"}]}`)
		default:
			fmt.Fprint(w, `{"results":[]}`)
		}
	}))
	defer srv.Close()
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(src, "")

	// remix album, no album artist tag
	q := coverQuery{Album: "The Doc's Experiment - Proof 2", Track: "Ophidian", Title: "The Sky On Fire (Dr. Peacock Remix)"}
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/proof2.jpg" {
		t.Fatalf("remix, no album artist: %q (calls %v)", u, calls)
	}
	// normal album, no album artist tag (e.g. foobar2000): the track artist is used as before
	q = coverQuery{Album: "Entangled Everything", Track: "Globular", Title: "Self Similar"}
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/ee.jpg" {
		t.Fatalf("normal, no album artist: %q (calls %v)", u, calls)
	}
	// a same-named album by an unrelated artist is still refused
	q = coverQuery{Album: "Same Name", Track: "Someone", Title: "Song"}
	if u := waitCoverQ(t, f, q); u != "" {
		t.Fatalf("unrelated artist accepted: %q", u)
	}
	// shared credit: searched as given, then by main name
	q = coverQuery{Track: "Astrix & Ace Ventura ft. Someone", Title: "X (Psymind Remix)"}
	if got := strings.Join(q.searchArtists(), ","); got != "Astrix & Ace Ventura,Astrix,Psymind" {
		t.Errorf("searchArtists: %s", got)
	}
}

func TestSongFallback(t *testing.T) {
	// Chart compilation that no database has as an album; the songs are easy to find.
	var albumCalls, songCalls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		title := q.Get("release_title")
		if strings.Contains(title, "Veronica") {
			albumCalls = append(albumCalls, q.Get("artist")+"|"+title)
			fmt.Fprint(w, `{"results":[]}`)
			return
		}
		songCalls = append(songCalls, q.Get("artist")+"|"+title)
		switch {
		case q.Get("artist") == "Robert Miles" && title == "Children":
			fmt.Fprint(w, `{"results":[
				{"title":"Robert Miles Tribute Band - Children","cover_image":"https://i.discogs.com/wrong.jpg"},
				{"title":"Robert Miles - Children","cover_image":"https://i.discogs.com/children.jpg"}]}`)
		case q.Get("artist") == "Faithless" && title == "Insomnia":
			fmt.Fprint(w, `{"results":[{"title":"Faithless - Insomnia","cover_image":"https://i.discogs.com/insomnia.jpg"}]}`)
		default:
			fmt.Fprint(w, `{"results":[]}`)
		}
	}))
	defer srv.Close()
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(newMultiSource(src), "")

	album := "Veronica Top 1000 Aller Tijden 2007"
	q := coverQuery{Album: album, Track: "Robert Miles", Title: "Children (Dream Version)"}
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/children.jpg" {
		t.Fatalf("Children: %q (album %v, song %v)", u, albumCalls, songCalls)
	}
	for _, c := range albumCalls {
		if strings.HasPrefix(c, "Dream|") {
			t.Fatalf("\"(Dream Version)\" taken as a remixer: %v", albumCalls)
		}
	}
	// another song from the same compilation gets its own cover
	q2 := coverQuery{Album: album, Track: "Faithless", Title: "Insomnia"}
	if u := waitCoverQ(t, f, q2); u != "https://i.discogs.com/insomnia.jpg" {
		t.Fatalf("Insomnia: %q", u)
	}
	// the first song again: everything from the cache, no new searches
	a, s := len(albumCalls), len(songCalls)
	if u, ok := f.Get(q); !ok || u != "https://i.discogs.com/children.jpg" || len(albumCalls) != a || len(songCalls) != s {
		t.Fatalf("cache: %q %v", u, ok)
	}
	// no album tag at all: the song is looked up directly
	f2 := newCoverFinder(newMultiSource(src), "")
	if u := waitCoverQ(t, f2, coverQuery{Track: "Robert Miles", Title: "Children"}); u != "https://i.discogs.com/children.jpg" {
		t.Fatalf("no album: %q", u)
	}
	// unknown song: nothing, and nothing wrong
	if u := waitCoverQ(t, f2, coverQuery{Album: album, Track: "Nobody", Title: "Nothing"}); u != "" {
		t.Fatalf("unknown: %q", u)
	}
}

func TestSongDeezerItunes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		switch {
		case r.URL.Path == "/search/track" && q.Get("q") == `artist:"Robert Miles" track:"Children"`:
			fmt.Fprint(w, `{"data":[
				{"title":"Children","artist":{"name":"Robert Miles Tribute"},"album":{"cover_xl":"https://cdn-images.dzcdn.net/images/cover/wrong/1000x1000.jpg"}},
				{"title":"Children (Dream Version)","artist":{"name":"Robert Miles"},"album":{"cover_xl":"https://cdn-images.dzcdn.net/images/cover/right/1000x1000.jpg"}}]}`)
		case r.URL.Path == "/search" && q.Get("entity") == "song" && q.Get("term") == "Robert Miles Children":
			fmt.Fprint(w, `{"results":[{"trackName":"Children","artistName":"Robert Miles","artworkUrl100":"https://is1-ssl.mzstatic.com/x/100x100bb.jpg"}]}`)
		default:
			fmt.Fprint(w, `{"data":[],"results":[]}`)
		}
	}))
	defer srv.Close()
	q := coverQuery{Album: "Some Chart Compilation", Track: "Robert Miles", Title: "Children (Original Mix)"}
	d := newDeezerSource()
	d.baseURL = srv.URL
	if u, err := d.findSong(q); err != nil || u != "https://cdn-images.dzcdn.net/images/cover/right/1000x1000.jpg" {
		t.Fatalf("Deezer: %q %v", u, err)
	}
	it := newItunesSource()
	it.baseURL, it.minGap = srv.URL, 0
	if u, err := it.findSong(q); err != nil || u != "https://is1-ssl.mzstatic.com/x/600x600bb.jpg" {
		t.Fatalf("iTunes: %q %v", u, err)
	}
}

func TestMusicBrainzBusyRetry(t *testing.T) {
	busy := 2 // answer "busy" twice, then normally
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/ws/2/release-group/":
			if busy > 0 {
				busy--
				w.WriteHeader(503)
				return
			}
			fmt.Fprint(w, `{"release-groups":[{"id":"rg1","title":"Children","artist-credit":[{"name":"Robert Miles"}]}]}`)
		case r.URL.Path == "/release-group/rg1/front-500":
			http.Redirect(w, r, srv.URL+"/download/mbid-1/front.jpg", http.StatusTemporaryRedirect)
		case strings.HasPrefix(r.URL.Path, "/download/"):
			w.Write([]byte{0xff, 0xd8})
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	imageScheme = "http://"
	defer func() { imageScheme = "https://" }()
	m := newMusicBrainzSource()
	m.baseURL, m.caaURL, m.minGap, m.retry = srv.URL, srv.URL, 0, 10*time.Millisecond
	u, err := m.findSong(coverQuery{Track: "Robert Miles", Title: "Children"})
	if err != nil || u != srv.URL+"/download/mbid-1/front.jpg" {
		t.Fatalf("after 2x busy: %q %v", u, err)
	}
	// busy every time: gives up with a temporary error (not "switched off")
	busy = 99
	_, err = m.find(coverQuery{Artist: "A", Album: "B"})
	var errAuth *authError
	if err == nil || errors.As(err, &errAuth) || !errors.Is(err, errBusy) && !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("always busy: %v", err)
	}
}

func TestLooseSearch(t *testing.T) {
	// Tag: "Safri Duo - Played a live", no album. Discogs knows "Played-A-Live (The Bongo Song)",
	// which the exact field search doesn't return, but a plain search does.
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		calls = append(calls, "artist="+q.Get("artist")+" title="+q.Get("release_title")+" q="+q.Get("q"))
		if q.Get("q") == "Safri Duo Played a live" {
			fmt.Fprint(w, `{"results":[
				{"title":"Safri Duo - Played-A-Live (Remixes)","cover_image":"https://i.discogs.com/remixes.jpg"},
				{"title":"Safri Duo Tribute - Played-A-Live (The Bongo Song)","cover_image":"https://i.discogs.com/wrong.jpg"},
				{"title":"Safri Duo - Played-A-Live (The Bongo Song)","cover_image":"https://i.discogs.com/bongo.jpg"}]}`)
			return
		}
		fmt.Fprint(w, `{"results":[]}`)
	}))
	defer srv.Close()
	src := newDiscogsSource("good")
	src.baseURL = srv.URL
	f := newCoverFinder(newMultiSource(src), "")
	q := coverQuery{Track: "Safri Duo", Title: "Played a live"}
	// "(Remixes)" comes first in the results, but the original "(The Bongo Song)" must win
	if u := waitCoverQ(t, f, q); u != "https://i.discogs.com/bongo.jpg" {
		t.Fatalf("got %q (calls %v)", u, calls)
	}
	if !strings.Contains(strings.Join(calls, "\n"), "artist=Safri Duo title=Played a live q=") {
		t.Errorf("exact search should come first: %v", calls)
	}

	// what the loose searches send to each service
	try := coverTry{artist: "Safri Duo", album: "Played a live", loose: true}
	if v := discogsValues(try, "master"); v.Get("q") != "Safri Duo Played a live" || v.Get("artist") != "" || v.Get("type") != "master" {
		t.Errorf("Discogs loose: %v", v)
	}
	if got := mbQuery(coverTry{artist: "A:B", album: `Say "Hi" (Live)`, loose: true}); got != "A B Say Hi Live" {
		t.Errorf("MusicBrainz loose: %q", got)
	}
	if got := deezerSearch(coverTry{artist: "Sylver", album: "Livin' My Life", loose: true}, "track"); got != "Sylver Livin' My Life" {
		t.Errorf("Deezer loose: %q", got)
	}
	if got := deezerSearch(coverTry{artist: "Sylver", album: "Livin' My Life"}, "track"); got != `artist:"Sylver" track:"Livin' My Life"` {
		t.Errorf("Deezer exact: %q", got)
	}
	if got := itunesTerm(coverTry{artist: "Safri Duo", album: "Played-A-Live", loose: true}); got != "Safri Duo Played A Live" {
		t.Errorf("iTunes loose: %q", got)
	}
	// loose try is last, for albums and songs
	tr := coverQuery{Artist: "Globular", Album: "Entangled Everything"}.tries()
	if !tr[len(tr)-1].loose || tr[len(tr)-1].artist != "Globular" {
		t.Errorf("album tries: %+v", tr)
	}
	st := coverQuery{Track: "Safri Duo", Title: "Played a live (Radio Edit)"}.songTries()
	if !st[len(st)-1].loose || st[len(st)-1].album != "Played a live" {
		t.Errorf("song tries: %+v", st)
	}
}

func TestTitleRankAndMasters(t *testing.T) {
	cases := []struct {
		found, wanted string
		want          int
	}{
		{"Played-A-Live (The Bongo Song)", "Played a live", 1},
		{"Played-A-Live (Remixes)", "Played a live", 2},
		{"Played-A-Live (Live)", "Played a live", 2},
		{"Children", "Children (Dream Version)", 1},
		{"Children (Dream Version)", "Children (Dream Version)", 0},
		{"Sunrise (Extended Mix)", "Sunrise (Extended Mix)", 0},
		{"Sunrise (Remixes)", "Sunrise (Remix)", 1}, // the tag asks for a remix: remix packages are fine
		{"Other Song", "Played a live", -1},
	}
	for _, c := range cases {
		if got := titleRank(c.found, c.wanted); got != c.want {
			t.Errorf("titleRank(%q, %q) = %d, want %d", c.found, c.wanted, got, c.want)
		}
	}

	// Discogs: the master's cover wins over a single release's own artwork
	var kinds []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		kinds = append(kinds, q.Get("type"))
		if q.Get("type") == "master" {
			fmt.Fprint(w, `{"results":[{"title":"Safri Duo - Played-A-Live (The Bongo Song)","cover_image":"https://i.discogs.com/master.jpg"}]}`)
			return
		}
		fmt.Fprint(w, `{"results":[{"title":"Safri Duo - Played-A-Live (The Bongo Song)","cover_image":"https://i.discogs.com/some-release.jpg"}]}`)
	}))
	defer srv.Close()
	d := newDiscogsSource("good")
	d.baseURL = srv.URL
	if u, err := d.findSong(coverQuery{Track: "Safri Duo", Title: "Played-A-Live (The Bongo Song)"}); err != nil || u != "https://i.discogs.com/master.jpg" {
		t.Fatalf("master first: %q %v (kinds %v)", u, err, kinds)
	}
	if kinds[0] != "master" {
		t.Fatalf("should ask for masters first: %v", kinds)
	}

	// Deezer: the best-ranked of several matches
	ds := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"title":"Played-A-Live (Remixes)","artist":{"name":"Safri Duo"},"album":{"cover_xl":"https://cdn-images.dzcdn.net/images/cover/remix/1.jpg"}},
			{"title":"Played-A-Live (The Bongo Song)","artist":{"name":"Safri Duo"},"album":{"cover_xl":"https://cdn-images.dzcdn.net/images/cover/orig/1.jpg"}}]}`)
	}))
	defer ds.Close()
	dz := newDeezerSource()
	dz.baseURL = ds.URL
	if u, _ := dz.findSong(coverQuery{Track: "Safri Duo", Title: "Played a live"}); u != "https://cdn-images.dzcdn.net/images/cover/orig/1.jpg" {
		t.Fatalf("Deezer ranking: %q", u)
	}
}

// slowSource waits until its lookup is stopped, except for the album named "Quick".
type slowSource struct {
	mu      sync.Mutex
	started []string
	stopped []string
	err     error
}

func (s *slowSource) name() string { return "slow" }
func (s *slowSource) find(q coverQuery) (string, error) {
	s.mu.Lock()
	s.started = append(s.started, q.Album)
	err := s.err
	s.mu.Unlock()
	if err != nil {
		return "", err
	}
	if q.Album == "Quick" {
		return "https://x/quick.jpg", nil
	}
	select {
	case <-q.context().Done():
		s.mu.Lock()
		s.stopped = append(s.stopped, q.Album)
		s.mu.Unlock()
		return "", q.context().Err()
	case <-time.After(5 * time.Second):
		return "https://x/slow.jpg", nil
	}
}

func TestOnlyCurrentSongLookedUp(t *testing.T) {
	var logs strings.Builder
	var logMu sync.Mutex
	log.SetOutput(writerFunc(func(p []byte) (int, error) { logMu.Lock(); defer logMu.Unlock(); return logs.Write(p) }))
	defer log.SetOutput(os.Stderr)

	src := &slowSource{}
	f := newCoverFinder(src, "")
	old := coverQuery{Artist: "IIO", Album: "Rapture"}
	if _, ok := f.Get(old); ok {
		t.Fatal("should be looking up")
	}
	f.Get(old) // same song again: no second lookup
	// the next song: the old lookup is stopped, the new one finishes
	if u := waitCover(t, f, "Someone", "Quick"); u != "https://x/quick.jpg" {
		t.Fatalf("new song: %q", u)
	}
	time.Sleep(50 * time.Millisecond)
	src.mu.Lock()
	sort.Strings(src.started) // the two lookups run side by side: either may ask first
	started, stopped := strings.Join(src.started, ","), strings.Join(src.stopped, ",")
	src.mu.Unlock()
	if started != "Quick,Rapture" || stopped != "Rapture" {
		t.Fatalf("started %q stopped %q", started, stopped)
	}
	f.mu.Lock()
	_, cached := f.cache[f.key(old)]
	f.mu.Unlock()
	if cached {
		t.Fatal("a stopped lookup must not be remembered as 'no cover'")
	}
	// the cached result is logged once, not every round
	f.Get(old) // starts again (it was stopped)
	f.Get(coverQuery{Artist: "Someone", Album: "Quick"})
	f.Get(coverQuery{Artist: "Someone", Album: "Quick"})
	logMu.Lock()
	out := logs.String()
	logMu.Unlock()
	for _, want := range []string{
		"Looking up cover for the album IIO - Rapture",
		"Stopped the cover lookup for the album IIO - Rapture (another song started)",
		"Cover found on slow for the album Someone - Quick",
		"Cover from the cache for the album Someone - Quick",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("log misses %q:\n%s", want, out)
		}
	}
	if n := strings.Count(out, "Cover from the cache"); n != 1 {
		t.Errorf("cache logged %d times:\n%s", n, out)
	}
}

func TestFailedLookupWaits(t *testing.T) {
	src := &slowSource{err: fmt.Errorf("timeout")}
	f := newCoverFinder(src, "")
	q := coverQuery{Artist: "IIO", Album: "Rapture"}
	f.Get(q)
	for i := 0; i < 100; i++ {
		f.mu.Lock()
		done := f.running == ""
		f.mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.Get(q)
	f.Get(q)
	src.mu.Lock()
	n := len(src.started)
	src.mu.Unlock()
	if n != 1 {
		t.Fatalf("asked %d times right after a failure, want 1", n)
	}
	f.mu.Lock()
	f.retryWait = 0
	f.mu.Unlock()
	f.Get(q)
	time.Sleep(50 * time.Millisecond)
	src.mu.Lock()
	n = len(src.started)
	src.mu.Unlock()
	if n != 2 {
		t.Fatalf("after the wait: asked %d times, want 2", n)
	}
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }
