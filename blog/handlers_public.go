package main

import (
	"encoding/json"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Pager 分页导航
type Pager struct {
	Page, Pages, Total int
	Prev, Next         string
}

func newPager(base string, extra url.Values, page, perPage, total int) Pager {
	mk := func(p int) string {
		v := url.Values{}
		for k, vals := range extra {
			v[k] = vals
		}
		v.Set("page", strconv.Itoa(p))
		return base + "?" + v.Encode()
	}
	pages := (total + perPage - 1) / perPage
	if pages < 1 {
		pages = 1
	}
	pg := Pager{Page: page, Pages: pages, Total: total}
	if page > 1 {
		pg.Prev = mk(page - 1)
	}
	if page < pages {
		pg.Next = mk(page + 1)
	}
	return pg
}

func pageOf(r *http.Request) int {
	p, _ := strconv.Atoi(r.URL.Query().Get("page"))
	if p < 1 {
		p = 1
	}
	if p > 1000 {
		p = 1000
	}
	return p
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// ---------- 首页 ----------

func (s *Server) home(w http.ResponseWriter, r *http.Request) {
	posts, _, err := s.store.ListPosts(PostFilter{Page: 1, PerPage: 5})
	if err != nil {
		s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
		return
	}
	projects, _ := s.store.Projects()
	tags, _ := s.store.AllTags()
	st, _ := s.store.Stats()
	var featured []Project
	for _, p := range projects {
		if p.Featured {
			featured = append(featured, p)
		}
	}
	if len(featured) == 0 {
		featured = projects
	}
	if len(featured) > 4 {
		featured = featured[:4]
	}
	s.render(w, r, http.StatusOK, "home", struct {
		Base
		Posts    []*Post
		Projects []Project
		Tags     []Tag
		Stats    Stats
	}{s.base(w, r, ""), posts, featured, tags, st})
}

// ---------- 文章列表 / 标签 ----------

func (s *Server) blogList(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	tag := strings.TrimSpace(r.URL.Query().Get("tag"))
	if tag != "" {
		http.Redirect(w, r, "/tag/"+url.PathEscape(Slugify(tag)), http.StatusSeeOther)
		return
	}
	s.listRender(w, r, "", q, "/blog")
}

func (s *Server) tagPage(w http.ResponseWriter, r *http.Request) {
	s.listRender(w, r, r.PathValue("slug"), "", "/tag/"+url.PathEscape(r.PathValue("slug")))
}

func (s *Server) listRender(w http.ResponseWriter, r *http.Request, tag, q, base string) {
	page := pageOf(r)
	perPage := s.cfg.Site.PostsPerPage
	posts, total, err := s.store.ListPosts(PostFilter{Tag: tag, Query: q, Page: page, PerPage: perPage})
	if err != nil {
		slogErr("列表查询", err)
		s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
		return
	}
	tags, _ := s.store.AllTags()
	var tagName string
	for _, t := range tags {
		if t.Slug == tag {
			tagName = t.Name
		}
	}
	extra := url.Values{}
	if tag != "" {
		extra.Set("tag", tag)
	}
	if q != "" {
		extra.Set("q", q)
	}
	title := "博客"
	if tagName != "" {
		title = "标签：" + tagName
	}
	if q != "" {
		title = "搜索：" + q
	}
	s.render(w, r, http.StatusOK, "blog", struct {
		Base
		Posts   []*Post
		Tags    []Tag
		Tag     string
		TagName string
		Query   string
		Pager   Pager
	}{s.base(w, r, title), posts, tags, tag, tagName, q, newPager(base, extra, page, perPage, total)})
}

// ---------- 项目 ----------

func (s *Server) projectsPage(w http.ResponseWriter, r *http.Request) {
	projects, _ := s.store.Projects()
	s.render(w, r, http.StatusOK, "projects", struct {
		Base
		Projects []Project
	}{s.base(w, r, "项目"), projects})
}

// ---------- 文章详情 ----------

type commentNode struct {
	*Comment
	Replies []*Comment
}

func (s *Server) postPage(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	p, err := s.store.GetPost(slug)
	if err == ErrNotFound || (err == nil && p.Status != "published") {
		s.errorPage(w, r, http.StatusNotFound, "这篇文章不存在（或还没发布）")
		return
	}
	if err != nil {
		slogErr("读文章", err)
		s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
		return
	}
	s.vc.Record(p.ID, s.visitorKey(r))

	var toc []TOCItem
	_ = json.Unmarshal([]byte(p.TOC), &toc)

	reactions, _ := s.store.ReactionsFor(p.ID)
	mine := map[string]bool{}
	if vk := s.visitorKey(r); vk != "" {
		mine, _ = s.store.ReactionsBy(p.ID, vk)
	}
	for _, emo := range reactionSet {
		found := false
		for _, rc := range reactions {
			if rc.Emoji == emo {
				found = true
			}
		}
		if !found {
			reactions = append(reactions, ReactionCount{Emoji: emo})
		}
	}

	comments, _ := s.store.Comments(p.ID, true)
	// 组织成一级 + 回复两级
	nodes := map[int64]*commentNode{}
	var roots []*commentNode
	for _, c := range comments {
		n := &commentNode{Comment: c}
		nodes[c.ID] = n
	}
	for _, c := range comments {
		n := nodes[c.ID]
		if c.ParentID > 0 {
			if parent, ok := nodes[c.ParentID]; ok && parent.PostID == c.PostID {
				parent.Replies = append(parent.Replies, c)
				continue
			}
		}
		roots = append(roots, n)
	}

	// 上一篇 / 下一篇 + 同标签推荐
	prevTitle, prevSlug := s.adjacentPost(p, false)
	nextTitle, nextSlug := s.adjacentPost(p, true)
	related := s.relatedPosts(p, 3)

	b := s.base(w, r, p.Title)
	b.Description = p.Summary
	s.render(w, r, http.StatusOK, "post", struct {
		Base
		Post                       *Post
		TOC                        []TOCItem
		Reactions                  []ReactionCount
		Mine                       map[string]bool
		Comments                   []*commentNode
		Count                      int
		PrevT, PrevS, NextT, NextS string
		Related                    []*Post
	}{b, p, toc, reactions, mine, roots, len(comments), prevTitle, prevSlug, nextTitle, nextSlug, related})
}

var reactionSet = []string{"🔥", "👍", "💡", "🤝", "🫶"}

func (s *Server) adjacentPost(p *Post, newer bool) (title, slug string) {
	op, order := "<", "DESC"
	if newer {
		op, order = ">", "ASC"
	}
	row := s.store.db.QueryRow(`SELECT title, slug FROM posts WHERE status='published' AND published_at `+op+` ? ORDER BY published_at `+order+` LIMIT 1`, iso(p.PublishedAt))
	if err := row.Scan(&title, &slug); err != nil {
		return "", ""
	}
	return
}

func (s *Server) relatedPosts(p *Post, n int) []*Post {
	if len(p.Tags) == 0 {
		return nil
	}
	rows, err := s.store.db.Query(`SELECT DISTINCT `+postCols+` FROM posts p
		JOIN post_tags pt ON pt.post_id = p.id
		JOIN post_tags pt2 ON pt2.tag_id = pt.tag_id AND pt2.post_id = ?
		WHERE p.status='published' AND p.id != ?
		ORDER BY p.published_at DESC LIMIT ?`, p.ID, p.ID, n)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*Post
	for rows.Next() {
		if x, err := scanPost(rows); err == nil {
			out = append(out, x)
		}
	}
	return out
}

// ---------- 评论 ----------

func (s *Server) commentPost(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		setFlash(w, "err", "登录后才能评论")
		http.Redirect(w, r, "/login?next="+url.QueryEscape(r.URL.RequestURI()), http.StatusSeeOther)
		return
	}
	if !s.checkCSRF(w, r) {
		return
	}
	p, err := s.store.GetPost(r.PathValue("slug"))
	if err != nil || p.Status != "published" {
		http.NotFound(w, r)
		return
	}
	content, ok := cleanComment(r.FormValue("content"))
	if !ok {
		setFlash(w, "err", "评论内容 1–1000 字")
		http.Redirect(w, r, "/blog/"+p.Slug, http.StatusSeeOther)
		return
	}
	ip := s.clientIP(r)
	if !s.rl.Allow("cmt:"+ip, 10, 10*time.Minute) {
		setFlash(w, "err", "评论太频繁，歇一会再发")
		http.Redirect(w, r, "/blog/"+p.Slug, http.StatusSeeOther)
		return
	}
	parentID, _ := strconv.ParseInt(r.FormValue("parent"), 10, 64)
	id, err := s.store.CreateComment(p.ID, parentID, u.ID, content)
	if err != nil {
		slogErr("写评论", err)
		setFlash(w, "err", "发送失败")
		http.Redirect(w, r, "/blog/"+p.Slug, http.StatusSeeOther)
		return
	}
	// 回复别人时通知被回复者（非必须，失败无感）
	if parentID > 0 {
		if parent, _ := s.store.CommentByID(parentID); parent != nil && parent.User.Email != u.Email {
			s.mailer.NotifyAsync(fmt.Sprintf("有人在「%s」回复了你", p.Title),
				fmt.Sprintf("<p>%s 回复了你的评论：</p><blockquote style=\"border-left:3px solid #c65d3b;padding-left:12px;color:#555;\">%s</blockquote><p><a href=\"%s/blog/%s#c%d\">查看</a></p>",
					html.EscapeString(u.Name), html.EscapeString(content), s.cfg.Site.BaseURL, p.Slug, id))
		}
	}
	if u.Role != "owner" {
		s.mailer.NotifyAsync("新评论 · "+p.Title, fmt.Sprintf("<p>%s（%s）评论了「%s」：</p><blockquote style=\"border-left:3px solid #c65d3b;padding-left:12px;\">%s</blockquote><p><a href=\"%s/blog/%s#c%d\">查看</a></p>",
			html.EscapeString(u.Name), html.EscapeString(u.Email), html.EscapeString(p.Title), html.EscapeString(content), s.cfg.Site.BaseURL, p.Slug, id))
	}
	http.Redirect(w, r, "/blog/"+p.Slug+"#c"+strconv.FormatInt(id, 10), http.StatusSeeOther)
}

func cleanComment(s string) (string, bool) {
	s = strings.TrimSpace(s)
	n := len([]rune(s))
	if n < 1 || n > 1000 {
		return "", false
	}
	return s, true
}

// ---------- 留言墙 ----------

func (s *Server) guestbookPage(w http.ResponseWriter, r *http.Request) {
	msgs, err := s.store.Guestbook(true)
	if err != nil {
		slogErr("读留言", err)
		msgs = nil
	}
	s.render(w, r, http.StatusOK, "guestbook", struct {
		Base
		Messages []*Comment
	}{s.base(w, r, "留言墙"), msgs})
}

func (s *Server) guestbookPost(w http.ResponseWriter, r *http.Request) {
	u := currentUser(r)
	if u == nil {
		setFlash(w, "err", "登录后才能留言")
		http.Redirect(w, r, "/login?next=/guestbook", http.StatusSeeOther)
		return
	}
	if !s.checkCSRF(w, r) {
		return
	}
	content, ok := cleanComment(r.FormValue("content"))
	if !ok {
		setFlash(w, "err", "留言 1–1000 字")
		http.Redirect(w, r, "/guestbook", http.StatusSeeOther)
		return
	}
	if !s.rl.Allow("gb:"+s.clientIP(r), 5, 10*time.Minute) {
		setFlash(w, "err", "留言太频繁，歇一会再发")
		http.Redirect(w, r, "/guestbook", http.StatusSeeOther)
		return
	}
	if _, err := s.store.CreateComment(0, 0, u.ID, content); err != nil {
		slogErr("写留言", err)
		setFlash(w, "err", "发送失败")
	} else {
		setFlash(w, "ok", "留言成功")
		if u.Role != "owner" {
			s.mailer.NotifyAsync("新留言", fmt.Sprintf("<p>%s（%s）：</p><blockquote style=\"border-left:3px solid #c65d3b;padding-left:12px;\">%s</blockquote><p><a href=\"%s/guestbook\">查看</a></p>",
				html.EscapeString(u.Name), html.EscapeString(u.Email), html.EscapeString(content), s.cfg.Site.BaseURL))
		}
	}
	http.Redirect(w, r, "/guestbook", http.StatusSeeOther)
}

// ---------- 表情反应 ----------

func (s *Server) reactionToggle(w http.ResponseWriter, r *http.Request) {
	vk := s.visitorKey(r)
	if vk == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "no voter"})
		return
	}
	var in struct {
		PostID int64  `json:"post_id"`
		Emoji  string `json:"emoji"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad json"})
		return
	}
	ok := false
	for _, e := range reactionSet {
		if e == in.Emoji {
			ok = true
		}
	}
	if !ok || in.PostID <= 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad input"})
		return
	}
	on, err := s.store.ToggleReaction(in.PostID, in.Emoji, vk)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db"})
		return
	}
	counts, _ := s.store.ReactionsFor(in.PostID)
	writeJSON(w, http.StatusOK, map[string]any{"on": on, "counts": counts})
}

// ---------- 搜索 / 订阅 / 站点地图 ----------

// apiHeatmap：首页活动热力格的真实数据——最近 100 天（含今天）每天的活动次数。
// 活动 = 登录 / 新建文章 / 修改文章 / 删除文章。
func (s *Server) apiHeatmap(w http.ResponseWriter, r *http.Request) {
	days, today := s.store.ActivityLast(100)
	writeJSON(w, http.StatusOK, map[string]any{"today": today, "days": days})
}

func (s *Server) apiSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		return
	}
	posts, _, err := s.store.ListPosts(PostFilter{Query: q, Page: 1, PerPage: 6})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "db"})
		return
	}
	type item struct {
		Title   string `json:"title"`
		Slug    string `json:"slug"`
		Summary string `json:"summary"`
	}
	out := make([]item, 0, len(posts))
	for _, p := range posts {
		out = append(out, item{p.Title, p.Slug, p.Summary})
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": out})
}

func (s *Server) feed(w http.ResponseWriter, r *http.Request) {
	posts, _, _ := s.store.ListPosts(PostFilter{Page: 1, PerPage: 20})
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom"><channel>`)
	fmt.Fprintf(&b, "<title>%s</title><link>%s</link><description>%s</description><language>zh-cn</language><lastBuildDate>%s</lastBuildDate>",
		html.EscapeString(s.cfg.Site.Title), s.cfg.Site.BaseURL, html.EscapeString(s.cfg.Site.Description), time.Now().UTC().Format(time.RFC1123Z))
	for _, p := range posts {
		link := s.cfg.Site.BaseURL + "/blog/" + p.Slug
		fmt.Fprintf(&b, "<item><title>%s</title><link>%s</link><guid>%s</guid><pubDate>%s</pubDate><description>%s</description></item>",
			html.EscapeString(p.Title), link, link, p.PublishedAt.UTC().Format(time.RFC1123Z), html.EscapeString(p.Summary))
	}
	b.WriteString("</channel></rss>")
	w.Header().Set("Content-Type", "application/rss+xml; charset=utf-8")
	fmt.Fprint(w, b.String())
}

func (s *Server) sitemap(w http.ResponseWriter, r *http.Request) {
	posts, _, _ := s.store.ListPosts(PostFilter{Page: 1, PerPage: 1000})
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	add := func(loc string, t time.Time) {
		mod := ""
		if !t.IsZero() {
			mod = "<lastmod>" + t.UTC().Format("2006-01-02") + "</lastmod>"
		}
		fmt.Fprintf(&b, "<url><loc>%s%s</loc>%s</url>", s.cfg.Site.BaseURL, loc, mod)
	}
	add("/", time.Time{})
	add("/blog", time.Time{})
	add("/projects", time.Time{})
	add("/guestbook", time.Time{})
	for _, p := range posts {
		add("/blog/"+p.Slug, p.UpdatedAt)
	}
	b.WriteString("</urlset>")
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	fmt.Fprint(w, b.String())
}

func (s *Server) robots(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain")
	fmt.Fprintf(w, "User-agent: *\nDisallow: /admin\nDisallow: /settings\nAllow: /\nSitemap: %s/sitemap.xml\n", s.cfg.Site.BaseURL)
}

// ---------- 错误页 ----------

func (s *Server) errorPage(w http.ResponseWriter, r *http.Request, status int, msg string) {
	b := s.base(w, r, fmt.Sprintf("%d", status))
	s.render(w, r, status, "error", struct {
		Base
		Status  int
		Message string
	}{b, status, msg})
}

func slogErr(what string, err error) {
	slog.Error(what, "err", err)
}
