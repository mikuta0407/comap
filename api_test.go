package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const testPassword = "correct-horse"

type testApp struct {
	t *testing.T
	s *Server
	h http.Handler
}

func newTestApp(t *testing.T) *testApp {
	t.Helper()
	ev, err := loadEvent(t.TempDir(), "c109")
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(filepath.Join(t.TempDir(), "test.db"), ev)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.bootstrap("admin", testPassword); err != nil {
		t.Fatal(err)
	}
	if err := db.createSession("tok", 1); err != nil {
		t.Fatal(err)
	}
	s := &Server{db: db, ev: ev, dataDir: t.TempDir(), imageDir: t.TempDir()}
	return &testApp{t, s, s.routes()}
}

func (a *testApp) do(method, url, body string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: "tok"})
	r.Header.Set("X-Comap-Group", "1")
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}

func (a *testApp) circle(method, url, body string) Circle {
	a.t.Helper()
	w := a.do(method, url, body)
	if w.Code != 200 {
		a.t.Fatalf("%s %s: %d %s", method, url, w.Code, w.Body)
	}
	var c Circle
	if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
		a.t.Fatal(err)
	}
	return c
}

func (a *testApp) seed() Circle {
	return a.circle("POST", "/api/circles", `{"day":1,"area":"東","block":"ア","num":1,"name":"T","pos_x":0.5,"pos_y":0.5,"map_id":"e123",
		"items":[{"name":"A","price":500},{"name":"B","price":700}]}`)
}

func TestPurchasesFromTwoPeopleBothSurvive(t *testing.T) {
	a := newTestApp(t)
	c := a.seed()
	a.circle("PATCH", fmt.Sprintf("/api/items/%d", c.Items[0].ID), `{"purchased":true}`)
	got := a.circle("PATCH", fmt.Sprintf("/api/items/%d", c.Items[1].ID), `{"purchased":true}`)
	if !got.Items[0].Purchased || !got.Items[1].Purchased {
		t.Fatalf("購入チェックが消えた: %+v", got.Items)
	}
}

func TestPatchKeepsUnsentFields(t *testing.T) {
	a := newTestApp(t)
	c := a.seed()
	url := fmt.Sprintf("/api/circles/%d", c.ID)
	a.circle("PATCH", fmt.Sprintf("/api/items/%d", c.Items[0].ID), `{"purchased":true}`)

	// 購入前の画面から価格を変更し、Bを削除、Cを追加
	got := a.circle("PATCH", url, fmt.Sprintf(`{"name":"T2","items":[{"id":%d,"price":600},{"name":"C"}],"removed_items":[%d]}`,
		c.Items[0].ID, c.Items[1].ID))
	if got.Name != "T2" || got.PosX == nil || got.Area != "東" || len(got.Items) != 2 {
		t.Fatalf("unexpected: %+v", got)
	}
	if it := got.Items[0]; it.ID != c.Items[0].ID || !it.Purchased || it.Price != 600 || it.Name != "A" {
		t.Fatalf("Aが不正: %+v", it)
	}
	if it := got.Items[1]; it.Name != "C" || it.Qty != 1 {
		t.Fatalf("Cが不正: %+v", it)
	}

	// 送っていないアイテムは消えない / null で位置だけ解除できる
	got = a.circle("PATCH", url, `{"items":[],"removed_items":[],"pos_x":null,"pos_y":null,"map_id":null}`)
	if len(got.Items) != 2 || got.PosX != nil || got.MapID != nil {
		t.Fatalf("unexpected: %+v", got)
	}
	// 旧画面(removed_items なし)は従来どおり置き換え
	if got = a.circle("PUT", url, `{"items":[{"name":"D"}]}`); len(got.Items) != 1 || got.Items[0].Name != "D" {
		t.Fatalf("unexpected: %+v", got.Items)
	}
}

func TestPatchErrors(t *testing.T) {
	a := newTestApp(t)
	c := a.seed()
	for _, tc := range []struct {
		url, body string
		want      int
	}{
		{"/api/circles/999", `{"name":"x"}`, 404},
		{"/api/items/999", `{"purchased":true}`, 404},
		{"/api/items/1", `{}`, 400},
		{fmt.Sprintf("/api/circles/%d", c.ID), `{"name":"broken","items":[{"id":1,"price":"x"}]}`, 400},
	} {
		if w := a.do("PATCH", tc.url, tc.body); w.Code != tc.want {
			t.Errorf("%s %s: %d, want %d", tc.url, tc.body, w.Code, tc.want)
		}
	}
	// 途中で失敗した保存は残らない
	cs, _ := a.s.db.listCircles(1)
	if cs[0].Name != "T" || len(cs[0].Items) != 2 {
		t.Fatalf("ロールバックされていない: %+v", cs[0])
	}
}

func TestStateETag(t *testing.T) {
	a := newTestApp(t)
	c := a.seed()
	w := a.do("GET", "/api/state?lite=1", "")
	etag := w.Header().Get("ETag")
	if strings.Contains(w.Body.String(), `"blocks"`) {
		t.Error("lite に blocks が含まれる")
	}
	if w := a.do("GET", "/api/state?lite=1", "", "If-None-Match", "W/"+etag); w.Code != 304 {
		t.Errorf("変更なし: %d", w.Code)
	}
	a.circle("PATCH", fmt.Sprintf("/api/items/%d", c.Items[0].ID), `{"purchased":true}`)
	if w := a.do("GET", "/api/state?lite=1", "", "If-None-Match", etag); w.Code != 200 {
		t.Errorf("変更あり: %d", w.Code)
	}
}

func TestLoginLimitAndCookie(t *testing.T) {
	a := newTestApp(t)
	// httptest の接続元は 192.0.2.1(公開アドレス扱い)なので X-Forwarded-For は無視される
	for i := range loginMaxPerIP {
		if w := a.do("POST", "/api/login", `{"name":"admin","password":"x"}`, "X-Forwarded-For", fmt.Sprintf("198.51.100.%d", i)); w.Code != 401 {
			t.Fatalf("%d回目: %d", i, w.Code)
		}
	}
	if w := a.do("POST", "/api/login", `{"name":"Admin","password":"`+testPassword+`"}`); w.Code != 429 {
		t.Fatalf("制限されない: %d", w.Code)
	}
	if ok, limited := a.s.logins.try("192.0.2.1", time.Now().Add(loginWindow), func() bool { return true }); !ok || limited {
		t.Fatal("時間経過で解除されない")
	}
	for origin, secure := range map[string]bool{"https://example.com": true, "http://127.0.0.1:8080": false} {
		w := a.do("POST", "/api/login", `{"name":"Admin","password":"`+testPassword+`"}`, "Origin", origin)
		if w.Code != 200 || w.Result().Cookies()[0].Secure != secure {
			t.Errorf("%s: %d %v", origin, w.Code, w.Header())
		}
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "172.18.0.1:1234"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 198.51.100.7")
	if got := clientIP(r); got != "198.51.100.7" {
		t.Errorf("proxy経由: %s", got)
	}
	r.RemoteAddr = "203.0.113.5:1234"
	if got := clientIP(r); got != "203.0.113.5" {
		t.Errorf("直接接続: %s", got)
	}
}

func TestSessionExpires(t *testing.T) {
	a := newTestApp(t)
	a.s.db.Exec(`UPDATE sessions SET created_at=?`, time.Now().AddDate(0, 0, -89).Format(time.RFC3339))
	if a.s.db.sessionUser("tok") == nil {
		t.Error("期限内なのに失効")
	}
	a.s.db.Exec(`UPDATE sessions SET created_at=?`, time.Now().AddDate(0, 0, -91).Format(time.RFC3339))
	if a.s.db.sessionUser("tok") != nil {
		t.Error("期限切れが有効")
	}
}

func TestImport(t *testing.T) {
	a := newTestApp(t)
	run := func(text string) (res struct {
		Added, Skipped int
		Errors         []string
	}) {
		t.Helper()
		body, _ := json.Marshal(map[string]string{"text": text})
		w := a.do("POST", "/api/import", string(body))
		if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		return
	}
	text := "１日目\t東ア０１ａ\t全角\t絶対\t\t新刊\t\t\n" +
		"1,東ア−02b,カンマ,絶対,,新刊,既刊\n" +
		"1,南Ａ03a,\"引用,符\",,,\"x,y\"\n" +
		"2\t東a04\t大文字化\n" +
		"1\t東ア01a\t全角\n" +
		"4\t東ア01a\t日が不正\n"
	if r := run(text); r.Added != 4 || r.Skipped != 1 || len(r.Errors) != 1 {
		t.Fatalf("1回目: %+v", r)
	}
	if r := run(text); r.Added != 0 || r.Skipped != 5 {
		t.Fatalf("2回目: %+v", r)
	}
	cs, _ := a.s.db.listCircles(1)
	got := map[string]string{}
	for _, c := range cs {
		got[c.Name] = fmt.Sprintf("%d%s%s%d%s|%s", c.Day, c.Area, c.Block, c.Num, c.Side, c.Note)
	}
	for name, want := range map[string]string{
		"全角": "1東ア1a|新刊", "カンマ": "1東ア2b|新刊,既刊", "引用,符": "1南a3a|x,y", "大文字化": "2東A4|",
	} {
		if got[name] != want {
			t.Errorf("%s: %q, want %q", name, got[name], want)
		}
	}
}

func TestImportOnlineCategory(t *testing.T) {
	a := newTestApp(t)
	body, _ := json.Marshal(map[string]string{"text": "1\t東ア01a\tA\t通販・DLあり\n1\t東ア02a\tB\t通販\n1\t東ア03a\tC\tDL\n1\t東ア04a\tD\tご挨拶"})
	a.do("POST", "/api/import", string(body))
	cs, _ := a.s.db.listCircles(1)
	if len(cs) != 4 {
		t.Fatalf("%d件", len(cs))
	}
	want := map[string]string{"A": "online", "B": "online", "C": "dl", "D": "greet"}
	for _, c := range cs {
		if c.Category != want[c.Name] {
			t.Errorf("%s: %s", c.Name, c.Category)
		}
	}
}

func TestSoldOut(t *testing.T) {
	a := newTestApp(t)
	a.do("POST", "/api/circles", `{"name":"A","area":"東","block":"ア","num":1}`)
	for _, c := range [][2]string{{"soldout", "soldout"}, {"done", "done"}, {"zzz", "auto"}} {
		cs, _ := a.s.db.listCircles(1)
		a.do("PATCH", fmt.Sprintf("/api/circles/%d", cs[0].ID), `{"done_override":"`+c[0]+`"}`)
		if cs, _ = a.s.db.listCircles(1); cs[0].DoneOverride != c[1] {
			t.Errorf("%s: %s", c[0], cs[0].DoneOverride)
		}
	}
}

func TestItemSoldOut(t *testing.T) {
	a := newTestApp(t)
	c := a.circle("POST", "/api/circles", `{"name":"A","area":"東","block":"ア","num":1,"items":[{"name":"x","soldout":true},{"name":"y","soldout":true,"purchased":true}]}`)
	check := func(c *Circle, i int, bought, sold bool, what string) {
		t.Helper()
		if it := c.Items[i]; it.Purchased != bought || it.SoldOut != sold {
			t.Errorf("%s: %+v", what, it)
		}
	}
	check(&c, 0, false, true, "完売で登録")
	check(&c, 1, true, false, "購入済みが優先")
	curl, id := fmt.Sprintf("/api/circles/%d", c.ID), c.Items[0].ID
	c = a.circle("PATCH", curl, fmt.Sprintf(`{"items":[{"id":%d,"name":"z"}],"removed_items":[]}`, id))
	check(&c, 0, false, true, "ほかの項目だけの変更")
	c = a.circle("PATCH", fmt.Sprintf("/api/items/%d", id), `{"purchased":true}`)
	check(&c, 0, true, false, "購入チェックで完売は消える")
	c = a.circle("PATCH", curl, fmt.Sprintf(`{"items":[{"id":%d,"purchased":false,"soldout":true}],"removed_items":[]}`, id))
	check(&c, 0, false, true, "完売に変える")
}

func TestDuplicateCircle(t *testing.T) {
	a := newTestApp(t)
	post := func(body string, code int, what string) {
		t.Helper()
		if w := a.do("POST", "/api/circles", body); w.Code != code {
			t.Errorf("%s: %d %s", what, w.Code, w.Body)
		}
	}
	post(`{"day":1,"name":"A","area":"東","block":"ア","num":1,"side":"a"}`, 200, "最初")
	post(`{"day":1,"name":"A","area":"東","block":"ア","num":1,"side":"A"}`, 409, "同じもの")
	post(`{"day":2,"name":"A","area":"東","block":"ア","num":1,"side":"a"}`, 200, "別の日")
	post(`{"day":1,"name":"A","area":"東","block":"ア","num":1,"side":"b"}`, 200, "別のスペース")
	post(`{"day":1,"name":"B","area":"東","block":"ア","num":1,"side":"a"}`, 200, "別の名前")
	if cs, _ := a.s.db.listCircles(1); len(cs) != 4 {
		t.Errorf("%d件", len(cs))
	}
}

func TestPriority(t *testing.T) {
	a := newTestApp(t)
	c := a.circle("POST", "/api/circles", `{"name":"A","area":"東","block":"ア","num":1,"priority":3}`)
	u := fmt.Sprintf("/api/circles/%d", c.ID)
	for _, p := range []struct {
		body string
		want int
	}{{`{"note":"x"}`, 3}, {`{"priority":12}`, 12}, {`{"priority":-1}`, 0}} {
		if got := a.circle("PATCH", u, p.body); got.Priority != p.want {
			t.Errorf("%s: %d", p.body, got.Priority)
		}
	}
}

func TestSetPriorities(t *testing.T) {
	a := newTestApp(t)
	x := a.circle("POST", "/api/circles", `{"name":"A","priority":1}`)
	y := a.circle("POST", "/api/circles", `{"name":"B"}`)
	other := a.circle("POST", "/api/circles", `{"name":"C","priority":5}`)
	if _, err := a.s.db.Exec(`INSERT INTO user_groups(id,name,created_at) VALUES(99,'他','')`); err != nil {
		t.Fatal(err)
	}
	a.s.db.Exec(`UPDATE circles SET group_id=99 WHERE id=?`, other.ID)
	w := a.do("PATCH", "/api/circles", fmt.Sprintf(`{"priorities":{"%d":2,"%d":1,"%d":9,"12345":3}}`, x.ID, y.ID, other.ID))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	cs, _ := a.s.db.listCircles(1, 99)
	for _, c := range cs {
		if want := map[string]int{"A": 2, "B": 1, "C": 5}[c.Name]; c.Priority != want {
			t.Errorf("%s: %d", c.Name, c.Priority)
		}
	}
}

func TestCombinedSpace(t *testing.T) {
	a := newTestApp(t)
	body, _ := json.Marshal(map[string]string{"text": "1\t東ア01ab\tA\n1\t東ア０２ＡＢ\tB\n1\t東ア03b\tC\n1\t東ア04\tD\n1\t東ア05ba\tE\n1\t東ア06abc\tF"})
	a.do("POST", "/api/import", string(body))
	a.do("POST", "/api/circles", `{"name":"G","area":"東","block":"ア","num":7,"side":"AB"}`)
	a.do("POST", "/api/circles", `{"name":"H","area":"東","block":"ア","num":8,"side":"zz"}`)
	cs, _ := a.s.db.listCircles(1)
	got := map[string]string{}
	for _, c := range cs {
		got[c.Name] = fmt.Sprintf("%s%d%s", c.Block, c.Num, c.Side)
	}
	want := map[string]string{"A": "ア1ab", "B": "ア2ab", "C": "ア3b", "D": "ア4", "G": "ア7ab", "H": "ア8"}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestCircleURL(t *testing.T) {
	for in, want := range map[string]string{
		"":                              "",
		" https://example.com/a?b=c#d ": "https://example.com/a?b=c#d",
		"http://example.com":            "http://example.com",
		"example.com/おしながき":             "https://example.com/%E3%81%8A%E3%81%97%E3%81%AA%E3%81%8C%E3%81%8D",
		"HTTPS://example.com":           "https://example.com",
	} {
		if got, err := normalizeURL(in); err != nil || got != want {
			t.Errorf("%q → %q, %v(期待 %q)", in, got, err, want)
		}
	}
	for _, in := range []string{"javascript:alert(1)", "javascript://example.com/%0aalert(1)", "data:text/html,x", "ftp://example.com", "https://", "お品書き https://example.com"} {
		if got, err := normalizeURL(in); err == nil {
			t.Errorf("%q が通った: %q", in, got)
		}
	}

	a := newTestApp(t)
	c := a.want(a.as("tok", 1, "POST", "/api/circles", `{"name":"x","url":"example.com/x"}`), 200, "追加")
	path := fmt.Sprintf("/api/circles/%v", c["id"])
	if got := a.want(a.as("tok", 1, "PATCH", path, `{"note":"n"}`), 200, "別の項目")["url"]; got != "https://example.com/x" {
		t.Errorf("url が変わった: %v", got)
	}
	a.want(a.as("tok", 1, "PATCH", path, `{"url":"javascript:alert(1)"}`), 400, "不正な URL")
	a.want(a.as("tok", 1, "POST", "/api/circles", `{"name":"y","url":"javascript:alert(1)"}`), 400, "不正な URL で追加")
	state := a.want(a.as("tok", 1, "GET", "/api/state", ""), 200, "state")["circles"].([]any)
	found := 0
	for _, x := range state {
		if x := x.(map[string]any); x["name"] == "y" {
			t.Error("不正な URL のサークルが追加された")
		} else if x["id"] == c["id"] && x["url"] == "https://example.com/x" {
			found++
		}
	}
	if found != 1 {
		t.Errorf("state: %v", state)
	}
	if got := a.want(a.as("tok", 1, "PATCH", path, `{"url":""}`), 200, "消す")["url"]; got != "" {
		t.Errorf("消えない: %v", got)
	}
}
