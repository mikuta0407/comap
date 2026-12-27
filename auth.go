package main

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "comap_sess"
	sessionDays   = 90
	sessionAge    = "-90 days" // SQLite の日付修飾子(sessionDays と合わせる)

	loginWindow      = 5 * time.Minute
	loginMaxPerIP    = 10
	loginMaxOverall  = 200 // 多数のIPからの総当たり対策
	loginMaxBodySize = 4 << 10
)

// loginLimiter はログイン失敗回数を一定時間ごとに数える
type loginLimiter struct {
	mu    sync.Mutex
	since time.Time
	total int
	byIP  map[string]int
}

// try は制限内なら check を実行する。確認と加算を同じロック内で行い、並列試行でのすり抜けを防ぐ。
func (l *loginLimiter) try(ip string, now time.Time, check func() bool) (ok, limited bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.byIP == nil || now.Sub(l.since) >= loginWindow {
		l.since, l.total, l.byIP = now, 0, map[string]int{}
	}
	if l.byIP[ip] >= loginMaxPerIP || l.total >= loginMaxOverall {
		return false, true
	}
	if check() {
		delete(l.byIP, ip)
		return true, false
	}
	l.byIP[ip]++
	l.total++
	return false, false
}

// clientIP は接続元IPを返す。X-Forwarded-For は、直接の接続元が
// ローカル/プライベートアドレス(=手前のリバースプロキシ)のときだけ信用する。
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate()) {
		// 末尾が直近のプロキシが付けた値(先頭側はクライアントが偽装できる)
		xff := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
		if fwd := net.ParseIP(strings.TrimSpace(xff[len(xff)-1])); fwd != nil {
			return fwd.String()
		}
	}
	return host
}

// isHTTPS はブラウザから見てHTTPSかを判定する。
// プロキシが X-Forwarded-Proto を付けない構成でも、ブラウザの Origin で判別できる。
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" ||
		strings.HasPrefix(r.Header.Get("Origin"), "https://")
}

type userKey struct{}

// userOf はログイン中のユーザーを返す(withAPIAuth / withPageAuth の中でだけ使う)
func userOf(r *http.Request) *User { return r.Context().Value(userKey{}).(*User) }

func (s *Server) sessionUser(r *http.Request) *User {
	c, err := r.Cookie(sessionCookie)
	if err != nil || c.Value == "" {
		return nil
	}
	return s.db.sessionUser(c.Value)
}

func (s *Server) withAuth(next http.HandlerFunc, denied http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := s.sessionUser(r)
		if u == nil {
			denied(w, r)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	}
}

// withPageAuth: 未ログインなら /login へリダイレクト
func (s *Server) withPageAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.withAuth(next, func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/login", http.StatusFound)
	})
}

// withAPIAuth: 未ログインなら 401 JSON
func (s *Server) withAPIAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.withAuth(next, func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
	})
}

// withAdmin: 全グループに影響する操作は管理者だけに許す
func (s *Server) withAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
		if !userOf(r).Admin {
			saveError(w, errForbidden)
			return
		}
		next(w, r)
	})
}

// tryLogin は名前とパスワードを確かめる。失敗したら応答まで返す(status と wrong はパスワード違いのとき)。
func (s *Server) tryLogin(w http.ResponseWriter, r *http.Request, name, password string, status int, wrong string) (uid int64, ok bool) {
	ok, limited := s.logins.try(clientIP(r), time.Now(), func() (ok bool) {
		uid, ok = s.db.login(name, password)
		return ok
	})
	if limited {
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "試行回数が多すぎます。5分ほど待ってからやり直してください"})
	} else if !ok {
		writeJSON(w, status, map[string]string{"error": wrong})
	}
	return uid, ok
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, uid int64) bool {
	token := newToken()
	if err := s.db.createSession(token, uid); err != nil {
		apiError(w, http.StatusInternalServerError, err)
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookie,
		Value:    token,
		Path:     "/",
		MaxAge:   sessionDays * 24 * 3600,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
	return true
}

func (s *Server) apiLogin(w http.ResponseWriter, r *http.Request) {
	var req struct{ Name, Password string }
	if !readJSON(w, r, &req) {
		return
	}
	if uid, ok := s.tryLogin(w, r, req.Name, req.Password, http.StatusUnauthorized, "名前かパスワードが違います"); ok && s.startSession(w, r, uid) {
		done(w, nil)
	}
}

func (s *Server) apiLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.db.deleteSession(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
