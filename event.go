package main

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// 同梱のイベント定義。<data>/events/<ID>/ に同じ ID の定義を置くと、そちらが優先される。
//
//go:embed events/*/*.json
var eventsFS embed.FS

// Event はイベント(C109 など)ごとに変わる値。events/<ID>/event.json から読む。
type Event struct {
	ID      string     `json:"-"` // ディレクトリ名
	Name    string     `json:"name"`
	Days    []string   `json:"days"`
	Areas   []Area     `json:"areas"`
	Maps    []EventMap `json:"maps"`
	Example string     `json:"example"` // 入力例に使うスペース番号

	Blocks  []BlockRect    `json:"-"` // blocks.json(省略可)
	Scenery map[string]any `json:"-"` // scenery.json(省略可)。図形だけの表示に描く柱など
	spaceRe *regexp.Regexp // 「東ア01a」形式の解釈
}

type Area struct {
	Name string `json:"name"`
	// 英字ブロックの表記。"upper" / "lower" なら地図に合わせて変換する。空ならそのまま
	BlockCase string `json:"block_case"`
}

type EventMap struct {
	ID     string     `json:"id"`
	Label  string     `json:"label"`
	Area   string     `json:"area"`
	Image  string     `json:"image"`  // <data>/maps/<イベントID>/ の中のファイル名
	Size   []int      `json:"size"`   // 画像の幅と高さ(省略可)。あれば、画像が無くても図形で表示できる
	Source *MapSource `json:"source"` // 画像が無いときの取得元(省略可)
}

type MapSource struct {
	URL    string `json:"url"`
	Page   int    `json:"page"`   // PDF のページ(省略時 1)
	DPI    int    `json:"dpi"`    // PDF を画像にする解像度(省略時 200)
	SHA256 string `json:"sha256"` // 座標を作ったときのファイル。違えば警告する(省略可)
}

var (
	idRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)
	imageRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*\.(png|jpg|jpeg|webp)$`)
)

func loadEvent(dataDir, id string) (*Event, error) {
	if !idRe.MatchString(id) {
		return nil, fmt.Errorf("イベントID %q が不正です(英小文字・数字・-・_)", id)
	}
	var fsys fs.FS
	if dir := filepath.Join(dataDir, "events", id); fileExists(filepath.Join(dir, "event.json")) {
		fsys = os.DirFS(dir)
	} else {
		fsys, _ = fs.Sub(eventsFS, "events/"+id)
	}
	raw, err := fs.ReadFile(fsys, "event.json")
	if err != nil {
		return nil, fmt.Errorf("イベント %q の定義がありません: %w", id, err)
	}
	ev := &Event{ID: id}
	if err := json.Unmarshal(raw, ev); err != nil {
		return nil, fmt.Errorf("%s/event.json: %w", id, err)
	}
	raw, err = fs.ReadFile(fsys, "blocks.json")
	if err == nil {
		err = json.Unmarshal(raw, &ev.Blocks)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s/blocks.json: %w", id, err)
	}
	raw, err = fs.ReadFile(fsys, "scenery.json")
	if err == nil {
		err = json.Unmarshal(raw, &ev.Scenery)
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%s/scenery.json: %w", id, err)
	}
	if err := ev.init(); err != nil {
		return nil, fmt.Errorf("%s/event.json: %w", id, err)
	}
	return ev, nil
}

func (ev *Event) init() error {
	if ev.Name == "" || len(ev.Days) == 0 || len(ev.Areas) == 0 || len(ev.Maps) == 0 {
		return errors.New("name, days, areas, maps は必須です")
	}
	areas := map[string]bool{}
	var names []string
	for _, a := range ev.Areas {
		if a.Name == "" || areas[a.Name] {
			return fmt.Errorf("areas の name %q が空か重複しています", a.Name)
		}
		if a.BlockCase != "" && a.BlockCase != "upper" && a.BlockCase != "lower" {
			return fmt.Errorf("block_case %q は upper か lower にしてください", a.BlockCase)
		}
		areas[a.Name] = true
		names = append(names, a.Name)
	}
	maps := map[string]bool{}
	for _, m := range ev.Maps {
		switch {
		case !idRe.MatchString(m.ID) || maps[m.ID]:
			return fmt.Errorf("maps の id %q が不正か重複しています", m.ID)
		case !areas[m.Area]:
			return fmt.Errorf("地図 %s の area %q が areas にありません", m.ID, m.Area)
		case !imageRe.MatchString(m.Image):
			return fmt.Errorf("地図 %s の image %q が不正です", m.ID, m.Image)
		case m.Size != nil && (len(m.Size) != 2 || m.Size[0] < 1 || m.Size[1] < 1):
			return fmt.Errorf("地図 %s の size は [幅, 高さ] にしてください", m.ID)
		}
		maps[m.ID] = true
	}
	for _, b := range ev.Blocks {
		if !maps[b.MapID] {
			return fmt.Errorf("blocks.json の map_id %q が maps にありません", b.MapID)
		}
	}
	if ev.Example == "" {
		ev.Example = ev.Areas[0].Name + "ア01a"
	}
	// 「東」と「東7」のような前方一致があるとき、長い方を先に試す
	sort.SliceStable(names, func(i, j int) bool { return len(names[i]) > len(names[j]) })
	for i := range names {
		names[i] = regexp.QuoteMeta(names[i])
	}
	ev.spaceRe = regexp.MustCompile(`^(` + strings.Join(names, "|") + `)\s*([^\d\s\-]{1,3})\s*-?\s*(\d{1,3})\s*((?i:ab|a|b)?)$`)
	return nil
}

// normalizeBlock はブロック名の表記を地図に合わせる
func (ev *Event) normalizeBlock(area, block string) string {
	block = strings.TrimSpace(toHalfWidth(block))
	for _, a := range ev.Areas {
		if a.Name == area {
			switch a.BlockCase {
			case "upper":
				return strings.ToUpper(block)
			case "lower":
				return strings.ToLower(block)
			}
		}
	}
	return block
}

// clientMaps は画面に渡す地図の一覧
func (ev *Event) clientMaps() []map[string]any {
	out := []map[string]any{}
	for _, m := range ev.Maps {
		out = append(out, map[string]any{
			"id": m.ID, "label": m.Label, "area": m.Area, "image": "/maps/" + ev.ID + "/" + m.Image, "size": m.Size,
		})
	}
	return out
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
