package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ImportPosts 把旧博客（v1）的 md 文件导入数据库。幂等：同 slug 跳过。
// 文件格式：可选的头部 `title: xxx` / `created: 2026-11-26 16:49`，空行后是正文。
func ImportPosts(cfg *Config, st *Store, dir, tag string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	imported, skipped := 0, 0
	for _, name := range names {
		slug := SlugifyASCII(strings.TrimSuffix(name, ".md"))
		if slug == "" {
			slug = fmt.Sprintf("post-%s", time.Now().Format("20060102-150405"))
		}
		if _, err := st.GetPost(slug); err == nil {
			skipped++
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		title, created, body := parseLegacyPost(string(raw))
		in := PostInput{Slug: slug, Title: title, Content: body, Status: "published"}
		if tag != "" {
			in.Tags = []string{tag}
		}
		rd := RenderMarkdown(body)
		in.ContentHTML, in.TOC, in.Minutes = string(rd.HTML), marshalTOC(rd.TOC), rd.Minutes
		if in.Summary == "" {
			in.Summary = rd.Summary
		}
		id, err := st.CreatePost(in)
		if err != nil {
			return fmt.Errorf("导入 %s: %w", name, err)
		}
		if !created.IsZero() {
			_, _ = st.db.Exec(`UPDATE posts SET published_at = ? WHERE id = ?`, iso(created), id)
		}
		imported++
		fmt.Printf("  ✓ %-40s %s\n", name, title)
	}
	fmt.Printf("导入完成：新增 %d 篇，跳过 %d 篇（已存在）\n", imported, skipped)
	return nil
}

// parseLegacyPost 解析 v1 格式：头部 key: value 行 + 空行 + 正文
func parseLegacyPost(raw string) (title string, created time.Time, body string) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	head, rest, found := strings.Cut(raw, "\n\n")
	if found {
		for _, line := range strings.Split(head, "\n") {
			k, v, ok := strings.Cut(line, ":")
			if !ok {
				continue
			}
			switch strings.ToLower(strings.TrimSpace(k)) {
			case "title":
				title = strings.TrimSpace(v)
			case "created":
				for _, layout := range []string{"2006-01-02 15:04", "2006-01-02 15:04:05", "2006-01-02"} {
					if t, err := time.ParseInLocation(layout, strings.TrimSpace(v), time.Local); err == nil {
						created = t
						break
					}
				}
			}
		}
		if title != "" {
			return title, created, strings.TrimSpace(rest)
		}
	}
	// 没有 header：取第一个 # 当标题
	for _, line := range strings.Split(raw, "\n") {
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(line[2:]), created, raw
		}
	}
	return "无标题", created, raw
}

// genSecret 子命令：打印一把随机密钥
func genSecret() {
	fmt.Println(randomHex(32))
}
