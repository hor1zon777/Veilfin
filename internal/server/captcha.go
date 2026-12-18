package server

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"veilfin/internal/api"
	"veilfin/internal/library"
)

const (
	defaultCaptchaAction = "login"
	captchaHTTPTimeout   = 10 * time.Second
	captchaMaxBody       = 1 << 20
	captchaDefaultTTL    = 5 * time.Minute
	captchaMaxTTL        = 10 * time.Minute
)

var (
	captchaSiteRE   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	captchaActionRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)
)

// captchaChallenge 保存服务端签发给当前会话的 ProofGate 挑战上下文，核销时严格比对。
type captchaChallenge struct {
	operation string
	origin    string
	action    string
	subject   string
	site      string
	expiresAt time.Time
}

// captchaPublic 是通过公开接口 sys.info 下发给前端的验证码配置（不含密钥）。
type captchaPublic struct {
	Enabled bool   `json:"enabled"`
	Service string `json:"service,omitempty"`
	Site    string `json:"site,omitempty"`
}

func deriveCaptchaKey(master []byte) []byte {
	mac := hmac.New(sha256.New, master)
	mac.Write([]byte("veilfin/proofgate/v1"))
	return mac.Sum(nil)
}

func randomCaptchaID() string {
	b := make([]byte, 24)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func (s *Server) captchaHMAC(domain, value string) string {
	mac := hmac.New(sha256.New, s.captchaKey)
	mac.Write([]byte(domain))
	mac.Write([]byte{0})
	mac.Write([]byte(value))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (s *Server) captchaSession(ss *serverSession) string {
	return s.captchaHMAC("session", hex.EncodeToString(ss.SID))
}

func (s *Server) captchaSubject(username string) string {
	return s.captchaHMAC("subject", strings.ToLower(strings.TrimSpace(username)))
}

// normalizeOrigin 校验并规范化精确来源（scheme://host[:port]），不含路径、查询参数或默认端口。
// 公开地址要求 HTTPS，本机回环地址允许 HTTP。
func normalizeOrigin(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", errors.New("地址不能为空")
	}
	if strings.ContainsAny(raw, " \t\r\n;,'\"<>\\") {
		return "", errors.New("地址包含非法字符")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("地址格式无效: %w", err)
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("请只填写精确来源（协议与域名/端口），不要带路径或参数")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("地址缺少主机名")
	}
	loopback := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if scheme != "https" && !(loopback && scheme == "http") {
		return "", errors.New("公网地址必须使用 HTTPS，仅本机（localhost / 127.0.0.1 / ::1）允许 HTTP")
	}
	port := u.Port()
	if port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return "", errors.New("端口号无效")
		}
		if (scheme == "https" && n == 443) || (scheme == "http" && n == 80) {
			port = ""
		}
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port), nil
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]", nil
	}
	return scheme + "://" + host, nil
}

func normalizeCaptchaSettings(st *library.Settings) error {
	st.CaptchaService = strings.TrimSpace(st.CaptchaService)
	st.CaptchaSite = strings.TrimSpace(st.CaptchaSite)
	st.CaptchaSecret = strings.TrimSpace(st.CaptchaSecret)
	st.CaptchaAction = strings.TrimSpace(st.CaptchaAction)

	if st.CaptchaService != "" {
		origin, err := normalizeOrigin(st.CaptchaService)
		if err != nil {
			return fmt.Errorf("ProofGate 服务地址无效：%v", err)
		}
		st.CaptchaService = origin
	}
	if st.CaptchaSite != "" && !captchaSiteRE.MatchString(st.CaptchaSite) {
		return errors.New("ProofGate 站点标识（Site Key）格式无效，仅允许字母、数字、下划线和连字符（1–80 位）")
	}
	if st.CaptchaAction != "" && !captchaActionRE.MatchString(st.CaptchaAction) {
		return errors.New("ProofGate 业务动作名称无效，需以小写字母开头，仅允许小写字母、数字、下划线和连字符（最长 32 位）")
	}
	if st.CaptchaEnabled {
		if st.CaptchaService == "" {
			return errors.New("启用验证码时必须填写 ProofGate 服务地址")
		}
		if st.CaptchaSite == "" {
			return errors.New("启用验证码时必须填写 ProofGate 站点标识（Site Key）")
		}
		if st.CaptchaSecret == "" {
			return errors.New("启用验证码时必须填写 ProofGate 站点密钥（Secret Key）")
		}
		if st.CaptchaAction == "" {
			st.CaptchaAction = defaultCaptchaAction
		}
	}
	return nil
}

func effectiveCaptchaAction(st library.Settings) string {
	if st.CaptchaAction != "" {
		return st.CaptchaAction
	}
	return defaultCaptchaAction
}

func (s *Server) captchaPublic(ctx context.Context) captchaPublic {
	st := s.Lib.Settings(ctx)
	if !st.CaptchaEnabled || st.CaptchaService == "" || st.CaptchaSite == "" || st.CaptchaSecret == "" {
		return captchaPublic{}
	}
	origin, err := normalizeOrigin(st.CaptchaService)
	if err != nil {
		return captchaPublic{}
	}
	return captchaPublic{Enabled: true, Service: origin, Site: st.CaptchaSite}
}

func (s *Server) captchaOrigin(ctx context.Context) string {
	return s.captchaPublic(ctx).Service
}

func (s *Server) captchaHTTP() *http.Client {
	if s.captchaClient != nil {
		return s.captchaClient
	}
	return &http.Client{
		Timeout: captchaHTTPTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

type proofGateErr struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (s *Server) callProofGate(ctx context.Context, service, secret, route string, payload any) (int, []byte, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, service+"/v1/"+route, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.captchaHTTP().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return resp.StatusCode, nil, fmt.Errorf("ProofGate 返回了重定向（HTTP %d），请填写最终的精确服务地址", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, captchaMaxBody+1))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	if len(body) > captchaMaxBody {
		return resp.StatusCode, nil, errors.New("ProofGate 响应体过大")
	}
	return resp.StatusCode, body, nil
}

func (s *Server) clientLoginIP(ctx context.Context, r *http.Request) string {
	st := s.Lib.Settings(ctx)
	proxies, _ := s.loginProxies(st.TrustedProxies)
	return proxies.loginIP(r, st.ClientIPHeader)
}

func resolveCaptchaOrigin(r *http.Request, clientOrigin string) (string, error) {
	reqOrigin := strings.TrimSpace(r.Header.Get("Origin"))
	if reqOrigin != "" {
		norm, err := normalizeOrigin(reqOrigin)
		if err != nil {
			return "", fmt.Errorf("当前页面来源不受支持：%v", err)
		}
		if strings.TrimSpace(clientOrigin) != "" {
			normClient, err := normalizeOrigin(clientOrigin)
			if err != nil || normClient != norm {
				return "", errors.New("页面来源不一致，请刷新页面后重试")
			}
		}
		return norm, nil
	}
	norm, err := normalizeOrigin(clientOrigin)
	if err != nil {
		return "", fmt.Errorf("当前页面来源无效：%v", err)
	}
	return norm, nil
}

func rpcCaptchaChallenge(s *Server, c *call) (any, error) {
	st := s.Lib.Settings(c.ctx)
	if !st.CaptchaEnabled || st.CaptchaService == "" || st.CaptchaSite == "" || st.CaptchaSecret == "" {
		return nil, errf(api.CodeBadRequest, "未启用登录验证码")
	}
	service, err := normalizeOrigin(st.CaptchaService)
	if err != nil {
		return nil, errf(api.CodeInternal, "验证码服务地址配置无效，请联系管理员")
	}
	var p struct {
		Username string `json:"username"`
		Origin   string `json:"origin"`
	}
	if err := c.bind(&p); err != nil {
		return nil, err
	}
	name := strings.TrimSpace(p.Username)
	if name == "" {
		return nil, errf(api.CodeBadRequest, "请先输入用户名")
	}
	origin, err := resolveCaptchaOrigin(c.httpReq, p.Origin)
	if err != nil {
		return nil, errf(api.CodeBadRequest, "%v", err)
	}
	remoteIP := s.clientLoginIP(c.ctx, c.httpReq)
	if remoteIP == "" {
		return nil, errf(api.CodeInternal, "无法解析访问来源 IP")
	}
	action := effectiveCaptchaAction(st)
	operation := randomCaptchaID()
	subject := s.captchaSubject(name)
	payload := map[string]string{
		"site":      st.CaptchaSite,
		"action":    action,
		"origin":    origin,
		"operation": operation,
		"remoteIp":  remoteIP,
		"session":   s.captchaSession(c.ss),
		"subject":   subject,
	}
	status, body, err := s.callProofGate(c.ctx, service, st.CaptchaSecret, "challenges", payload)
	if err != nil {
		log.Printf("ProofGate 签发挑战请求失败: %v", err)
		return nil, errf(api.CodeInternal, "验证码服务暂不可用，请稍后重试")
	}
	if status != http.StatusOK {
		var pgErr proofGateErr
		_ = json.Unmarshal(body, &pgErr)
		return nil, mapChallengeError(status, pgErr)
	}
	var meta struct {
		Parameters struct {
			ExpiresAt int64 `json:"expiresAt"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(body, &meta); err != nil {
		return nil, errf(api.CodeInternal, "验证码服务返回格式异常，请稍后重试")
	}
	now := s.now()
	exp := now.Add(captchaDefaultTTL)
	if meta.Parameters.ExpiresAt > 0 {
		t := time.Unix(meta.Parameters.ExpiresAt, 0)
		// 票据核销有效期最长为挑战有效期的两倍（签发 TTL + 票据 TTL），上限 10 分钟
		if d := t.Sub(now); d > 0 {
			exp = now.Add(min(d*2, captchaMaxTTL))
		}
	}
	c.ss.setCaptcha(&captchaChallenge{
		operation: operation,
		origin:    origin,
		action:    action,
		subject:   subject,
		site:      st.CaptchaSite,
		expiresAt: exp,
	})
	return json.RawMessage(body), nil
}

func mapChallengeError(status int, pgErr proofGateErr) error {
	switch {
	case pgErr.Code == "step_up_required":
		return errf(api.CodeForbidden, "当前登录风险较高，已被验证服务拦截，请稍后再试或联系管理员")
	case status == http.StatusTooManyRequests || pgErr.Code == "rate_limited":
		return errf(api.CodeTooMany, "验证请求过于频繁，请稍后再试")
	case status == http.StatusForbidden:
		return errf(api.CodeForbidden, "验证码服务拒绝了本次请求，请管理员检查站点密钥、允许来源与业务动作配置")
	case status == http.StatusBadRequest:
		if pgErr.Message != "" {
			return errf(api.CodeBadRequest, "无法获取验证挑战：%s", pgErr.Message)
		}
		return errf(api.CodeBadRequest, "无法获取验证挑战，请重试")
	default:
		return errf(api.CodeInternal, "验证码服务暂不可用，请稍后重试")
	}
}

func (s *Server) verifyLoginCaptcha(c *call, st library.Settings, username, token string) (*captchaChallenge, error) {
	service, err := normalizeOrigin(st.CaptchaService)
	if err != nil || st.CaptchaSite == "" || st.CaptchaSecret == "" {
		return nil, errf(api.CodeInternal, "登录验证码配置不完整，请联系管理员检查设置")
	}
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errf(api.CodeCaptcha, "请先完成安全验证")
	}
	ch := c.ss.takeCaptcha()
	if ch == nil || s.now().After(ch.expiresAt) {
		return nil, errf(api.CodeCaptcha, "安全验证已过期，请重新验证")
	}
	if ch.site != st.CaptchaSite || ch.action != effectiveCaptchaAction(st) {
		return nil, errf(api.CodeCaptcha, "验证配置已变更，请重新验证")
	}
	if ch.subject != s.captchaSubject(username) {
		return nil, errf(api.CodeCaptcha, "用户名已变更，请重新验证")
	}
	if len(token) != 43 {
		return nil, errf(api.CodeCaptcha, "安全验证票据无效，请重新验证")
	}
	status, body, err := s.callProofGate(c.ctx, service, st.CaptchaSecret, "siteverify", map[string]string{
		"site":      ch.site,
		"origin":    ch.origin,
		"action":    ch.action,
		"operation": ch.operation,
		"token":     token,
	})
	if err != nil {
		log.Printf("ProofGate 核销票据请求失败: %v", err)
		return nil, errf(api.CodeCaptcha, "验证码服务暂不可用，请稍后重试")
	}
	if status != http.StatusOK {
		return nil, errf(api.CodeCaptcha, "安全验证未通过或已过期，请重新验证")
	}
	var res struct {
		Success   bool   `json:"success"`
		Site      string `json:"site"`
		Origin    string `json:"origin"`
		Action    string `json:"action"`
		Operation string `json:"operation"`
	}
	if err := json.Unmarshal(body, &res); err != nil || !res.Success ||
		res.Site != ch.site || res.Origin != ch.origin || res.Action != ch.action || res.Operation != ch.operation {
		return nil, errf(api.CodeCaptcha, "安全验证校验失败，请重新验证")
	}
	return ch, nil
}

func (s *Server) sendCaptchaFeedback(st library.Settings, operation, kind string) {
	service, err := normalizeOrigin(st.CaptchaService)
	if err != nil || st.CaptchaSite == "" || st.CaptchaSecret == "" || operation == "" {
		return
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	status, _, err := s.callProofGate(ctx, service, st.CaptchaSecret, "feedback", map[string]string{
		"site":      st.CaptchaSite,
		"operation": operation,
		"event":     randomCaptchaID(),
		"kind":      kind,
	})
	if err != nil || status != http.StatusOK {
		log.Printf("ProofGate 回传业务结果失败 (status=%d, err=%v)", status, err)
	}
}

// rpcTestCaptcha 在不修改设置、不消耗 ProofGate 配额的前提下检测配置是否可用。
func rpcTestCaptcha(s *Server, c *call) (any, error) {
	var p struct {
		CaptchaService string `json:"captchaService"`
		CaptchaSite    string `json:"captchaSite"`
		CaptchaSecret  string `json:"captchaSecret"`
		CaptchaAction  string `json:"captchaAction"`
		Origin         string `json:"origin"`
	}
	if err := c.bind(&p); err != nil {
		return nil, err
	}
	tmp := library.Settings{
		CaptchaEnabled: true,
		CaptchaService: p.CaptchaService,
		CaptchaSite:    p.CaptchaSite,
		CaptchaSecret:  p.CaptchaSecret,
		CaptchaAction:  p.CaptchaAction,
	}
	if err := normalizeCaptchaSettings(&tmp); err != nil {
		return nil, errf(api.CodeBadRequest, "%v", err)
	}
	origin, err := resolveCaptchaOrigin(c.httpReq, p.Origin)
	if err != nil {
		return nil, errf(api.CodeBadRequest, "%v", err)
	}

	// 1. 检查 ProofGate 健康状态
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, tmp.CaptchaService+"/healthz", nil)
	if err != nil {
		return nil, errf(api.CodeBadRequest, "服务地址无效：%v", err)
	}
	resp, err := s.captchaHTTP().Do(req)
	if err != nil {
		return nil, errf(api.CodeBadRequest, "无法连接 ProofGate 服务：%v", err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, errf(api.CodeBadRequest, "ProofGate 服务返回了重定向（HTTP %d），请填写最终的精确地址", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, errf(api.CodeBadRequest, "ProofGate 健康检查失败（HTTP %d）", resp.StatusCode)
	}

	// 2. 探测 /v1/challenges：使用合法 site / origin / action / operation 与空 session。
	// ProofGate 会先校验密钥权限（challenges）、站点启用状态、允许来源与业务动作，再因 session 为空返回 400 invalid_input，
	// 不会写入 flows/decisions 或消耗配额。
	op := randomCaptchaID()
	status, body, err := s.callProofGate(c.ctx, tmp.CaptchaService, tmp.CaptchaSecret, "challenges", map[string]string{
		"site":      tmp.CaptchaSite,
		"action":    tmp.CaptchaAction,
		"origin":    origin,
		"operation": op,
		"remoteIp":  "127.0.0.1",
		"session":   "",
		"subject":   "",
	})
	if err != nil {
		return nil, errf(api.CodeBadRequest, "检测挑战接口失败：%v", err)
	}
	var pgErr proofGateErr
	_ = json.Unmarshal(body, &pgErr)
	if status == http.StatusForbidden {
		return nil, errf(api.CodeBadRequest, "挑战签发被拒绝（403）：请检查站点标识、站点密钥（需具备 challenges 权限）、站点是否启用，以及是否在允许来源中添加了 %s 并配置了动作 %s", origin, tmp.CaptchaAction)
	}
	if status != http.StatusBadRequest && status != http.StatusOK {
		return nil, errf(api.CodeBadRequest, "挑战接口返回异常（HTTP %d %s）", status, pgErr.Code)
	}

	// 3. 探测 /v1/siteverify：确认密钥同时具备 siteverify 权限，使用短 token 触发前置校验而不写数据库。
	status, body, err = s.callProofGate(c.ctx, tmp.CaptchaService, tmp.CaptchaSecret, "siteverify", map[string]string{
		"site":      tmp.CaptchaSite,
		"action":    tmp.CaptchaAction,
		"origin":    origin,
		"operation": op,
		"token":     "check",
	})
	if err != nil {
		return nil, errf(api.CodeBadRequest, "检测核销接口失败：%v", err)
	}
	pgErr = proofGateErr{}
	_ = json.Unmarshal(body, &pgErr)
	if status == http.StatusForbidden {
		return nil, errf(api.CodeBadRequest, "票据核销被拒绝（403）：请确认该站点密钥具备 siteverify 权限")
	}
	if status != http.StatusBadRequest && status != http.StatusOK {
		return nil, errf(api.CodeBadRequest, "核销接口返回异常（HTTP %d %s）", status, pgErr.Code)
	}

	return map[string]any{
		"ok":      true,
		"service": tmp.CaptchaService,
		"origin":  origin,
		"action":  tmp.CaptchaAction,
	}, nil
}
