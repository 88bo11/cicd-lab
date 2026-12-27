package main

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode"

	"crypto/sha256"
	"encoding/json"
	_ "github.com/go-sql-driver/mysql" // 纯 Go MySQL/MariaDB 驱动
	"github.com/redis/go-redis/v9"
)

// ErrNotFound 统一的「没找到」
var ErrNotFound = errors.New("not found")

// Store 是唯一的数据访问入口。所有 SQL 集中在这里，handler 不碰 SQL。
type Store struct {
	db      *sql.DB
	rdb     *redis.Client
	cacheNS string // 缓存命名空间（按数据库名隔离，测试与运行互不污染）
}

//go:embed migrations/*.sql
var migrationsFS embed.FS

func OpenDB(dsn string) (*Store, error) {
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(15)
	db.SetMaxIdleConns(5)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("连接 MySQL 失败: %w", err)
	}
	// 用数据库名作为缓存命名空间
	ns := "blog"
	if idx := strings.LastIndex(dsn, "/"); idx >= 0 {
		rest := dsn[idx+1:]
		if q := strings.Index(rest, "?"); q >= 0 {
			rest = rest[:q]
		}
		if rest != "" {
			ns = rest
		}
	}
	s := &Store{db: db, cacheNS: ns}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	// Redis 缓存客户端：连不上则降级直查 MySQL，不影响博客可用性
	addr := os.Getenv("BLOG_REDIS_ADDR")
	if addr == "" {
		addr = "192.168.229.11:6379"
	}
	rdb := redis.NewClient(&redis.Options{Addr: addr, DB: 5})
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	err = rdb.Ping(ctx).Err()
	cancel()
	if err != nil {
		slog.Warn("Redis 不可用，文章列表缓存降级直查 MySQL", "err", err)
		_ = rdb.Close()
	} else {
		s.rdb = rdb
	}
	return s, nil
}

func (s *Store) Close() error {
	if s.rdb != nil {
		_ = s.rdb.Close()
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	if _, err := s.db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (version VARCHAR(64) PRIMARY KEY, applied_at VARCHAR(32) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4`); err != nil {
		return fmt.Errorf("建迁移表: %w", err)
	}
	entries, err := migrationsFS.ReadDir("migrations")
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		var exists int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, e.Name()).Scan(&exists); err != nil {
			return err
		}
		if exists > 0 {
			continue
		}
		raw, err := migrationsFS.ReadFile("migrations/" + e.Name())
		if err != nil {
			return err
		}
		for _, stmt := range strings.Split(string(raw), ";") {
			// 去掉每行 -- 注释，过滤空语句
			var lines []string
			for _, line := range strings.Split(stmt, "\n") {
				if i := strings.Index(line, "--"); i >= 0 {
					line = line[:i]
				}
				if strings.TrimSpace(line) != "" {
					lines = append(lines, line)
				}
			}
			clean := strings.TrimSpace(strings.Join(lines, " "))
			if clean == "" {
				continue
			}
			if _, err := s.db.Exec(clean); err != nil {
				return fmt.Errorf("执行迁移 %s: %w (SQL: %s)", e.Name(), err, clean[:min(80, len(clean))])
			}
		}
		if _, err := s.db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, e.Name(), nowISO()); err != nil {
			return err
		}
		slog.Info("已应用迁移", "file", e.Name())
	}
	return nil
}

// ---------- 时间/小工具 ----------

func nowISO() string         { return time.Now().UTC().Format(time.RFC3339) }
func iso(t time.Time) string { return t.UTC().Format(time.RFC3339) }
func parseISO(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}
	}
	return t
}
func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ---------- 模型 ----------

type User struct {
	ID        int64
	Email     string
	Name      string
	Role      string // reader | owner
	CreatedAt time.Time
}

type Tag struct {
	ID    int64
	Name  string
	Slug  string
	Count int
}

type Post struct {
	ID             int64
	Slug           string
	Title          string
	Summary        string
	Cover          string
	Content        string
	ContentHTML    string
	TOC            string // JSON
	Status         string // draft | published
	Pinned         bool
	Views          int
	ReadingMinutes int
	PublishedAt    time.Time
	CreatedAt      time.Time
	UpdatedAt      time.Time
	Tags           []Tag
}

type Project struct {
	ID          int64
	Name        string
	Description string
	URL         string
	Tech        string
	Year        string
	Featured    bool
	Sort        int
}

type ReactionCount struct {
	Emoji string `json:"emoji"`
	Count int    `json:"count"`
}

type Comment struct {
	ID        int64
	PostID    int64 // 0 = 留言墙
	ParentID  int64 // 0 = 一级
	User      *User
	Content   string
	Status    string
	CreatedAt time.Time
}

// ---------- 文章 ----------

const postCols = `p.id, p.slug, p.title, p.summary, p.cover, p.content, p.content_html, p.toc, p.status, p.pinned, p.views, p.reading_minutes, p.published_at, p.created_at, p.updated_at,
 (SELECT GROUP_CONCAT(t.name, char(44)) FROM post_tags pt JOIN tags t ON t.id = pt.tag_id WHERE pt.post_id = p.id) AS tag_names`

type rowScanner interface{ Scan(...any) error }

func scanPost(sc rowScanner) (*Post, error) {
	var p Post
	var pub, created, updated, tagNames sql.NullString
	var pinned int
	if err := sc.Scan(&p.ID, &p.Slug, &p.Title, &p.Summary, &p.Cover, &p.Content, &p.ContentHTML, &p.TOC, &p.Status, &pinned, &p.Views, &p.ReadingMinutes, &pub, &created, &updated, &tagNames); err != nil {
		return nil, err
	}
	p.Pinned = pinned != 0
	p.PublishedAt, p.CreatedAt, p.UpdatedAt = parseISO(pub.String), parseISO(created.String), parseISO(updated.String)
	for _, n := range strings.Split(tagNames.String, ",") {
		if n = strings.TrimSpace(n); n != "" {
			p.Tags = append(p.Tags, Tag{Name: n, Slug: Slugify(n)})
		}
	}
	return &p, nil
}

// PostFilter 列表筛选条件
type PostFilter struct {
	Tag     string
	Query   string
	Page    int
	PerPage int
	Status  string // 空 = 只看已发布
}

type cachedListResult struct {
	Posts []*Post
	Total int
}

func (s *Store) cacheKey(f PostFilter) string {
	b, _ := json.Marshal(f)
	return fmt.Sprintf("%s:list:%s:%x", s.cacheNS, s.cacheVersion(), sha256.Sum256(b))
}

func (s *Store) cacheVersion() string {
	if s.rdb == nil {
		return "0"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	v, err := s.rdb.Get(ctx, s.cacheNS+":ver").Result()
	if err != nil {
		return "0"
	}
	return v
}

func (s *Store) bumpCacheVersion() {
	if s.rdb == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := s.rdb.Incr(ctx, s.cacheNS+":ver").Err(); err != nil {
		slog.Warn("Redis 缓存版本号递增失败", "err", err)
	}
}

func (s *Store) ListPosts(f PostFilter) (posts []*Post, total int, err error) {
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PerPage < 1 {
		f.PerPage = 8
	}
	if f.Status == "" {
		f.Status = "published"
	}
	key := s.cacheKey(f)
	if s.rdb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		val, cerr := s.rdb.Get(ctx, key).Result()
		cancel()
		if cerr == nil {
			var c cachedListResult
			if json.Unmarshal([]byte(val), &c) == nil {
				return c.Posts, c.Total, nil
			}
		}
	}

	where := []string{"p.status = ?"}
	args := []any{f.Status}
	join := ""
	order := "p.pinned DESC, p.published_at DESC, p.id DESC"
	if f.Tag != "" {
		join = " JOIN post_tags fpt ON fpt.post_id = p.id JOIN tags ft ON ft.id = fpt.tag_id"
		where = append(where, "ft.slug = ?")
		args = append(args, f.Tag)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		like := "%" + escapeLike(q) + "%"
		where = append(where, "(p.title LIKE ? ESCAPE '\\\\' OR p.content LIKE ? ESCAPE '\\\\')")
		args = append(args, like, like)
	}
	w := strings.Join(where, " AND ")
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM posts p`+join+` WHERE `+w, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	offset := (f.Page - 1) * f.PerPage
	rows, err := s.db.Query(`SELECT `+postCols+` FROM posts p`+join+` WHERE `+w+` ORDER BY `+order+` LIMIT ? OFFSET ?`, append(args, f.PerPage, offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPost(rows)
		if err != nil {
			return nil, 0, err
		}
		posts = append(posts, p)
	}
	if rows.Err() != nil {
		return nil, 0, rows.Err()
	}
	if s.rdb != nil {
		if b, merr := json.Marshal(cachedListResult{Posts: posts, Total: total}); merr == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
			_ = s.rdb.Set(ctx, key, b, 60*time.Second).Err()
			cancel()
		}
	}
	return posts, total, nil
}

func (s *Store) LatestPosts(n int) ([]*Post, error) {
	posts, _, err := s.ListPosts(PostFilter{Page: 1, PerPage: n})
	return posts, err
}

func (s *Store) GetPost(slug string) (*Post, error) {
	p, err := scanPost(s.db.QueryRow(`SELECT `+postCols+` FROM posts p WHERE p.slug = ?`, slug))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Store) GetPostByID(id int64) (*Post, error) {
	p, err := scanPost(s.db.QueryRow(`SELECT `+postCols+` FROM posts p WHERE p.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

// AllPosts 后台用：不分状态，按更新时间倒序。
func (s *Store) AllPosts(page, perPage int) (posts []*Post, total int, err error) {
	if page < 1 {
		page = 1
	}
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&total); err != nil {
		return
	}
	rows, err := s.db.Query(`SELECT `+postCols+` FROM posts p ORDER BY p.updated_at DESC LIMIT ? OFFSET ?`, perPage, (page-1)*perPage)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		p, e := scanPost(rows)
		if e != nil {
			return nil, 0, e
		}
		posts = append(posts, p)
	}
	return posts, total, rows.Err()
}

// PostInput 是写入文章的输入。
type PostInput struct {
	Slug        string
	Title       string
	Summary     string
	Cover       string
	Content     string
	ContentHTML string
	TOC         string
	Status      string
	Pinned      bool
	Minutes     int
	Tags        []string
}

func (s *Store) CreatePost(in PostInput) (int64, error) {
	now := nowISO()
	var pub any
	if in.Status == "published" {
		pub = now
	}
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO posts (slug, title, summary, cover, content, content_html, toc, status, pinned, reading_minutes, published_at, created_at, updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)`, in.Slug, in.Title, in.Summary, in.Cover, in.Content, in.ContentHTML, in.TOC, in.Status, boolInt(in.Pinned), in.Minutes, pub, now, now)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	if err := syncTags(ctx, tx, id, in.Tags); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	s.bumpCacheVersion()
	return id, nil
}

func (s *Store) UpdatePost(id int64, in PostInput) error {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var pub sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT published_at FROM posts WHERE id = ?`, id).Scan(&pub); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	}
	// 已发布过的保留原发布时间；草稿首次发布才打上时间戳
	if in.Status == "published" && !pub.Valid {
		pub = sql.NullString{String: nowISO(), Valid: true}
	}
	if in.Status != "published" {
		// 转回草稿时清空发布时间，列表查询靠 published_at 排序才不会乱
		pub = sql.NullString{}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE posts SET slug=?, title=?, summary=?, cover=?, content=?, content_html=?, toc=?, status=?, pinned=?, reading_minutes=?, published_at=?, updated_at=? WHERE id=?`,
		in.Slug, in.Title, in.Summary, in.Cover, in.Content, in.ContentHTML, in.TOC, in.Status, boolInt(in.Pinned), in.Minutes, pub, nowISO(), id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM post_tags WHERE post_id = ?`, id); err != nil {
		return err
	}
	if err := syncTags(ctx, tx, id, in.Tags); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bumpCacheVersion()
	return nil
}

func (s *Store) DeletePost(id int64) error {
	res, err := s.db.Exec(`DELETE FROM posts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.bumpCacheVersion()
	return nil
}

func syncTags(ctx context.Context, tx *sql.Tx, postID int64, tags []string) error {
	for _, raw := range tags {
		name := strings.TrimSpace(raw)
		if name == "" {
			continue
		}
		slug := Slugify(name)
		if slug == "" {
			slug = fmt.Sprintf("tag-%x", []byte(name))
		}
		if _, err := tx.ExecContext(ctx, `INSERT IGNORE INTO tags (name, slug) VALUES (?, ?)`, name, slug); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO post_tags (post_id, tag_id) SELECT ?, id FROM tags WHERE slug = ?`, postID, slug); err != nil {
			return err
		}
	}
	return nil
}

// FlushViews 把内存里攒的阅读数批量落库（一次写，不抖）。
func (s *Store) FlushViews(delta map[int64]int) error {
	if len(delta) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for id, n := range delta {
		if n <= 0 {
			continue
		}
		if _, err := tx.Exec(`UPDATE posts SET views = views + ? WHERE id = ?`, n, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ---------- 标签 ----------

func (s *Store) AllTags() ([]Tag, error) {
	rows, err := s.db.Query(`SELECT t.id, t.name, t.slug, COUNT(pt.post_id) AS n
		FROM tags t JOIN post_tags pt ON pt.tag_id = t.id JOIN posts p ON p.id = pt.post_id AND p.status='published'
		GROUP BY t.id ORDER BY n DESC, t.name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tags []Tag
	for rows.Next() {
		var t Tag
		if err := rows.Scan(&t.ID, &t.Name, &t.Slug, &t.Count); err != nil {
			return nil, err
		}
		tags = append(tags, t)
	}
	return tags, rows.Err()
}

// ---------- 反应（表情）----------

func (s *Store) ReactionsFor(postID int64) ([]ReactionCount, error) {
	rows, err := s.db.Query(`SELECT emoji, COUNT(*) FROM reactions WHERE post_id = ? GROUP BY emoji`, postID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReactionCount
	for rows.Next() {
		var r ReactionCount
		if err := rows.Scan(&r.Emoji, &r.Count); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) ReactionsBy(postID int64, voter string) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT emoji FROM reactions WHERE post_id = ? AND voter = ?`, postID, voter)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := map[string]bool{}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		m[e] = true
	}
	return m, rows.Err()
}

// ToggleReaction 返回切换后的状态：true = 已选中
func (s *Store) ToggleReaction(postID int64, emoji, voter string) (bool, error) {
	res, err := s.db.Exec(`DELETE FROM reactions WHERE post_id = ? AND emoji = ? AND voter = ?`, postID, emoji, voter)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		return false, nil
	}
	if _, err := s.db.Exec(`INSERT INTO reactions (post_id, emoji, voter, created_at) VALUES (?,?,?,?)`, postID, emoji, voter, nowISO()); err != nil {
		return false, err
	}
	return true, nil
}

// ---------- 评论 / 留言墙 ----------

const commentCols = `c.id, c.post_id, c.parent_id, c.content, c.status, c.created_at, u.id, u.email, u.name, u.role, u.created_at`

func scanComment(sc rowScanner) (*Comment, error) {
	var c Comment
	var postID, parentID sql.NullInt64
	var created, uCreated string
	u := &User{}
	if err := sc.Scan(&c.ID, &postID, &parentID, &c.Content, &c.Status, &created, &u.ID, &u.Email, &u.Name, &u.Role, &uCreated); err != nil {
		return nil, err
	}
	c.PostID, c.ParentID = postID.Int64, parentID.Int64
	c.CreatedAt = parseISO(created)
	u.CreatedAt = parseISO(uCreated)
	c.User = u
	return &c, nil
}

func (s *Store) Comments(postID int64, onlyVisible bool) ([]*Comment, error) {
	q := `SELECT ` + commentCols + ` FROM comments c JOIN users u ON u.id = c.user_id WHERE c.post_id = ?`
	if onlyVisible {
		q += ` AND c.status = 'visible'`
	}
	q += ` ORDER BY c.created_at ASC`
	return s.queryComments(q, postID)
}

func (s *Store) Guestbook(onlyVisible bool) ([]*Comment, error) {
	q := `SELECT ` + commentCols + ` FROM comments c JOIN users u ON u.id = c.user_id WHERE c.post_id IS NULL`
	if onlyVisible {
		q += ` AND c.status = 'visible'`
	}
	q += ` ORDER BY c.created_at DESC LIMIT 200`
	return s.queryComments(q)
}

func (s *Store) queryComments(q string, args ...any) ([]*Comment, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Comment
	for rows.Next() {
		c, err := scanComment(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) CreateComment(postID, parentID int64, userID int64, content string) (int64, error) {
	var pid, parent any
	if postID > 0 {
		pid = postID
	}
	if parentID > 0 {
		parent = parentID
	}
	res, err := s.db.Exec(`INSERT INTO comments (post_id, parent_id, user_id, content, status, created_at) VALUES (?,?,?,?, 'visible', ?)`, pid, parent, userID, content, nowISO())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

func (s *Store) CommentByID(id int64) (*Comment, error) {
	c, err := scanComment(s.db.QueryRow(`SELECT `+commentCols+` FROM comments c JOIN users u ON u.id = c.user_id WHERE c.id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// RecentComments 后台首页用：所有评论/留言按时间倒序。
func (s *Store) RecentComments(n int) ([]*Comment, error) {
	return s.queryComments(`SELECT `+commentCols+` FROM comments c JOIN users u ON u.id = c.user_id ORDER BY c.created_at DESC LIMIT ?`, n)
}

// AllComments 后台管理用：文章评论（含隐藏）。
func (s *Store) AllComments() ([]*Comment, error) {
	return s.queryComments(`SELECT ` + commentCols + ` FROM comments c JOIN users u ON u.id = c.user_id WHERE c.post_id IS NOT NULL ORDER BY c.created_at DESC LIMIT 300`)
}

func (s *Store) SetCommentStatus(id int64, status string) error {
	res, err := s.db.Exec(`UPDATE comments SET status = ? WHERE id = ?`, status, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteComment(id int64) error {
	_, err := s.db.Exec(`DELETE FROM comments WHERE id = ?`, id)
	return err
}

// ---------- 项目 ----------

func (s *Store) Projects() ([]Project, error) {
	rows, err := s.db.Query(`SELECT id, name, description, url, tech, year, featured, sort FROM projects ORDER BY featured DESC, sort ASC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		var feat int
		if err := rows.Scan(&p.ID, &p.Name, &p.Description, &p.URL, &p.Tech, &p.Year, &feat, &p.Sort); err != nil {
			return nil, err
		}
		p.Featured = feat != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

type ProjectInput struct {
	Name, Description, URL, Tech, Year string
	Featured                           bool
	Sort                               int
}

func (s *Store) SaveProject(id int64, in ProjectInput) error {
	if id == 0 {
		_, err := s.db.Exec(`INSERT INTO projects (name, description, url, tech, year, featured, sort) VALUES (?,?,?,?,?,?,?)`,
			in.Name, in.Description, in.URL, in.Tech, in.Year, boolInt(in.Featured), in.Sort)
		return err
	}
	res, err := s.db.Exec(`UPDATE projects SET name=?, description=?, url=?, tech=?, year=?, featured=?, sort=? WHERE id=?`,
		in.Name, in.Description, in.URL, in.Tech, in.Year, boolInt(in.Featured), in.Sort, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) DeleteProject(id int64) error {
	_, err := s.db.Exec(`DELETE FROM projects WHERE id = ?`, id)
	return err
}

// ---------- 统计 ----------

type Stats struct {
	Posts, Drafts, Tags, Comments, Users, Views, Words int
}

func (s *Store) Stats() (Stats, error) {
	var st Stats
	err := s.db.QueryRow(`SELECT
		(SELECT COUNT(*) FROM posts WHERE status='published'),
		(SELECT COUNT(*) FROM posts WHERE status='draft'),
		(SELECT COUNT(*) FROM tags),
		(SELECT COUNT(*) FROM comments),
		(SELECT COUNT(*) FROM users),
		(SELECT COALESCE(SUM(views),0) FROM posts),
		(SELECT COALESCE(SUM(LENGTH(content)),0) FROM posts WHERE status='published')`).Scan(&st.Posts, &st.Drafts, &st.Tags, &st.Comments, &st.Users, &st.Views, &st.Words)
	return st, err
}

// ---------- 用户 / 会话 / 验证码 ----------

func (s *Store) UserByEmail(email string) (*User, error) {
	return scanUser(s.db.QueryRow(`SELECT id, email, name, role, created_at FROM users WHERE email = ?`, email))
}

func scanUser(sc rowScanner) (*User, error) {
	u := &User{}
	var created string
	if err := sc.Scan(&u.ID, &u.Email, &u.Name, &u.Role, &created); err != nil {
		return nil, err
	}
	u.CreatedAt = parseISO(created)
	return u, nil
}

func (s *Store) UpsertUser(email, name, role string) (*User, error) {
	if _, err := s.db.Exec(`INSERT INTO users (email, name, role, created_at, last_seen_at) VALUES (?,?,?,?,?)
		ON DUPLICATE KEY UPDATE last_seen_at = VALUES(last_seen_at)`,
		email, name, role, nowISO(), nowISO()); err != nil {
		return nil, err
	}
	return s.UserByEmail(email)
}

func (s *Store) UpdateUserName(id int64, name string) error {
	_, err := s.db.Exec(`UPDATE users SET name = ? WHERE id = ?`, name, id)
	return err
}

func (s *Store) CreateSession(userID int64, id, csrf string, ttl time.Duration) error {
	now := time.Now().UTC()
	_, err := s.db.Exec(`INSERT INTO sessions (id, user_id, csrf, created_at, expires_at) VALUES (?,?,?,?,?)`,
		id, userID, csrf, iso(now), iso(now.Add(ttl)))
	return err
}

func (s *Store) Session(id string) (*Session, error) {
	var sess Session
	var uid int64
	var created, expires string
	err := s.db.QueryRow(`SELECT id, user_id, csrf, created_at, expires_at FROM sessions WHERE id = ?`, id).Scan(&sess.ID, &uid, &sess.CSRF, &created, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	exp := parseISO(expires)
	if !exp.After(time.Now()) {
		_, _ = s.db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
		return nil, ErrNotFound
	}
	sess.User, err = s.UserByID(uid)
	if err != nil {
		return nil, err
	}
	return &sess, nil
}

func (s *Store) UserByID(id int64) (*User, error) {
	u, err := scanUser(s.db.QueryRow(`SELECT id, email, name, role, created_at FROM users WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return u, err
}

func (s *Store) DeleteSession(id string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE id = ?`, id)
	return err
}

// CleanupSessions 顺手清理过期会话与验证码（后台定时跑）。
func (s *Store) CleanupSessions() {
	_, _ = s.db.Exec(`DELETE FROM sessions WHERE expires_at <= ?`, nowISO())
	_, _ = s.db.Exec(`DELETE FROM login_codes WHERE expires_at <= ?`, nowISO())
}

func (s *Store) CreateLoginCode(email, hash, ip string, ttl time.Duration) (int64, error) {
	res, err := s.db.Exec(`INSERT INTO login_codes (email, code_hash, ip, attempts, created_at, expires_at) VALUES (?,?,?,0,?,?)`,
		email, hash, ip, nowISO(), iso(time.Now().UTC().Add(ttl)))
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// LatestCode 取该邮箱最新一条未过期验证码。
func (s *Store) LatestCode(email string) (id int64, hash string, attempts int, err error) {
	err = s.db.QueryRow(`SELECT id, code_hash, attempts FROM login_codes WHERE email = ? AND expires_at > ? ORDER BY id DESC LIMIT 1`, email, nowISO()).Scan(&id, &hash, &attempts)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", 0, ErrNotFound
	}
	return
}

func (s *Store) IncCodeAttempts(id int64) error {
	_, err := s.db.Exec(`UPDATE login_codes SET attempts = attempts + 1 WHERE id = ?`, id)
	return err
}

func (s *Store) DeleteLoginCodes(email string) error {
	_, err := s.db.Exec(`DELETE FROM login_codes WHERE email = ?`, email)
	return err
}

// CodeSendCount 最近 window 内该邮箱发送次数（限流用）。
func (s *Store) CodeSendCount(email string, window time.Duration) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM login_codes WHERE email = ? AND created_at > ?`, email, iso(time.Now().UTC().Add(-window))).Scan(&n)
	return n, err
}

// ---------- 全文检索 ----------

// cjkTokenize 把每个 CJK 字符用空格隔开，其余保持原样。
func cjkTokenize(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 16)
	lastCJK := false
	for _, r := range s {
		c := isCJK(r)
		if c {
			b.WriteByte(' ')
			b.WriteRune(r)
			b.WriteByte(' ')
		} else if r == '"' || r == '\'' {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
		lastCJK = c
	}
	_ = lastCJK
	return b.String()
}

func isCJK(r rune) bool {
	switch {
	case r >= 0x3000 && r <= 0x303F, // CJK 标点
		r >= 0x3400 && r <= 0x4DBF,
		r >= 0x4E00 && r <= 0x9FFF,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0x3040 && r <= 0x30FF,
		r >= 0xAC00 && r <= 0xD7AF:
		return true
	}
	return false
}

// buildFTSQuery 把用户输入变成安全的 FTS5 MATCH 表达式。
// 每个词 → 一个带引号的短语（中文按字拆开后仍按相邻顺序，等于子串匹配）；词与词之间 AND。
func buildFTSQuery(q string) string {
	q = strings.TrimSpace(q)
	if len(q) > 200 {
		q = q[:200]
	}
	var parts []string
	for _, term := range strings.Fields(q) {
		var toks []string
		for _, t := range strings.Fields(cjkTokenize(term)) {
			t = strings.ReplaceAll(t, "\"", "")
			if t != "" {
				toks = append(toks, t)
			}
		}
		if len(toks) == 0 {
			continue
		}
		parts = append(parts, `"`+strings.Join(toks, " ")+`"`)
	}
	return strings.Join(parts, " AND ")
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	return strings.ReplaceAll(s, `_`, `\_`)
}

// Slugify：小写 ASCII，非字母数字变 -，去首尾 -。中文等非 ASCII 会被去掉（由调用方兜底）。
func SlugifyASCII(s string) string {
	var b strings.Builder
	lastDash := true
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			// 非 ASCII 字母（中文等）用 - 代替
			if r < 0x80 {
				b.WriteRune(r)
				lastDash = false
			} else if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// Slugify：标签用。ASCII 走 SlugifyASCII；纯中文标签直接用原名（浏览器会百分号编码，路由照样能匹配）。
func Slugify(s string) string {
	if id := SlugifyASCII(s); id != "" {
		return id
	}
	return strings.TrimSpace(s)
}

// ---------- 站长活动（首页热力格）----------

// LogActivity 记一条站长活动（login / post_new / post_edit / post_delete）。
// 出错只记日志，绝不影响登录和保存文章的主流程。
func (s *Store) LogActivity(kind string) {
	day := time.Now().Format("2006-01-02")
	if _, err := s.db.Exec(`INSERT INTO activity (day, kind, created_at) VALUES (?, ?, ?)`, day, kind, nowISO()); err != nil {
		slog.Error("记录活动失败", "kind", kind, "err", err)
	}
}

// DayCount 是热力格里一天的活动次数。
type DayCount struct {
	Date  string `json:"date"`
	Count int    `json:"n"`
}

// ActivityLast 返回最近 days 天（含今天）每天的活动总数，按日期升序，并带今天的日期。
func (s *Store) ActivityLast(days int) ([]DayCount, string) {
	today := time.Now()
	start := today.AddDate(0, 0, -(days - 1))
	counts := map[string]int{}
	rows, err := s.db.Query(`SELECT day, COUNT(*) FROM activity WHERE day >= ? GROUP BY day`, start.Format("2006-01-02"))
	if err != nil {
		slog.Error("查活动失败", "err", err)
	}
	for rows != nil && rows.Next() {
		var day string
		var n int
		if err := rows.Scan(&day, &n); err == nil {
			counts[day] = n
		}
	}
	if rows != nil {
		rows.Close()
	}
	out := make([]DayCount, 0, days)
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		out = append(out, DayCount{Date: d, Count: counts[d]})
	}
	return out, today.Format("2006-01-02")
}
