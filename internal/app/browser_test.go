package app

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestBrowserHub(t *testing.T) {
	h := newBrowserHub()
	now := time.Unix(1000, 0)
	h.now = func() time.Time { return now }

	if _, ok := h.Current(); ok {
		t.Fatal("empty hub should have nothing")
	}
	h.Update(browserReport{Tab: 1, Site: "youtube", URL: "u1", Title: "Liveset", Artist: "Chan", Playing: true, Position: 60})
	now = now.Add(5 * time.Second)
	cur, ok := h.Current()
	if !ok || cur.rep.Title != "Liveset" || cur.PosMs(now) != 65000 {
		t.Fatalf("tab 1: %+v %v pos=%d", cur.rep, ok, cur.PosMs(now))
	}
	// second tab starts later: it wins
	h.Update(browserReport{Tab: 2, Site: "soundcloud", URL: "u2", Title: "Track", Artist: "Artist", Playing: true})
	if cur, _ := h.Current(); cur.rep.Tab != 2 {
		t.Fatalf("newest should win, got tab %d", cur.rep.Tab)
	}
	// heartbeat from tab 1 (still the same item) does not make it newest
	now = now.Add(time.Second)
	h.Update(browserReport{Tab: 1, Site: "youtube", URL: "u1", Title: "Liveset", Artist: "Chan", Playing: true, Position: 66})
	if cur, _ := h.Current(); cur.rep.Tab != 2 {
		t.Fatalf("heartbeat stole focus: tab %d", cur.rep.Tab)
	}
	// tab 2 pauses: tab 1 shows again
	h.Update(browserReport{Tab: 2, Site: "soundcloud", URL: "u2", Title: "Track", Playing: false, Position: 3})
	if cur, _ := h.Current(); cur.rep.Tab != 1 {
		t.Fatalf("after pause: tab %d", cur.rep.Tab)
	}
	// paused position does not run on
	h.Update(browserReport{Tab: 1, Site: "youtube", URL: "u1", Title: "Liveset", Playing: false, Position: 70})
	if _, ok := h.Current(); ok {
		t.Fatal("nothing playing")
	}
	// resume tab 2 -> newest again
	now = now.Add(time.Second)
	h.Update(browserReport{Tab: 2, Site: "soundcloud", URL: "u2", Title: "Track", Playing: true, Position: 3})
	if cur, _ := h.Current(); cur.rep.Tab != 2 {
		t.Fatal("resume")
	}
	// closed tab disappears
	h.Update(browserReport{Tab: 2, Closed: true})
	if _, ok := h.Current(); ok {
		t.Fatal("closed tab still shown")
	}
	// sharing switched off: everything cleared
	h.Update(browserReport{Tab: 4, Site: "youtube", URL: "u4", Title: "Not music", Playing: true})
	h.Update(browserReport{Tab: 5, Site: "mixcloud", URL: "u5", Title: "Mix", Playing: true})
	h.Update(browserReport{ClearAll: true})
	if _, ok := h.Current(); ok || len(h.tabs) != 0 {
		t.Fatal("clearall should remove all tabs")
	}
	// silent tab expires
	h.Update(browserReport{Tab: 3, Site: "mixcloud", URL: "u3", Title: "Mix", Playing: true})
	now = now.Add(browserStale + time.Second)
	if _, ok := h.Current(); ok {
		t.Fatal("stale tab still shown")
	}
}

func TestBrowserListener(t *testing.T) {
	hub := newBrowserHub()
	const key = "correct-horse-battery"
	ln, err := startBrowserListener(hub, 0, key) // port 0 = any free port for the test
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	base := "http://" + ln.Addr().String()
	if !strings.HasPrefix(ln.Addr().String(), "127.0.0.1:") {
		t.Fatalf("must listen on 127.0.0.1 only, got %s", ln.Addr())
	}

	post := func(body, k, origin string) int {
		req, _ := http.NewRequest("POST", base+"/nowplaying", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if k != "" {
			req.Header.Set("X-WinFoo-Key", k)
		}
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	good := `{"tab":7,"site":"youtube","url":"https://www.youtube.com/watch?v=x","title":"Set","artist":"Ch","playing":true,"position":12.5}`
	if c := post(good, "", ""); c != 401 {
		t.Fatalf("no key: %d", c)
	}
	if c := post(good, "wrong-key-123456", ""); c != 401 {
		t.Fatalf("wrong key: %d", c)
	}
	if c := post(good, key, "https://evil.example"); c != 403 {
		t.Fatalf("web page origin: %d", c)
	}
	if c := post(`{"tab":1,"site":"twitch","title":"x","playing":true}`, key, ""); c != 400 {
		t.Fatalf("other site: %d", c)
	}
	if c := post(good, key, "chrome-extension://abcdef"); c != 204 {
		t.Fatalf("good report: %d", c)
	}
	if cur, ok := hub.Current(); !ok || cur.rep.Title != "Set" || cur.rep.Tab != 7 {
		t.Fatalf("hub: %+v %v", cur.rep, ok)
	}
	// ping
	req, _ := http.NewRequest("GET", base+"/ping", nil)
	req.Header.Set("X-WinFoo-Key", key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("ping: %v %v", err, resp)
	}
	resp.Body.Close()
	// CORS preflight from a web page is never approved
	req, _ = http.NewRequest("OPTIONS", base+"/nowplaying", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Access-Control-Request-Method", "POST")
	resp, _ = http.DefaultClient.Do(req)
	if resp.Header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("preflight must not be allowed")
	}
	resp.Body.Close()

	if _, err := startBrowserListener(hub, 0, "short"); err == nil {
		t.Fatal("short key accepted")
	}
	_ = fmt.Sprint()
}
