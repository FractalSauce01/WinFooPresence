package app

// Browser media: the WinFooPresence Connector extension (one for all three programs)
// reports what plays on YouTube, SoundCloud and Mixcloud to a small listener on 127.0.0.1.

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultBrowserPort = 47863
	browserStale       = 30 * time.Second // a tab that stops reporting is forgotten
	minBrowserKeyLen   = 12
)

// browserReport is what the extension sends.
type browserReport struct {
	Tab      int     `json:"tab"`
	Site     string  `json:"site"` // youtube, soundcloud, mixcloud
	URL      string  `json:"url"`
	Title    string  `json:"title"`
	Artist   string  `json:"artist"`
	Artwork  string  `json:"artwork"`
	Playing  bool    `json:"playing"`
	Position float64 `json:"position"` // seconds
	Duration float64 `json:"duration"` // seconds, 0 = unknown (livestream)
	Link     string  `json:"link"`     // page of what is playing
	Closed   bool    `json:"closed"`
	ClearAll bool    `json:"clearall"` // sharing switched off in the extension
}

type browserTab struct {
	rep       browserReport
	received  time.Time
	startedAt time.Time // when this tab started playing this item
}

// PosMs is the playing position now, counting on from the last report.
func (t browserTab) PosMs(now time.Time) int64 {
	ms := int64(t.rep.Position * 1000)
	if t.rep.Playing {
		ms += now.Sub(t.received).Milliseconds()
	}
	if ms < 0 {
		ms = 0
	}
	return ms
}

func (t browserTab) siteName() string {
	switch t.rep.Site {
	case "youtube":
		return "YouTube"
	case "soundcloud":
		return "SoundCloud"
	case "mixcloud":
		return "Mixcloud"
	}
	return "browser"
}

type browserHub struct {
	mu   sync.Mutex
	tabs map[int]*browserTab
	now  func() time.Time
}

func newBrowserHub() *browserHub {
	return &browserHub{tabs: map[int]*browserTab{}, now: time.Now}
}

func validSite(s string) bool {
	return s == "youtube" || s == "soundcloud" || s == "mixcloud"
}

func (h *browserHub) Update(r browserReport) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	if r.ClearAll {
		h.tabs = map[int]*browserTab{}
		return
	}
	if r.Closed {
		delete(h.tabs, r.Tab)
		return
	}
	r.Title = strings.TrimSpace(r.Title)
	r.Artist = strings.TrimSpace(r.Artist)
	t, ok := h.tabs[r.Tab]
	if !ok {
		t = &browserTab{}
		h.tabs[r.Tab] = t
	}
	sameItem := ok && t.rep.URL == r.URL && t.rep.Title == r.Title
	if r.Playing && (!t.rep.Playing || !sameItem) {
		t.startedAt = now // (re)started: this tab becomes the newest
	}
	t.rep, t.received = r, now
}

// Current returns the playing tab that started most recently.
func (h *browserHub) Current() (browserTab, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	var best *browserTab
	for id, t := range h.tabs {
		if now.Sub(t.received) > browserStale {
			delete(h.tabs, id)
			continue
		}
		if !t.rep.Playing || t.rep.Title == "" {
			continue
		}
		if best == nil || t.startedAt.After(best.startedAt) {
			best = t
		}
	}
	if best == nil {
		return browserTab{}, false
	}
	return *best, true
}

// browserHandler serves the extension. Only requests with the right key are accepted;
// web pages can't send the key header without a CORS check, which this server never passes.
func browserHandler(hub *browserHub, key string) http.Handler {
	mux := http.NewServeMux()
	check := func(w http.ResponseWriter, r *http.Request) bool {
		if o := r.Header.Get("Origin"); o != "" && !strings.HasPrefix(o, "chrome-extension://") && !strings.HasPrefix(o, "extension://") {
			http.Error(w, "forbidden", http.StatusForbidden)
			return false
		}
		got := r.Header.Get("X-WinFoo-Key")
		if subtle.ConstantTimeCompare([]byte(got), []byte(key)) != 1 {
			http.Error(w, "wrong key", http.StatusUnauthorized)
			return false
		}
		return true
	}
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if !check(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true,"app":"` + appName + `"}`))
	})
	mux.HandleFunc("/nowplaying", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST only", http.StatusMethodNotAllowed)
			return
		}
		if !check(w, r) {
			return
		}
		var rep browserReport
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&rep); err != nil {
			http.Error(w, "bad data", http.StatusBadRequest)
			return
		}
		if !rep.Closed && !rep.ClearAll && !validSite(rep.Site) {
			http.Error(w, "unknown site", http.StatusBadRequest)
			return
		}
		hub.Update(rep)
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// startBrowserListener listens on 127.0.0.1 only, so nothing outside this PC can reach it.
func startBrowserListener(hub *browserHub, port int, key string) (net.Listener, error) {
	if len(key) < minBrowserKeyLen {
		return nil, errors.New("browser_key is too short")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	srv := &http.Server{Handler: browserHandler(hub, key), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, net.ErrClosed) {
			log.Println("Browser listener stopped:", err)
		}
	}()
	return ln, nil
}
