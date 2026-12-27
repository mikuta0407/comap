package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
)

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, loginMaxBodySize)).Decode(v); err != nil {
		apiError(w, 400, errors.New("リクエストの形式が不正です"))
		return false
	}
	return true
}

func pathID(r *http.Request, name string) int64 {
	id, _ := strconv.ParseInt(r.PathValue(name), 10, 64)
	return id
}

func done(w http.ResponseWriter, err error) {
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// currentGroup は、画面が選んでいるグループ(X-Comap-Group)を返す。
// タブごとに違うグループを開けるよう、セッションではなくリクエストで受け取る。
// 参加していないグループなら nil。strict でなければ最初のグループで代用する。
func (s *Server) currentGroup(r *http.Request, groups []Group, strict bool) *Group {
	want, _ := strconv.ParseInt(r.Header.Get("X-Comap-Group"), 10, 64)
	for i := range groups {
		if groups[i].ID == want {
			return &groups[i]
		}
	}
	if !strict && len(groups) > 0 {
		return &groups[0]
	}
	return nil
}

// writeGroup は追加先のグループを返す。取り違えを防ぐため、必ず明示されたものだけを使う。
func (s *Server) writeGroup(w http.ResponseWriter, r *http.Request) (int64, bool) {
	groups, err := s.db.groupsOf(userOf(r).ID)
	if err != nil {
		apiError(w, 500, err)
		return 0, false
	}
	g := s.currentGroup(r, groups, true)
	if g == nil {
		apiError(w, 403, errNoGroup)
		return 0, false
	}
	return g.ID, true
}

func (s *Server) apiCreateGroup(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name string }
	if !readJSON(w, r, &req) {
		return
	}
	name, err := cleanName(req.Name, "グループ名")
	if err != nil {
		saveError(w, err)
		return
	}
	id, err := s.db.createGroup(name, userOf(r).ID)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"id": id})
}

// inGroup は、グループの参加者(owner なら所有者)だけに処理を許す
func (s *Server) inGroup(owner bool, next func(http.ResponseWriter, *http.Request, int64)) http.HandlerFunc {
	return s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
		gid := pathID(r, "id")
		role, err := s.db.roleIn(gid, userOf(r).ID)
		if err == nil && owner && role != "owner" {
			err = errForbidden
		}
		if err != nil {
			saveError(w, err)
			return
		}
		next(w, r, gid)
	})
}

func (s *Server) apiGroup(w http.ResponseWriter, r *http.Request, gid int64) {
	members, err := s.db.listMembers(gid)
	if err != nil {
		saveError(w, err)
		return
	}
	out := map[string]any{"members": members}
	if role, _ := s.db.roleIn(gid, userOf(r).ID); role == "owner" {
		if out["invites"], err = s.db.listInvites(&gid); err != nil {
			saveError(w, err)
			return
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) apiRenameGroup(w http.ResponseWriter, r *http.Request, gid int64) {
	var req struct{ Name string }
	if !readJSON(w, r, &req) {
		return
	}
	name, err := cleanName(req.Name, "グループ名")
	if err == nil {
		err = s.db.renameGroup(gid, name)
	}
	done(w, err)
}

func (s *Server) apiChangeRole(w http.ResponseWriter, r *http.Request, gid int64) {
	var req struct{ Role string }
	if !readJSON(w, r, &req) {
		return
	}
	if req.Role != "owner" && req.Role != "member" {
		apiError(w, 400, errors.New("role が不正です"))
		return
	}
	done(w, s.db.changeMember(gid, pathID(r, "uid"), req.Role))
}

// apiRemoveMember は、オーナーなら誰でも外せる。それ以外の人は自分が抜けるときだけ使える。
func (s *Server) apiRemoveMember(w http.ResponseWriter, r *http.Request, gid int64) {
	me, uid := userOf(r).ID, pathID(r, "uid")
	if role, _ := s.db.roleIn(gid, me); role != "owner" && uid != me {
		saveError(w, errForbidden)
		return
	}
	done(w, s.db.changeMember(gid, uid, ""))
}

func (s *Server) apiCreateInvite(w http.ResponseWriter, r *http.Request, gid int64) {
	token, expires, err := s.db.createInvite(&gid, nil, &userOf(r).ID)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"token": token, "expires_at": expires})
}

func (s *Server) apiDeleteInvite(w http.ResponseWriter, r *http.Request, gid int64) {
	done(w, s.db.deleteInvite(&gid, pathID(r, "iid")))
}

/* ---- リンクを開いた人(登録と再設定は未ログインで使う) ---- */

func (s *Server) apiInviteInfo(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token string }
	if !readJSON(w, r, &req) {
		return
	}
	info, err := findInvite(s.db, req.Token)
	if err != nil {
		saveError(w, err)
		return
	}
	out := map[string]any{"kind": info.Kind, "group": info.GroupName, "user": info.UserName, "me": ""}
	if u := s.sessionUser(r); u != nil {
		out["me"] = u.Name
	}
	writeJSON(w, 200, out)
}

// apiRegister は登録リンクでユーザーを作り、そのままログインする
func (s *Server) apiRegister(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token, Name, Password string }
	if !readJSON(w, r, &req) {
		return
	}
	name, err := cleanName(req.Name, "名前")
	if err == nil {
		err = validPassword(req.Password)
	}
	if err != nil {
		saveError(w, err)
		return
	}
	uid, err := s.db.register(req.Token, name, req.Password)
	if err != nil {
		saveError(w, err)
		return
	}
	if s.startSession(w, r, uid) {
		done(w, nil)
	}
}

// apiJoin は、ログイン中の人を参加リンクのグループに入れる
func (s *Server) apiJoin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token string }
	if !readJSON(w, r, &req) {
		return
	}
	gid, err := s.db.join(req.Token, userOf(r).ID)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]int64{"group": gid})
}

func (s *Server) apiResetPassword(w http.ResponseWriter, r *http.Request) {
	var req struct{ Token, Password string }
	if !readJSON(w, r, &req) {
		return
	}
	if err := validPassword(req.Password); err != nil {
		saveError(w, err)
		return
	}
	uid, err := s.db.resetPassword(req.Token, req.Password)
	if err != nil {
		saveError(w, err)
		return
	}
	if s.startSession(w, r, uid) {
		done(w, nil)
	}
}

/* ---- アカウント ---- */

// apiUpdateMe は、どの端末でも同じにしたい本人の設定を保存する
func (s *Server) apiUpdateMe(w http.ResponseWriter, r *http.Request) {
	var req struct{ Vector *bool }
	if !readJSON(w, r, &req) {
		return
	}
	if req.Vector != nil {
		if _, err := s.db.Exec(`UPDATE users SET vector=? WHERE id=?`, *req.Vector, userOf(r).ID); err != nil {
			apiError(w, 500, err)
			return
		}
	}
	done(w, nil)
}

func (s *Server) apiChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct{ Current, Password string }
	if !readJSON(w, r, &req) {
		return
	}
	if err := validPassword(req.Password); err != nil {
		saveError(w, err)
		return
	}
	u := userOf(r)
	if _, ok := s.tryLogin(w, r, u.Name, req.Current, 403, "今のパスワードが違います"); !ok {
		return
	}
	c, _ := r.Cookie(sessionCookie)
	done(w, s.db.changePassword(u.ID, req.Password, c.Value))
}

func (s *Server) apiUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.db.listUsers()
	if err != nil {
		apiError(w, 500, err)
		return
	}
	invites, err := s.db.listInvites(nil)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"users": users, "invites": invites})
}

func (s *Server) apiCreateSignup(w http.ResponseWriter, r *http.Request) {
	token, expires, err := s.db.createInvite(nil, nil, &userOf(r).ID)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"token": token, "expires_at": expires})
}

func (s *Server) apiDeleteSignup(w http.ResponseWriter, r *http.Request) {
	done(w, s.db.deleteInvite(nil, pathID(r, "iid")))
}

func (s *Server) apiCreateReset(w http.ResponseWriter, r *http.Request) {
	uid := pathID(r, "uid")
	token, expires, err := s.db.createInvite(nil, &uid, &userOf(r).ID)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"token": token, "expires_at": expires})
}
