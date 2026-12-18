package server

import (
	"sync"
	"time"

	"veilfin/internal/proto"
)

const (
	sessionMaxAge  = 24 * time.Hour
	sessionIdleTTL = 2 * time.Hour
	maxSessions    = 10000
)

type serverSession struct {
	*proto.Session

	mu            sync.Mutex
	userID        int64
	unlockedUntil time.Time
	loginFails    int
	lastSeen      time.Time
	rids          map[string]time.Time // 防重放：最近见过的请求 ID
	captcha       *captchaChallenge    // 当前待核销的登录验证码挑战
}

// setUser 切换会话身份。身份变化时一律清除解锁状态，防止继承上一个用户的 PIN 解锁。
func (ss *serverSession) setUser(uid int64) {
	ss.mu.Lock()
	ss.userID, ss.unlockedUntil, ss.loginFails = uid, time.Time{}, 0
	ss.mu.Unlock()
}

// reserveLoginAttempt 在校验密码前先给本会话记一次失败（登录成功后 setUser 会清零）。
// 返回 false 表示本会话的失败次数已达上限。
func (ss *serverSession) reserveLoginAttempt(max int) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if ss.loginFails >= max {
		return false
	}
	ss.loginFails++
	return true
}

func (ss *serverSession) uid() int64 {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return ss.userID
}

func (ss *serverSession) unlocked(now time.Time) bool {
	ss.mu.Lock()
	defer ss.mu.Unlock()
	return now.Before(ss.unlockedUntil)
}

func (ss *serverSession) setCaptcha(ch *captchaChallenge) {
	ss.mu.Lock()
	ss.captcha = ch
	ss.mu.Unlock()
}

// takeCaptcha 原子取出并清除当前会话的验证码挑战，确保同一操作不会被并发重放。
func (ss *serverSession) takeCaptcha() *captchaChallenge {
	ss.mu.Lock()
	ch := ss.captcha
	ss.captcha = nil
	ss.mu.Unlock()
	return ch
}

type sessionStore struct {
	mu sync.Mutex
	m  map[string]*serverSession
}

func newSessionStore() *sessionStore {
	return &sessionStore{m: map[string]*serverSession{}}
}

func (st *sessionStore) add(s *proto.Session, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.m) >= maxSessions { // 防止握手洪水耗尽内存：优先淘汰未登录的、最久未活动的会话
		var oldestK string
		var oldest time.Time
		oldestAuthed := true
		for k, v := range st.m {
			v.mu.Lock()
			ls, authed := v.lastSeen, v.userID != 0
			v.mu.Unlock()
			better := oldestK == "" || (oldestAuthed && !authed) || (authed == oldestAuthed && ls.Before(oldest))
			if better {
				oldestK, oldest, oldestAuthed = k, ls, authed
			}
		}
		delete(st.m, oldestK)
	}
	st.m[string(s.SID)] = &serverSession{Session: s, lastSeen: now, rids: map[string]time.Time{}}
}

func (st *sessionStore) get(sid []byte, now time.Time) *serverSession {
	st.mu.Lock()
	ss := st.m[string(sid)]
	st.mu.Unlock()
	if ss == nil {
		return nil
	}
	ss.mu.Lock()
	defer ss.mu.Unlock()
	if now.Sub(ss.Created) > sessionMaxAge || now.Sub(ss.lastSeen) > sessionIdleTTL {
		return nil
	}
	return ss
}

// touch 在消息解密成功后更新活跃时间。
func (ss *serverSession) touch(now time.Time) {
	ss.mu.Lock()
	ss.lastSeen = now
	ss.mu.Unlock()
}

func (st *sessionStore) gc(now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for k, ss := range st.m {
		ss.mu.Lock()
		if now.Sub(ss.Created) > sessionMaxAge || now.Sub(ss.lastSeen) > sessionIdleTTL {
			delete(st.m, k)
		} else {
			for rid, t := range ss.rids {
				if now.Sub(t) > ridTTL {
					delete(ss.rids, rid)
				}
			}
		}
		ss.mu.Unlock()
	}
}

func (st *sessionStore) clear() {
	st.mu.Lock()
	st.m = map[string]*serverSession{}
	st.mu.Unlock()
}

// logoutUser 让某个用户的所有会话退出登录（禁用账号、删除账号、改密码时使用），keep 不为 nil 时保留这个会话。
func (st *sessionStore) logoutUser(uid int64, keep *serverSession) {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, ss := range st.m {
		if ss == keep {
			continue
		}
		ss.mu.Lock()
		if ss.userID == uid {
			ss.userID = 0
			ss.unlockedUntil = time.Time{}
		}
		ss.mu.Unlock()
	}
}
