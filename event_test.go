package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testEvent = `{"name":"夏<祭>","days":["8/1(土)"],
	"areas":[{"name":"A館"},{"name":"A"}],"example":"A館x1",
	"maps":[{"id":"m1","label":"1F","area":"A館","image":"m1.png"}]}`

func writeEvent(t *testing.T, dataDir, id, event, blocks string) {
	t.Helper()
	dir := filepath.Join(dataDir, "events", id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "event.json"), []byte(event), 0o644)
	if blocks != "" {
		os.WriteFile(filepath.Join(dir, "blocks.json"), []byte(blocks), 0o644)
	}
}

func TestBundledC109(t *testing.T) {
	ev, err := loadEvent(t.TempDir(), "c109")
	if err != nil {
		t.Fatal(err)
	}
	if ev.Name != "C109" || len(ev.Days) != 3 || len(ev.Maps) != 4 || len(ev.Blocks) != 459 {
		t.Fatalf("%s days=%d maps=%d blocks=%d", ev.Name, len(ev.Days), len(ev.Maps), len(ev.Blocks))
	}
	if ev.spaceRe.FindStringSubmatch(ev.Example) == nil {
		t.Error("入力例が解釈できない")
	}
}

func TestCustomEventIsSeparate(t *testing.T) {
	data := t.TempDir()
	writeEvent(t, data, "natsu", testEvent, `[{"map_id":"m1","block":"x","nfrom":1,"nto":4,"x":0,"y":0,"w":1,"h":1,"orient":"v"}]`)
	path := filepath.Join(data, "comap.db")
	open := func(id string) *testApp {
		ev, err := loadEvent(data, id)
		if err != nil {
			t.Fatal(err)
		}
		db, err := openDB(path, ev)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.seedBlocks(); err != nil {
			t.Fatal(err)
		}
		if _, err := db.bootstrap("admin", testPassword); err != nil {
			t.Fatal(err)
		}
		db.createSession("tok", 1)
		s := &Server{db: db, ev: ev, dataDir: data}
		return &testApp{t, s, s.routes()}
	}
	count := func(a *testApp) (circles, blocks int) {
		cs, _ := a.s.db.listCircles(1)
		bs, _ := a.s.db.listBlocks()
		return len(cs), len(bs)
	}

	a := open("c109")
	a.seed()
	if c, b := count(a); c != 1 || b != 459 {
		t.Fatalf("c109: %d, %d", c, b)
	}
	if n, err := a.s.db.seedBlocks(); n != 0 || err != nil {
		t.Fatalf("2回目の投入: %d %v", n, err)
	}
	a.s.db.Close()

	a = open("natsu")
	if c, b := count(a); c != 0 || b != 1 {
		t.Fatalf("natsu: %d, %d", c, b)
	}
	// 前方一致する館名は長い方を優先し、日数は定義に従う
	a.do("POST", "/api/import", `{"text":"1\tA館x3\tあり\n2\tA館x3\t日が範囲外"}`)
	cs, _ := a.s.db.listCircles(1)
	if len(cs) != 1 || cs[0].Area != "A館" || cs[0].Block != "x" {
		t.Fatalf("%+v", cs)
	}
	if body := a.do("GET", "/", "").Body.String(); !strings.Contains(body, "夏&lt;祭&gt;") || strings.Contains(body, "{{") {
		t.Error("イベント名が埋め込まれていない")
	}
	if body := a.do("GET", "/api/state", "").Body.String(); !strings.Contains(body, "/maps/natsu/m1.png") {
		t.Error("地図のURLが不正")
	}
	a.s.db.Close()

	a = open("c109")
	defer a.s.db.Close()
	if c, b := count(a); c != 1 || b != 459 {
		t.Fatalf("戻した後の c109: %d, %d", c, b)
	}
}

func TestInvalidEvents(t *testing.T) {
	data := t.TempDir()
	for id, event := range map[string]string{
		"nodays":   strings.Replace(testEvent, `"8/1(土)"`, "", 1),
		"badarea":  strings.Replace(testEvent, `"area":"A館"`, `"area":"B"`, 1),
		"badimage": strings.Replace(testEvent, `m1.png`, `../m1.png`, 1),
		"broken":   `{`,
	} {
		writeEvent(t, data, id, event, "")
		if _, err := loadEvent(data, id); err == nil {
			t.Errorf("%s: エラーにならない", id)
		}
	}
	for _, id := range []string{"none", "../c109", ""} {
		if _, err := loadEvent(data, id); err == nil {
			t.Errorf("%q: エラーにならない", id)
		}
	}
}

func TestFetchMaps(t *testing.T) {
	var img bytes.Buffer
	png.Encode(&img, image.NewGray(image.Rect(0, 0, 2, 2)))
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if r.URL.Path == "/ok" {
			w.Write(img.Bytes())
		} else {
			w.Write([]byte("<html>工事中</html>"))
		}
	}))
	defer srv.Close()
	dir := t.TempDir()
	ev := &Event{Maps: []EventMap{
		{ID: "ok", Image: "ok.png", Source: &MapSource{URL: srv.URL + "/ok"}},
		{ID: "html", Image: "html.png", Source: &MapSource{URL: srv.URL + "/html"}},
		{ID: "nosource", Image: "nosource.png"},
	}}
	fetchMaps(context.Background(), ev, dir)
	if got, _ := os.ReadFile(filepath.Join(dir, "ok.png")); !bytes.Equal(got, img.Bytes()) {
		t.Error("画像が保存されていない")
	}
	if files, _ := os.ReadDir(dir); len(files) != 1 {
		t.Errorf("余計なファイルが残っている: %v", files)
	}
	fetchMaps(context.Background(), ev, dir)
	if hits != 3 {
		t.Errorf("取得済みの地図を取り直している: %d回", hits)
	}
}
