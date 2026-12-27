package main

import (
	"compress/gzip"
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookie = "blog_session"
	anonCookie    = "blog_a"
	ctxSessionKey = ctxKey("session")
	ctxAnonKey    = ctxKey("anon")
)

type ctxKey string

// ---------- 上下文取值 ----------

func currentSession(r *http.Request) *Session {
	if s, ok := r.Context().Value(ctxSessionKey).(*Session); ok {
		return s
	}
	return nil
}

func currentUser(r *http.Request) *User {
	if s := currentSession(r); s != nil {
		return s.User
	}
	return nil
}

// clientIP：trust_proxy 时读 X-Forwarded-For 第一段，否则用 RemoteAddr。
func (s *Server) clientIP(r *http.Request) string {
	if s.cfg.Server.TrustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			return strings.TrimSpace(strings.Split(xff, ",")[0])
		}
		if rip := r.Header.Get("X-Real-IP"); rip != "" {
			return strings.TrimSpace(rip)
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// ---------- 中间件 ----------

func recoverMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if rec == http.ErrAbortHandler { // 客户端断开，正常现象
					panic(rec)
				}
				slog.Error("panic", "path", r.URL.Path, "panic", fmt.Sprint(rec), "method", r.Method)
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, "500 internal error")
			}
		}()
		next.ServeHTTP(w, r)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(b)
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(sw, r)
		args := []any{"method", r.Method, "path", r.URL.RequestURI(), "status", sw.status, "ms", time.Since(start).Milliseconds(), "ip", s.clientIP(r)}
		if sw.status >= 500 {
			slog.Error("请求", args...)
		} else {
			slog.Debug("请求", args...)
		}
	})
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	csp := "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; font-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", csp)
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if s.cfg.CookieSecure() {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

func isCompressible(ct string) bool {
	ct = strings.ToLower(ct)
	for _, p := range []string{"text/", "application/json", "application/xml", "image/svg+xml", "application/javascript", "application/rss"} {
		if strings.HasPrefix(ct, p) {
			return true
		}
	}
	return false
}

// gzipWriter 首次 Write 时才决定压不压（看 Content-Type），图片等二进制直接透传。
type gzipWriter struct {
	http.ResponseWriter
	pool    *sync.Pool
	gz      *gzip.Writer
	decided bool
}

func (g *gzipWriter) WriteHeader(code int) {
	if !g.decided {
		g.decided = true
		if ct := g.Header().Get("Content-Type"); ct == "" || isCompressible(ct) {
			if g.Header().Get("Content-Encoding") == "" {
				g.Header().Set("Content-Encoding", "gzip")
				g.Header().Del("Content-Length")
				g.gz = g.pool.Get().(*gzip.Writer)
				g.gz.Reset(g.ResponseWriter)
			}
		}
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipWriter) Write(b []byte) (int, error) {
	if !g.decided {
		g.WriteHeader(http.StatusOK)
	}
	if g.gz != nil {
		return g.gz.Write(b)
	}
	return g.ResponseWriter.Write(b)
}

// Flush 支持 SSE/流式（本项目暂不使用，但 http.ResponseController 需要）
func (g *gzipWriter) Flush() {
	if g.gz != nil {
		g.gz.Flush()
		return
	}
	if f, ok := g.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func gzipMiddleware(next http.Handler) http.Handler {
	pool := &sync.Pool{New: func() any { return gzip.NewWriter(nil) }}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") || r.Method == http.MethodHead || strings.HasPrefix(r.URL.Path, "/uploads/") {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Add("Vary", "Accept-Encoding")
		g := &gzipWriter{ResponseWriter: w, pool: pool}
		next.ServeHTTP(g, r)
		if g.gz != nil {
			g.gz.Close()
			pool.Put(g.gz)
			g.gz = nil
		}
	})
}

// withSession：匿名 id → 会话 → 写请求来源校验。
func (s *Server) withSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			c, err := r.Cookie(anonCookie)
			if err != nil || c.Value == "" {
				c = &http.Cookie{Name: anonCookie, Value: randomHex(16), Path: "/", HttpOnly: true,
					MaxAge: 3600 * 24 * 365, SameSite: http.SameSiteLaxMode, Secure: s.cfg.CookieSecure()}
				http.SetCookie(w, c)
			}
			// 本次请求就能拿到匿名 id（首次访问还没带 cookie 时也能投票/计数）
			r = r.WithContext(context.WithValue(r.Context(), ctxAnonKey, c.Value))
		}
		if c, err := r.Cookie(sessionCookie); err == nil && c.Value != "" {
			if sess, err := s.store.Session(c.Value); err == nil {
				r = r.WithContext(context.WithValue(r.Context(), ctxSessionKey, sess))
			} else {
				http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: s.cfg.CookieSecure()})
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if origin := r.Header.Get("Origin"); origin != "" && !s.sameOrigin(origin, r) {
				http.Error(w, "cross-site request rejected", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) sameOrigin(origin string, r *http.Request) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(u.Host), []byte(r.Host)) == 1
}

// ---------- 守卫 ----------

func (s *Server) requireLogin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r) == nil {
			setFlash(w, "err", "请先登录")
			http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

func (s *Server) requireOwner(next http.HandlerFunc) http.HandlerFunc {
	return s.requireLogin(func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).Role != "owner" {
			s.errorPage(w, r, http.StatusForbidden, "只有站长能进这里")
			return
		}
		next(w, r)
	})
}

// checkCSRF 校验表单里的 _csrf 与会话一致。
func (s *Server) checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	sess := currentSession(r)
	if sess == nil {
		return false
	}
	got := r.FormValue("_csrf")
	if got == "" {
		got = r.Header.Get("X-CSRF-Token")
	}
	if subtle.ConstantTimeCompare([]byte(got), []byte(sess.CSRF)) == 1 {
		return true
	}
	http.Error(w, "CSRF token mismatch", http.StatusForbidden)
	return false
}

// saneNext 只允许站内相对路径，防开放重定向。
func saneNext(p string) string {
	if strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.Contains(p, "://") {
		return p
	}
	return "/"
}

// serveUploads 提供上传图片：只允许图片扩展名，强缓存。
func (s *Server) serveUploads() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := filepath.Base(r.URL.Path)
		switch strings.ToLower(filepath.Ext(name)) {
		case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".avif", ".svg":
		default:
			http.NotFound(w, r)
			return
		}
		full := filepath.Join(s.uploadsDir, name)
		if _, err := os.Stat(full); err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeFile(w, r, full)
	})
}
