package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// as は指定したセッションとグループでリクエストする
func (a *testApp) as(token string, group int64, method, url, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, strings.NewReader(body))
	if token != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	r.Header.Set("X-Comap-Group", fmt.Sprint(group))
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}

func (a *testApp) want(w *httptest.ResponseRecorder, code int, what string) map[string]any {
	a.t.Helper()
	if w.Code != code {
		a.t.Fatalf("%s: %d, want %d: %s", what, w.Code, code, w.Body)
	}
	out := map[string]any{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return out
}

func (a *testApp) invite(token string, group int64) string {
	a.t.Helper()
	return a.want(a.as(token, group, "POST", fmt.Sprintf("/api/groups/%d/invites", group), ""), 200, "招待")["token"].(string)
}

func (a *testApp) register(invite, name string) (token string) {
	a.t.Helper()
	w := a.as("", 0, "POST", "/api/join", fmt.Sprintf(`{"token":%q,"register":true,"name":%q,"password":"password-%s"}`, invite, name, name))
	a.want(w, 200, name+" の登録")
	return w.Result().Cookies()[0].Value
}

func TestOtherGroupsAreInvisible(t *testing.T) {
	a := newTestApp(t)
	c := a.seed() // グループ1
	bob := a.register(a.invite("tok", 1), "bob")
	gid := int64(a.want(a.as(bob, 0, "POST", "/api/groups", `{"name":"別グループ"}`), 200, "作成")["id"].(float64))
	carol := a.register(a.invite(bob, gid), "carol") // グループ2だけに参加

	curl, iurl := fmt.Sprintf("/api/circles/%d", c.ID), fmt.Sprintf("/api/items/%d", c.Items[0].ID)
	a.want(a.as(carol, 1, "PATCH", curl, `{"name":"改ざん"}`), 404, "他グループの更新")
	a.want(a.as(carol, 1, "PUT", curl, `{"items":[]}`), 404, "他グループの置き換え")
	a.want(a.as(carol, 1, "PATCH", iurl, `{"purchased":true}`), 404, "他グループの購入チェック")
	a.as(carol, 1, "DELETE", curl, "")
	a.want(a.as(carol, 1, "POST", "/api/circles", `{"name":"x"}`), 403, "他グループへの追加")
	a.want(a.as(carol, 1, "POST", "/api/import", `{"text":"1\t東ア01a\tx"}`), 403, "他グループへの取り込み")
	for _, m := range [][2]string{{"GET", ""}, {"PATCH", ""}, {"POST", "/invites"}, {"DELETE", "/invites/1"}, {"DELETE", "/members/1"}, {"PATCH", "/members/1"}} {
		a.want(a.as(carol, 1, m[0], "/api/groups/1"+m[1], `{"name":"x","role":"owner"}`), 404, "他グループの "+m[0]+m[1])
	}
	st := a.want(a.as(carol, 1, "GET", "/api/state", ""), 200, "state")
	if g := st["group"].(map[string]any); int64(g["id"].(float64)) != gid || len(st["circles"].([]any)) != 0 || len(st["groups"].([]any)) != 1 {
		t.Fatalf("他グループが見える: %v", st["group"])
	}
	if cs, _ := a.s.db.listCircles(1); len(cs) != 1 || cs[0].Name != "T" || cs[0].Items[0].Purchased {
		t.Fatalf("変更された: %+v", cs)
	}

	// 参加者なら共有できる。ただしメンバーの管理やブロック枠の変更はできない
	a.want(a.as(bob, 1, "PATCH", iurl, `{"purchased":true}`), 200, "参加者の購入チェック")
	a.want(a.as(bob, 1, "POST", "/api/groups/1/invites", ""), 403, "メンバーの招待")
	a.want(a.as(bob, 1, "PATCH", "/api/groups/1/members/2", `{"role":"owner"}`), 403, "自分をオーナーに")
	a.want(a.as(bob, 1, "DELETE", "/api/groups/1/members/1", ""), 403, "オーナーを外す")
	for _, m := range [][2]string{{"POST", "/api/blocks"}, {"PUT", "/api/blocks/1"}, {"DELETE", "/api/blocks/1"}, {"GET", "/api/users"}, {"POST", "/api/users/1/reset"}} {
		a.want(a.as(bob, 1, m[0], m[1], `{}`), 403, "管理者でない人の "+m[1])
	}

	// 外された人は、すぐに見られなくなる
	a.want(a.as("tok", 1, "DELETE", "/api/groups/1/members/2", ""), 200, "外す")
	a.want(a.as(bob, 1, "PATCH", iurl, `{"purchased":false}`), 404, "外された後")
	a.want(a.as("tok", 1, "DELETE", "/api/groups/1/members/1", ""), 400, "最後のオーナーが抜ける")
}

func TestInvites(t *testing.T) {
	a := newTestApp(t)
	inv := a.invite("tok", 1)
	join := func(token, name, pw string) *httptest.ResponseRecorder {
		return a.as("", 0, "POST", "/api/join", fmt.Sprintf(`{"token":%q,"register":true,"name":%q,"password":%q}`, token, name, pw))
	}
	a.want(join(inv, "short", "123456789"), 400, "短いパスワード")
	a.want(join(inv, " ", "0123456789"), 400, "空の名前")
	a.want(join(inv, "ADMIN", "0123456789"), 409, "使用済みの名前")
	a.want(join("nope", "x", "0123456789"), 410, "無いトークン")
	a.want(a.as("", 0, "POST", "/api/join", fmt.Sprintf(`{"token":%q}`, inv)), 401, "未ログインで参加")
	a.want(a.as("", 0, "POST", "/api/reset", fmt.Sprintf(`{"token":%q,"password":"0123456789"}`, inv)), 410, "招待で再設定")
	a.register(inv, "bob")
	a.want(a.as("tok", 0, "POST", "/api/join", fmt.Sprintf(`{"token":%q}`, inv)), 200, "参加済みの人")

	var id, uses int64
	a.s.db.QueryRow(`SELECT id,uses FROM invites`).Scan(&id, &uses)
	if uses != 1 {
		t.Errorf("使用回数 %d", uses)
	}
	var raw int
	a.s.db.QueryRow(`SELECT count(*) FROM invites WHERE token_hash=?`, inv).Scan(&raw)
	if raw != 0 {
		t.Error("トークンがそのまま保存されている")
	}
	a.want(a.as("tok", 1, "DELETE", fmt.Sprintf("/api/groups/1/invites/%d", id), ""), 200, "取り消し")
	a.want(join(inv, "late", "0123456789"), 410, "取り消し後")

	inv = a.invite("tok", 1)
	a.s.db.Exec(`UPDATE invites SET expires_at='2020-01-01T00:00:00Z'`)
	a.want(join(inv, "late", "0123456789"), 410, "期限切れ")
	inv = a.invite("tok", 1)
	a.s.db.Exec(`UPDATE invites SET uses=max_uses`)
	a.want(join(inv, "late", "0123456789"), 410, "上限")
	if us, _ := a.s.db.listUsers(); len(us) != 2 {
		t.Errorf("失敗した登録でユーザーが増えた: %v", us)
	}
}

func TestPasswords(t *testing.T) {
	a := newTestApp(t)
	bob := a.register(a.invite("tok", 1), "bob")
	a.want(a.as(bob, 1, "POST", "/api/password", `{"current":"wrong","password":"new-password-1"}`), 403, "今のパスワード違い")
	a.s.db.createSession("other", 2)
	a.want(a.as(bob, 1, "POST", "/api/password", `{"current":"password-bob","password":"new-password-1"}`), 200, "変更")
	a.want(a.as(bob, 1, "GET", "/api/state", ""), 200, "変更した端末")
	a.want(a.as("other", 1, "GET", "/api/state", ""), 401, "ほかの端末")

	link := a.want(a.as("tok", 1, "POST", "/api/users/2/reset", ""), 200, "再設定リンク")["token"].(string)
	body := fmt.Sprintf(`{"token":%q,"password":"new-password-2"}`, link)
	a.want(a.as("tok", 1, "POST", "/api/join", body), 410, "再設定リンクで参加")
	a.want(a.as("", 0, "POST", "/api/reset", body), 200, "再設定")
	a.want(a.as("", 0, "POST", "/api/reset", body), 410, "再利用")
	a.want(a.as(bob, 1, "GET", "/api/state", ""), 401, "再設定前のセッション")
	a.want(a.as("", 0, "POST", "/api/login", `{"name":"BOB","password":"new-password-2"}`), 200, "新しいパスワード")
	a.want(a.as("", 0, "POST", "/api/login", `{"name":"nobody","password":"new-password-2"}`), 401, "いない人")
}

// ユーザーの区別が無かった頃の DB を開いても、リストが最初のグループに引き継がれる
func TestUpgradeFromSharedPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "comap.db")
	old, _ := sql.Open("sqlite", path)
	if _, err := old.Exec(schema + `INSERT INTO circles(day,name) VALUES(1,'前から');
		INSERT INTO items(circle_id,name) VALUES(1,'本'); INSERT INTO sessions VALUES('old','2099-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	ev, _ := loadEvent(t.TempDir(), "c109")
	db, err := openDB(path, ev)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.bootstrap("admin", ""); err == nil {
		t.Error("パスワード無しで作れた")
	}
	if _, err := db.bootstrap("admin", "short"); err == nil {
		t.Error("短いパスワードで作れた")
	}
	if created, err := db.bootstrap("admin", testPassword); !created || err != nil {
		t.Fatal(created, err)
	}
	if created, _ := db.bootstrap("other", ""); created {
		t.Error("2人目の管理者が作られた")
	}
	if cs, _ := db.listCircles(1); len(cs) != 1 || cs[0].Name != "前から" || len(cs[0].Items) != 1 {
		t.Fatalf("引き継がれていない: %+v", cs)
	}
	if db.sessionUser("old") != nil {
		t.Error("ユーザーの無いセッションが有効")
	}
}
