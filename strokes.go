package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// 地図に手書きした線。グループで共有し、日と地図ごとに分ける。

// Stroke は1本の線。点は x,y の順に並べ、地図の幅と高さをそれぞれ strokeScale とした整数にする
type Stroke struct {
	ID      int64  `json:"id"`
	GroupID int64  `json:"group_id"`
	Day     int    `json:"day"`
	MapID   string `json:"map_id"`
	Color   string `json:"color"`
	Points  []int  `json:"points"`
}

const (
	strokeScale     = 10000
	maxStrokePoints = 2000 // 1本の点の数
	maxStrokes      = 1000 // 1グループの本数(開催回ごと)。全部まとめて画面に送るため
)

var strokeColors = []string{"red", "blue", "green", "black"}

const strokeSchema = `
CREATE TABLE IF NOT EXISTS strokes(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  event_id TEXT NOT NULL,
  group_id INTEGER NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
  user_id INTEGER REFERENCES users(id) ON DELETE SET NULL,
  day INTEGER NOT NULL,
  map_id TEXT NOT NULL,
  color TEXT NOT NULL,
  points TEXT NOT NULL,
  created_at TEXT NOT NULL
);
`

var errTooManyStrokes = errors.New("手書きの線が多すぎます。要らない線を消してください")

func (ev *Event) checkStroke(s *Stroke) error {
	switch {
	case s.Day < 1 || s.Day > len(ev.Days):
		return errors.New("日が不正です")
	case !slices.ContainsFunc(ev.Maps, func(m EventMap) bool { return m.ID == s.MapID }):
		return errors.New("地図が不正です")
	case !slices.Contains(strokeColors, s.Color):
		return errors.New("色が不正です")
	case len(s.Points) < 4 || len(s.Points)%2 != 0 || len(s.Points) > maxStrokePoints*2:
		return errors.New("線の点の数が不正です")
	}
	for i, p := range s.Points {
		s.Points[i] = min(max(p, 0), strokeScale)
	}
	return nil
}

func (db *DB) listStrokes(gids ...int64) ([]Stroke, error) {
	ids, err := json.Marshal(gids)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(`SELECT id,group_id,day,map_id,color,points FROM strokes
		WHERE event_id=? AND group_id IN (SELECT value FROM json_each(?)) ORDER BY id`, db.ev.ID, string(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Stroke{}
	for rows.Next() {
		var s Stroke
		var points string
		if err := rows.Scan(&s.ID, &s.GroupID, &s.Day, &s.MapID, &s.Color, &points); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(points), &s.Points); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

func (s *Server) apiCreateStroke(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventOf(w, r)
	if !ok {
		return
	}
	gid, ok := s.writeGroup(w, r)
	if !ok {
		return
	}
	var st Stroke
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&st); err != nil {
		apiError(w, 400, err)
		return
	}
	if err := ev.checkStroke(&st); err != nil {
		apiError(w, 400, err)
		return
	}
	points, err := json.Marshal(st.Points)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	// 本数の上限も同じ文で確かめる
	res, err := s.db.Exec(`INSERT INTO strokes(event_id,group_id,user_id,day,map_id,color,points,created_at)
		SELECT ?,?,?,?,?,?,?,? WHERE (SELECT count(*) FROM strokes WHERE event_id=? AND group_id=?) < ?`,
		ev.ID, gid, userOf(r).ID, st.Day, st.MapID, st.Color, string(points), time.Now().Format(time.RFC3339), ev.ID, gid, maxStrokes)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		apiError(w, 409, errTooManyStrokes)
		return
	}
	st.ID, _ = res.LastInsertId()
	st.GroupID = gid
	writeJSON(w, 200, st)
}

// apiDeleteStroke は、グループの人なら誰でも使える。ほかの人が先に消していても成功とする
func (s *Server) apiDeleteStroke(w http.ResponseWriter, r *http.Request) {
	_, err := s.db.Exec(`DELETE FROM strokes WHERE id=? AND `+canUse, pathID(r, "id"), userOf(r).ID)
	done(w, err)
}
