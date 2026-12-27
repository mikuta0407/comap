package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const maxMapSource = 64 << 20

// fetchMaps は、まだ無い地図画像を配布元から取得する。
// 画像は著作物なのでリポジトリやイメージには含めず、各自の環境で取得する。
func fetchMaps(ctx context.Context, ev *Event, dir string) {
	for _, m := range ev.Maps {
		dst := filepath.Join(dir, m.Image)
		if fileExists(dst) {
			continue
		}
		if m.Source == nil {
			log.Printf("地図 %s がありません。%s に置いてください", m.ID, dst)
			continue
		}
		log.Printf("地図 %s を取得しています: %s", m.ID, m.Source.URL)
		if err := fetchMap(ctx, m, dst); err != nil {
			log.Printf("地図 %s を取得できませんでした(次の起動時に再試行します): %v", m.ID, err)
			continue
		}
		log.Printf("地図 %s を保存しました: %s", m.ID, dst)
	}
}

func fetchMap(ctx context.Context, m EventMap, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", m.Source.URL, nil)
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %s", res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxMapSource+1))
	if err != nil {
		return err
	}
	if len(body) > maxMapSource {
		return fmt.Errorf("ファイルが大きすぎます(上限 %d MiB)", maxMapSource>>20)
	}
	if sum := fmt.Sprintf("%x", sha256.Sum256(body)); m.Source.SHA256 != "" && sum != m.Source.SHA256 {
		log.Printf("警告: 地図 %s の配布元のファイルが、座標を作ったときと違います。位置がずれていないか確認してください", m.ID)
	}

	// 途中で止まっても壊れた画像を残さないよう、別名で作ってから置き換える
	tmp, err := os.MkdirTemp(filepath.Dir(dst), ".fetch-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	out := filepath.Join(tmp, "map.png")
	if bytes.HasPrefix(body, []byte("%PDF-")) {
		src := filepath.Join(tmp, "map.pdf")
		if err := os.WriteFile(src, body, 0o644); err != nil {
			return err
		}
		page, dpi := max(m.Source.Page, 1), m.Source.DPI
		if dpi <= 0 {
			dpi = 200
		}
		cmd := exec.CommandContext(ctx, "pdftoppm", "-png", "-r", strconv.Itoa(dpi),
			"-f", strconv.Itoa(page), "-singlefile", src, strings.TrimSuffix(out, ".png"))
		if msg, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("pdftoppm(poppler-utils)で変換できません: %w %s", err, bytes.TrimSpace(msg))
		}
	} else if strings.HasPrefix(http.DetectContentType(body), "image/") {
		if err := os.WriteFile(out, body, 0o644); err != nil {
			return err
		}
	} else {
		return fmt.Errorf("PDF でも画像でもないファイルです(%s)", http.DetectContentType(body))
	}
	return os.Rename(out, dst)
}
