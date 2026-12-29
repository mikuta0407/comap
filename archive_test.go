package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchive(t *testing.T) {
	a := newTestApp(t)
	c := a.seed()
	// 次の回に切り替える
	writeEvent(t, a.s.dataDir, "natsu", testEvent, "")
	ev, err := loadEvent(a.s.dataDir, "natsu")
	if err != nil {
		t.Fatal(err)
	}
	a.s.ev, a.s.db = ev, a.s.db.at(ev)
	past := []string{"X-Comap-Event", "c109"}

	if body := a.do("GET", "/api/state", "").Body.String(); strings.Contains(body, `"name":"T"`) || !strings.Contains(body, `"id":"natsu"`) {
		t.Fatalf("今の回に過去のサークルが出る: %s", body)
	}
	if body := a.do("GET", "/api/state", "", past...).Body.String(); !strings.Contains(body, `"name":"T"`) || !strings.Contains(body, "/maps/c109/e123.png") {
		t.Fatalf("過去の回が見られない: %.300s", body)
	}
	if body := a.do("GET", "/archive/c109", "").Body.String(); !strings.Contains(body, "<title>comap C109</title>") {
		t.Error("過去の回のページが出ない")
	}
	for _, id := range []string{"none", "..%2Fevents", "C109"} {
		if w := a.do("GET", "/archive/"+id, ""); w.Code != 302 {
			t.Errorf("/archive/%s: %d", id, w.Code)
		}
	}
	if w := a.do("GET", "/api/state", "", "X-Comap-Event", "../x"); w.Code != 404 {
		t.Errorf("不正なイベント: %d", w.Code)
	}

	// 編集は、画面がどの回でも、そのサークルの回の館と日程に合わせる(natsu は東も3日目も無い)
	url := fmt.Sprintf("/api/circles/%d", c.ID)
	if got := a.circle("PATCH", url, `{"day":3,"area":"東","block":"d"}`); got.Day != 3 || got.Block != "D" {
		t.Errorf("今の回の定義で解釈された: %+v", got)
	}
	if got := a.circle("PUT", url+"/image", pngOf(5, 5)); !fileExists(filepath.Join(a.s.imageDir, "c109", got.Image)) || a.do("GET", "/images/"+got.Image, "").Code != 200 {
		t.Error("画像がその回のディレクトリに入らない")
	}
	if w := a.do("POST", "/api/circles", `{"day":3,"area":"東","block":"ア","num":2,"name":"後から"}`, past...); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if w := a.do("POST", "/api/import", `{"text":"3\t東ア03a\t取り込み"}`, past...); !strings.Contains(w.Body.String(), `"added":1`) {
		t.Fatal(w.Body)
	}
	var n int
	a.s.db.QueryRow(`SELECT count(*) FROM circles WHERE event_id='c109' AND day=3`).Scan(&n)
	if n != 3 {
		t.Errorf("過去の回への追加: %d", n)
	}

	a.do("POST", "/api/circles", `{"day":1,"area":"A館","name":"今"}`)
	a.s.db.Exec(`INSERT INTO circles(name,event_id,group_id) VALUES('x','lost',1),('他の人','secret',NULL)`)
	want := `[{"id":"lost","name":"lost","circles":1,"current":false,"missing":true},` +
		`{"id":"natsu","name":"夏\u003c祭\u003e","circles":1,"current":true,"missing":false},` +
		`{"id":"c109","name":"C109","circles":3,"current":false,"missing":false}]`
	if got := strings.TrimSpace(a.do("GET", "/api/events", "").Body.String()); got != want {
		t.Errorf("一覧:\n%s\n%s", got, want)
	}
	// 定義が無い回のサークルは、違う館として保存せずに断る
	a.s.db.QueryRow(`SELECT id FROM circles WHERE event_id='lost'`).Scan(&n)
	if w := a.do("PATCH", fmt.Sprintf("/api/circles/%d", n), `{"name":"y"}`); w.Code != 400 {
		t.Errorf("定義が無い回の編集: %d", w.Code)
	}
	a.do("DELETE", url, "")
	if fs, _ := os.ReadDir(filepath.Join(a.s.imageDir, "c109")); len(fs) != 0 {
		t.Error("サークルを消しても画像が残る")
	}
}
