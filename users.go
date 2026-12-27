package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	minPassword   = 10
	pbkdf2Iter    = 600_000
	inviteDays    = 7
	inviteMaxUses = 20
)

type User struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Admin bool   `json:"admin"`
}

type Group struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"` // 自分の役割: owner / member
}

type Member struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

type Invite struct {
	ID        int64  `json:"id"`
	CreatedBy string `json:"created_by"`
	ExpiresAt string `json:"expires_at"`
	Uses      int    `json:"uses"`
}

const userSchema = `
CREATE TABLE IF NOT EXISTS users(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL UNIQUE COLLATE NOCASE,
  password TEXT NOT NULL,
  admin INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS user_groups(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  name TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS members(
  group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
  user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role TEXT NOT NULL DEFAULT 'member',
  PRIMARY KEY(group_id, user_id)
);
-- group_id があれば招待、user_id があればその人のパスワード再設定
CREATE TABLE IF NOT EXISTS invites(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  token_hash TEXT NOT NULL UNIQUE,
  group_id INTEGER REFERENCES user_groups(id) ON DELETE CASCADE,
  user_id INTEGER REFERENCES users(id) ON DELETE CASCADE,
  created_by INTEGER REFERENCES users(id) ON DELETE CASCADE,
  expires_at TEXT NOT NULL,
  uses INTEGER NOT NULL DEFAULT 0,
  max_uses INTEGER NOT NULL
);
`

var (
	errForbidden = errors.New("この操作をする権限がありません")
	errNoGroup   = errors.New("グループに参加していません")
	errInvite    = errors.New("このリンクは無効です(期限切れか、取り消された可能性があります)")
	errNameTaken = errors.New("この名前は使われています。別の名前にしてください")
)

/* ---- パスワード ---- */

func hashPassword(pw string) string {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, pbkdf2Iter, 32)
	if err != nil {
		panic(err) // 引数が固定なので起きない
	}
	b64 := base64.RawStdEncoding.EncodeToString
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", pbkdf2Iter, b64(salt), b64(key))
}

func checkPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	var iter int
	if len(parts) != 4 || parts[0] != "pbkdf2-sha256" {
		return false
	}
	if _, err := fmt.Sscanf(parts[1], "%d", &iter); err != nil {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(parts[2])
	want, err2 := base64.RawStdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil || len(want) == 0 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, iter, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// 存在しない名前でも同じだけ時間をかけ、応答時間から名前の有無が分からないようにする
var dummyHash = hashPassword("dummy")

func validPassword(pw string) error {
	if n := utf8.RuneCountInString(pw); n < minPassword || len(pw) > 200 {
		return badRequest{fmt.Errorf("パスワードは%d文字以上にしてください", minPassword)}
	}
	return nil
}

func cleanName(name, what string) (string, error) {
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 30 || strings.ContainsFunc(name, unicode.IsControl) {
		return "", badRequest{fmt.Errorf("%sは1〜30文字にしてください", what)}
	}
	return name, nil
}

func newToken() string {
	buf := make([]byte, 24)
	rand.Read(buf)
	return hex.EncodeToString(buf)
}

func tokenHash(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }

func utcNow() string { return time.Now().UTC().Format(time.RFC3339) }

/* ---- ユーザー ---- */

// bootstrap は、ユーザーが1人もいなければ最初の管理者とグループを作り、
// ユーザーの区別が無かった頃のリストをそのグループに引き継ぐ。
func (db *DB) bootstrap(name, password string) (created bool, err error) {
	var n int
	if err := db.QueryRow(`SELECT count(*) FROM users`).Scan(&n); err != nil || n > 0 {
		return false, err
	}
	if password == "" {
		return false, errors.New("最初の管理者を作るため、COMAP_PASSWORD(か -password)を設定してください")
	}
	if err := validPassword(password); err != nil {
		return false, fmt.Errorf("COMAP_PASSWORD: %w", err)
	}
	if name, err = cleanName(name, "COMAP_ADMIN"); err != nil {
		return false, err
	}
	tx, err := db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	uid, err := insertUser(tx, name, password, true)
	if err != nil {
		return false, err
	}
	gid, err := insertGroup(tx, "最初のグループ", uid)
	if err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE circles SET group_id=? WHERE group_id IS NULL`, gid); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

func insertUser(tx *sql.Tx, name, password string, admin bool) (int64, error) {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM users WHERE name=?`, name).Scan(&n); err != nil {
		return 0, err
	}
	if n > 0 {
		return 0, errNameTaken
	}
	res, err := tx.Exec(`INSERT INTO users(name,password,admin,created_at) VALUES(?,?,?,?)`,
		name, hashPassword(password), admin, utcNow())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (db *DB) login(name, password string) (uid int64, ok bool) {
	hash := dummyHash
	err := db.QueryRow(`SELECT id,password FROM users WHERE name=?`, strings.TrimSpace(name)).Scan(&uid, &hash)
	return uid, checkPassword(hash, password) && err == nil
}

// setPassword はパスワードを変え、keep 以外のセッションをすべて無効にする
func setPassword(tx *sql.Tx, uid int64, password, keep string) error {
	if _, err := tx.Exec(`UPDATE users SET password=? WHERE id=?`, hashPassword(password), uid); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM sessions WHERE user_id=? AND token<>?`, uid, keep)
	return err
}

func (db *DB) changePassword(uid int64, password, keep string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := setPassword(tx, uid, password, keep); err != nil {
		return err
	}
	return tx.Commit()
}

func (db *DB) listUsers() ([]User, error) {
	rows, err := db.Query(`SELECT id,name,admin FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Name, &u.Admin); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

/* ---- グループ ---- */

func insertGroup(tx *sql.Tx, name string, owner int64) (int64, error) {
	res, err := tx.Exec(`INSERT INTO user_groups(name,created_at) VALUES(?,?)`, name, utcNow())
	if err != nil {
		return 0, err
	}
	gid, err := res.LastInsertId()
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(`INSERT INTO members(group_id,user_id,role) VALUES(?,?,'owner')`, gid, owner)
	return gid, err
}

func (db *DB) createGroup(name string, owner int64) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	gid, err := insertGroup(tx, name, owner)
	if err != nil {
		return 0, err
	}
	return gid, tx.Commit()
}

func (db *DB) groupsOf(uid int64) ([]Group, error) {
	rows, err := db.Query(`SELECT g.id,g.name,m.role FROM members m JOIN user_groups g ON g.id=m.group_id
		WHERE m.user_id=? ORDER BY g.id`, uid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Group{}
	for rows.Next() {
		var g Group
		if err := rows.Scan(&g.ID, &g.Name, &g.Role); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// roleIn はグループでの役割を返す。参加していなければ errNotFound(存在するかどうかも教えない)
func (db *DB) roleIn(gid, uid int64) (string, error) {
	var role string
	err := db.QueryRow(`SELECT role FROM members WHERE group_id=? AND user_id=?`, gid, uid).Scan(&role)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNotFound
	}
	return role, err
}

func (db *DB) listMembers(gid int64) ([]Member, error) {
	rows, err := db.Query(`SELECT u.id,u.name,m.role FROM members m JOIN users u ON u.id=m.user_id
		WHERE m.group_id=? ORDER BY m.role DESC,u.id`, gid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Member{}
	for rows.Next() {
		var m Member
		if err := rows.Scan(&m.ID, &m.Name, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (db *DB) renameGroup(gid int64, name string) error {
	_, err := db.Exec(`UPDATE user_groups SET name=? WHERE id=?`, name, gid)
	return err
}

// changeMember は役割を変える。role が空なら外す。オーナーが1人もいなくなる変更はできない。
func (db *DB) changeMember(gid, uid int64, role string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var res sql.Result
	if role == "" {
		res, err = tx.Exec(`DELETE FROM members WHERE group_id=? AND user_id=?`, gid, uid)
	} else {
		res, err = tx.Exec(`UPDATE members SET role=? WHERE group_id=? AND user_id=?`, role, gid, uid)
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errNotFound
	}
	var owners int
	if err := tx.QueryRow(`SELECT count(*) FROM members WHERE group_id=? AND role='owner'`, gid).Scan(&owners); err != nil {
		return err
	}
	if owners == 0 {
		return badRequest{errors.New("オーナーがいなくなるため変更できません。先に別の人をオーナーにしてください")}
	}
	return tx.Commit()
}

/* ---- 招待とパスワード再設定 ---- */

// createInvite はリンク用のトークンを返す。DB にはハッシュだけを残すので、後から表示はできない。
// gid を渡すとグループへの招待、uid を渡すとその人のパスワード再設定になる。
func (db *DB) createInvite(gid, uid, by *int64) (token, expires string, err error) {
	token = newToken()
	life, uses := inviteDays*24*time.Hour, inviteMaxUses
	if uid != nil {
		life, uses = 24*time.Hour, 1
	}
	expires = time.Now().UTC().Add(life).Format(time.RFC3339)
	if _, err = db.Exec(`DELETE FROM invites WHERE julianday(expires_at) <= julianday('now')`); err != nil {
		return "", "", err
	}
	_, err = db.Exec(`INSERT INTO invites(token_hash,group_id,user_id,created_by,expires_at,max_uses) VALUES(?,?,?,?,?,?)`,
		tokenHash(token), gid, uid, by, expires, uses)
	return token, expires, err
}

type inviteInfo struct {
	id        int64
	groupID   *int64
	userID    *int64
	GroupName string `json:"group,omitempty"`
	UserName  string `json:"user,omitempty"` // パスワードを再設定する人
}

type rowQuerier interface {
	QueryRow(string, ...any) *sql.Row
}

func findInvite(q rowQuerier, token string) (*inviteInfo, error) {
	var i inviteInfo
	err := q.QueryRow(`SELECT i.id,i.group_id,i.user_id,coalesce(g.name,''),coalesce(u.name,'') FROM invites i
		LEFT JOIN user_groups g ON g.id=i.group_id LEFT JOIN users u ON u.id=i.user_id
		WHERE i.token_hash=? AND i.uses<i.max_uses AND julianday(i.expires_at) > julianday('now')`,
		tokenHash(token)).Scan(&i.id, &i.groupID, &i.userID, &i.GroupName, &i.UserName)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errInvite
	}
	return &i, err
}

// acceptInvite は招待を使う。uid が 0 なら新しいユーザーを登録してから参加する。
func (db *DB) acceptInvite(token string, uid int64, name, password string) (int64, int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, 0, err
	}
	defer tx.Rollback()
	inv, err := findInvite(tx, token)
	if err != nil {
		return 0, 0, err
	}
	if inv.groupID == nil {
		return 0, 0, errInvite
	}
	if uid == 0 {
		if uid, err = insertUser(tx, name, password, false); err != nil {
			return 0, 0, err
		}
	}
	res, err := tx.Exec(`INSERT OR IGNORE INTO members(group_id,user_id,role) VALUES(?,?,'member')`, *inv.groupID, uid)
	if err != nil {
		return 0, 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 { // 参加済みの人が開き直しても回数は減らさない
		if _, err := tx.Exec(`UPDATE invites SET uses=uses+1 WHERE id=?`, inv.id); err != nil {
			return 0, 0, err
		}
	}
	return uid, *inv.groupID, tx.Commit()
}

func (db *DB) resetPassword(token, password string) (int64, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	inv, err := findInvite(tx, token)
	if err != nil {
		return 0, err
	}
	if inv.userID == nil {
		return 0, errInvite
	}
	if err := setPassword(tx, *inv.userID, password, ""); err != nil {
		return 0, err
	}
	// 同じ人に出した別の再設定リンクも無効にする
	if _, err := tx.Exec(`DELETE FROM invites WHERE user_id=?`, *inv.userID); err != nil {
		return 0, err
	}
	return *inv.userID, tx.Commit()
}

func (db *DB) listInvites(gid int64) ([]Invite, error) {
	rows, err := db.Query(`SELECT i.id,coalesce(u.name,''),i.expires_at,i.uses FROM invites i LEFT JOIN users u ON u.id=i.created_by
		WHERE i.group_id=? AND i.uses<i.max_uses AND julianday(i.expires_at) > julianday('now') ORDER BY i.id`, gid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Invite{}
	for rows.Next() {
		var i Invite
		if err := rows.Scan(&i.ID, &i.CreatedBy, &i.ExpiresAt, &i.Uses); err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

func (db *DB) deleteInvite(gid, id int64) error {
	_, err := db.Exec(`DELETE FROM invites WHERE id=? AND group_id=?`, id, gid)
	return err
}
