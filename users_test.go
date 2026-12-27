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

func (a *testApp) signup() string {
	a.t.Helper()
	return a.want(a.as("tok", 0, "POST", "/api/invites", ""), 200, "登録リンク")["token"].(string)
}

func (a *testApp) register(name string) (token string) {
	a.t.Helper()
	w := a.as("", 0, "POST", "/api/register", fmt.Sprintf(`{"token":%q,"name":%q,"password":"password-%s"}`, a.signup(), name, name))
	a.want(w, 200, name+" の登録")
	return w.Result().Cookies()[0].Value
}

func (a *testApp) join(token, invite string, code int) {
	a.t.Helper()
	a.want(a.as(token, 0, "POST", "/api/join", fmt.Sprintf(`{"token":%q}`, invite)), code, "参加")
}

func TestOtherGroupsAreInvisible(t *testing.T) {
	a := newTestApp(t)
	c := a.seed() // グループ1
	bob := a.register("bob")
	a.join(bob, a.invite("tok", 1), 200)
	gid := int64(a.want(a.as(bob, 0, "POST", "/api/groups", `{"name":"別グループ"}`), 200, "作成")["id"].(float64))
	carol := a.register("carol") // グループ1には参加しない
	a.join(carol, a.invite(bob, gid), 200)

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
	if g := st["group"].(map[string]any); g["name"] != "carol" || g["mine"] != true || len(st["circles"].([]any)) != 0 || len(st["groups"].([]any)) != 2 {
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
	for _, m := range [][2]string{{"POST", "/api/blocks"}, {"PUT", "/api/blocks/1"}, {"DELETE", "/api/blocks/1"}, {"GET", "/api/users"}, {"POST", "/api/users/1/reset"}, {"POST", "/api/invites"}, {"DELETE", "/api/invites/1"}} {
		a.want(a.as(bob, 1, m[0], m[1], `{}`), 403, "管理者でない人の "+m[1])
	}

	// 全グループ表示には、参加しているグループのものだけが入る。追加先は1つに決めないと拒否する
	stateAll := func(token string) map[string]any {
		r := httptest.NewRequest("GET", "/api/state", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		r.Header.Set("X-Comap-Group", "all")
		w := httptest.NewRecorder()
		a.h.ServeHTTP(w, r)
		return a.want(w, 200, "全グループ")
	}
	made := a.want(a.as(bob, gid, "POST", "/api/circles", `{"name":"別","group_id":1}`), 200, "追加")
	if int64(made["group_id"].(float64)) != gid {
		t.Errorf("本文の group_id が使われた: %v", made)
	}
	a.want(a.as(bob, gid, "PATCH", fmt.Sprintf("/api/circles/%v", made["id"]), `{"group_id":1}`), 200, "更新")
	groupsSeen := func(st map[string]any) (out []int64) {
		for _, c := range st["circles"].([]any) {
			out = append(out, int64(c.(map[string]any)["group_id"].(float64)))
		}
		return out
	}
	if st := stateAll(bob); st["all"] != true || st["group"] != nil || fmt.Sprint(groupsSeen(st)) != fmt.Sprint([]int64{gid, 1}) {
		t.Errorf("bob の全グループ: %v %v", st["all"], groupsSeen(st))
	}
	if got := groupsSeen(stateAll(carol)); len(got) != 1 || got[0] != gid {
		t.Errorf("carol に他グループが見える: %v", got)
	}
	if st := stateAll("tok"); st["all"] != false || st["group"] == nil {
		t.Errorf("1グループだけの人: %v", st["all"])
	}
	r := httptest.NewRequest("POST", "/api/circles", strings.NewReader(`{"name":"x"}`))
	r.AddCookie(&http.Cookie{Name: sessionCookie, Value: bob})
	r.Header.Set("X-Comap-Group", "all")
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	a.want(w, 403, "追加先を決めずに追加")

	// 外された人は、すぐに見られなくなる
	a.want(a.as("tok", 1, "DELETE", "/api/groups/1/members/2", ""), 200, "外す")
	a.want(a.as(bob, 1, "PATCH", iurl, `{"purchased":false}`), 404, "外された後")
	a.want(a.as("tok", 1, "DELETE", "/api/groups/1/members/1", ""), 400, "自分の名前のグループから抜ける")
	a.want(a.as(bob, gid, "DELETE", fmt.Sprintf("/api/groups/%d/members/2", gid), ""), 400, "最後のオーナーが抜ける")
}

func TestInvites(t *testing.T) {
	a := newTestApp(t)
	signup, group := a.signup(), a.invite("tok", 1)
	register := func(token, name, pw string) *httptest.ResponseRecorder {
		return a.as("", 0, "POST", "/api/register", fmt.Sprintf(`{"token":%q,"name":%q,"password":%q}`, token, name, pw))
	}
	a.want(register(signup, "short", "123456789"), 400, "短いパスワード")
	a.want(register(signup, " ", "0123456789"), 400, "空の名前")
	a.want(register(signup, "ADMIN", "0123456789"), 409, "使用済みの名前")
	a.want(register("nope", "x", "0123456789"), 410, "無いトークン")
	// 2種類のリンクは、互いの代わりにならない
	a.want(register(group, "x", "0123456789"), 410, "参加リンクで登録")
	a.join("tok", signup, 410)
	a.join("", group, 401)
	for _, tok := range []string{signup, group} {
		a.want(a.as("", 0, "POST", "/api/reset", fmt.Sprintf(`{"token":%q,"password":"0123456789"}`, tok)), 410, "別のリンクで再設定")
	}

	// 登録しただけでは、自分の名前のグループにしか入らない
	bob := a.register("bob")
	st := a.want(a.as(bob, 0, "GET", "/api/state", ""), 200, "state")
	if g := st["group"].(map[string]any); g["name"] != "bob" || g["mine"] != true || g["role"] != "owner" || len(st["groups"].([]any)) != 1 {
		t.Fatalf("登録直後のグループ: %v", st["groups"])
	}
	a.join(bob, group, 200)
	a.join(bob, group, 200) // 参加済み
	a.join("tok", group, 200)

	var id, uses int64
	a.s.db.QueryRow(`SELECT id,uses FROM invites WHERE token_hash=?`, tokenHash(group)).Scan(&id, &uses)
	if uses != 1 {
		t.Errorf("使用回数 %d", uses)
	}
	var raw int
	a.s.db.QueryRow(`SELECT count(*) FROM invites WHERE token_hash IN (?,?)`, signup, group).Scan(&raw)
	if raw != 0 {
		t.Error("トークンがそのまま保存されている")
	}
	carol := a.register("carol")
	a.want(a.as("tok", 1, "DELETE", fmt.Sprintf("/api/invites/%d", id), ""), 200, "登録リンクの取り消しでは消えない")
	a.join(carol, group, 200)
	a.want(a.as("tok", 1, "DELETE", fmt.Sprintf("/api/groups/1/invites/%d", id), ""), 200, "取り消し")
	a.join(carol, group, 410)
	a.s.db.QueryRow(`SELECT id FROM invites WHERE token_hash=?`, tokenHash(signup)).Scan(&id)
	a.want(a.as("tok", 1, "DELETE", fmt.Sprintf("/api/invites/%d", id), ""), 200, "取り消し")
	a.want(register(signup, "late", "0123456789"), 410, "取り消し後")

	signup = a.signup()
	a.s.db.Exec(`UPDATE invites SET expires_at='2020-01-01T00:00:00Z'`)
	a.want(register(signup, "late", "0123456789"), 410, "期限切れ")
	signup = a.signup()
	a.s.db.Exec(`UPDATE invites SET uses=max_uses`)
	a.want(register(signup, "late", "0123456789"), 410, "上限")
	if us, _ := a.s.db.listUsers(); len(us) != 3 {
		t.Errorf("失敗した登録でユーザーが増えた: %v", us)
	}
}

// 「最初のグループ」があった版の DB を開くと、管理者の名前のグループに変わる
func TestPersonalGroupsForExistingUsers(t *testing.T) {
	a := newTestApp(t)
	a.seed()
	a.register("bob")
	a.s.db.Exec(`DELETE FROM user_groups WHERE id>1; UPDATE user_groups SET personal_of=NULL, name='最初のグループ'`)
	check := func() {
		t.Helper()
		if err := a.s.db.ensurePersonalGroups(); err != nil {
			t.Fatal(err)
		}
		for uid, name := range map[int64]string{1: "admin", 2: "bob"} {
			gs, _ := a.s.db.groupsOf(uid)
			if len(gs) != 1 || gs[0].Name != name || !gs[0].Mine || gs[0].Role != "owner" {
				t.Fatalf("%s: %+v", name, gs)
			}
		}
	}
	check()
	check() // 起動のたびに増えない
	if cs, _ := a.s.db.listCircles(1); len(cs) != 1 {
		t.Fatalf("サークルが残っていない: %+v", cs)
	}
}

func TestPasswords(t *testing.T) {
	a := newTestApp(t)
	bob := a.register("bob")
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

func TestRasterSetting(t *testing.T) {
	a := newTestApp(t)
	bob := a.register("bob")
	raster := func(token string) any {
		return a.want(a.as(token, 0, "GET", "/api/state", ""), 200, "state")["me"].(map[string]any)["raster"]
	}
	a.want(a.as(bob, 0, "PATCH", "/api/me", `{"raster":true}`), 200, "設定")
	a.want(a.as(bob, 0, "PATCH", "/api/me", `{}`), 200, "項目なしでは変わらない")
	if raster(bob) != true || raster("tok") != nil {
		t.Errorf("bob %v, admin %v", raster(bob), raster("tok"))
	}
	a.want(a.as(bob, 0, "PATCH", "/api/me", `{"raster":false}`), 200, "戻す")
	if raster(bob) != nil {
		t.Error("戻らない")
	}
	a.want(a.as("", 0, "PATCH", "/api/me", `{"raster":true}`), 401, "未ログイン")
}
