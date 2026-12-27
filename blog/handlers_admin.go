package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ---------- 后台首页 ----------

func (s *Server) adminHome(w http.ResponseWriter, r *http.Request) {
	st, _ := s.store.Stats()
	recent, _ := s.store.RecentComments(8)
	posts, _, _ := s.store.ListPosts(PostFilter{Status: "", Page: 1, PerPage: 5})
	s.render(w, r, http.StatusOK, "admin/home", struct {
		Base
		Stats   Stats
		Recent  []*Comment
		Posts   []*Post
		Storage string
	}{s.base(w, r, "后台"), st, recent, posts, ""})
}

// ---------- 文章管理 ----------

func (s *Server) adminPosts(w http.ResponseWriter, r *http.Request) {
	page := pageOf(r)
	posts, total, err := s.store.AllPosts(page, 20)
	if err != nil {
		s.errorPage(w, r, http.StatusInternalServerError, "服务器开小差了")
		return
	}
	s.render(w, r, http.StatusOK, "admin/posts", struct {
		Base
		Posts []*Post
		Pager Pager
	}{s.base(w, r, "文章管理"), posts, newPager("/admin/posts", nil, page, 20, total)})
}

func (s *Server) adminPostNew(w http.ResponseWriter, r *http.Request) {
	s.renderPostEditor(w, r, &Post{Status: "published"}, "")
}

func (s *Server) adminPostEdit(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	p, err := s.store.GetPostByID(id)
	if err != nil {
		s.errorPage(w, r, http.StatusNotFound, "文章不存在")
		return
	}
	s.renderPostEditor(w, r, p, "")
}

type editorData struct {
	Base
	Post      *Post
	TagLine   string
	SavedAt   string
	Published bool
}

func (s *Server) renderPostEditor(w http.ResponseWriter, r *http.Request, p *Post, savedAt string) {
	var names []string
	for _, t := range p.Tags {
		names = append(names, t.Name)
	}
	b := s.base(w, r, "写文章")
	b.Editor = true
	s.render(w, r, http.StatusOK, "admin/editor", editorData{b, p, strings.Join(names, ","), savedAt, p.Status == "published"})
}

// postForm 解析并校验编辑器表单 → PostInput
func (s *Server) postForm(r *http.Request) (PostInput, error) {
	if err := r.ParseMultipartForm(32 << 20); err != nil && !strings.HasPrefix(err.Error(), "http: request body too large") {
		// 普通表单也能走这里；失败再退回 ParseForm
		_ = r.ParseForm()
	}
	in := PostInput{
		Title:   strings.TrimSpace(r.FormValue("title")),
		Summary: strings.TrimSpace(r.FormValue("summary")),
		Cover:   strings.TrimSpace(r.FormValue("cover")),
		Content: strings.ReplaceAll(r.FormValue("content"), "\r\n", "\n"),
		Status:  r.FormValue("status"),
		Pinned:  r.FormValue("pinned") == "on" || r.FormValue("pinned") == "1",
	}
	for _, t := range strings.Split(r.FormValue("tags"), ",") {
		if t = strings.TrimSpace(t); t != "" {
			in.Tags = append(in.Tags, t)
		}
	}
	if in.Status != "draft" {
		in.Status = "published"
	}
	if in.Title == "" {
		return in, errors.New("标题不能为空")
	}
	if strings.TrimSpace(in.Content) == "" {
		return in, errors.New("正文不能为空")
	}
	if len([]rune(in.Title)) > 120 {
		return in, errors.New("标题太长了（120 字以内）")
	}
	in.Slug = SlugifyASCII(strings.TrimSpace(r.FormValue("slug")))
	if in.Slug == "" {
		in.Slug = SlugifyASCII(in.Title)
	}
	if in.Slug == "" {
		in.Slug = fmt.Sprintf("post-%s", time.Now().Format("20060102-150405"))
	}
	rd := RenderMarkdown(in.Content)
	in.ContentHTML, in.TOC, in.Minutes = string(rd.HTML), marshalTOC(rd.TOC), rd.Minutes
	if in.Summary == "" {
		in.Summary = rd.Summary
	}
	return in, nil
}

func marshalTOC(t []TOCItem) string {
	if len(t) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(t)
	return string(b)
}

func (s *Server) adminPostCreate(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	in, err := s.postForm(r)
	if err != nil {
		setFlash(w, "err", err.Error())
		http.Redirect(w, r, "/admin/posts/new", http.StatusSeeOther)
		return
	}
	id, err := s.store.CreatePost(in)
	if err != nil {
		slogErr("建文章", err)
		setFlash(w, "err", "保存失败：slug 可能重复")
		http.Redirect(w, r, "/admin/posts/new", http.StatusSeeOther)
		return
	}
	s.store.LogActivity("post_new")
	setFlash(w, "ok", "已保存")
	http.Redirect(w, r, fmt.Sprintf("/admin/posts/%d", id), http.StatusSeeOther)
}

func (s *Server) adminPostUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	in, err := s.postForm(r)
	if err != nil {
		setFlash(w, "err", err.Error())
		http.Redirect(w, r, fmt.Sprintf("/admin/posts/%d", id), http.StatusSeeOther)
		return
	}
	if err := s.store.UpdatePost(id, in); err != nil {
		slogErr("改文章", err)
		setFlash(w, "err", "保存失败：slug 可能重复")
		http.Redirect(w, r, fmt.Sprintf("/admin/posts/%d", id), http.StatusSeeOther)
		return
	}
	s.store.LogActivity("post_edit")
	if r.FormValue("action") == "continue" {
		p, _ := s.store.GetPostByID(id)
		s.renderPostEditor(w, r, p, time.Now().Format("15:04:05"))
		return
	}
	setFlash(w, "ok", "已保存")
	http.Redirect(w, r, fmt.Sprintf("/admin/posts/%d", id), http.StatusSeeOther)
}

func (s *Server) adminPostDelete(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err := s.store.DeletePost(id); err != nil {
		setFlash(w, "err", "删除失败")
	} else {
		s.store.LogActivity("post_delete")
		setFlash(w, "ok", "已删除")
	}
	http.Redirect(w, r, "/admin/posts", http.StatusSeeOther)
}

// adminPreview：编辑器实时预览（服务端渲染，保证和正文一致）
func (s *Server) adminPreview(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Content string `json:"content"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "bad json"})
		return
	}
	rd := RenderMarkdown(strings.ReplaceAll(in.Content, "\r\n", "\n"))
	writeJSON(w, http.StatusOK, map[string]any{"html": string(rd.HTML), "toc": rd.TOC, "minutes": rd.Minutes, "words": rd.Words})
}

// adminUpload：Markdown 编辑器里粘贴/拖入图片
func (s *Server) adminUpload(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, int64(s.cfg.Upload.MaxSizeMB)<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "没有文件或文件太大（上限 %d MB）", "max": s.cfg.Upload.MaxSizeMB})
		return
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, int64(s.cfg.Upload.MaxSizeMB)<<20+1))
	if err != nil || len(data) > s.cfg.Upload.MaxSizeMB<<20 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "文件太大"})
		return
	}
	ct := http.DetectContentType(data)
	var ext string
	switch ct {
	case "image/png":
		ext = ".png"
	case "image/jpeg":
		ext = ".jpg"
	case "image/gif":
		ext = ".gif"
	case "image/webp":
		ext = ".webp"
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "只支持 png / jpg / gif / webp", "type": ct})
		return
	}
	// 解码头信息：确认是合法图片且像素不超过 40MP（防伪装、防超大图吃内存）
	if ext != ".webp" {
		cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "不是合法图片"})
			return
		}
		if cfg.Width*cfg.Height > 40_000_000 {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "图片尺寸太大（上限 4000 万像素）"})
			return
		}
	}
	if err := os.MkdirAll(s.uploadsDir, 0o755); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "创建上传目录失败"})
		return
	}
	name := fmt.Sprintf("%s-%s%s", time.Now().Format("20060102-150405"), randomHex(4), ext)
	if err := os.WriteFile(filepath.Join(s.uploadsDir, name), data, 0o644); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "写入失败"})
		return
	}
	_ = hdr
	writeJSON(w, http.StatusOK, map[string]any{"url": "/uploads/" + name})
}

// ---------- 项目管理 ----------

func (s *Server) adminProjects(w http.ResponseWriter, r *http.Request) {
	projects, _ := s.store.Projects()
	s.render(w, r, http.StatusOK, "admin/projects", struct {
		Base
		Projects []Project
	}{s.base(w, r, "项目管理"), projects})
}

func (s *Server) adminProjectSave(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.FormValue("id"), 10, 64)
	sort, _ := strconv.Atoi(r.FormValue("sort"))
	in := ProjectInput{
		Name: strings.TrimSpace(r.FormValue("name")), Description: strings.TrimSpace(r.FormValue("description")),
		URL: strings.TrimSpace(r.FormValue("url")), Tech: strings.TrimSpace(r.FormValue("tech")),
		Year: strings.TrimSpace(r.FormValue("year")), Featured: r.FormValue("featured") == "on" || r.FormValue("featured") == "1", Sort: sort,
	}
	if in.Name == "" {
		setFlash(w, "err", "项目名不能为空")
		http.Redirect(w, r, "/admin/projects", http.StatusSeeOther)
		return
	}
	if err := s.store.SaveProject(id, in); err != nil {
		setFlash(w, "err", "保存失败")
	} else {
		setFlash(w, "ok", "已保存")
	}
	http.Redirect(w, r, "/admin/projects", http.StatusSeeOther)
}

func (s *Server) adminProjectDelete(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	s.store.DeleteProject(id)
	setFlash(w, "ok", "已删除")
	http.Redirect(w, r, "/admin/projects", http.StatusSeeOther)
}

// ---------- 评论/留言管理 ----------

func (s *Server) adminComments(w http.ResponseWriter, r *http.Request) {
	kind := r.URL.Query().Get("kind")
	var list []*Comment
	if kind == "guestbook" {
		list, _ = s.store.Guestbook(false)
	} else {
		list, _ = s.store.AllComments()
	}
	s.render(w, r, http.StatusOK, "admin/comments", struct {
		Base
		Comments []*Comment
		Kind     string
		Posts    map[int64]*Post
	}{s.base(w, r, "评论管理"), list, kind, s.postMap(list)})
}

func (s *Server) postMap(list []*Comment) map[int64]*Post {
	m := map[int64]*Post{}
	for _, c := range list {
		if c.PostID > 0 {
			if _, ok := m[c.PostID]; !ok {
				if p, err := s.store.GetPostByID(c.PostID); err == nil {
					m[c.PostID] = p
				}
			}
		}
	}
	return m
}

func (s *Server) adminCommentAction(w http.ResponseWriter, r *http.Request) {
	if !s.checkCSRF(w, r) {
		return
	}
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	back := "/admin/comments"
	switch r.PathValue("action") {
	case "hide":
		s.store.SetCommentStatus(id, "hidden")
	case "show":
		s.store.SetCommentStatus(id, "visible")
	case "delete":
		s.store.DeleteComment(id)
	}
	if r.FormValue("kind") == "guestbook" {
		back += "?kind=guestbook"
	}
	http.Redirect(w, r, back, http.StatusSeeOther)
}
