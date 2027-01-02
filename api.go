package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

// apiState は全データを返す。?lite=1 は定期同期用で、ブロック枠を省く。
// 内容が変わっていなければ 304 を返し、弱い電波での通信量を抑える。
func (s *Server) apiState(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventOf(w, r)
	if !ok {
		return
	}
	db, u := s.db.at(ev), userOf(r)
	groups, err := s.db.groupsOf(u.ID)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	// "all" なら参加している全グループをまとめて返す(1つだけなら、そのグループを開く)
	all := r.Header.Get("X-Comap-Group") == "all" && len(groups) > 1
	var group *Group
	var gids []int64
	if all {
		for _, g := range groups {
			gids = append(gids, g.ID)
		}
	} else if group = s.currentGroup(r, groups, false); group != nil {
		gids = []int64{group.ID}
	}
	circles, err := db.listCircles(gids...)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	strokes, err := db.listStrokes(gids...)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	areas := []string{}
	for _, a := range ev.Areas {
		areas = append(areas, a.Name)
	}
	state := map[string]any{
		"event":   map[string]string{"id": ev.ID, "name": ev.Name, "example": ev.Example},
		"days":    ev.Days,
		"areas":   areas,
		"maps":    ev.clientMaps(),
		"circles": circles,
		"strokes": strokes,
		"me":      u,
		"groups":  groups,
		"group":   group, // 参加しているグループが無いときと、全グループ表示のときは null
		"all":     all,
	}
	if r.URL.Query().Get("lite") == "" {
		state["scenery"] = ev.Scenery
		if state["blocks"], err = db.listBlocks(); err != nil {
			apiError(w, 500, err)
			return
		}
	}
	body, err := json.Marshal(state)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	etag := fmt.Sprintf(`"%x"`, sha256.Sum256(body))
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, no-cache")
	// リバースプロキシが圧縮時に弱いETag(W/)へ変えることがある
	if strings.TrimPrefix(r.Header.Get("If-None-Match"), "W/") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Write(body)
}

// toHalfWidth は全角の英数字・記号・空白を半角にする(ア01ａ → ア01a)
func toHalfWidth(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r >= '！' && r <= '～':
			return r - '！' + '!'
		case r == '\u3000':
			return ' '
		case r == '\u2212' || r == '\u2010' || r == '\u2013': // − ‐ –
			return '-'
		}
		return r
	}, s)
}

// normalizeURL はリンクとして開ける URL だけを通す。https:// は省略できる。
// javascript: などを通すと、同じグループの人が開いたときに実行されてしまう。
func normalizeURL(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if !strings.Contains(s, "://") {
		s = "https://" + s
	}
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || len(s) > 2000 {
		return "", errors.New("URL は http:// か https:// で始まるものを入れてください")
	}
	return u.String(), nil
}

func normalizePriority(p int) int { return min(max(p, 0), 9999) }

func (ev *Event) normalizeCircle(c *Circle) {
	c.Block = ev.normalizeBlock(c.Area, c.Block)
	if c.Day < 1 || c.Day > len(ev.Days) {
		c.Day = 1
	}
	switch c.Side = strings.ToLower(c.Side); c.Side {
	case "", "a", "b", "ab": // ab は机1本を使う合体サークル
	default:
		c.Side = ""
	}
	if c.Category == "" {
		c.Category = "want"
	}
	c.Priority = normalizePriority(c.Priority)
	if c.MemoMode != "memo" {
		c.MemoMode = "items"
	}
	switch c.DoneOverride {
	case "done", "undone", "soldout":
	default:
		c.DoneOverride = "auto"
	}
	if c.Items == nil {
		c.Items = []Item{}
	}
	for i := range c.Items {
		if c.Items[i].Qty < 1 {
			c.Items[i].Qty = 1
		}
	}
}

func (s *Server) apiCreateCircle(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventOf(w, r)
	if !ok {
		return
	}
	gid, ok := s.writeGroup(w, r)
	if !ok {
		return
	}
	var c Circle
	if err := json.NewDecoder(r.Body).Decode(&c); err != nil {
		apiError(w, 400, err)
		return
	}
	c.ID, c.Image = 0, ""
	ev.normalizeCircle(&c)
	var err error
	if c.URL, err = normalizeURL(c.URL); err != nil {
		apiError(w, 400, err)
		return
	}
	if err := s.db.at(ev).createCircle(gid, &c); err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, c)
}

// badRequest: クライアントが送った内容に問題があるエラー
type badRequest struct{ error }

func saveError(w http.ResponseWriter, err error) {
	var bad badRequest
	switch {
	case errors.Is(err, errNotFound):
		apiError(w, 404, err)
	case errors.Is(err, errInvite):
		apiError(w, 410, err)
	case errors.Is(err, errForbidden):
		apiError(w, 403, err)
	case errors.Is(err, errNameTaken), errors.Is(err, errDuplicate):
		apiError(w, 409, err)
	case errors.As(err, &bad):
		apiError(w, 400, err)
	default:
		apiError(w, 500, err)
	}
}

// apiPatchCircle は送られた項目だけを更新する(詳細は DB.patchCircle)
func (s *Server) apiPatchCircle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	// 館や日程の解釈は、開いている画面ではなく、そのサークルのイベントに合わせる
	evID, err := s.db.checkCircle(userOf(r).ID, id)
	if err != nil {
		saveError(w, err)
		return
	}
	ev, err := s.event(evID)
	if err != nil {
		saveError(w, badRequest{err})
		return
	}
	c, err := s.db.at(ev).patchCircle(userOf(r).ID, id, body)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, c)
}

// apiSetPriorities は、リストで並べ替えた優先度をまとめて保存する
func (s *Server) apiSetPriorities(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Priorities map[int64]int `json:"priorities"` // サークルの ID → 優先度
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiError(w, 400, err)
		return
	}
	done(w, s.db.setPriorities(userOf(r).ID, req.Priorities))
}

func (s *Server) apiPatchItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	var req struct {
		Purchased *bool `json:"purchased"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiError(w, 400, err)
		return
	}
	if req.Purchased == nil {
		apiError(w, 400, errors.New("purchased is required"))
		return
	}
	c, err := s.db.setPurchased(userOf(r).ID, id, *req.Purchased)
	if err != nil {
		saveError(w, err)
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) apiDeleteCircle(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	evID, image, err := s.db.deleteCircle(userOf(r).ID, id)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	s.removeImage(evID, image)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) apiCreateBlock(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventOf(w, r)
	if !ok {
		return
	}
	var b BlockRect
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		apiError(w, 400, err)
		return
	}
	b.ID = 0
	if err := s.db.at(ev).saveBlock(&b); err != nil {
		apiError(w, 500, err)
		return
	}
	writeJSON(w, 200, b)
}

func (s *Server) apiUpdateBlock(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	var b BlockRect
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		apiError(w, 400, err)
		return
	}
	b.ID = id
	if err := s.db.saveBlock(&b); err != nil {
		apiError(w, 500, err)
		return
	}
	writeJSON(w, 200, b)
}

func (s *Server) apiDeleteBlock(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		apiError(w, 400, err)
		return
	}
	if err := s.db.deleteBlock(id); err != nil {
		apiError(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---- 一括インポート ----
// 形式(タブ or カンマ区切り、1行1サークル):
//
//	日, スペース, サークル名, 分類, 依頼者, メモ
//	例: 1	東ア01a	サンプルサークル	絶対		新刊
//
// 日とスペースは全角でもよい。同じ日・スペース・サークル名が登録済みの行は取り込まない。
var categoryNames = map[string]string{
	"絶対": "must", "できれば": "want", "もしあれば": "maybe", "見送り": "skip", "お使い": "errand", "ご挨拶": "greet",
	"通販": "online", "通販・DLあり": "online", "online": "online", "DL": "dl", "dl": "dl",
	"must": "must", "want": "want", "maybe": "maybe", "skip": "skip", "errand": "errand", "greet": "greet",
}

// splitImportLine は1行を最大6列に分ける。最後の列(メモ)に含まれる区切り文字は残す。
func splitImportLine(line string) []string {
	const cols = 6
	if strings.Contains(line, "\t") {
		return strings.SplitN(strings.TrimRight(line, "\t"), "\t", cols)
	}
	line = strings.TrimRight(line, ",")
	if strings.Contains(line, `"`) { // "a,b" 形式の引用符つきCSV
		if f, err := csv.NewReader(strings.NewReader(line)).Read(); err == nil {
			if len(f) > cols {
				f = append(f[:cols-1:cols-1], strings.Join(f[cols-1:], ","))
			}
			return f
		}
	}
	return strings.SplitN(line, ",", cols)
}

func (s *Server) apiImport(w http.ResponseWriter, r *http.Request) {
	ev, ok := s.eventOf(w, r)
	if !ok {
		return
	}
	db := s.db.at(ev)
	var req struct {
		Text string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		apiError(w, 400, err)
		return
	}
	type circleKey struct {
		day, num                int
		area, block, side, name string
	}
	keyOf := func(c *Circle) circleKey {
		return circleKey{c.Day, c.Num, c.Area, c.Block, c.Side, c.Name}
	}
	gid, ok := s.writeGroup(w, r)
	if !ok {
		return
	}
	existing, err := db.listCircles(gid)
	if err != nil {
		apiError(w, 500, err)
		return
	}
	seen := map[circleKey]bool{}
	for i := range existing {
		seen[keyOf(&existing[i])] = true
	}

	added, skipped := 0, 0
	var errs []string
	for ln, line := range strings.Split(req.Text, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := splitImportLine(line)
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		get := func(i int) string {
			if i < len(fields) {
				return fields[i]
			}
			return ""
		}
		c := Circle{DoneOverride: "auto", MemoMode: "items", Items: []Item{}}

		dayStr := strings.TrimSpace(strings.TrimSuffix(toHalfWidth(get(0)), "日目"))
		day, err := strconv.Atoi(dayStr)
		if err != nil || day < 1 || day > len(ev.Days) {
			errs = append(errs, fmt.Sprintf("%d行目: 日が不正です(1〜%d): %q", ln+1, len(ev.Days), get(0)))
			continue
		}
		c.Day = day

		m := ev.spaceRe.FindStringSubmatch(strings.TrimSpace(toHalfWidth(get(1))))
		if m == nil {
			errs = append(errs, fmt.Sprintf("%d行目: スペースを解釈できません(例: %s): %q", ln+1, ev.Example, get(1)))
			continue
		}
		c.Area = m[1]
		c.Block = ev.normalizeBlock(m[1], m[2])
		c.Num, _ = strconv.Atoi(m[3])
		c.Side = strings.ToLower(m[4])

		c.Name = get(2)
		if c.Name == "" {
			errs = append(errs, fmt.Sprintf("%d行目: サークル名が空です", ln+1))
			continue
		}
		if cat, ok := categoryNames[get(3)]; ok {
			c.Category = cat
		} else if get(3) == "" {
			c.Category = "want"
		} else {
			errs = append(errs, fmt.Sprintf("%d行目: 分類が不正です(絶対/できれば/もしあれば/見送り/お使い/ご挨拶/通販/DL): %q", ln+1, get(3)))
			continue
		}
		c.Requester = get(4)
		c.Note = get(5)
		if c.Note != "" {
			c.MemoMode = "memo"
		}
		if seen[keyOf(&c)] {
			skipped++
			continue
		}
		if err := db.createCircle(gid, &c); err != nil {
			apiError(w, 500, err)
			return
		}
		seen[keyOf(&c)] = true
		added++
	}
	writeJSON(w, 200, map[string]any{"added": added, "skipped": skipped, "errors": errs})
}
