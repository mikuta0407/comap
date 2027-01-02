package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	_ "modernc.org/sqlite"
)

type DB struct {
	*sql.DB
	ev *Event // 読み書きの対象。ほかのイベントの行はそのまま残す
}

type Item struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Price     int    `json:"price"`
	Qty       int    `json:"qty"`
	Purchased bool   `json:"purchased"`
	SoldOut   bool   `json:"soldout"` // 買えなかった。Purchased と同時には立たない
	Requester string `json:"requester"`
	Ord       int    `json:"ord"`
}

type Circle struct {
	ID           int64    `json:"id"`
	GroupID      int64    `json:"group_id"` // 読み取り専用。後から別のグループには移せない
	Day          int      `json:"day"`
	Area         string   `json:"area"`
	Block        string   `json:"block"`
	Num          int      `json:"num"`
	Side         string   `json:"side"`
	Name         string   `json:"name"`
	Category     string   `json:"category"`
	Priority     int      `json:"priority"` // 小さいほど先。0 は未設定
	Requester    string   `json:"requester"`
	MemoMode     string   `json:"memo_mode"`
	Note         string   `json:"note"`
	URL          string   `json:"url"`   // 空か http(s) の URL
	Image        string   `json:"image"` // 画像のファイル名。変更は /api/circles/{id}/image だけで行う
	MapID        *string  `json:"map_id"`
	PosX         *float64 `json:"pos_x"`
	PosY         *float64 `json:"pos_y"`
	LabelDX      *float64 `json:"label_dx"`
	LabelDY      *float64 `json:"label_dy"`
	DoneOverride string   `json:"done_override"`
	Items        []Item   `json:"items"`
}

type BlockRect struct {
	ID     int64   `json:"id,omitempty"`
	MapID  string  `json:"map_id"`
	Block  string  `json:"block"`
	NFrom  int     `json:"nfrom"`
	NTo    int     `json:"nto"`
	Rows   int     `json:"rows"` // 0 = 自動 (= (nto-nfrom+1)/2 で矩形全体を埋める)
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	W      float64 `json:"w"`
	H      float64 `json:"h"`
	Orient string  `json:"orient"`
	Flip   bool    `json:"flip"`
}

const schema = `
CREATE TABLE IF NOT EXISTS circles(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  day INTEGER NOT NULL DEFAULT 1,
  area TEXT NOT NULL DEFAULT '東',
  block TEXT NOT NULL DEFAULT '',
  num INTEGER NOT NULL DEFAULT 0,
  side TEXT NOT NULL DEFAULT '',
  name TEXT NOT NULL DEFAULT '',
  category TEXT NOT NULL DEFAULT 'want',
  requester TEXT NOT NULL DEFAULT '',
  memo_mode TEXT NOT NULL DEFAULT 'items',
  note TEXT NOT NULL DEFAULT '',
  map_id TEXT,
  pos_x REAL, pos_y REAL,
  label_dx REAL, label_dy REAL,
  done_override TEXT NOT NULL DEFAULT 'auto',
  updated_at TEXT
);
CREATE TABLE IF NOT EXISTS items(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  circle_id INTEGER NOT NULL REFERENCES circles(id) ON DELETE CASCADE,
  name TEXT NOT NULL DEFAULT '',
  price INTEGER NOT NULL DEFAULT 0,
  qty INTEGER NOT NULL DEFAULT 1,
  purchased INTEGER NOT NULL DEFAULT 0,
  requester TEXT NOT NULL DEFAULT '',
  ord INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS blocks(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  map_id TEXT NOT NULL,
  block TEXT NOT NULL,
  nfrom INTEGER NOT NULL DEFAULT 1,
  nto INTEGER NOT NULL DEFAULT 32,
  rows INTEGER NOT NULL DEFAULT 0,
  x REAL NOT NULL, y REAL NOT NULL, w REAL NOT NULL, h REAL NOT NULL,
  orient TEXT NOT NULL DEFAULT 'v',
  flip INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS sessions(
  token TEXT PRIMARY KEY,
  created_at TEXT NOT NULL
);
`

func openDB(path string, ev *Event) (*DB, error) {
	db, err := sql.Open("sqlite", path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(wal)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + userSchema + strokeSchema); err != nil {
		return nil, err
	}
	// イベントの区別が無かった頃の DB は、すべて C109 のデータ
	// ユーザーの区別が無かった頃のサークルは bootstrap で最初のグループに入れる
	for _, col := range [][3]string{
		{"circles", "event_id", "TEXT NOT NULL DEFAULT 'c109'"},
		{"blocks", "event_id", "TEXT NOT NULL DEFAULT 'c109'"},
		{"circles", "group_id", "INTEGER REFERENCES user_groups(id) ON DELETE CASCADE"},
		{"user_groups", "personal_of", "INTEGER REFERENCES users(id) ON DELETE SET NULL"},
		{"circles", "url", "TEXT NOT NULL DEFAULT ''"},
		{"circles", "image", "TEXT NOT NULL DEFAULT ''"},
		{"circles", "priority", "INTEGER NOT NULL DEFAULT 0"},
		{"items", "soldout", "INTEGER NOT NULL DEFAULT 0"},
		{"users", "raster", "INTEGER NOT NULL DEFAULT 0"},
		{"sessions", "user_id", "INTEGER REFERENCES users(id) ON DELETE CASCADE"},
	} {
		var n int
		if err := db.QueryRow(`SELECT count(*) FROM pragma_table_info(?) WHERE name=?`, col[0], col[1]).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			if _, err := db.Exec(`ALTER TABLE ` + col[0] + ` ADD COLUMN ` + col[1] + ` ` + col[2]); err != nil {
				return nil, err
			}
		}
	}
	return &DB{db, ev}, nil
}

// at は、読み書きの対象を別のイベントにしたもの(接続は共有する)
func (db *DB) at(ev *Event) *DB { return &DB{db.DB, ev} }

func (db *DB) listCircles(gids ...int64) ([]Circle, error) {
	ids, err := json.Marshal(gids)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT id,group_id,day,area,block,num,side,name,category,requester,memo_mode,note,
		map_id,pos_x,pos_y,label_dx,label_dy,done_override,url,image,priority FROM circles WHERE event_id=? AND group_id IN (SELECT value FROM json_each(?))
		ORDER BY day,area,block,num,id`, db.ev.ID, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Circle
	byID := map[int64]*Circle{}
	for rows.Next() {
		var c Circle
		if err := rows.Scan(&c.ID, &c.GroupID, &c.Day, &c.Area, &c.Block, &c.Num, &c.Side, &c.Name, &c.Category,
			&c.Requester, &c.MemoMode, &c.Note, &c.MapID, &c.PosX, &c.PosY, &c.LabelDX, &c.LabelDY,
			&c.DoneOverride, &c.URL, &c.Image, &c.Priority); err != nil {
			return nil, err
		}
		c.Items = []Item{}
		out = append(out, c)
	}
	for i := range out {
		byID[out[i].ID] = &out[i]
	}
	irows, err := db.Query(`SELECT id,circle_id,name,price,qty,purchased,soldout,requester,ord FROM items ORDER BY circle_id,ord,id`)
	if err != nil {
		return nil, err
	}
	defer irows.Close()
	for irows.Next() {
		var it Item
		var cid int64
		if err := irows.Scan(&it.ID, &cid, &it.Name, &it.Price, &it.Qty, &it.Purchased, &it.SoldOut, &it.Requester, &it.Ord); err != nil {
			return nil, err
		}
		if c, ok := byID[cid]; ok {
			c.Items = append(c.Items, it)
		}
	}
	if out == nil {
		out = []Circle{}
	}
	return out, nil
}

// errNotFound: 対象が(他の人に削除されるなどして)存在しない
var errNotFound = errors.New("対象が見つかりません(他の人が削除した可能性があります)")

// canUse はサークルが、その人の参加しているグループのものかを調べる条件
const canUse = `group_id IN (SELECT group_id FROM members WHERE user_id=?)`

// getCircle は uid の人が見られるサークルだけを返す。見られないものは errNotFound になる。
func getCircle(tx *sql.Tx, uid, id int64) (*Circle, error) {
	c := Circle{Items: []Item{}}
	err := tx.QueryRow(`SELECT id,group_id,day,area,block,num,side,name,category,requester,memo_mode,note,
		map_id,pos_x,pos_y,label_dx,label_dy,done_override,url,image,priority FROM circles WHERE id=? AND `+canUse, id, uid).Scan(
		&c.ID, &c.GroupID, &c.Day, &c.Area, &c.Block, &c.Num, &c.Side, &c.Name, &c.Category,
		&c.Requester, &c.MemoMode, &c.Note, &c.MapID, &c.PosX, &c.PosY, &c.LabelDX, &c.LabelDY,
		&c.DoneOverride, &c.URL, &c.Image, &c.Priority)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(`SELECT id,name,price,qty,purchased,soldout,requester,ord FROM items WHERE circle_id=? ORDER BY ord,id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var it Item
		if err := rows.Scan(&it.ID, &it.Name, &it.Price, &it.Qty, &it.Purchased, &it.SoldOut, &it.Requester, &it.Ord); err != nil {
			return nil, err
		}
		c.Items = append(c.Items, it)
	}
	return &c, rows.Err()
}

func insertItem(tx *sql.Tx, circleID int64, it *Item) error {
	it.SoldOut = it.SoldOut && !it.Purchased
	res, err := tx.Exec(`INSERT INTO items(circle_id,name,price,qty,purchased,soldout,requester,ord) VALUES(?,?,?,?,?,?,?,?)`,
		circleID, it.Name, it.Price, it.Qty, it.Purchased, it.SoldOut, it.Requester, it.Ord)
	if err != nil {
		return err
	}
	it.ID, err = res.LastInsertId()
	return err
}

// errDuplicate: 同じサークルが登録済み
var errDuplicate = errors.New("同日/同スペース に 同一名称のサークルが、既に登録されています")

func (db *DB) createCircle(gid int64, c *Circle) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var dup bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM circles WHERE event_id=? AND group_id=? AND day=? AND area=? AND block=? AND num=? AND side=? AND name=?)`,
		db.ev.ID, gid, c.Day, c.Area, c.Block, c.Num, c.Side, c.Name).Scan(&dup); err != nil {
		return err
	}
	if dup {
		return errDuplicate
	}
	res, err := tx.Exec(`INSERT INTO circles(day,area,block,num,side,name,category,requester,memo_mode,note,
		map_id,pos_x,pos_y,label_dx,label_dy,done_override,url,updated_at,event_id,group_id,priority)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		c.Day, c.Area, c.Block, c.Num, c.Side, c.Name, c.Category, c.Requester, c.MemoMode, c.Note,
		c.MapID, c.PosX, c.PosY, c.LabelDX, c.LabelDY, c.DoneOverride, c.URL, time.Now().Format(time.RFC3339), db.ev.ID, gid, c.Priority)
	if err != nil {
		return err
	}
	if c.ID, err = res.LastInsertId(); err != nil {
		return err
	}
	c.GroupID = gid
	for i := range c.Items {
		c.Items[i].Ord = i
		if err := insertItem(tx, c.ID, &c.Items[i]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// patchCircle は body(JSON)に含まれる項目だけを現在の値に上書きする。db は、そのサークルのイベントのもの(at)を使う。
// 古い画面からの保存で、他の人の変更(購入チェック等)を巻き戻さないため。
//
// items も同様に id で突き合わせ、送られた項目だけを変更する。id なしは新規追加。
// 削除は removed_items で指定する(removed_items 自体が無い場合は、items に無い行を削除する)。
func (db *DB) patchCircle(uid, id int64, body []byte) (*Circle, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	c, err := getCircle(tx, uid, id)
	if err != nil {
		return nil, err
	}
	current := map[int64]Item{}
	for _, it := range c.Items {
		current[it.ID] = it
	}

	var req struct {
		Items        []json.RawMessage `json:"items"`
		RemovedItems []int64           `json:"removed_items"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, badRequest{err}
	}
	c.Items = nil
	if err := json.Unmarshal(body, c); err != nil {
		return nil, badRequest{err}
	}
	c.ID = id
	db.ev.normalizeCircle(c)
	if c.URL, err = normalizeURL(c.URL); err != nil {
		return nil, badRequest{err}
	}
	if _, err := tx.Exec(`UPDATE circles SET day=?,area=?,block=?,num=?,side=?,name=?,category=?,requester=?,
		memo_mode=?,note=?,map_id=?,pos_x=?,pos_y=?,label_dx=?,label_dy=?,done_override=?,url=?,priority=?,updated_at=? WHERE id=?`,
		c.Day, c.Area, c.Block, c.Num, c.Side, c.Name, c.Category, c.Requester, c.MemoMode, c.Note,
		c.MapID, c.PosX, c.PosY, c.LabelDX, c.LabelDY, c.DoneOverride, c.URL, c.Priority, time.Now().Format(time.RFC3339), id); err != nil {
		return nil, err
	}

	if req.Items != nil {
		kept := map[int64]bool{}
		for i, raw := range req.Items {
			var key struct {
				ID int64 `json:"id"`
			}
			if err := json.Unmarshal(raw, &key); err != nil {
				return nil, badRequest{err}
			}
			it, exists := current[key.ID]
			if key.ID != 0 && !exists {
				continue // 他の人が削除済み
			}
			if err := json.Unmarshal(raw, &it); err != nil {
				return nil, badRequest{err}
			}
			it.Ord = i
			if it.Qty < 1 {
				it.Qty = 1
			}
			if !exists {
				if err := insertItem(tx, id, &it); err != nil {
					return nil, err
				}
				continue
			}
			kept[it.ID] = true
			it.SoldOut = it.SoldOut && !it.Purchased
			if _, err := tx.Exec(`UPDATE items SET name=?,price=?,qty=?,purchased=?,soldout=?,requester=?,ord=? WHERE id=?`,
				it.Name, it.Price, it.Qty, it.Purchased, it.SoldOut, it.Requester, it.Ord, it.ID); err != nil {
				return nil, err
			}
		}
		if req.RemovedItems == nil {
			for iid := range current {
				if !kept[iid] {
					req.RemovedItems = append(req.RemovedItems, iid)
				}
			}
		}
	}
	for _, iid := range req.RemovedItems {
		if _, err := tx.Exec(`DELETE FROM items WHERE id=? AND circle_id=?`, iid, id); err != nil {
			return nil, err
		}
	}

	out, err := getCircle(tx, uid, id)
	if err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// setPriorities は、見られるサークルの優先度だけを変える。ほかの人が削除したものは飛ばす
func (db *DB) setPriorities(uid int64, prio map[int64]int) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, p := range prio {
		if _, err := tx.Exec(`UPDATE circles SET priority=?,updated_at=? WHERE id=? AND `+canUse,
			normalizePriority(p), time.Now().Format(time.RFC3339), id, uid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// setPurchased はアイテム1件の購入チェックだけを変更し(完売は取り消す)、変更後のサークルを返す
func (db *DB) setPurchased(uid, itemID int64, purchased bool) (*Circle, error) {
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var cid int64
	err = tx.QueryRow(`UPDATE items SET purchased=?,soldout=0 WHERE id=? RETURNING circle_id`, purchased, itemID).Scan(&cid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	c, err := getCircle(tx, uid, cid)
	if err != nil {
		return nil, err
	}
	return c, tx.Commit()
}

// deleteCircle は、要らなくなった画像の場所(イベントとファイル名)も返す
func (db *DB) deleteCircle(uid, id int64) (event, image string, err error) {
	err = db.QueryRow(`DELETE FROM circles WHERE id=? AND `+canUse+` RETURNING event_id,image`, id, uid).Scan(&event, &image)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil // 他の人が削除済み
	}
	return event, image, err
}

func (db *DB) listBlocks() ([]BlockRect, error) {
	rows, err := db.Query(`SELECT id,map_id,block,nfrom,nto,rows,x,y,w,h,orient,flip FROM blocks WHERE event_id=? ORDER BY map_id,block,nfrom,id`, db.ev.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []BlockRect{}
	for rows.Next() {
		var b BlockRect
		if err := rows.Scan(&b.ID, &b.MapID, &b.Block, &b.NFrom, &b.NTo, &b.Rows, &b.X, &b.Y, &b.W, &b.H, &b.Orient, &b.Flip); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, nil
}

const insertBlock = `INSERT INTO blocks(map_id,block,nfrom,nto,rows,x,y,w,h,orient,flip,event_id) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`

// seedBlocks は、このイベントのブロック枠が1件も無ければ blocks.json の内容を登録する
func (db *DB) seedBlocks() (int, error) {
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM blocks WHERE event_id=?`, db.ev.ID).Scan(&n); err != nil || n > 0 {
		return 0, err
	}
	for _, b := range db.ev.Blocks {
		if _, err := tx.Exec(insertBlock,
			b.MapID, b.Block, b.NFrom, b.NTo, b.Rows, b.X, b.Y, b.W, b.H, b.Orient, b.Flip, db.ev.ID); err != nil {
			return 0, err
		}
	}
	return len(db.ev.Blocks), tx.Commit()
}

func (db *DB) saveBlock(b *BlockRect) error {
	if b.ID == 0 {
		res, err := db.Exec(insertBlock,
			b.MapID, b.Block, b.NFrom, b.NTo, b.Rows, b.X, b.Y, b.W, b.H, b.Orient, b.Flip, db.ev.ID)
		if err != nil {
			return err
		}
		b.ID, _ = res.LastInsertId()
		return nil
	}
	_, err := db.Exec(`UPDATE blocks SET map_id=?,block=?,nfrom=?,nto=?,rows=?,x=?,y=?,w=?,h=?,orient=?,flip=? WHERE id=?`,
		b.MapID, b.Block, b.NFrom, b.NTo, b.Rows, b.X, b.Y, b.W, b.H, b.Orient, b.Flip, b.ID)
	return err
}

func (db *DB) deleteBlock(id int64) error {
	_, err := db.Exec(`DELETE FROM blocks WHERE id=?`, id)
	return err
}

func (db *DB) createSession(token string, uid int64) error {
	// 期限切れセッションの掃除
	if _, err := db.Exec(`DELETE FROM sessions WHERE julianday(created_at) <= julianday('now', ?)`, sessionAge); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO sessions(token,created_at,user_id) VALUES(?,?,?)`, token, utcNow(), uid)
	return err
}

func (db *DB) sessionUser(token string) *User {
	var u User
	err := db.QueryRow(`SELECT u.id,u.name,u.admin,u.raster FROM sessions s JOIN users u ON u.id=s.user_id
		WHERE s.token=? AND julianday(s.created_at) > julianday('now', ?)`, token, sessionAge).Scan(&u.ID, &u.Name, &u.Admin, &u.Raster)
	if err != nil {
		return nil
	}
	return &u
}

func (db *DB) deleteSession(token string) {
	db.Exec(`DELETE FROM sessions WHERE token=?`, token)
}
