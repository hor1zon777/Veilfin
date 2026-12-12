package e2e

import (
	"encoding/json"
	"net/http"
	"testing"

	"veilfin/internal/db"
	"veilfin/internal/library"
)

func TestLuckyLoginIPPreview(t *testing.T) {
	e := newEnv(t)
	origin := e.cdn.next
	e.cdn.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.RemoteAddr = "192.168.1.1:8097"
		r.Header.Set("X-Real-IP", "192.168.1.1")
		r.Header.Set("X-Forwarded-For", "203.0.113.8, 192.0.2.50")
		r.Header.Set("X-Visitor-IP", "203.0.113.8")
		origin.ServeHTTP(w, r)
	})
	admin := e.setupAdmin()
	var viewer struct{ ID int64 }
	admin.must("admin.users.create", map[string]string{"username": "viewer", "password": "viewer-pass"}, &viewer)
	const method = "admin.settings.testLoginIP"
	admin.expectCode(method, map[string]string{"trustedProxies": "bad"}, "bad_request")
	admin.expectCode(method, map[string]string{"clientIPHeader": "bad header"}, "bad_request")
	for _, tc := range []struct{ proxies, header, want, source string }{
		{"", "auto", "192.168.1.1", ""},
		{"192.168.1.1", "auto", "192.0.2.50", "X-Forwarded-For"},
		{"192.168.1.1,192.0.2.50", "auto", "203.0.113.8", "X-Forwarded-For"},
		{"192.168.1.1", "X-Visitor-IP", "203.0.113.8", "X-Visitor-IP"},
	} {
		var check struct {
			Result struct {
				IP, Peer, Source string
				Trusted          bool
			}
			ForwardedFor []string
			RealIP       string
		}
		admin.must(method, map[string]string{"trustedProxies": tc.proxies, "clientIPHeader": tc.header}, &check)
		if check.Result.IP != tc.want || check.Result.Source != tc.source || check.Result.Trusted != (tc.proxies != "") ||
			check.Result.Peer != "192.168.1.1" || check.RealIP != "192.168.1.1" || len(check.ForwardedFor) != 2 {
			t.Fatalf("检测 %v 得到 %+v", tc, check)
		}
	}
	user := e.newClient()
	user.must("auth.login", map[string]string{"username": "viewer", "password": "viewer-pass"}, nil)
	user.expectCode(method, nil, "forbidden")
	var history struct{ Items []db.LoginEvent }
	admin.must("admin.users.logins", viewer, &history)
	if len(history.Items) != 1 || history.Items[0].IP != "192.168.1.1" {
		t.Fatalf("预览改变了登录配置: %+v", history)
	}
}

func TestLoginHistoryThroughCDN(t *testing.T) {
	e := newEnv(t)
	origin := e.cdn.next
	e.cdn.next = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 反代看见的是 CDN 回源节点，边缘写入的访客 IP 通过专用头保留。
		r.Header.Set("X-Forwarded-For", "192.0.2.10")
		r.Header.Set("X-Real-IP", "192.0.2.11")
		r.Header.Set("EO-Connecting-IP", "203.0.113.5")
		r.Header.Set("X-Visitor-IP", "2001:db8::42")
		origin.ServeHTTP(w, r)
	})
	admin := e.setupAdmin()
	var info struct {
		Settings        library.Settings
		ClientIPPresets []struct{ Provider, Header string }
	}
	admin.must("admin.settings.get", nil, &info)
	if len(info.ClientIPPresets) == 0 {
		t.Fatal("管理后台未收到 CDN 预设")
	}
	st := info.Settings
	trusted := "127.0.0.1,::1"
	st.TrustedProxies = &trusted
	st.ClientIPHeader = "X-Visitor-IP"
	admin.must("admin.settings.set", st, &st)
	raw, err := e.srv.DB.GetSetting(e.ctx, "config")
	var saved library.Settings
	if err != nil || json.Unmarshal([]byte(raw), &saved) != nil || saved.TrustedProxies == nil || *saved.TrustedProxies != trusted || saved.ClientIPHeader != st.ClientIPHeader {
		t.Fatal("登录来源配置未持久化")
	}
	admin.expectCode("admin.settings.set", map[string]string{"trustedProxies": "bad CIDR"}, "bad_request")
	admin.expectCode("admin.settings.set", map[string]string{"clientIPHeader": "Header: value"}, "bad_request")
	var viewer struct{ ID int64 }
	admin.must("admin.users.create", map[string]string{"username": "viewer", "password": "viewer-pass"}, &viewer)
	user := e.newClient()
	user.expectCode("auth.login", map[string]string{"username": "viewer", "password": "incorrect"}, "unauthorized")
	user.must("auth.login", map[string]string{"username": "viewer", "password": "viewer-pass"}, nil)
	var history struct{ Items []db.LoginEvent }
	admin.must("admin.users.logins", viewer, &history)
	if len(history.Items) != 2 {
		t.Fatalf("期望两条登录记录: %+v", history)
	}
	for _, event := range history.Items {
		if event.IP != "2001:db8::42" {
			t.Fatalf("登录记录未采用 CDN 透传 IP: %+v", event)
		}
	}
	user.expectCode("admin.settings.set", st, "forbidden")
	// 不重启服务，依次切换自动识别、指定头、通用代理链和关闭代理。
	for _, tc := range []struct{ header, proxies, want string }{
		{"auto", trusted, "203.0.113.5"},
		{"x-real-ip", trusted, "192.0.2.11"},
		{"X-Forwarded-For", trusted, "192.0.2.10"},
		{"auto", "", "127.0.0.1"},
	} {
		st.ClientIPHeader, st.TrustedProxies = tc.header, &tc.proxies
		admin.must("admin.settings.set", st, nil)
		e.newClient().must("auth.login", map[string]string{"username": "viewer", "password": "viewer-pass"}, nil)
		admin.must("admin.users.logins", viewer, &history)
		if history.Items[0].IP != tc.want {
			t.Fatalf("设置 %q 后登录 IP = %s，期望 %s", tc.header, history.Items[0].IP, tc.want)
		}
	}
}

func TestAdminUserActivity(t *testing.T) {
	e := newEnv(t)
	admin := e.setupAdmin()
	var viewer struct{ ID int64 }
	admin.must("admin.users.create", map[string]any{"username": "viewer", "password": "viewer-pass"}, &viewer)
	q := db.ActivityQuery{ID: viewer.ID}
	user := e.newClient()
	user.expectCode("auth.login", map[string]string{"username": "viewer", "password": "incorrect"}, "unauthorized")
	user.must("auth.login", map[string]string{"username": "viewer", "password": "viewer-pass"}, nil)
	for _, method := range []string{"admin.users.history", "admin.users.logins"} {
		user.expectCode(method, q, "forbidden")
		admin.expectCode(method, db.ActivityQuery{ID: 999}, "not_found")
		admin.expectCode(method, db.ActivityQuery{ID: viewer.ID, Offset: -1}, "bad_request")
	}

	logins := func(q db.ActivityQuery, want int) []db.LoginEvent {
		t.Helper()
		var r struct {
			Total int
			Items []db.LoginEvent
		}
		admin.must("admin.users.logins", q, &r)
		if r.Total != want || r.Items == nil {
			t.Fatalf("登录记录数量不符: %+v", r)
		}
		return r.Items
	}
	events := logins(q, 2)
	if len(events) != 2 || events[0].Method != "password" || events[0].Result != "success" || events[1].Result != "wrong_password" {
		t.Fatalf("登录记录顺序或结果错误: %+v", events)
	}
	for _, event := range events {
		if event.IP != "127.0.0.1" || event.UA == "" {
			t.Fatalf("登录来源缺失: %+v", event)
		}
	}
	logins(db.ActivityQuery{ID: viewer.ID, Since: events[0].At + 1}, 0)
	if logins(db.ActivityQuery{ID: viewer.ID, Result: "failure"}, 1)[0].ID != events[1].ID {
		t.Fatal("登录失败筛选不正确")
	}
	if logins(db.ActivityQuery{ID: viewer.ID, Offset: 1, Limit: 1}, 2)[0].ID != events[1].ID {
		t.Fatal("登录记录分页不正确")
	}

	// 同一视频分两次观看，并添加一条受限记录。
	addVideo := func(name string, restricted bool) int64 {
		t.Helper()
		lib, err := e.srv.DB.CreateLibrary(e.ctx, &db.Library{Name: name, Restricted: restricted})
		if err != nil {
			t.Fatal(err)
		}
		id, err := e.srv.DB.InsertItem(e.ctx, &db.Item{LibraryID: lib, Path: name + ".mp4", VideoBlob: name, Title: name})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	video, hidden := addVideo("Travel", false), addVideo("受限视频", true)
	report := func(id int64, play string, pos float64, at int64) {
		t.Helper()
		if _, err := e.srv.DB.ReportProgress(e.ctx, viewer.ID, id, play, pos, 100, at); err != nil {
			t.Fatal(err)
		}
	}
	report(video, "first", 1, 100)
	report(video, "first", 10, 109)
	report(video, "second", 20, 200)
	report(hidden, "restricted", 30, 300)
	history := func(q db.ActivityQuery, want int, locked bool) []db.WatchEvent {
		t.Helper()
		var r struct {
			Items  []db.WatchEvent
			Total  int
			Locked bool
		}
		admin.must("admin.users.history", q, &r)
		if r.Total != want || r.Locked != locked || r.Items == nil {
			t.Fatalf("观看记录数量或锁定状态不符: %+v", r)
		}
		return r.Items
	}
	admin.must("auth.setPin", map[string]string{"password": adminPass, "pin": "2468"}, nil)
	watches := history(q, 2, true)
	if len(watches) != 2 || watches[0].Position != 20 || watches[1].Position != 10 || watches[1].Watched != 9 {
		t.Fatalf("当次进度或观看时长不正确: %+v", watches)
	}
	history(db.ActivityQuery{ID: viewer.ID, Search: "受限"}, 0, true)
	admin.must("auth.unlock", map[string]string{"pin": "2468"}, nil)
	history(q, 3, false)
	history(db.ActivityQuery{ID: viewer.ID, Search: "travel", Since: 200}, 1, false)
	user.must("history.clear", nil, nil)
	history(q, 0, false)
	logins(q, 2)
	admin.must("admin.users.update", map[string]any{"id": viewer.ID, "disabled": true}, nil)
	e.newClient().expectCode("auth.login", map[string]string{"username": "viewer", "password": "viewer-pass"}, "forbidden")
	if got := logins(q, 3)[0].Result; got != "disabled" {
		t.Fatalf("禁用账号登录结果不正确: %s", got)
	}
	logins(db.ActivityQuery{ID: viewer.ID, Result: "success"}, 1)
	admin.must("admin.users.delete", q, nil)
	if _, total, err := e.srv.DB.LoginHistory(e.ctx, q); err != nil || total != 0 {
		t.Fatalf("删除账号后仍有记录: %d, %v", total, err)
	}
}
