package main

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

//go:embed web/templates web/templates/_*.html web/static
var webFS embed.FS

// Server 持有所有共享依赖。
type Server struct {
	cfg        *Config
	store      *Store
	mailer     *Mailer
	views      *Templates
	rl         *RateLimiter
	vc         *viewCounter
	uploadsDir string
	mux        *http.ServeMux
	bannerOnce sync.Once
	bannerText string
}

func NewServer(cfg *Config, store *Store, mailer *Mailer, uploadsDir string) (*Server, error) {
	views, err := LoadTemplates()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg: cfg, store: store, mailer: mailer, views: views,
		rl: NewRateLimiter(), vc: newViewCounter(store), uploadsDir: uploadsDir,
		mux: http.NewServeMux(),
	}
	s.routes()
	return s, nil
}

func (s *Server) routes() {
	m := s.mux
	// ---- 前台 ----
	m.HandleFunc("GET /{$}", s.home)
	m.HandleFunc("GET /blog", s.blogList)
	m.HandleFunc("GET /blog/{slug}", s.postPage)
	m.HandleFunc("GET /tag/{slug}", s.tagPage)
	m.HandleFunc("GET /projects", s.projectsPage)
	m.HandleFunc("GET /guestbook", s.guestbookPage)
	m.HandleFunc("POST /guestbook", s.guestbookPost)
	m.HandleFunc("POST /blog/{slug}/comments", s.commentPost)
	m.HandleFunc("POST /api/reactions", s.reactionToggle)
	m.HandleFunc("GET /api/search", s.apiSearch)
	m.HandleFunc("GET /api/heatmap", s.apiHeatmap)
	// ---- 账号 ----
	m.HandleFunc("GET /login", s.loginPage)
	m.HandleFunc("POST /login", s.loginStart)
	m.HandleFunc("GET /verify", s.verifyPage)
	m.HandleFunc("POST /verify", s.loginVerify)
	m.HandleFunc("POST /logout", s.logout)
	m.HandleFunc("GET /settings", s.requireLogin(s.settingsPage))
	m.HandleFunc("POST /settings", s.requireLogin(s.settingsPost))
	m.HandleFunc("GET /avatar/{seed}", s.avatar)
	// ---- 对外元数据 ----
	m.HandleFunc("GET /feed.xml", s.feed)
	m.HandleFunc("GET /sitemap.xml", s.sitemap)
	m.HandleFunc("GET /robots.txt", s.robots)
	m.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	// ---- 后台（仅站长） ----
	m.HandleFunc("GET /admin", s.requireOwner(s.adminHome))
	m.HandleFunc("GET /admin/posts", s.requireOwner(s.adminPosts))
	m.HandleFunc("GET /admin/posts/new", s.requireOwner(s.adminPostNew))
	m.HandleFunc("POST /admin/posts/new", s.requireOwner(s.adminPostCreate))
	m.HandleFunc("GET /admin/posts/{id}", s.requireOwner(s.adminPostEdit))
	m.HandleFunc("POST /admin/posts/{id}", s.requireOwner(s.adminPostUpdate))
	m.HandleFunc("POST /admin/posts/{id}/delete", s.requireOwner(s.adminPostDelete))
	m.HandleFunc("POST /admin/preview", s.requireOwner(s.adminPreview))
	m.HandleFunc("POST /admin/upload", s.requireOwner(s.adminUpload))
	m.HandleFunc("GET /admin/projects", s.requireOwner(s.adminProjects))
	m.HandleFunc("POST /admin/projects", s.requireOwner(s.adminProjectSave))
	m.HandleFunc("POST /admin/projects/{id}/delete", s.requireOwner(s.adminProjectDelete))
	m.HandleFunc("GET /admin/comments", s.requireOwner(s.adminComments))
	m.HandleFunc("POST /admin/comments/{id}/{action}", s.requireOwner(s.adminCommentAction))

	// 静态资源：嵌入二进制，长期缓存（内容随版本发布才变）
	staticFS, err := fs.Sub(webFS, "web/static")
	if err != nil {
		panic(err)
	}
	m.Handle("GET /static/", http.StripPrefix("/static/", staticCache(http.FileServerFS(staticFS), 7*24*time.Hour)))
	m.Handle("GET /uploads/", http.StripPrefix("/uploads/", s.serveUploads()))
}

// Handler 返回套好中间件的总 handler（从内到外：会话 → gzip → 安全头 → 日志 → recover）。
func (s *Server) Handler() http.Handler {
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := s.mux.Handler(r); pattern == "" {
			s.errorPage(w, r, http.StatusNotFound, "这里什么都没有。地址打错了？")
			return
		}
		s.mux.ServeHTTP(w, r)
	})
	h = s.withSession(h)
	h = gzipMiddleware(h)
	h = s.securityHeaders(h)
	h = s.accessLog(h)
	h = recoverMiddleware(h)
	return h
}

// ---------- 模板 ----------

// Templates 启动时把每个页面预编译成 *template.Template，运行时零解析开销。
type Templates struct {
	pages map[string]*template.Template
}

// Base 是每个页面都有的基础数据，所有页面 data 都把它嵌在 "Base" 字段里。
type Base struct {
	Title       string
	Site        *Config
	User        *User
	CSRF        string
	Path        string
	Flash       string
	FlashKind   string // ok | err
	IsOwner     bool
	Editor      bool
	Description string
	Stats       Stats
	Year        int
	Banner      string
	ASCII       string
	Ver         string // 静态资源内容指纹，拼在 ?v= 后面
}

// staticVer 是 web/static 的内容指纹。静态文件走 7 天强缓存，URL 不带版本的话
// 改了 CSS/JS 浏览器也不会来取新版，新 HTML 配旧样式会直接乱掉。
var staticVer = func() string {
	h := sha256.New()
	if entries, err := fs.ReadDir(webFS, "web/static"); err == nil {
		for _, e := range entries {
			if b, err := webFS.ReadFile("web/static/" + e.Name()); err == nil {
				h.Write([]byte(e.Name()))
				h.Write(b)
			}
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:4])
}()

func LoadTemplates() (*Templates, error) {
	funcs := template.FuncMap{
		"datefmt":  func(t time.Time) string { return t.Local().Format("2006.01.02") },
		"timefmt":  func(t time.Time) string { return t.Local().Format("2006-01-02 15:04") },
		"relfmt":   relativeTime,
		"safeHTML": func(s string) template.HTML { return template.HTML(s) },
		"add":      func(a, b int) int { return a + b },
		"sub":      func(a, b int) int { return a - b },
		"seq": func(n int) []int {
			out := make([]int, n)
			for i := range out {
				out[i] = i + 1
			}
			return out
		},
		"dict":       dict,
		"join":       strings.Join,
		"lower":      strings.ToLower,
		"trim":       strings.TrimSpace,
		"icon":       iconASCII,
		"avatar":     avatarTag,
		"avatarSeed": avatarSeed,
		"hasPrefix":  strings.HasPrefix,
		"splitLines": func(s string) []string { return strings.Split(strings.TrimRight(s, "\n"), "\n") },
	}
	t := &Templates{pages: map[string]*template.Template{}}
	load := func(dir string) error {
		entries, err := webFS.ReadDir(dir)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := strings.TrimSuffix(e.Name(), ".html")
			if e.IsDir() || strings.HasPrefix(name, "_") {
				continue
			}
			tt, err := template.New("layout.html").Funcs(funcs).ParseFS(webFS,
				"web/templates/_*.html", "web/templates/layout.html", dir+"/"+e.Name())
			if err != nil {
				return fmt.Errorf("模板 %s/%s: %w", dir, e.Name(), err)
			}
			if dir != "web/templates" {
				name = filepath.Base(dir) + "/" + name
			}
			t.pages[name] = tt
		}
		return nil
	}
	if err := load("web/templates"); err != nil {
		return nil, err
	}
	if err := load("web/templates/admin"); err != nil {
		return nil, err
	}
	return t, nil
}

// render 输出整页。
func (s *Server) render(w http.ResponseWriter, r *http.Request, status int, page string, data any) {
	t, ok := s.views.pages[page]
	if !ok {
		s.errorPage(w, r, http.StatusInternalServerError, "模板不存在: "+page)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := t.ExecuteTemplate(w, "layout.html", data); err != nil {
		slog.Error("渲染模板失败", "page", page, "err", err)
	}
}

// base 构造每个页面都有的基础数据（含 flash 消息：读一次即清）。
func (s *Server) base(w http.ResponseWriter, r *http.Request, title string) Base {
	b := Base{
		Title: title, Site: s.cfg, Path: r.URL.Path, Year: time.Now().Year(),
		Banner: s.banner(), ASCII: s.asciiArt(), Ver: staticVer,
	}
	b.Stats, _ = s.store.Stats()
	b.FlashKind, b.Flash = s.readFlash(w, r)
	if u := currentUser(r); u != nil {
		b.User = u
		b.IsOwner = u.Role == "owner"
		if sess := currentSession(r); sess != nil {
			b.CSRF = sess.CSRF
		}
	}
	return b
}

func (s *Server) banner() string {
	s.bannerOnce.Do(func() { s.bannerText = ASCIIBanner(s.cfg.Owner.Banner) })
	return s.bannerText
}

func (s *Server) asciiArt() string {
	if s.cfg.Owner.AsciiArt != "" {
		return s.cfg.Owner.AsciiArt
	}
	return DefaultASCII
}

// setFlash 写一条一次性消息到 cookie，下个页面读出后清掉。
func setFlash(w http.ResponseWriter, kind, msg string) {
	http.SetCookie(w, &http.Cookie{Name: "blog_flash", Value: kind + "|" + url.QueryEscape(msg), Path: "/", HttpOnly: true, MaxAge: 60, SameSite: http.SameSiteLaxMode})
}

func (s *Server) readFlash(w http.ResponseWriter, r *http.Request) (kind, msg string) {
	c, err := r.Cookie("blog_flash")
	if err != nil {
		return "", ""
	}
	http.SetCookie(w, &http.Cookie{Name: "blog_flash", Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	parts := strings.SplitN(c.Value, "|", 2)
	if len(parts) != 2 {
		return "", ""
	}
	m, _ := url.QueryUnescape(parts[1])
	return parts[0], m
}

func dict(kv ...any) map[string]any {
	m := map[string]any{}
	for i := 0; i+1 < len(kv); i += 2 {
		if k, ok := kv[i].(string); ok {
			m[k] = kv[i+1]
		}
	}
	return m
}

func relativeTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case d < 365*24*time.Hour:
		return fmt.Sprintf("%d 个月前", int(d.Hours()/(24*30)))
	}
	return t.Local().Format("2006.01.02")
}

// iconASCII 给常用动作配一个纯文本图标（不引图标库，保持 ASCII 风格）
var iconSet = map[string]string{
	"arrow": "→", "back": "←", "search": "/", "close": "×", "heart": "♥", "link": "↗", "edit": "✎",
	"check": "✓", "trash": "⌫", "mail": "@", "user": "◉", "star": "★", "pin": "↑", "eye": "◌",
	"comment": "❯", "home": "~", "tag": "#", "terminal": ">_", "folder": "▸", "external": "↗",
}

func iconASCII(name string) string {
	if v, ok := iconSet[name]; ok {
		return v
	}
	return "•"
}

// ---------- 阅读数：内存攒批，定时落库 ----------

type viewCounter struct {
	mu    sync.Mutex
	store *Store
	delta map[int64]int
	seen  map[string]int64 // visitorKey -> 最近访问时间；30 分钟内同一人同一篇只计一次
}

func newViewCounter(store *Store) *viewCounter {
	v := &viewCounter{store: store, delta: map[int64]int{}, seen: map[string]int64{}}
	go func() {
		t := time.NewTicker(15 * time.Second)
		defer t.Stop()
		for range t.C {
			v.Flush()
		}
	}()
	return v
}

func (v *viewCounter) Record(postID int64, visitor string) {
	if visitor == "" {
		return
	}
	key := fmt.Sprintf("%d|%s", postID, visitor)
	now := time.Now().Unix()
	v.mu.Lock()
	defer v.mu.Unlock()
	if t, ok := v.seen[key]; ok && now-t < 1800 {
		return
	}
	v.seen[key] = now
	v.delta[postID]++
}

func (v *viewCounter) Flush() {
	v.mu.Lock()
	d := v.delta
	v.delta = map[int64]int{}
	now := time.Now().Unix()
	for k, t := range v.seen {
		if now-t > 3600 {
			delete(v.seen, k)
		}
	}
	v.mu.Unlock()
	if err := v.store.FlushViews(d); err != nil {
		slog.Error("落库阅读数失败", "err", err)
		v.mu.Lock() // 失败的合并回去，避免丢
		for id, n := range d {
			v.delta[id] += n
		}
		v.mu.Unlock()
	}
}

// visitorKey：登录用户按用户 id，匿名访客按匿名 cookie。
func (s *Server) visitorKey(r *http.Request) string {
	if u := currentUser(r); u != nil {
		return fmt.Sprintf("u%d", u.ID)
	}
	if v, ok := r.Context().Value(ctxAnonKey).(string); ok && v != "" {
		return "a" + v
	}
	return ""
}

func staticCache(h http.Handler, ttl time.Duration) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age="+fmt.Sprint(int(ttl.Seconds())))
		h.ServeHTTP(w, r)
	})
}
