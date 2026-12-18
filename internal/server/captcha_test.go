package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"veilfin/internal/api"
	"veilfin/internal/auth"
	"veilfin/internal/library"
	"veilfin/internal/proto"
)

func TestNormalizeOriginAndCaptchaSettings(t *testing.T) {
	valid := map[string]string{
		"https://ProofGate.Example.com/":     "https://proofgate.example.com",
		"https://pg.example.com:443":         "https://pg.example.com",
		"https://pg.example.com:8443/":       "https://pg.example.com:8443",
		"http://127.0.0.1:8787/":             "http://127.0.0.1:8787",
		"http://localhost:80":                "http://localhost",
		"http://[::1]:8787":                  "http://[::1]:8787",
	}
	for in, want := range valid {
		got, err := normalizeOrigin(in)
		if err != nil || got != want {
			t.Errorf("normalizeOrigin(%q) = (%q, %v), want (%q, nil)", in, got, err, want)
		}
	}
	invalid := []string{
		"",
		"http://proofgate.example.com",
		"https://proofgate.example.com/path",
		"https://proofgate.example.com?a=1",
		"https://user:pass@proofgate.example.com",
		"https://proofgate.example.com; script-src *",
		"ftp://127.0.0.1:8787",
	}
	for _, in := range invalid {
		if got, err := normalizeOrigin(in); err == nil {
			t.Errorf("normalizeOrigin(%q) = %q, 期望拒绝", in, got)
		}
	}

	st := library.Settings{
		CaptchaEnabled: true,
		CaptchaService: "https://pg.example.com/",
		CaptchaSite:    "pc_demo_site",
		CaptchaSecret:  "secret-token",
	}
	if err := normalizeCaptchaSettings(&st); err != nil {
		t.Fatalf("合法配置应通过校验: %v", err)
	}
	if st.CaptchaService != "https://pg.example.com" || st.CaptchaAction != "login" {
		t.Fatalf("规范化结果不符: %+v", st)
	}
	bad := st
	bad.CaptchaSecret = ""
	if err := normalizeCaptchaSettings(&bad); err == nil {
		t.Fatal("缺少密钥时应拒绝启用")
	}
	bad = st
	bad.CaptchaAction = "Login!"
	if err := normalizeCaptchaSettings(&bad); err == nil {
		t.Fatal("非法动作名应拒绝")
	}
}

type fakeProofGate struct {
	mu             sync.Mutex
	site           string
	secret         string
	allowedOrigin  string
	allowedAction  string
	validTokens    map[string]string // operation -> 43-char token
	challengeCalls int
	verifyCalls    int
	feedbackKinds  []string
	nextErrStatus  int
	nextErrCode    string
	lastChallenge  map[string]string
}

func (f *fakeProofGate) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"ok":true}`))
	})
	mux.HandleFunc("POST /v1/challenges", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"code":"invalid_input"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+f.secret || body["site"] != f.site ||
			body["origin"] != f.allowedOrigin || body["action"] != f.allowedAction {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"code":"forbidden","message":"denied"}`))
			return
		}
		if body["session"] == "" {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"code":"invalid_input","message":"need session"}`))
			return
		}
		if f.nextErrStatus != 0 {
			st, code := f.nextErrStatus, f.nextErrCode
			f.nextErrStatus, f.nextErrCode = 0, ""
			w.WriteHeader(st)
			json.NewEncoder(w).Encode(map[string]string{"code": code})
			return
		}
		if (body["action"] == "login" || body["action"] == "sms") && len(body["subject"]) < 16 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"code":"invalid_input","message":"missing subject"}`))
			return
		}
		f.challengeCalls++
		f.lastChallenge = body
		tok := strings.Repeat("A", 43)
		if f.validTokens == nil {
			f.validTokens = map[string]string{}
		}
		f.validTokens[body["operation"]] = tok
		json.NewEncoder(w).Encode(map[string]any{
			"parameters": map[string]any{
				"algorithm": "PBKDF2/SHA-256",
				"expiresAt": time.Now().Add(2 * time.Minute).Unix(),
				"data": map[string]string{
					"site":      body["site"],
					"origin":    body["origin"],
					"action":    body["action"],
					"operation": body["operation"],
				},
			},
			"signature": "mock-sig",
		})
	})
	mux.HandleFunc("POST /v1/siteverify", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, `{"code":"invalid_input"}`, http.StatusBadRequest)
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer "+f.secret || body["site"] != f.site {
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"code":"forbidden"}`))
			return
		}
		if body["origin"] != f.allowedOrigin || body["action"] != f.allowedAction || len(body["token"]) != 43 {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"code":"invalid_ticket"}`))
			return
		}
		f.verifyCalls++
		want, ok := f.validTokens[body["operation"]]
		if !ok || want != body["token"] {
			w.WriteHeader(http.StatusBadRequest)
			w.Write([]byte(`{"code":"invalid_ticket"}`))
			return
		}
		delete(f.validTokens, body["operation"])
		json.NewEncoder(w).Encode(map[string]any{
			"success":   true,
			"site":      body["site"],
			"origin":    body["origin"],
			"action":    body["action"],
			"operation": body["operation"],
			"risk":      "normal",
			"id":        "chg_1",
		})
	})
	mux.HandleFunc("POST /v1/feedback", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		if r.Header.Get("Authorization") == "Bearer "+f.secret && body["site"] == f.site {
			f.feedbackKinds = append(f.feedbackKinds, body["kind"])
		}
		f.mu.Unlock()
		w.Write([]byte(`{"success":true}`))
	})
	return mux
}

func TestProofGateLoginFlow(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pageOrigin := "https://media.example.com"
	pg := &fakeProofGate{
		site:          "pc_test_site",
		secret:        "pg_secret_123456",
		allowedOrigin: pageOrigin,
		allowedAction: "login",
	}
	pgSrv := httptest.NewServer(pg.handler())
	defer pgSrv.Close()

	srv, err := New(ctx, Config{DataDir: t.TempDir(), Web: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.captchaClient = pgSrv.Client()
	srv.now = time.Now

	if _, err := srv.DB.CreateUser(ctx, "alice", auth.Hash("correct-password"), true, true); err != nil {
		t.Fatal(err)
	}
	srv.needsSetup = false

	// 1. 未启用时 CSP 不含 ProofGate 来源，sys.info 不泄露密钥
	if csp := srv.webCSP(ctx); strings.Contains(csp, pgSrv.URL) || strings.Contains(csp, "frame-src") {
		t.Fatalf("未启用验证码时 CSP 不应放开外部来源: %s", csp)
	}

	// 2. 通过 rpcTestCaptcha 测试配置（无配额消耗）
	newSession := func() *serverSession {
		return &serverSession{
			Session:  &proto.Session{SID: []byte("0123456789abcdef0123456789abcdef"), Created: time.Now()},
			lastSeen: time.Now(),
			rids:     map[string]time.Time{},
		}
	}
	makeCall := func(ss *serverSession, method string, params any) *call {
		raw, _ := json.Marshal(params)
		req := httptest.NewRequest("POST", "/x", nil)
		req.RemoteAddr = "203.0.113.10:54321"
		req.Header.Set("Origin", pageOrigin)
		return &call{ctx: ctx, httpReq: req, ss: ss, req: &api.Request{M: method, P: raw}}
	}

	ssAdmin := newSession()
	if _, err := rpcTestCaptcha(srv, makeCall(ssAdmin, "admin.settings.testCaptcha", map[string]any{
		"captchaService": pgSrv.URL,
		"captchaSite":    pg.site,
		"captchaSecret":  pg.secret,
		"captchaAction":  "login",
		"origin":         pageOrigin,
	})); err != nil {
		t.Fatalf("正确配置测试连接应成功: %v", err)
	}
	if pg.challengeCalls != 0 || pg.verifyCalls != 0 {
		t.Fatalf("测试连接不应消耗签发或核销配额: challenges=%d verify=%d", pg.challengeCalls, pg.verifyCalls)
	}
	if _, err := rpcTestCaptcha(srv, makeCall(ssAdmin, "admin.settings.testCaptcha", map[string]any{
		"captchaService": pgSrv.URL,
		"captchaSite":    pg.site,
		"captchaSecret":  "wrong-secret",
		"captchaAction":  "login",
		"origin":         pageOrigin,
	})); err == nil {
		t.Fatal("错误密钥测试连接应失败")
	}

	// 3. 启用验证码设置
	st := srv.Lib.Settings(ctx)
	st.CaptchaEnabled = true
	st.CaptchaService = pgSrv.URL
	st.CaptchaSite = pg.site
	st.CaptchaSecret = pg.secret
	st.CaptchaAction = "login"
	if err := srv.Lib.SaveSettings(ctx, st); err != nil {
		t.Fatal(err)
	}

	// CSP 应放开 ProofGate 来源
	csp := srv.webCSP(ctx)
	if !strings.Contains(csp, "script-src 'self' "+pgSrv.URL) || !strings.Contains(csp, "frame-src "+pgSrv.URL) {
		t.Fatalf("启用验证码后 CSP 未放开 ProofGate: %s", csp)
	}

	// sys.info 仅返回公开字段，不泄露密钥
	infoRaw, _ := json.Marshal(mustRPC(t, srv, makeCall(ssAdmin, "sys.info", nil), rpcSysInfo))
	if strings.Contains(string(infoRaw), pg.secret) {
		t.Fatal("sys.info 不得泄露站点密钥")
	}
	if !strings.Contains(string(infoRaw), pg.site) || !strings.Contains(string(infoRaw), pgSrv.URL) {
		t.Fatalf("sys.info 缺少公开验证码配置: %s", infoRaw)
	}

	// 4. 未完成验证码直接登录应返回 captcha_required 且不计入会话密码失败次数
	ss := newSession()
	_, err = rpcLogin(srv, makeCall(ss, "auth.login", map[string]any{
		"username": "alice", "password": "correct-password",
	}))
	if re, ok := err.(*rpcError); !ok || re.code != api.CodeCaptcha {
		t.Fatalf("缺少票据应返回 %s，实际 %v", api.CodeCaptcha, err)
	}
	if ss.loginFails != 0 {
		t.Fatalf("验证码未通过不应增加密码失败次数，实际 %d", ss.loginFails)
	}

	// 5. 签发挑战并检查发往 ProofGate 的字段安全合规
	chRes := mustRPC(t, srv, makeCall(ss, "auth.captchaChallenge", map[string]any{
		"username": "Alice", "origin": pageOrigin,
	}), rpcCaptchaChallenge)
	if chRes == nil || pg.challengeCalls != 1 {
		t.Fatalf("应成功签发挑战: calls=%d", pg.challengeCalls)
	}
	if pg.lastChallenge["remoteIp"] != "203.0.113.10" {
		t.Fatalf("remoteIp 不符: %q", pg.lastChallenge["remoteIp"])
	}
	if strings.Contains(strings.ToLower(pg.lastChallenge["subject"]), "alice") {
		t.Fatal("subject 不得包含明文用户名")
	}
	if len(pg.lastChallenge["session"]) != 43 || len(pg.lastChallenge["subject"]) != 43 {
		t.Fatalf("匿名 session/subject 长度不符: %+v", pg.lastChallenge)
	}

	// 6. 变更用户名使用旧挑战应被拒
	_, err = rpcLogin(srv, makeCall(ss, "auth.login", map[string]any{
		"username": "bob", "password": "correct-password", "captchaToken": strings.Repeat("A", 43),
	}))
	if re, ok := err.(*rpcError); !ok || re.code != api.CodeCaptcha {
		t.Fatalf("变更用户名应拒绝旧挑战，实际 %v", err)
	}

	// 7. 重新签发挑战 -> 票据有效但密码错误：核销票据但登录失败、不回传 completed、不可重放
	mustRPC(t, srv, makeCall(ss, "auth.captchaChallenge", map[string]any{
		"username": "alice", "origin": pageOrigin,
	}), rpcCaptchaChallenge)
	_, err = rpcLogin(srv, makeCall(ss, "auth.login", map[string]any{
		"username": "alice", "password": "wrong-password", "captchaToken": strings.Repeat("A", 43),
	}))
	if re, ok := err.(*rpcError); !ok || re.code != api.CodeUnauthorized {
		t.Fatalf("错误密码应返回 unauthorized，实际 %v", err)
	}
	// 重放同一票据应失败
	_, err = rpcLogin(srv, makeCall(ss, "auth.login", map[string]any{
		"username": "alice", "password": "correct-password", "captchaToken": strings.Repeat("A", 43),
	}))
	if re, ok := err.(*rpcError); !ok || re.code != api.CodeCaptcha {
		t.Fatalf("重放票据应被拒，实际 %v", err)
	}

	// 8. 正常重新签发 -> 核销并登录成功 -> 异步回传 completed
	mustRPC(t, srv, makeCall(ss, "auth.captchaChallenge", map[string]any{
		"username": "alice", "origin": pageOrigin,
	}), rpcCaptchaChallenge)
	if _, err := rpcLogin(srv, makeCall(ss, "auth.login", map[string]any{
		"username": "alice", "password": "correct-password", "captchaToken": strings.Repeat("A", 43),
	})); err != nil {
		t.Fatalf("有效票据与正确密码应登录成功: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		pg.mu.Lock()
		n := len(pg.feedbackKinds)
		pg.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	pg.mu.Lock()
	defer pg.mu.Unlock()
	if len(pg.feedbackKinds) != 1 || pg.feedbackKinds[0] != "completed" {
		t.Fatalf("登录成功后应仅回传一次 completed 反馈，实际 %v", pg.feedbackKinds)
	}
}

func mustRPC(t *testing.T, s *Server, c *call, fn func(*Server, *call) (any, error)) any {
	t.Helper()
	res, err := fn(s, c)
	if err != nil {
		t.Fatalf("RPC %s 失败: %v", c.req.M, err)
	}
	return res
}
