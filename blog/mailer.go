package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html/template"
	"log/slog"
	"strings"
	"sync"
	"time"

	gomail "github.com/wneessen/go-mail"
)

// Mailer 负责发登录验证码与通知邮件。DevMode 下不真正发信。
type Mailer struct {
	cfg     *Config
	client  *gomail.Client
	devMu   sync.Mutex
	devLast map[string]string // dev 模式：email -> 最新验证码
}

func NewMailer(cfg *Config) (*Mailer, error) {
	m := &Mailer{cfg: cfg, devLast: map[string]string{}}
	if cfg.SMTP.DevMode {
		slog.Warn("SMTP 处于开发模式：邮件不会真的发出，验证码会打到日志和页面上")
		return m, nil
	}
	if cfg.SMTP.Host == "" {
		return m, nil
	}
	opts := []gomail.Option{
		gomail.WithPort(cfg.SMTP.Port),
		gomail.WithTimeout(15 * time.Second),
		gomail.WithTLSPolicy(gomail.TLSMandatory),
	}
	if cfg.SMTP.User != "" {
		opts = append(opts, gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover), gomail.WithUsername(cfg.SMTP.User), gomail.WithPassword(cfg.SMTP.Pass))
	}
	if cfg.SMTP.SSL {
		opts = append(opts, gomail.WithSSL())
	}
	c, err := gomail.NewClient(cfg.SMTP.Host, opts...)
	if err != nil {
		return nil, fmt.Errorf("SMTP 配置: %w", err)
	}
	m.client = c
	return m, nil
}

func (m *Mailer) from() string {
	if m.cfg.SMTP.From != "" {
		return m.cfg.SMTP.From
	}
	if m.cfg.SMTP.User != "" {
		return m.cfg.SMTP.User
	}
	return "no-reply@" + hostOf(m.cfg.Site.BaseURL)
}

func hostOf(url string) string {
	h := strings.TrimPrefix(strings.TrimPrefix(url, "https://"), "http://")
	if i := strings.IndexAny(h, "/:"); i >= 0 {
		h = h[:i]
	}
	return h
}

// Send 发一封 HTML 邮件，带整体超时，不阻塞请求。
func (m *Mailer) Send(to, subject, body string) error {
	if m.cfg.SMTP.DevMode {
		slog.Info("[dev] 模拟发邮件", "to", to, "subject", subject)
		return nil
	}
	if m.client == nil {
		return fmt.Errorf("SMTP 未配置")
	}
	msg := gomail.NewMsg()
	if err := msg.From(m.from()); err != nil {
		return err
	}
	if err := msg.To(to); err != nil {
		return err
	}
	msg.Subject(subject)
	msg.SetBodyString(gomail.TypeTextHTML, body)
	done := make(chan error, 1)
	go func() { done <- m.client.DialAndSend(msg) }()
	select {
	case err := <-done:
		return err
	case <-time.After(20 * time.Second):
		return fmt.Errorf("发送超时")
	}
}

// SendLoginCode 发验证码；dev 模式记录到内存并打日志。
func (m *Mailer) SendLoginCode(to, code string) error {
	if m.cfg.SMTP.DevMode {
		m.devMu.Lock()
		m.devLast[to] = code
		m.devMu.Unlock()
		slog.Info("[dev] 登录验证码", "email", to, "code", code)
		return nil
	}
	body := fmt.Sprintf(loginCodeTpl, template.HTMLEscapeString(m.cfg.Site.Title), code, int(m.cfg.CodeTTL().Minutes()))
	return m.Send(to, fmt.Sprintf("【%s】登录验证码", m.cfg.Site.Title), body)
}

// DevCode 供开发模式的页面直接显示验证码。
func (m *Mailer) DevCode(email string) string {
	if !m.cfg.SMTP.DevMode {
		return ""
	}
	m.devMu.Lock()
	defer m.devMu.Unlock()
	return m.devLast[email]
}

// Notify 给站长发一封通知（新评论 / 新留言）。失败只记日志。
func (m *Mailer) Notify(subject, body string) {
	to := m.cfg.Auth.OwnerEmail
	if to == "" || m.cfg.SMTP.DevMode {
		return
	}
	if err := m.Send(to, subject, body); err != nil {
		slog.Error("发送通知邮件失败", "err", err)
	}
}

func (m *Mailer) NotifyAsync(subject, body string) {
	go m.Notify(subject, body)
}

const loginCodeTpl = `<!doctype html><html><body style="margin:0;padding:0;background:#faf6f0;font-family:-apple-system,'PingFang SC','Microsoft YaHei',sans-serif;color:#2b2420;">
<table width="100%%" cellpadding="0" cellspacing="0" style="padding:40px 16px;"><tr><td align="center">
<table width="420" cellpadding="0" cellspacing="0" style="background:#fffdf9;border:1px solid #e9dfd3;border-radius:14px;overflow:hidden;">
<tr><td style="background:#c65d3b;padding:14px 24px;color:#fff;font-family:ui-monospace,Consolas,monospace;font-size:13px;">%s · 登录验证</td></tr>
<tr><td style="padding:32px 32px 24px;">
<p style="margin:0 0 6px;font-size:14px;color:#7a6e66;">你好，下面是你的登录验证码：</p>
<p style="margin:0 0 16px;font-family:ui-monospace,Consolas,monospace;font-size:40px;letter-spacing:10px;color:#c65d3b;font-weight:700;">%s</p>
<p style="margin:0;font-size:13px;color:#7a6e66;line-height:1.7;">%d 分钟内有效。如果不是你本人操作，忽略这封邮件即可。</p>
</td></tr>
<tr><td style="padding:14px 32px 22px;font-family:ui-monospace,Consolas,monospace;font-size:11px;color:#a89c92;">-- <br>此邮件由系统自动发送，请勿回复</td></tr>
</table></td></tr></table></body></html>`

// ---------- 密码学小工具 ----------

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("系统随机数不可用: " + err.Error())
	}
	return hex.EncodeToString(b)
}

// newSessionID：32 字节随机，URL 安全
func newSessionID() string { return randomHex(32) }

func hmacHex(secret, data string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(data))
	return hex.EncodeToString(mac.Sum(nil))
}
