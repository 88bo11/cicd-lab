package main

import (
	"crypto/rand"
	"fmt"
	"html/template"
	"log/slog"
	"math/big"
	"net/http"
	"net/mail"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

// Session 是一次登录态。
type Session struct {
	ID        string
	CSRF      string
	User      *User
	ExpiresAt time.Time
}

var emailReplacer = strings.NewReplacer(" ", "")

func normalizeEmail(s string) string {
	return strings.ToLower(strings.TrimSpace(emailReplacer.Replace(s)))
}

func validEmail(s string) bool {
	if len(s) > 254 {
		return false
	}
	_, err := mail.ParseAddress(s)
	return err == nil && strings.Contains(s, "@")
}

func genCode() string {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf("%06d", n.Int64())
}

// ---- GET /login ----
func (s *Server) loginPage(w http.ResponseWriter, r *http.Request) {
	if currentUser(r) != nil {
		http.Redirect(w, r, saneNext(r.URL.Query().Get("next")), http.StatusSeeOther)
		return
	}
	b := s.base(w, r, "登录")
	s.render(w, r, http.StatusOK, "login", struct {
		Base
		Next, Email string
	}{b, saneNext(r.URL.Query().Get("next")), r.URL.Query().Get("email")})
}

// ---- POST /login：邮箱 → 发验证码 ----
func (s *Server) loginStart(w http.ResponseWriter, r *http.Request) {
	email := normalizeEmail(r.FormValue("email"))
	next := saneNext(r.FormValue("next"))
	ip := s.clientIP(r)
	q := url.Values{}
	q.Set("next", next)
	q.Set("email", email)
	redirect := func() { http.Redirect(w, r, "/verify?"+q.Encode(), http.StatusSeeOther) }

	if !validEmail(email) {
		setFlash(w, "err", "邮箱格式不对")
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	// 限流：同一 IP 每小时 10 次；同一邮箱每分钟 1 次、每小时 5 次
	if !s.rl.Allow("ip:"+ip, 10, time.Hour) {
		setFlash(w, "err", "发送太频繁了，一小时后再试")
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	if !s.rl.Allow("mail:"+email, 1, time.Minute) || !s.rl.Allow("mailh:"+email, 5, time.Hour) {
		setFlash(w, "err", "发送太频繁，请一分钟后再试")
		redirect()
		return
	}
	code := genCode()
	if _, err := s.store.CreateLoginCode(email, hmacHex(s.cfg.Auth.Secret, email+"|"+code), ip, s.cfg.CodeTTL()); err != nil {
		slog.Error("写验证码失败", "err", err)
		s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
		return
	}
	if err := s.mailer.SendLoginCode(email, code); err != nil {
		slog.Error("发送验证码邮件失败", "email", email, "err", err)
		s.store.DeleteLoginCodes(email)
		setFlash(w, "err", "邮件发送失败，稍后再试或换个邮箱")
		http.Redirect(w, r, "/login?next="+url.QueryEscape(next), http.StatusSeeOther)
		return
	}
	redirect()
}

// ---- GET /verify ----
func (s *Server) verifyPage(w http.ResponseWriter, r *http.Request) {
	email := normalizeEmail(r.URL.Query().Get("email"))
	next := saneNext(r.URL.Query().Get("next"))
	b := s.base(w, r, "输入验证码")
	s.render(w, r, http.StatusOK, "verify", struct {
		Base
		Email, Next, DevCode string
	}{b, email, next, s.mailer.DevCode(email)})
}

// ---- POST /verify ----
func (s *Server) loginVerify(w http.ResponseWriter, r *http.Request) {
	email := normalizeEmail(r.FormValue("email"))
	code := strings.TrimSpace(r.FormValue("code"))
	next := saneNext(r.FormValue("next"))
	ip := s.clientIP(r)
	fail := func(msg string) {
		setFlash(w, "err", msg)
		http.Redirect(w, r, "/verify?email="+url.QueryEscape(email)+"&next="+url.QueryEscape(next), http.StatusSeeOther)
	}
	if !s.rl.Allow("verify:"+ip, 30, time.Hour) {
		fail("尝试次数太多，一小时后再试")
		return
	}
	id, hash, attempts, err := s.store.LatestCode(email)
	if err != nil || attempts >= 5 {
		fail("验证码已失效，请重新获取")
		return
	}
	expect := hmacHex(s.cfg.Auth.Secret, fmt.Sprintf("%s|%s", email, code))
	if subtleEqual(expect, hash) {
		// 登录成功：清掉该邮箱所有验证码，建会话
		s.store.DeleteLoginCodes(email)
		role := "reader"
		if s.cfg.Auth.OwnerEmail != "" && email == s.cfg.Auth.OwnerEmail {
			role = "owner"
		}
		name := email[:strings.Index(email, "@")]
		u, err := s.store.UpsertUser(email, name, role)
		if err != nil {
			slog.Error("建用户失败", "err", err)
			s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
			return
		}
		// 已有账号的话保留原昵称
		if u.Name == "" {
			s.store.UpdateUserName(u.ID, name)
			u.Name = name
		}
		s.store.LogActivity("login")
		s.startSession(w, r, u)
		s.rl.Reset("verify:" + ip)
		setFlash(w, "ok", "登录成功，欢迎回来")
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	s.store.IncCodeAttempts(id)
	fail("验证码不对")
}

func subtleEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var v byte
	for i := 0; i < len(a); i++ {
		v |= a[i] ^ b[i]
	}
	return v == 0
}

func (s *Server) startSession(w http.ResponseWriter, r *http.Request, u *User) {
	sid, csrf := newSessionID(), newSessionID()
	if err := s.store.CreateSession(u.ID, sid, csrf, s.cfg.SessionTTL()); err != nil {
		slog.Error("建会话失败", "err", err)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: sid, Path: "/", HttpOnly: true,
		MaxAge: int(s.cfg.SessionTTL().Seconds()), SameSite: http.SameSiteLaxMode, Secure: s.cfg.CookieSecure()})
}

// ---- POST /logout ----
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if sess := currentSession(r); sess != nil {
		s.store.DeleteSession(sess.ID)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.CookieSecure()})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ---- /settings：改昵称 ----
func (s *Server) settingsPage(w http.ResponseWriter, r *http.Request) {
	b := s.base(w, r, "个人设置")
	s.render(w, r, http.StatusOK, "settings", struct{ Base }{b})
}

func (s *Server) settingsPost(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("name"))
	if utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 24 {
		setFlash(w, "err", "昵称长度 1–24 个字符")
		http.Redirect(w, r, "/settings", http.StatusSeeOther)
		return
	}
	u := currentUser(r)
	if err := s.store.UpdateUserName(u.ID, name); err != nil {
		setFlash(w, "err", "保存失败")
	} else {
		setFlash(w, "ok", "已保存")
	}
	http.Redirect(w, r, "/settings", http.StatusSeeOther)
}

// ---- /avatar/{seed}.svg ----
func (s *Server) avatar(w http.ResponseWriter, r *http.Request) {
	seed := r.PathValue("seed")
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	fmt.Fprint(w, identiconSVG(seed, 96))
}

// avatarTag 输出头像 <img>（模板里用）。
func avatarTag(email string) template.HTML {
	return template.HTML(`<img class="avatar" src="/avatar/` + hashHex(strings.ToLower(email), 16) + `.svg" alt="" width="40" height="40" loading="lazy">`)
}
