package main

import (
	"bytes"
	"fmt"
	"html/template"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

type TOCItem struct {
	ID    string
	Title string
	Level int
}

// Rendered 是一篇 Markdown 渲染后的全部产物。
type Rendered struct {
	HTML    template.HTML
	TOC     []TOCItem
	Summary string // 纯文本摘要
	Words   int    // 字数（中文按字、英文按词）
	Minutes int    // 阅读分钟
}

var md = newMarkdown()

// externalLinks 给站外链接加 target=_blank rel=nofollow（SEO + 安全）。
type externalLinks struct{}

func (e *externalLinks) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if l, ok := n.(*ast.Link); ok && entering {
			dest := string(l.Destination)
			if strings.HasPrefix(dest, "http://") || strings.HasPrefix(dest, "https://") {
				l.SetAttributeString("target", []byte("_blank"))
				l.SetAttributeString("rel", []byte("noopener noreferrer nofollow"))
			}
		}
		return ast.WalkContinue, nil
	})
}

var ctxIDs = parser.NewContextKey()

type headingIDs struct{}

func (h *headingIDs) Transform(doc *ast.Document, reader text.Reader, pc parser.Context) {
	seen := pc.ComputeIfAbsent(ctxIDs, func() any { return map[string]int{} }).(map[string]int)
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		h, ok := n.(*ast.Heading)
		if !ok || !entering {
			return ast.WalkContinue, nil
		}
		if _, has := h.AttributeString("id"); has {
			return ast.WalkContinue, nil
		}
		id := anchorID(string(h.Text(reader.Source())))
		if n := seen[id]; n > 0 {
			seen[id] = n + 1
			id = fmt.Sprintf("%s-%d", id, n)
		}
		seen[id] = 1
		h.SetAttributeString("id", []byte(id))
		return ast.WalkContinue, nil
	})
}

// anchorID：小写，保留汉字/字母/数字，其它一律变 -，去首尾和连续 -
func anchorID(s string) string {
	var b strings.Builder
	dash := true
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			dash = false
		default:
			if !dash {
				b.WriteByte('-')
				dash = true
			}
		}
	}
	id := strings.Trim(b.String(), "-")
	if id == "" {
		return "h"
	}
	return id
}

func newMarkdown() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(
			extension.Table,
			extension.Strikethrough,
			extension.TaskList,
			extension.Linkify,
			highlighting.NewHighlighting(
				highlighting.WithFormatOptions(chromahtml.WithClasses(true)),
				highlighting.WithGuessLanguage(false),
			),
		),
		// 不开 html.WithUnsafe：Markdown 里的原始 HTML 一律转义，XSS 从根上杜绝
		// 标题 id 自己生成：goldmark 默认会把中文全删掉只剩 "heading-1"，我们的保留汉字
		goldmark.WithParserOptions(parser.WithASTTransformers(
			util.Prioritized(&headingIDs{}, 100),
			util.Prioritized(&externalLinks{}, 999),
		)),
	)
}

// RenderMarkdown 渲染正文。写入时调用一次，结果存库；读取零开销。
func RenderMarkdown(src string) Rendered {
	srcb := []byte(src)
	ctx := parser.NewContext()
	doc := md.Parser().Parse(text.NewReader(srcb), parser.WithContext(ctx))
	var out bytes.Buffer
	if err := md.Renderer().Render(&out, srcb, doc); err != nil {
		return Rendered{HTML: template.HTML("<!-- render error -->"), Minutes: 1}
	}

	r := Rendered{HTML: template.HTML(spaceCJK(out.Bytes()))}
	r.TOC = tocFrom(doc, srcb)
	r.Summary = plainExcerpt(doc, srcb, 160)
	r.Words = countWords(src)
	r.Minutes = readingMinutes(r.Words)
	if r.Minutes < 1 {
		r.Minutes = 1
	}
	return r
}

func tocFrom(doc ast.Node, src []byte) []TOCItem {
	var items []TOCItem
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if h, ok := n.(*ast.Heading); ok && entering && h.Level >= 2 && h.Level <= 3 {
			id, _ := n.AttributeString("id")
			if b, ok := id.([]byte); ok {
				items = append(items, TOCItem{ID: string(b), Title: string(h.Text(src)), Level: h.Level})
			}
		}
		return ast.WalkContinue, nil
	})
	return items
}

// plainExcerpt 取正文前面一段纯文本做摘要（跳过标题）。
func plainExcerpt(doc ast.Node, src []byte, max int) string {
	var b strings.Builder
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if b.Len() >= max*3 {
			return ast.WalkStop, nil
		}
		switch n.(type) {
		case *ast.Heading, *ast.CodeBlock, *ast.FencedCodeBlock, *ast.HTMLBlock:
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			if entering {
				b.Write(n.(*ast.Text).Segment.Value(src))
				b.WriteByte(' ')
			}
		}
		return ast.WalkContinue, nil
	})
	s := strings.Join(strings.Fields(b.String()), " ")
	runes := []rune(s)
	if len(runes) > max {
		runes = runes[:max]
		s = string(runes) + "…"
	}
	return s
}

var cjkRe = regexp.MustCompile(`[\x{3040}-\x{30ff}\x{3400}-\x{4dbf}\x{4e00}-\x{9fff}\x{ac00}-\x{d7af}]`)

// countWords：中文按字数，英文按词数。
func countWords(src string) int {
	words := len(cjkRe.FindAllString(src, -1))
	latin := cjkRe.ReplaceAllString(src, " ")
	for _, w := range strings.Fields(latin) {
		if strings.HasPrefix(w, "#") || strings.HasPrefix(w, "```") || strings.HasPrefix(w, "|") || strings.HasPrefix(w, "http") {
			continue
		}
		words++
	}
	return words
}

func readingMinutes(words int) int {
	return (words + 299) / 300 // 中文约 300 字/分钟
}

// spaceCJK 在中文与英文/数字之间补一个空格（排版细节）。
// 只处理文本节点：跳过 <pre>/<code> 内部与所有标签内部。
func spaceCJK(src []byte) []byte {
	out := make([]byte, 0, len(src)+64)
	inPre := 0
	i := 0
	for i < len(src) {
		c := src[i]
		if c == '<' {
			end := bytes.IndexByte(src[i:], '>')
			if end < 0 {
				out = append(out, src[i:]...)
				break
			}
			tag := src[i : i+end+1]
			lower := bytes.ToLower(tag)
			if bytes.HasPrefix(lower, []byte("<pre")) || bytes.HasPrefix(lower, []byte("<code")) {
				inPre++
			} else if bytes.HasPrefix(lower, []byte("</pre")) || bytes.HasPrefix(lower, []byte("</code")) {
				if inPre > 0 {
					inPre--
				}
			}
			out = append(out, tag...)
			i += end + 1
			continue
		}
		if inPre > 0 {
			out = append(out, c)
			i++
			continue
		}
		r, size := utf8.DecodeRune(src[i:])
		if r != utf8.RuneError || size > 1 {
			// 判断是否需要补空格：当前是 CJK 且前一个是 ASCII 字母数字，或当前是 ASCII 字母数字且前一个是 CJK
			if len(out) > 0 {
				prev, _ := utf8.DecodeLastRune(out)
				if needSpace(prev, r) {
					out = append(out, ' ')
				}
			}
			out = append(out, src[i:i+size]...)
			i += size
			continue
		}
		out = append(out, c)
		i++
	}
	return out
}

func needSpace(prev, cur rune) bool {
	cjk := func(r rune) bool { return unicode.Is(unicode.Han, r) || (r >= 0x3040 && r <= 0x30FF) }
	ascii := func(r rune) bool { return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') }
	return (cjk(prev) && ascii(cur)) || (ascii(prev) && cjk(cur))
}
