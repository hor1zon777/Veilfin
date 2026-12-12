package db

import (
	"context"
	"database/sql"
)

// LoginEvent 只记录登录来源和结果，不保存登录凭据。
type LoginEvent struct {
	ID     int64  `json:"id"`
	At     int64  `json:"at"`
	Method string `json:"method"`
	Result string `json:"result"`
	IP     string `json:"ip"`
	UA     string `json:"ua"`
}

func (d *DB) RecordLogin(ctx context.Context, uid int64, event LoginEvent) error {
	return d.Tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "INSERT INTO login_events(user_id,occurred_at,method,result,ip,ua) VALUES(?,?,?,?,?,?)",
			uid, event.At, event.Method, event.Result, event.IP, event.UA); err != nil {
			return err
		}
		if event.Result == "success" {
			_, err := tx.ExecContext(ctx, "UPDATE users SET last_login_at=MAX(last_login_at,?) WHERE id=?", event.At, uid)
			return err
		}
		return nil
	})
}

type ActivityQuery struct {
	ID     int64  `json:"id"`
	Since  int64  `json:"since"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
	Search string `json:"search"`
	Result string `json:"result"`
}

func (d *DB) LoginHistory(ctx context.Context, q ActivityQuery) ([]LoginEvent, int, error) {
	from := " FROM login_events WHERE user_id=? AND occurred_at>=?"
	args := []any{q.ID, q.Since}
	if q.Result == "failure" {
		from += " AND result IN ('wrong_password','locked','disabled')"
	} else if q.Result == "success" {
		from += " AND result='success'"
	}
	var total int
	if err := d.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.R.QueryContext(ctx, "SELECT id,occurred_at,method,result,ip,ua"+from+" ORDER BY occurred_at DESC,id DESC LIMIT ? OFFSET ?",
		append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []LoginEvent{}
	for rows.Next() {
		var e LoginEvent
		if err := rows.Scan(&e.ID, &e.At, &e.Method, &e.Result, &e.IP, &e.UA); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

// 每次播放使用当次的 last_pos，而不是用户在这个视频上的最新进度。
type WatchEvent struct {
	ID        int64   `json:"id"`
	StartedAt int64   `json:"startedAt"`
	Title     string  `json:"title"`
	Library   string  `json:"library"`
	Watched   float64 `json:"watched"`
	Position  float64 `json:"position"`
	Duration  float64 `json:"duration"`
}

func (d *DB) WatchHistory(ctx context.Context, q ActivityQuery, visible []int64) ([]WatchEvent, int, error) {
	out := []WatchEvent{}
	if len(visible) == 0 {
		return out, 0, nil
	}
	from := ` FROM play_events e JOIN items i ON i.id=e.item_id JOIN libraries l ON l.id=i.library_id
		WHERE e.user_id=? AND e.started_at>=? AND i.library_id IN (` + placeholders(len(visible)) + ")"
	args := append([]any{q.ID, q.Since}, int64Args(visible)...)
	if q.Search != "" {
		from += " AND instr(lower(i.title), lower(?))>0"
		args = append(args, q.Search)
	}
	var total int
	if err := d.R.QueryRowContext(ctx, "SELECT COUNT(*)"+from, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := d.R.QueryContext(ctx, "SELECT e.id,e.started_at,i.title,l.name,e.watched,e.last_pos,i.duration"+from+
		" ORDER BY e.started_at DESC,e.id DESC LIMIT ? OFFSET ?", append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var e WatchEvent
		if err := rows.Scan(&e.ID, &e.StartedAt, &e.Title, &e.Library, &e.Watched, &e.Position, &e.Duration); err != nil {
			return nil, 0, err
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}
