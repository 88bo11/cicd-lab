package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
)

func cleanTables(st *Store) {
	tables := []string{"reactions", "comments", "post_tags", "tags", "posts", "sessions", "login_codes", "projects", "activity", "users"}
	_, _ = st.db.Exec("SET FOREIGN_KEY_CHECKS=0")
	for _, tb := range tables {
		if _, err := st.db.Exec("TRUNCATE TABLE " + tb); err != nil {
			panic("truncate " + tb + ": " + err.Error())
		}
	}
	_, _ = st.db.Exec("SET FOREIGN_KEY_CHECKS=1")
	st.bumpCacheVersion()
}

func testDSN(t *testing.T) string {
	t.Helper()
	dsn := os.Getenv("BLOG_TEST_DSN")
	if dsn == "" {
		t.Skip("未设置 BLOG_TEST_DSN，跳过依赖 MySQL 测试库的用例")
	}
	return dsn
}

func testStore(t *testing.T) *Store {
	t.Helper()
	st, err := OpenDB(testDSN(t))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	cleanTables(st)
	t.Cleanup(func() { st.Close() })
	return st
}

func testPostInput(slug, title, content, status string, tags ...string) PostInput {
	rd := RenderMarkdown(content)
	return PostInput{
		Slug: slug, Title: title, Content: content, ContentHTML: string(rd.HTML), TOC: marshalTOC(rd.TOC),
		Summary: rd.Summary, Minutes: rd.Minutes, Status: status, Tags: tags,
	}
}

func TestStorePostsTagsAndSearch(t *testing.T) {
	st := testStore(t)
	in := testPostInput("go-concurrency", "Go 并发编程", "## 什么是并发\n\n并发不是并行，goroutine 很好用。", "published", "Go", "并发")
	id, err := st.CreatePost(in)
	if err != nil {
		t.Fatalf("CreatePost: %v", err)
	}
	if _, err := st.CreatePost(in); err == nil {
		t.Error("重复 slug 应报错")
	}

	p, err := st.GetPost("go-concurrency")
	if err != nil {
		t.Fatalf("GetPost: %v", err)
	}
	if p.ID != id || len(p.Tags) != 2 || p.Status != "published" || p.PublishedAt.IsZero() {
		t.Errorf("文章数据不对: %+v", p)
	}
	if !strings.Contains(p.TOC, "什么是并发") {
		t.Error("目录没存进库")
	}
	if !strings.Contains(p.ContentHTML, "<h2") {
		t.Error("渲染后的 HTML 没存进库")
	}

	posts, total, err := st.ListPosts(PostFilter{Page: 1, PerPage: 10})
	if err != nil || total != 1 || len(posts) != 1 {
		t.Errorf("列表不对: total=%d n=%d err=%v", total, len(posts), err)
	}
	posts, _, err = st.ListPosts(PostFilter{Tag: "并发"})
	if err != nil || len(posts) != 1 {
		t.Errorf("标签筛选不对: %d err=%v", len(posts), err)
	}
	posts, _, err = st.ListPosts(PostFilter{Query: "并发"})
	if err != nil || len(posts) != 1 {
		t.Errorf("中文子串搜索不对: %d err=%v", len(posts), err)
	}

	// 改草稿：前台列表应看不到，后台 AllPosts 能看到
	in.Status = "draft"
	if err := st.UpdatePost(id, in); err != nil {
		t.Fatalf("UpdatePost: %v", err)
	}
	_, total, _ = st.ListPosts(PostFilter{})
	if total != 0 {
		t.Error("草稿不应出现在前台")
	}
	_, total, _ = st.AllPosts(1, 10)
	if total != 1 {
		t.Error("后台应能看到草稿")
	}

	// 从草稿再次发布：保留第一次的 published_at
	firstPub := p.PublishedAt
	in.Status = "published"
	if err := st.UpdatePost(id, in); err != nil {
		t.Fatal(err)
	}
	p2, _ := st.GetPostByID(id)
	if !p2.PublishedAt.Equal(firstPub) {
		t.Errorf("发布时间不该变: %v -> %v", firstPub, p2.PublishedAt)
	}

	if err := st.DeletePost(id); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetPost("go-concurrency"); !errors.Is(err, ErrNotFound) {
		t.Errorf("删除后应 ErrNotFound, got %v", err)
	}
}

func TestStoreCommentsGuestbookProjects(t *testing.T) {
	st := testStore(t)
	u, err := st.UpsertUser("a@b.com", "A", "reader")
	if err != nil || u.Email != "a@b.com" {
		t.Fatalf("UpsertUser: %+v %v", u, err)
	}
	postID, _ := st.CreatePost(testPostInput("p1", "P1", "正文", "published"))
	cid, err := st.CreateComment(postID, 0, u.ID, "第一条评论")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateComment(postID, cid, u.ID, "回复"); err != nil {
		t.Fatal(err)
	}
	list, _ := st.Comments(postID, true)
	if len(list) != 2 {
		t.Errorf("应有 2 条评论, got %d", len(list))
	}
	if err := st.SetCommentStatus(cid, "hidden"); err != nil {
		t.Fatal(err)
	}
	list, _ = st.Comments(postID, true)
	if len(list) != 1 {
		t.Errorf("隐藏后应剩 1 条, got %d", len(list))
	}
	gid, _ := st.CreateComment(0, 0, u.ID, "留言一句")
	msgs, _ := st.Guestbook(true)
	if len(msgs) != 1 || msgs[0].ID != gid || msgs[0].User.Name != "A" {
		t.Errorf("留言墙不对: %+v", msgs)
	}
	if err := st.DeleteComment(gid); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < 2; i++ {
		if err := st.SaveProject(0, ProjectInput{Name: "P", Sort: i}); err != nil {
			t.Fatal(err)
		}
	}
	projects, _ := st.Projects()
	if len(projects) != 2 {
		t.Errorf("项目数不对: %d", len(projects))
	}
	if err := st.DeleteProject(projects[0].ID); err != nil {
		t.Fatal(err)
	}
}

func TestStoreSessionsCodesAndViews(t *testing.T) {
	st := testStore(t)
	u, _ := st.UpsertUser("owner@x.com", "Owner", "owner")
	if err := st.CreateSession(u.ID, "sid-1", "csrf-1", 3600000000000); err != nil {
		t.Fatal(err)
	}
	sess, err := st.Session("sid-1")
	if err != nil || sess.User.ID != u.ID || sess.CSRF != "csrf-1" {
		t.Errorf("Session 不对: %+v %v", sess, err)
	}
	st.DeleteSession("sid-1")
	if _, err := st.Session("sid-1"); !errors.Is(err, ErrNotFound) {
		t.Errorf("删除会话后应 ErrNotFound, got %v", err)
	}

	hash := hmacHex("secret", "owner@x.com|123456")
	if _, err := st.CreateLoginCode("owner@x.com", hash, "127.0.0.1", 60000000000); err != nil {
		t.Fatal(err)
	}
	id, gotHash, attempts, err := st.LatestCode("owner@x.com")
	if err != nil || gotHash != hash || attempts != 0 {
		t.Errorf("LatestCode 不对: %d %s %d %v", id, gotHash, attempts, err)
	}
	st.IncCodeAttempts(id)
	_, _, attempts, _ = st.LatestCode("owner@x.com")
	if attempts != 1 {
		t.Errorf("attempts 应自增, got %d", attempts)
	}
	n, _ := st.CodeSendCount("owner@x.com", 3600000000000)
	if n != 1 {
		t.Errorf("发送计数不对: %d", n)
	}
	st.DeleteLoginCodes("owner@x.com")
	if _, _, _, err := st.LatestCode("owner@x.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("验证码应被清除, got %v", err)
	}

	pid, _ := st.CreatePost(testPostInput("v1", "V1", "正文", "published"))
	st.FlushViews(map[int64]int{pid: 7})
	p, _ := st.GetPostByID(pid)
	if p.Views != 7 {
		t.Errorf("阅读数落库不对: %d", p.Views)
	}
}

func TestMigrationsIdempotent(t *testing.T) {
	st := testStore(t)
	// 再跑一遍迁移不应报错（建表 IF NOT EXISTS + schema_migrations 去重）
	if err := st.migrate(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	var n int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations`).Scan(&n); err != nil || n < 1 {
		t.Errorf("迁移记录不对: %d %v", n, err)
	}
}

func TestRedisListCacheAndInvalidation(t *testing.T) {
	st := testStore(t)
	if st.rdb == nil {
		t.Fatal("预期 Redis 应可用")
	}
	in := testPostInput("cache-post-1", "缓存测试第一篇", "内容", "published")
	if _, err := st.CreatePost(in); err != nil {
		t.Fatal(err)
	}
	posts, total, err := st.ListPosts(PostFilter{})
	if err != nil || total != 1 || len(posts) != 1 {
		t.Fatalf("首次查询不符: total=%d err=%v", total, err)
	}
	keys, err := st.rdb.Keys(context.Background(), st.cacheNS+":list:*").Result()
	if err != nil || len(keys) == 0 {
		t.Fatalf("预期 Redis 中已生成缓存键: keys=%v err=%v", keys, err)
	}
	if _, total2, err := st.ListPosts(PostFilter{}); err != nil || total2 != 1 {
		t.Fatalf("缓存查询不符: total=%d err=%v", total2, err)
	}
	in2 := testPostInput("cache-post-2", "缓存测试第二篇", "内容", "published")
	if _, err := st.CreatePost(in2); err != nil {
		t.Fatal(err)
	}
	if _, total3, err := st.ListPosts(PostFilter{}); err != nil || total3 != 2 {
		t.Fatalf("缓存失效未生效，期望 total=2 实际 %d err=%v", total3, err)
	}
}
