package library

import (
	"context"
	"log"
	"time"
)

// 三种计划互斥。旧配置只包含小时数，全部为空或 0 时关闭定时扫描。
func (st *Settings) normalizeSchedule() {
	if st.ScanDailyAt != "" {
		if _, err := time.Parse("15:04", st.ScanDailyAt); err == nil && len(st.ScanDailyAt) == 5 {
			st.ScanIntervalHours, st.ScanIntervalMinutes = 0, 0
			return
		}
		st.ScanDailyAt = ""
	}
	const maxInterval = time.Duration(1<<63 - 1)
	st.ScanIntervalMinutes = min(max(st.ScanIntervalMinutes, 0), int(maxInterval/time.Minute))
	st.ScanIntervalHours = min(max(st.ScanIntervalHours, 0), int(maxInterval/time.Hour))
	if st.ScanIntervalMinutes > 0 {
		st.ScanIntervalHours = 0
	}
}

// NextScanAt 以各库上次完成目录比对的时间为起点。返回 0 表示关闭。
func (st Settings) NextScanAt(lastScanAt int64) int64 {
	last := time.Unix(lastScanAt, 0)
	if st.ScanDailyAt != "" {
		at, err := time.Parse("15:04", st.ScanDailyAt)
		if err != nil {
			return 0
		}
		next := time.Date(last.Year(), last.Month(), last.Day(), at.Hour(), at.Minute(), 0, 0, last.Location())
		if !next.After(last) {
			next = next.AddDate(0, 0, 1)
		}
		return next.Unix()
	}
	if st.ScanIntervalMinutes > 0 {
		return last.Add(time.Duration(st.ScanIntervalMinutes) * time.Minute).Unix()
	}
	if st.ScanIntervalHours > 0 {
		return last.Add(time.Duration(st.ScanIntervalHours) * time.Hour).Unix()
	}
	return 0
}

// RunScheduler 保留启动扫描和目录监听。设置变更后立刻重新计算计划。
func (s *Service) RunScheduler(ctx context.Context) {
	libs, err := s.DB.ListLibraries(ctx)
	if err != nil {
		log.Printf("启动扫描读取媒体库失败: %v", err)
	}
	for _, l := range libs {
		s.EnqueueScan(l.ID, false)
	}
	s.RestartWatcher()
	defer s.stopWatcher()
	for ctx.Err() == nil {
		var tick <-chan time.Time
		st := s.Settings(ctx)
		if st.ScanDailyAt != "" || st.ScanIntervalHours > 0 || st.ScanIntervalMinutes > 0 {
			tick = time.After(s.scheduleScans(ctx, st, time.Now()))
		}
		select {
		case <-ctx.Done():
			return
		case <-s.scheduleChanged:
		case <-tick:
		}
	}
}

// 按最近的到期时间唤醒，至少每分钟重新检查新增库、任务完成情况和系统时间。
func (s *Service) scheduleScans(ctx context.Context, st Settings, now time.Time) time.Duration {
	wait := time.Minute
	libs, err := s.DB.ListLibraries(ctx)
	if err != nil {
		log.Printf("定时扫描读取媒体库失败: %v", err)
		return wait
	}
	for _, l := range libs {
		next := st.NextScanAt(l.LastScanAt)
		if next == 0 {
			continue
		}
		if delay := time.Unix(next, 0).Sub(now); delay > 0 {
			wait = min(wait, delay)
		} else if ctx.Err() == nil && !s.progress.active(l.ID) {
			// 已在排队、扫描或生成预览图时不重复派发，也不重置正在显示的进度。
			s.EnqueueScan(l.ID, false)
		}
	}
	return wait
}
