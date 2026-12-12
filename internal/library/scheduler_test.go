package library

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"veilfin/internal/db"
)

func TestNextScanAt(t *testing.T) {
	last := time.Date(2026, 12, 31, 15, 30, 0, 0, time.Local)
	for _, tc := range []struct {
		st   Settings
		want int64
	}{
		{Settings{}, 0},
		{DefaultSettings(), last.Add(6 * time.Hour).Unix()},
		{Settings{ScanIntervalHours: 2}, last.Add(2 * time.Hour).Unix()},
		{Settings{ScanIntervalMinutes: 15}, last.Add(15 * time.Minute).Unix()},
		{Settings{ScanDailyAt: "15:31"}, last.Add(time.Minute).Unix()},
		{Settings{ScanDailyAt: "15:30"}, last.AddDate(0, 0, 1).Unix()},
		{Settings{ScanDailyAt: "00:00"}, time.Date(2027, 1, 1, 0, 0, 0, 0, time.Local).Unix()},
	} {
		if got := tc.st.NextScanAt(last.Unix()); got != tc.want {
			t.Errorf("%+v: next = %d, want %d", tc.st, got, tc.want)
		}
	}
}

// 不启用目录监听和 ffmpeg，确保文件变更由定时器发现，未变化的条目不重复入队。
func TestScheduledIncrementalScan(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	d, err := db.Open(db.PathIn(t.TempDir()))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.SetSetting(ctx, "config", `{"scanIntervalHours":0,"watchEnabled":false}`); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	id, err := d.CreateLibrary(ctx, &db.Library{Name: "测试", Kind: "home", Paths: []string{root}, Scraper: "tmdb"})
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, content string) {
		t.Helper()
		p := filepath.Join(root, name+".mp4")
		if err := os.WriteFile(p, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		mtime := time.Now().Add(-time.Hour)
		if err := os.Chtimes(p, mtime, mtime); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name+".json"), []byte(`{"title":"本地标题"}`), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("unchanged", "a")
	write("changed", "b")
	write("removed", "c")
	s := New(ctx, d, nil, t.TempDir())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.RunScheduler(ctx)
	}()
	defer func() {
		cancel()
		<-done
		s.Stopped()
	}()
	waitScan := func(added int) ScanProgress {
		t.Helper()
		for ctx.Err() == nil {
			for _, p := range s.ScanProgress() {
				if p.Phase == "failed" || p.Failed != 0 {
					t.Fatalf("扫描失败: %+v", p)
				}
				if p.Phase == "done" && p.Added == added {
					return p
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("扫描超时: %+v", s.ScanProgress())
		return ScanProgress{}
	}
	waitScan(3) // 即使关闭定时扫描，仍然执行启动扫描
	st := s.Settings(ctx)
	if st.NextScanAt(time.Now().Unix()) != 0 {
		t.Fatal("旧设置中的关闭状态应保留")
	}
	write("changed", "longer")
	write("new", "d")
	if err := os.Remove(filepath.Join(root, "removed.mp4")); err != nil {
		t.Fatal(err)
	}
	// 将下次计划放在一秒后，不必等待完整的一分钟。
	last := time.Now().Unix() - 59
	if _, err := d.W.ExecContext(ctx, "UPDATE libraries SET last_scan_at=? WHERE id=?", last, id); err != nil {
		t.Fatal(err)
	}
	st.ScanIntervalMinutes = 1
	if err := s.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}
	p := waitScan(1)
	if p.Refresh || p.Started < last+60 || p.Found != 3 || p.Changed != 1 || p.Removed != 1 || p.Total != 1 {
		t.Fatalf("增量扫描结果不正确: %+v", p)
	}
	files, err := d.LibraryFiles(ctx, id)
	if err != nil || len(files) != 3 || files[filepath.Join(root, "changed.mp4")].Size != 6 || files[filepath.Join(root, "new.mp4")].ID == 0 {
		t.Fatalf("文件变更未同步: %v, %v", files, err)
	}
	s.scheduleScans(ctx, st, time.Now().Add(2*time.Minute))
	if p := waitScan(0); p.Total != 0 || p.Changed != 0 || p.Removed != 0 {
		t.Fatalf("无变化时不应重复处理: %+v", p)
	}
}
