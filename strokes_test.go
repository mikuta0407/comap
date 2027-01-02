package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestStrokes(t *testing.T) {
	a := newTestApp(t)
	list := func(h ...string) []Stroke {
		t.Helper()
		var st struct{ Strokes []Stroke }
		if err := json.Unmarshal(a.do("GET", "/api/state", "", h...).Body.Bytes(), &st); err != nil {
			t.Fatal(err)
		}
		return st.Strokes
	}
	w := a.do("POST", "/api/strokes", `{"day":2,"map_id":"e123","color":"blue","points":[0,10,20000,-5]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	got := list()
	if len(got) != 1 || got[0].Day != 2 || got[0].MapID != "e123" || got[0].Color != "blue" || fmt.Sprint(got[0].Points) != "[0 10 10000 0]" {
		t.Fatalf("%+v", got)
	}
	for name, body := range map[string]string{
		"日":    `{"day":9,"map_id":"e123","color":"red","points":[0,0,1,1]}`,
		"地図":   `{"day":1,"map_id":"zz","color":"red","points":[0,0,1,1]}`,
		"色":    `{"day":1,"map_id":"e123","color":"url(x)","points":[0,0,1,1]}`,
		"点が無い": `{"day":1,"map_id":"e123","color":"red","points":[]}`,
		"奇数":   `{"day":1,"map_id":"e123","color":"red","points":[0,0,1,1,2]}`,
		"多すぎ":  `{"day":1,"map_id":"e123","color":"red","points":[0` + strings.Repeat(",0", maxStrokePoints*2+1) + `]}`,
	} {
		if w := a.do("POST", "/api/strokes", body); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}

	// 参加していないグループの線は、見えず、消せず、描けない
	if _, err := a.s.db.Exec(`INSERT INTO user_groups(id,name,created_at) VALUES(99,'他',''); UPDATE strokes SET group_id=99`); err != nil {
		t.Fatal(err)
	}
	u := fmt.Sprintf("/api/strokes/%d", got[0].ID)
	a.do("DELETE", u, "")
	var n int
	a.s.db.QueryRow(`SELECT count(*) FROM strokes`).Scan(&n)
	if n != 1 || len(list()) != 0 {
		t.Errorf("他のグループの線: 残り%d、見える%d", n, len(list()))
	}
	if w := a.do("POST", "/api/strokes", `{"day":1,"map_id":"e123","color":"red","points":[0,0,1,1]}`, "X-Comap-Group", "99"); w.Code != 403 {
		t.Errorf("他のグループに描けた: %d", w.Code)
	}
	a.s.db.Exec(`UPDATE strokes SET group_id=1`)
	for range 2 { // 2回目は、ほかの人が先に消していたのと同じ
		if w := a.do("DELETE", u, ""); w.Code != 200 || len(list()) != 0 {
			t.Errorf("消せない: %d", w.Code)
		}
	}

	// 上限
	if _, err := a.s.db.Exec(`WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x+1 FROM c WHERE x<?)
		INSERT INTO strokes(event_id,group_id,day,map_id,color,points,created_at) SELECT 'c109',1,1,'e123','red','[0,0,1,1]','' FROM c`, maxStrokes); err != nil {
		t.Fatal(err)
	}
	if w := a.do("POST", "/api/strokes", `{"day":1,"map_id":"e123","color":"red","points":[0,0,1,1]}`); w.Code != 409 {
		t.Errorf("上限を超えて描けた: %d", w.Code)
	}
}
