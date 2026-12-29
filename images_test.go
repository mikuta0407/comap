package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
)

func pngOf(w, h int) string {
	var b bytes.Buffer
	png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)))
	return b.String()
}

func TestCircleImage(t *testing.T) {
	a := newTestApp(t)
	files := func() int {
		fs, _ := os.ReadDir(a.s.imageDir)
		return len(fs)
	}
	c := a.seed()
	url := fmt.Sprintf("/api/circles/%d", c.ID)
	if c.Image != "" {
		t.Fatal("最初は画像なしのはず")
	}
	first := a.circle("PUT", url+"/image", pngOf(180, 256))
	if w := a.do("GET", "/images/"+first.Image, ""); w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Body.String() != pngOf(180, 256) {
		t.Fatalf("画像が返らない: %d %v", w.Code, w.Header())
	}
	// 通常の保存では変えられず、消えもしない
	if got := a.circle("PATCH", url, `{"name":"U","image":"../comap.db"}`); got.Image != first.Image || got.Name != "U" {
		t.Fatalf("%+v", got)
	}
	if got := a.circle("POST", "/api/circles", `{"name":"V","image":"`+first.Image+`"}`); got.Image != "" {
		t.Fatal("登録時に他の画像を指せてしまう")
	}
	// 差し替えると前のファイルは消える
	second := a.circle("PUT", url+"/image", pngOf(10, 10))
	if second.Image == first.Image || files() != 1 || a.do("GET", "/images/"+first.Image, "").Code != 404 {
		t.Fatal("差し替え前の画像が残っている")
	}
	for name, body := range map[string]string{
		"画像でない": "<svg onload=alert(1)>", "空": "", "大きすぎる寸法": pngOf(maxImageSide+1, 1),
		"大きすぎるファイル": pngOf(10, 10) + strings.Repeat("x", maxImageBytes),
	} {
		if w := a.do("PUT", url+"/image", body); w.Code != 400 {
			t.Errorf("%s: %d", name, w.Code)
		}
	}
	if a.do("GET", "/images/..%2Fcomap.db", "").Code != 404 || files() != 1 {
		t.Error("不正な名前か、失敗した画像が残っている")
	}

	// 参加していないグループの画像は、見ることも変えることもできない
	if _, err := a.s.db.Exec(`UPDATE circles SET group_id=(SELECT id FROM user_groups WHERE id<>1 LIMIT 1) WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := a.s.db.Exec(`DELETE FROM members WHERE group_id IS NOT 1`); err != nil {
		t.Fatal(err)
	}
	var gid any
	a.s.db.QueryRow(`SELECT group_id FROM circles WHERE id=?`, c.ID).Scan(&gid)
	for _, r := range [][3]string{{"GET", "/images/" + second.Image, ""}, {"PUT", url + "/image", pngOf(5, 5)}, {"DELETE", url + "/image", ""}} {
		if w := a.do(r[0], r[1], r[2]); w.Code != 404 {
			t.Errorf("他のグループ(%v)の %s: %d", gid, r[0], w.Code)
		}
	}
	a.do("DELETE", url, "")
	if files() != 1 {
		t.Error("他のグループの画像が消えた")
	}
	if _, err := a.s.db.Exec(`UPDATE circles SET group_id=1 WHERE id=?`, c.ID); err != nil {
		t.Fatal(err)
	}

	if got := a.circle("DELETE", url+"/image", ""); got.Image != "" || files() != 0 {
		t.Error("画像を外せない")
	}
	a.circle("PUT", url+"/image", pngOf(5, 5))
	a.do("DELETE", url, "")
	if files() != 0 {
		t.Error("サークルを消しても画像が残る")
	}
}
