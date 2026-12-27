package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// 用真实的 Server + Handler + SQLite 跑端到端测试（不连外网、不发邮件）。
func newTestServer(t *testing.T) (*Server, *httptest.Server, *Mailer) {
	t.Helper()
	if os.Getenv("BLOG_TEST_DSN") == "" {
		t.Skip("未设置 BLOG_TEST_DSN，跳过依赖 MySQL 测试库的用例")
	}
	dir := t.TempDir()
	cfg, err := LoadConfig(filepath.Join(dir, "config.yaml")) // 文件不存在 → 走默认值
	if err != nil {
		t.Fatal(err)
	}
	cfg.Site.Title = "TestBlog"
	cfg.Site.BaseURL = "http://example.com"
	cfg.Owner.Banner = "TEST"
	cfg.Server.UploadsDir = filepath.Join(dir, "uploads")
	cfg.Auth.OwnerEmail = "owner@example.com"
	cfg.Auth.Secret = "0123456789abcdef0123456789abcdef"
	cfg.SMTP.DevMode = true
	cfg.SMTP.Host = ""

	st, err := OpenDB(testDSN(t))
	if err != nil {
		t.Fatal(err)
	}
	cleanTables(st)
	if err := seedIfEmpty(st); err != nil {
		t.Fatal(err)
	}
	mailer, err := NewMailer(cfg)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := NewServer(cfg, st, mailer, cfg.Server.UploadsDir)
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() { ts.Close(); st.Close() })
	return srv, ts, mailer
}

var noRedirect = &http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}

var csrfRe = regexp.MustCompile(`name="_csrf" value="([a-f0-9]+)"`)

func doReq(t *testing.T, method, urlStr string, body io.Reader, contentType, sid string, headers map[string]string, client *http.Client) (*http.Response, []byte) {
	t.Helper()
	if client == nil {
		client = noRedirect
	}
	req, err := http.NewRequest(method, urlStr, body)
	if err != nil {
		t.Fatal(err)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if sid != "" {
		req.Header.Set("Cookie", "blog_session="+sid)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, raw
}

func postForm(t *testing.T, urlStr string, form url.Values, sid string, headers map[string]string) (*http.Response, []byte) {
	return doReq(t, http.MethodPost, urlStr, strings.NewReader(form.Encode()), "application/x-www-form-urlencoded", sid, headers, nil)
}

func loginOwner(t *testing.T, ts *httptest.Server, mailer *Mailer) string {
	t.Helper()
	resp, _ := postForm(t, ts.URL+"/login", url.Values{"email": {"owner@example.com"}, "next": {"/admin"}}, "", nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/verify") {
		t.Fatalf("login 应 303 到 /verify, got %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	code := mailer.DevCode("owner@example.com")
	if len(code) != 6 {
		t.Fatalf("dev 验证码应 6 位, got %q", code)
	}
	resp, _ = postForm(t, ts.URL+"/verify", url.Values{"email": {"owner@example.com"}, "code": {code}, "next": {"/admin"}}, "", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("verify 应 303, got %d", resp.StatusCode)
	}
	// Set-Cookie 可能有多个（匿名 id + 会话），不能用 Header.Get 只取第一个
	allCookies := strings.Join(resp.Header.Values("Set-Cookie"), "; ")
	m := regexp.MustCompile(`blog_session=([a-f0-9]+)`).FindStringSubmatch(allCookies)
	if len(m) != 2 {
		t.Fatalf("没有下发会话 cookie: %q", allCookies)
	}
	return m[1]
}

func TestPublicRoutes(t *testing.T) {
	_, ts, _ := newTestServer(t)
	cases := []struct {
		path, marker string
		status       int
	}{
		{"/", "latest posts", 200},
		{"/blog", "ls ~/blog", 200},
		{"/blog/hello-world", "你好，世界", 200},
		{"/tag/go", "标签：", 200},
		{"/projects", "做过的东西", 200},
		{"/guestbook", "留言墙", 200},
		{"/login", "邮箱登录", 200},
		{"/verify?email=owner%40example.com", "输入验证码", 200},
		{"/feed.xml", "<rss", 200},
		{"/sitemap.xml", "<urlset", 200},
		{"/robots.txt", "Sitemap:", 200},
		{"/healthz", "ok", 200},
		{"/static/style.css", "--accent", 200},
		{"/avatar/abc", "<svg", 200},
		{"/nope", "这里什么都没有", 404},
	}
	for _, c := range cases {
		resp, body := doReq(t, http.MethodGet, ts.URL+c.path, nil, "", "", nil, nil)
		if resp.StatusCode != c.status || !strings.Contains(string(body), c.marker) {
			t.Errorf("%s: status=%d 期望 %d，marker %q 缺失", c.path, resp.StatusCode, c.status, c.marker)
		}
	}
}

func TestLoginAdminAndInteractions(t *testing.T) {
	srv, ts, mailer := newTestServer(t)
	sid := loginOwner(t, ts, mailer)

	resp, body := doReq(t, http.MethodGet, ts.URL+"/admin", nil, "", sid, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "kpi") {
		t.Fatalf("后台首页不对: %d", resp.StatusCode)
	}
	_, body = doReq(t, http.MethodGet, ts.URL+"/admin/posts/new", nil, "", sid, nil, nil)
	csrf := csrfRe.FindStringSubmatch(string(body))
	if len(csrf) != 2 {
		t.Fatal("编辑器里没有 CSRF token")
	}
	token := csrf[1]

	// 写一篇带标题/表格/代码的文章
	resp, _ = postForm(t, ts.URL+"/admin/posts/new", url.Values{
		"_csrf": {token}, "title": {"测试文章 Test Post"}, "slug": {"test-post"},
		"tags": {"测试,Go"}, "status": {"published"},
		"content": {"## 第一节\n\n这是 **粗体** hello world 中文English。\n\n```go\nfunc main() {}\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n<script>alert(1)</script>"},
	}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/admin/posts/") {
		t.Fatalf("保存文章失败: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}

	resp, body = doReq(t, http.MethodGet, ts.URL+"/blog/test-post", nil, "", "", nil, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("文章页 %d", resp.StatusCode)
	}
	for _, marker := range []string{"<h2 id=\"第一节\"", "<table>", "<span class=\"kd\">", "中文 English"} {
		if !strings.Contains(string(body), marker) {
			t.Errorf("文章页缺少 %q", marker)
		}
	}
	if strings.Contains(string(body), "<script>alert(1)</script>") {
		t.Error("XSS：原始 script 被执行/输出")
	}

	// 评论 + 回复
	resp, _ = postForm(t, ts.URL+"/blog/test-post/comments", url.Values{"_csrf": {token}, "content": {"沙发！第一条评论"}}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "#c") {
		t.Fatalf("评论失败: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	_, body = doReq(t, http.MethodGet, ts.URL+"/blog/test-post", nil, "", sid, nil, nil)
	if strings.Count(string(body), "沙发！第一条评论") < 1 {
		t.Error("评论没显示")
	}
	pid := regexp.MustCompile(`id="c(\d+)"`).FindStringSubmatch(string(body))[1]
	resp, _ = postForm(t, ts.URL+"/blog/test-post/comments", url.Values{"_csrf": {token}, "parent": {pid}, "content": {"回复一层"}}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("回复失败: %d", resp.StatusCode)
	}
	_, body = doReq(t, http.MethodGet, ts.URL+"/blog/test-post", nil, "", sid, nil, nil)
	if !strings.Contains(string(body), "reply-item") {
		t.Error("回复没渲染成子节点")
	}

	// 留言墙
	resp, _ = postForm(t, ts.URL+"/guestbook", url.Values{"_csrf": {token}, "content": {"路过，站点很暖"}}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("留言失败: %d", resp.StatusCode)
	}
	_, body = doReq(t, http.MethodGet, ts.URL+"/guestbook", nil, "", "", nil, nil)
	if !strings.Contains(string(body), "路过，站点很暖") {
		t.Error("留言没显示")
	}

	// 表情反应：开 → 关
	for i, want := range []bool{true, false} {
		resp, body = doReq(t, http.MethodPost, ts.URL+"/api/reactions", strings.NewReader(`{"post_id":2,"emoji":"🔥"}`), "application/json", sid, nil, nil)
		if resp.StatusCode != 200 {
			t.Fatalf("reaction 失败: %d %s", resp.StatusCode, body)
		}
		var got struct {
			On bool `json:"on"`
		}
		if err := json.Unmarshal(body, &got); err != nil || got.On != want {
			t.Errorf("第 %d 次 reaction: on=%v want=%v err=%v", i+1, got.On, want, err)
		}
	}

	// 后台预览、项目管理、评论审核
	resp, body = doReq(t, http.MethodPost, ts.URL+"/admin/preview", strings.NewReader(`{"content":"## 预览标题\n\n正文 text 中文English"}`), "application/json", sid, nil, nil)
	if resp.StatusCode != 200 || !strings.Contains(string(body), "预览标题") {
		t.Errorf("预览失败: %d %s", resp.StatusCode, body)
	}
	resp, _ = postForm(t, ts.URL+"/admin/projects", url.Values{"_csrf": {token}, "name": {"新项目"}, "sort": {"99"}}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("项目保存失败: %d", resp.StatusCode)
	}
	resp, _ = postForm(t, ts.URL+"/admin/comments/1/hide", url.Values{"_csrf": {token}}, sid, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("隐藏评论失败: %d", resp.StatusCode)
	}
	_, body = doReq(t, http.MethodGet, ts.URL+"/blog/test-post", nil, "", "", nil, nil)
	if strings.Contains(string(body), "沙发！第一条评论") {
		t.Error("已隐藏的评论还在前台")
	}

	_ = srv // 保留引用，避免走失
}

func TestGuardsCSRFAndOrigin(t *testing.T) {
	_, ts, mailer := newTestServer(t)
	for _, p := range []string{"/admin", "/admin/posts", "/settings"} {
		resp, _ := doReq(t, http.MethodGet, ts.URL+p, nil, "", "", nil, nil)
		if resp.StatusCode != http.StatusSeeOther || !strings.Contains(resp.Header.Get("Location"), "/login") {
			t.Errorf("未登录访问 %s 应跳登录, got %d", p, resp.StatusCode)
		}
	}
	resp, _ := postForm(t, ts.URL+"/guestbook", url.Values{"content": {"x"}}, "", nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("未登录留言应跳登录, got %d", resp.StatusCode)
	}

	// 跨域 Origin 直接拒绝
	resp, _ = postForm(t, ts.URL+"/guestbook", url.Values{"content": {"x"}}, "", map[string]string{"Origin": "https://evil.com"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("跨域 POST 应 403, got %d", resp.StatusCode)
	}

	// 登录用户但 CSRF token 错误
	sid := loginOwner(t, ts, mailer)
	resp, _ = postForm(t, ts.URL+"/guestbook", url.Values{"_csrf": {"wrong"}, "content": {"x"}}, sid, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("CSRF 不匹配应 403, got %d", resp.StatusCode)
	}
	resp, _ = postForm(t, ts.URL+"/admin/posts/new", url.Values{"_csrf": {"wrong"}, "title": {"x"}, "content": {"x"}}, sid, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("后台 CSRF 不匹配应 403, got %d", resp.StatusCode)
	}
}

func TestSecurityHeadersGzipAnd404(t *testing.T) {
	_, ts, _ := newTestServer(t)
	resp, _ := doReq(t, http.MethodGet, ts.URL+"/", nil, "", "", nil, nil)
	for k, marker := range map[string]string{
		"Content-Security-Policy": "script-src 'self'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "strict-origin",
		"X-Frame-Options":         "DENY",
	} {
		if v := resp.Header.Get(k); !strings.Contains(v, marker) {
			t.Errorf("响应头 %s = %q, 应含 %q", k, v, marker)
		}
	}

	gzipClient := &http.Client{Transport: &http.Transport{DisableCompression: true}, CheckRedirect: func(r *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}
	req, _ := http.NewRequest(http.MethodGet, ts.URL+"/blog", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	gr, err := gzipClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	gr.Body.Close()
	if gr.Header.Get("Content-Encoding") != "gzip" {
		t.Error("带 Accept-Encoding 应返回 gzip")
	}

	resp, body := doReq(t, http.MethodGet, ts.URL+"/static/style.css", nil, "", "", nil, nil)
	if !strings.Contains(resp.Header.Get("Cache-Control"), "max-age") {
		t.Error("静态资源应有缓存头")
	}
	if resp.StatusCode != 200 {
		t.Errorf("静态资源 %d", resp.StatusCode)
	}
	_ = body
}
