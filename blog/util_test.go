package main

import (
	"strings"
	"testing"
	"time"
)

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Go Gin 框架":    "go-gin",
		"hello_world":  "hello-world",
		"--Trim--Me--": "trim-me",
		"   ":          "",
	}
	for in, want := range cases {
		if got := Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Slugify("测试"); got != "测试" {
		t.Errorf("纯中文标签应保留原名, got %q", got)
	}
	if SlugifyASCII("测试") != "" {
		t.Error("SlugifyASCII 应去掉非 ASCII")
	}
}

func TestBuildFTSQuery(t *testing.T) {
	cases := map[string]string{
		"go":     `"go"`,
		"并发":     `"并 发"`,
		"Go 并发":  `"Go" AND "并 发"`,
		`he"llo`: `"he llo"`, // 引号是分词符，不是注入
		"":       "",
		"   ":    "",
	}
	for in, want := range cases {
		if got := buildFTSQuery(in); got != want {
			t.Errorf("buildFTSQuery(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRenderMarkdown(t *testing.T) {
	src := "# 标题 Title\n\n这是**粗体** hello world 中文English 123\n\n## 二级 小节\n\n```go\nfunc main() {}\n```\n\n<script>alert(1)</script>\n"
	rd := RenderMarkdown(src)
	if !strings.Contains(string(rd.HTML), "<strong>粗体</strong>") {
		t.Errorf("缺少粗体: %s", rd.HTML)
	}
	if strings.Contains(string(rd.HTML), "中文English") || !strings.Contains(string(rd.HTML), "中文 English") {
		t.Errorf("中英之间应补空格: %s", rd.HTML)
	}
	if strings.Contains(string(rd.HTML), "<script>") {
		t.Error("原始 HTML 必须被过滤，XSS 风险")
	}
	if len(rd.TOC) != 1 || rd.TOC[0].ID != "二级-小节" {
		t.Errorf("目录不对: %+v", rd.TOC)
	}
	if rd.Words == 0 || rd.Minutes < 1 {
		t.Errorf("字数/阅读时间不对: %d %d", rd.Words, rd.Minutes)
	}
	if rd.Summary == "" {
		t.Error("摘要为空")
	}
}

// 代码块里的内容不能被中英加空格改写
func TestSpaceCJKSkipsCode(t *testing.T) {
	in := []byte("<pre><code>中文English</code></pre><p>中文English</p>")
	out := string(spaceCJK(in))
	if !strings.Contains(out, "<code>中文English</code>") {
		t.Errorf("代码块不应改: %s", out)
	}
	if !strings.Contains(out, "<p>中文 English</p>") {
		t.Errorf("正文应补空格: %s", out)
	}
}

func TestAnchorID(t *testing.T) {
	if got := anchorID("三、binding 校验 + var in:Gin 的真香点"); got != "三-binding-校验-var-in-gin-的真香点" {
		t.Errorf("anchorID = %q", got)
	}
	if anchorID("!!!") != "h" {
		t.Error("空标题应回退 h")
	}
}

func TestASCIIBanner(t *testing.T) {
	b := ASCIIBanner("Hi")
	lines := strings.Split(b, "\n")
	if len(lines) != 5 {
		t.Fatalf("应 5 行, got %d", len(lines))
	}
	for _, l := range lines {
		if len([]rune(l)) != 12 {
			t.Errorf("行宽应一致(12): %q", l)
		}
	}
}

func TestParseLegacyPost(t *testing.T) {
	raw := "title: 测试文章\r\ncreated: 2026-11-27 23:52\r\n\r\n# 正文\r\n\r\n内容"
	title, created, body := parseLegacyPost(raw)
	if title != "测试文章" || created.Format("2006-01-02") != "2026-11-27" || !strings.HasPrefix(body, "# 正文\n") {
		t.Errorf("解析不对: %q %v %q", title, created, body)
	}
	if _, _, body := parseLegacyPost("# 只有标题\n正文"); !strings.Contains(body, "正文") {
		t.Error("无 header 时应返回原文")
	}
}

func TestSaneNext(t *testing.T) {
	if saneNext("/blog/x") != "/blog/x" || saneNext("//evil.com") != "/" || saneNext("https://evil.com") != "/" {
		t.Error("next 校验失效（开放重定向风险）")
	}
}

func TestIdenticon(t *testing.T) {
	a, b := identiconSVG("a@x.com", 96), identiconSVG("b@x.com", 96)
	if a == b {
		t.Error("不同邮箱应生成不同头像")
	}
	if !strings.HasPrefix(a, "<svg") || !strings.Contains(a, "rect") {
		t.Error("头像 SVG 格式不对")
	}
}

func TestAuthHelpers(t *testing.T) {
	if !validEmail("you@example.com") || validEmail("not-an-email") {
		t.Error("邮箱校验不对")
	}
	if normalizeEmail("  You@Example.com ") != "you@example.com" {
		t.Error("邮箱归一化不对")
	}
	if len(genCode()) != 6 || strings.Trim(genCode(), "0123456789") != "" {
		t.Error("验证码应为 6 位数字")
	}
	if subtleEqual(hmacHex("s", "data"), hmacHex("s", "data")) == false || subtleEqual("abc", "abd") {
		t.Error("HMAC 比较不对")
	}
	if len(randomHex(32)) != 64 {
		t.Error("randomHex(32) 应输出 64 个十六进制字符")
	}
}

func TestRateLimiter(t *testing.T) {
	r := NewRateLimiter()
	for i := 0; i < 3; i++ {
		if !r.Allow("k", 3, time.Minute) {
			t.Fatalf("第 %d 次应允许", i+1)
		}
	}
	if r.Allow("k", 3, time.Minute) {
		t.Error("第 4 次应被限")
	}
	r.Reset("k")
	if !r.Allow("k", 3, time.Minute) {
		t.Error("Reset 后应恢复")
	}
}
