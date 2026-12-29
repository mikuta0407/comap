package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestPWAFiles(t *testing.T) {
	h := newTestApp(t).s.routes()
	get := func(path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	sw := get("/sw.js")
	if sw.Code != 200 || !strings.Contains(sw.Header().Get("Content-Type"), "javascript") || sw.Header().Get("Cache-Control") != "no-cache" {
		t.Fatalf("sw.js: %d %v", sw.Code, sw.Header())
	}
	man := get("/static/manifest.webmanifest")
	var m struct {
		StartURL string `json:"start_url"`
		Icons    []struct{ Src string }
	}
	if err := json.Unmarshal(man.Body.Bytes(), &m); err != nil || m.StartURL != "/" || man.Header().Get("Content-Type") != "application/manifest+json" {
		t.Fatalf("manifest: %v %+v %v", err, m, man.Header())
	}
	for _, i := range m.Icons {
		if w := get(i.Src); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" {
			t.Errorf("%s: %d", i.Src, w.Code)
		}
	}
	// 画面が使うファイルは、版が付いていて、全部取れること(1つでも欠けると控えを作れない)
	w := httptest.NewRecorder()
	(&Server{ev: &Event{Name: "T"}}).page(w, "web/index.html")
	urls := regexp.MustCompile(`/static/[^"]+`).FindAllString(w.Body.String(), -1)
	if len(urls) < 4 || strings.Contains(w.Body.String(), "{{") {
		t.Fatalf("index: %v", urls)
	}
	for _, u := range urls {
		if !strings.HasSuffix(u, "?v="+webVersion()) || get(u).Code != http.StatusOK {
			t.Errorf("%s", u)
		}
	}
}
