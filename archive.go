package main

import (
	"errors"
	"net/http"
	"sync"
)

// 過去の回。/archive/<ID> は今の回と同じ画面で、X-Comap-Event で見る回を伝えてくる。

// pastEvents は、今の回以外のイベント定義を、一度読んだら覚えておく
type pastEvents struct {
	sync.Mutex
	byID map[string]*Event
}

// event はイベント定義を返す。空なら今の回
func (s *Server) event(id string) (*Event, error) {
	if id == "" || id == s.ev.ID {
		return s.ev, nil
	}
	s.past.Lock()
	defer s.past.Unlock()
	if ev := s.past.byID[id]; ev != nil {
		return ev, nil
	}
	ev, err := loadEvent(s.dataDir, id)
	if err != nil {
		return nil, err
	}
	if s.past.byID == nil {
		s.past.byID = map[string]*Event{}
	}
	s.past.byID[id] = ev
	return ev, nil
}

// eventOf は、画面が見ている回を返す
func (s *Server) eventOf(w http.ResponseWriter, r *http.Request) (*Event, bool) {
	ev, err := s.event(r.Header.Get("X-Comap-Event"))
	if err != nil {
		apiError(w, 404, errors.New("この回の定義がありません"))
		return nil, false
	}
	return ev, true
}

func (s *Server) archivePage(w http.ResponseWriter, r *http.Request) {
	ev, err := s.event(r.PathValue("id"))
	if err != nil {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	s.page(w, "web/index.html", ev)
}

// apiEvents は、参加しているグループにサークルがある回を、新しい順に返す
func (s *Server) apiEvents(w http.ResponseWriter, r *http.Request) {
	rows, err := s.db.Query(`SELECT event_id,count(*) FROM circles WHERE `+canUse+` GROUP BY event_id ORDER BY max(id) DESC`, userOf(r).ID)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	defer rows.Close()
	type event struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Circles int    `json:"circles"`
		Current bool   `json:"current"`
		Missing bool   `json:"missing"` // 定義のファイルが無く、開けない
	}
	out := []event{}
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.ID, &e.Circles); err != nil {
			apiError(w, 500, err)
			return
		}
		e.Name, e.Current = e.ID, e.ID == s.ev.ID
		if ev, err := s.event(e.ID); err == nil {
			e.Name = ev.Name
		} else {
			e.Missing = true
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		apiError(w, 500, err)
		return
	}
	writeJSON(w, 200, out)
}
