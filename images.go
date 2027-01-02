package main

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
)

// サークルの画像(サークルカットなど)。ファイルは images/<イベントID>/ に、DB にはファイル名だけを置く。
// 容量のため、終わったイベントの画像はディレクトリごと消してよい(サークル名の表示に戻る)。
// 縮小は画面側で行う。ファイル名は登録のたびに変えるので、画面側は同じ名前の画像を取り直さなくてよい。
const (
	maxImageBytes = 4 << 20
	maxImageSide  = 2000
)

var (
	imageNameRe = regexp.MustCompile(`^[0-9a-f]{32}\.(jpeg|png)$`)
	errImage    = badRequest{errors.New("画像は JPEG か PNG で、4MB・2000px 以内にしてください")}
)

func (s *Server) apiPutImage(w http.ResponseWriter, r *http.Request) {
	uid, id := userOf(r).ID, pathID(r, "id")
	evID, err := s.db.checkCircle(uid, id)
	if err != nil { // ファイルを受け取る前に確かめる
		saveError(w, err)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxImageBytes))
	if err != nil {
		saveError(w, errImage)
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxImageSide || cfg.Height > maxImageSide {
		saveError(w, errImage)
		return
	}
	key := make([]byte, 16)
	rand.Read(key)
	name := hex.EncodeToString(key) + "." + format
	path := filepath.Join(s.imageDir, evID, name)
	os.MkdirAll(filepath.Dir(path), 0o755) // 動いている間に消されたとき用
	if err := os.WriteFile(path, body, 0o644); err != nil {
		os.Remove(path)
		log.Printf("画像を保存できません: %v", err)
		apiError(w, 500, errors.New("画像を保存できませんでした"))
		return
	}
	s.setImage(w, evID, uid, id, name)
}

func (s *Server) apiDeleteImage(w http.ResponseWriter, r *http.Request) {
	uid, id := userOf(r).ID, pathID(r, "id")
	evID, err := s.db.checkCircle(uid, id)
	if err != nil {
		saveError(w, err)
		return
	}
	s.setImage(w, evID, uid, id, "")
}

func (s *Server) setImage(w http.ResponseWriter, evID string, uid, id int64, name string) {
	c, old, err := s.db.setImage(uid, id, name)
	if err != nil {
		s.removeImage(evID, name)
		saveError(w, err)
		return
	}
	s.removeImage(evID, old)
	writeJSON(w, 200, c)
}

func (s *Server) removeImage(evID, name string) {
	if !imageNameRe.MatchString(name) {
		return
	}
	if err := os.Remove(filepath.Join(s.imageDir, evID, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("画像を消せません: %v", err)
	}
}

// getImage は、その画像のサークルを見られる人にだけ返す
func (s *Server) getImage(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var evID string
	if imageNameRe.MatchString(name) {
		err := s.db.QueryRow(`SELECT event_id FROM circles WHERE image=? AND `+canUse, name, userOf(r).ID).Scan(&evID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			apiError(w, 500, err)
			return
		}
	}
	path := filepath.Join(s.imageDir, evID, name)
	if evID == "" || !fileExists(path) {
		apiError(w, 404, errNotFound)
		return
	}
	w.Header().Set("Cache-Control", "private, no-cache") // 控えは app.js が持ち、ログアウトで消す
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeFile(w, r, path)
}

// checkCircle は、その人が見られるサークルかを確かめ、どのイベントのものかを返す
func (db *DB) checkCircle(uid, id int64) (event string, err error) {
	err = db.QueryRow(`SELECT event_id FROM circles WHERE id=? AND `+canUse, id, uid).Scan(&event)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound
	}
	return event, err
}

// setImage は画像のファイル名を変え、変更後のサークルと、要らなくなったファイル名を返す
func (db *DB) setImage(uid, id int64, name string) (*Circle, string, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	c, err := getCircle(tx, uid, id)
	if err != nil {
		return nil, "", err
	}
	old := c.Image
	if _, err := tx.Exec(`UPDATE circles SET image=? WHERE id=?`, name, id); err != nil {
		return nil, "", err
	}
	c.Image = name
	return c, old, tx.Commit()
}

// moveImages は、イベントで分ける前に images/ の直下へ置いた画像を <ID>/ に移す
func (db *DB) moveImages(root string) error {
	rows, err := db.Query(`SELECT event_id,image FROM circles WHERE image<>''`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return err
		}
		old := filepath.Join(root, name)
		if !imageNameRe.MatchString(name) || !idRe.MatchString(id) || !fileExists(old) {
			continue
		}
		if err := os.MkdirAll(filepath.Join(root, id), 0o755); err != nil {
			return err
		}
		if err := os.Rename(old, filepath.Join(root, id, name)); err != nil {
			return err
		}
	}
	return rows.Err()
}
