package main

import (
	"context"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"flag"
	"fmt"
	"html"
	"io/fs"
	"log"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

//go:embed web
var webFS embed.FS

type Server struct {
	db       *DB
	ev       *Event // 今の回
	dataDir  string
	imageDir string // サークルの画像。この下をイベントで分ける
	past     pastEvents
	logins   loginLimiter
}

func main() {
	addr := flag.String("addr", ":8080", "listen address")
	dataDir := flag.String("data", "./data", "data directory (comap.db, maps/)")
	imageDir := flag.String("images", os.Getenv("COMAP_IMAGES"), "directory of circle images (default <data>/images, or env COMAP_IMAGES)")
	password := flag.String("password", os.Getenv("COMAP_PASSWORD"), "password of the first admin, used only when no user exists (or env COMAP_PASSWORD)")
	admin := flag.String("admin", envOr("COMAP_ADMIN", "admin"), "name of the first admin (or env COMAP_ADMIN)")
	reset := flag.String("reset-password", "", "print a password reset link for the user and exit")
	eventID := flag.String("event", envOr("COMAP_EVENT", "c109"), "event ID (events/<ID>/; or env COMAP_EVENT)")
	fetch := flag.Bool("fetch-maps", true, "download missing map images from the event's source URLs")
	export := flag.Bool("export-blocks", false, "print the event's block rectangles as blocks.json and exit")
	flag.Parse()
	if *imageDir == "" {
		*imageDir = filepath.Join(*dataDir, "images")
	}

	ev, err := loadEvent(*dataDir, *eventID)
	if err != nil {
		log.Fatal(err)
	}
	if *export {
		if err := exportBlocks(*dataDir, ev); err != nil {
			log.Fatal(err)
		}
		return
	}

	mapDir := filepath.Join(*dataDir, "maps", ev.ID)
	if err := os.MkdirAll(mapDir, 0o755); err != nil {
		log.Fatal(err)
	}

	db, err := openDB(filepath.Join(*dataDir, "comap.db"), ev)
	if err != nil {
		log.Fatal(err)
	}

	if *reset != "" {
		if err := printResetLink(db, *reset); err != nil {
			log.Fatal(err)
		}
		return
	}
	if created, err := db.bootstrap(*admin, *password); err != nil {
		log.Fatal(err)
	} else if created {
		log.Printf("管理者 %q を作りました。COMAP_PASSWORD のパスワードでログインしてください", *admin)
	}
	if err := db.ensurePersonalGroups(); err != nil {
		log.Fatal(err)
	}
	if n, err := db.seedBlocks(); err != nil {
		log.Fatal(err)
	} else if n > 0 {
		log.Printf("ブロック枠 %d件を登録しました", n)
	}
	if *fetch {
		go fetchMaps(context.Background(), ev, mapDir)
	}

	if err := db.moveImages(*imageDir); err != nil {
		log.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(*imageDir, ev.ID), 0o755); err != nil {
		log.Fatal(err)
	}

	s := &Server{db: db, ev: ev, dataDir: *dataDir, imageDir: *imageDir}
	log.Printf("comap listening on %s (event: %s, data: %s)", *addr, ev.Name, *dataDir)
	log.Fatal(http.ListenAndServe(*addr, s.routes()))
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// printResetLink は、管理者もログインできなくなったときのための入口
func printResetLink(db *DB, name string) error {
	var uid int64
	if err := db.QueryRow(`SELECT id FROM users WHERE name=?`, name).Scan(&uid); err != nil {
		return fmt.Errorf("ユーザー %q が見つかりません", name)
	}
	token, _, err := db.createInvite(nil, &uid, nil)
	if err != nil {
		return err
	}
	fmt.Printf("24時間以内に、サイトのURLに続けて次を開いてください:\n/join#%s\n", token)
	return nil
}

// exportBlocks は画面で調整したブロック枠を blocks.json の形式で標準出力に書く
func exportBlocks(dataDir string, ev *Event) error {
	db, err := openDB(filepath.Join(dataDir, "comap.db"), ev)
	if err != nil {
		return err
	}
	defer db.Close()
	blocks, err := db.listBlocks()
	if err != nil {
		return err
	}
	for i := range blocks {
		blocks[i].ID = 0
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", " ")
	return enc.Encode(blocks)
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFS, "web")

	mux.HandleFunc("GET /login", s.loginPage)
	mux.HandleFunc("GET /join", func(w http.ResponseWriter, r *http.Request) { s.page(w, "web/join.html", s.ev) })
	mux.HandleFunc("POST /api/login", s.apiLogin)
	mux.HandleFunc("POST /api/invite", s.apiInviteInfo)
	mux.HandleFunc("POST /api/register", s.apiRegister)
	mux.HandleFunc("POST /api/join", s.withAPIAuth(s.apiJoin))
	mux.HandleFunc("POST /api/reset", s.apiResetPassword)
	mux.HandleFunc("GET /sw.js", func(w http.ResponseWriter, r *http.Request) { // サイト全体を受け持つため、/static/ の外に置く
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeFileFS(w, r, static, "sw.js")
	})
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))

	mux.Handle("GET /maps/", s.withPageAuth(http.StripPrefix("/maps/",
		http.FileServer(http.Dir(filepath.Join(s.dataDir, "maps")))).ServeHTTP))
	mux.HandleFunc("GET /{$}", s.withPageAuth(s.indexPage))
	mux.HandleFunc("GET /archive/{id}", s.withPageAuth(s.archivePage))

	mux.HandleFunc("POST /api/logout", s.withAPIAuth(s.apiLogout))
	mux.HandleFunc("GET /api/state", s.withAPIAuth(s.apiState))
	mux.HandleFunc("GET /api/events", s.withAPIAuth(s.apiEvents))
	mux.HandleFunc("POST /api/circles", s.withAPIAuth(s.apiCreateCircle))
	mux.HandleFunc("PATCH /api/circles", s.withAPIAuth(s.apiSetPriorities))
	mux.HandleFunc("PATCH /api/circles/{id}", s.withAPIAuth(s.apiPatchCircle))
	mux.HandleFunc("PUT /api/circles/{id}", s.withAPIAuth(s.apiPatchCircle)) // 更新前の画面を開いたままの端末用
	mux.HandleFunc("PATCH /api/items/{id}", s.withAPIAuth(s.apiPatchItem))
	mux.HandleFunc("DELETE /api/circles/{id}", s.withAPIAuth(s.apiDeleteCircle))
	mux.HandleFunc("PUT /api/circles/{id}/image", s.withAPIAuth(s.apiPutImage))
	mux.HandleFunc("DELETE /api/circles/{id}/image", s.withAPIAuth(s.apiDeleteImage))
	mux.HandleFunc("GET /images/{name}", s.withAPIAuth(s.getImage))
	mux.HandleFunc("POST /api/strokes", s.withAPIAuth(s.apiCreateStroke))
	mux.HandleFunc("DELETE /api/strokes/{id}", s.withAPIAuth(s.apiDeleteStroke))
	mux.HandleFunc("POST /api/import", s.withAPIAuth(s.apiImport))
	mux.HandleFunc("POST /api/blocks", s.withAdmin(s.apiCreateBlock))
	mux.HandleFunc("PUT /api/blocks/{id}", s.withAdmin(s.apiUpdateBlock))
	mux.HandleFunc("DELETE /api/blocks/{id}", s.withAdmin(s.apiDeleteBlock))

	mux.HandleFunc("PATCH /api/me", s.withAPIAuth(s.apiUpdateMe))
	mux.HandleFunc("POST /api/password", s.withAPIAuth(s.apiChangePassword))
	mux.HandleFunc("POST /api/groups", s.withAPIAuth(s.apiCreateGroup))
	mux.HandleFunc("GET /api/groups/{id}", s.inGroup(false, s.apiGroup))
	mux.HandleFunc("PATCH /api/groups/{id}", s.inGroup(true, s.apiRenameGroup))
	mux.HandleFunc("PATCH /api/groups/{id}/members/{uid}", s.inGroup(true, s.apiChangeRole))
	mux.HandleFunc("DELETE /api/groups/{id}/members/{uid}", s.inGroup(false, s.apiRemoveMember))
	mux.HandleFunc("POST /api/groups/{id}/invites", s.inGroup(true, s.apiCreateInvite))
	mux.HandleFunc("DELETE /api/groups/{id}/invites/{iid}", s.inGroup(true, s.apiDeleteInvite))
	mux.HandleFunc("GET /api/users", s.withAdmin(s.apiUsers))
	mux.HandleFunc("POST /api/invites", s.withAdmin(s.apiCreateSignup))
	mux.HandleFunc("DELETE /api/invites/{iid}", s.withAdmin(s.apiDeleteSignup))
	mux.HandleFunc("POST /api/users/{uid}/reset", s.withAdmin(s.apiCreateReset))

	return mux
}

func (s *Server) indexPage(w http.ResponseWriter, r *http.Request) {
	s.page(w, "web/index.html", s.ev)
}

func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if s.sessionUser(r) != nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.page(w, "web/login.html", s.ev)
}

// webVersion は web/ の中身から決まる版。JS や CSS の URL に付け、更新したら必ず読み直させる
var webVersion = sync.OnceValue(func() string {
	h := sha256.New()
	fs.WalkDir(webFS, "web", func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := webFS.ReadFile(path)
			fmt.Fprintf(h, "%s %d\n%s", path, len(b), b)
		}
		return err
	})
	return fmt.Sprintf("%x", h.Sum(nil))[:12]
})

func init() { mime.AddExtensionType(".webmanifest", "application/manifest+json") }

// page は {{EVENT}} をイベント名に、{{V}} を版に置き換えてHTMLを返す
func (s *Server) page(w http.ResponseWriter, name string, ev *Event) {
	data, err := webFS.ReadFile(name)
	if err != nil {
		http.Error(w, "page not found", 500)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	strings.NewReplacer("{{EVENT}}", html.EscapeString(ev.Name), "{{V}}", webVersion()).WriteString(w, string(data))
}
