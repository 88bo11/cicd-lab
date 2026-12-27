// 博客 v3：单二进制、零外部依赖的个人博客。
//
// 用法：
//
//	blog -config config.yaml                 启动服务
//	blog -config config.yaml import <dir>   导入 md 文件（v1 posts/）
//	blog gen-secret                          生成 BLOG_SECRET
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"
	"time"
)

var version = "dev"

func main() {
	configPath := flag.String("config", "config.yaml", "配置文件路径")
	importTag := flag.String("tag", "", "import 时给所有文章打的标签（可选）")
	showVersion := flag.Bool("version", false, "打印版本")
	flag.Parse()

	if *showVersion {
		fmt.Println("blog", version, runtime.Version())
		return
	}
	args := flag.Args()
	if len(args) > 0 && args[0] == "gen-secret" {
		genSecret()
		return
	}

	cfgPath, err := filepath.Abs(*configPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置路径:", err)
		os.Exit(1)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置错误:", err)
		os.Exit(1)
	}
	cfg.DB.Path = ResolvePath(cfgPath, cfg.DB.Path)
	cfg.Server.UploadsDir = ResolvePath(cfgPath, cfg.Server.UploadsDir)

	// 日志：生产 JSON，开发文本
	if cfg.IsProd() {
		slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	} else {
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelDebug})))
	}

	// 密钥：开发态自动生成（重启后登录态失效，无所谓）；生产必须显式给
	if cfg.Auth.Secret == "" {
		if cfg.IsProd() {
			fmt.Fprintln(os.Stderr, "生产模式必须设置 BLOG_SECRET（运行 `blog gen-secret` 生成）")
			os.Exit(1)
		}
		cfg.Auth.Secret = randomHex(32)
		slog.Warn("未设置 BLOG_SECRET，本次运行使用临时密钥（重启后需重新登录）")
	}

	dsn := os.Getenv("BLOG_DB_DSN")
	if dsn == "" {
		dsn = cfg.DB.DSN
	}
	if dsn == "" {
		fmt.Fprintln(os.Stderr, "必须设置环境变量 BLOG_DB_DSN 或 database.dsn")
		os.Exit(1)
	}
	store, err := OpenDB(dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, "打开数据库:", err)
		os.Exit(1)
	}
	defer store.Close()

	// ---- 子命令：import ----
	if len(args) >= 2 && args[0] == "import" {
		if err := ImportPosts(cfg, store, args[1], *importTag); err != nil {
			fmt.Fprintln(os.Stderr, "导入失败:", err)
			os.Exit(1)
		}
		return
	}

	if err := seedIfEmpty(store); err != nil {
		slog.Warn("初始数据填充失败（忽略）", "err", err)
	}

	mailer, err := NewMailer(cfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, "邮件配置:", err)
		os.Exit(1)
	}
	if err := os.MkdirAll(cfg.Server.UploadsDir, 0o755); err != nil {
		fmt.Fprintln(os.Stderr, "上传目录:", err)
		os.Exit(1)
	}

	srv, err := NewServer(cfg, store, mailer, cfg.Server.UploadsDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "初始化:", err)
		os.Exit(1)
	}

	httpSrv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           healthWrapper(srv.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelError),
	}

	// 后台：每小时清过期会话/验证码
	stopClean := make(chan struct{})
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-t.C:
				store.CleanupSessions()
			case <-stopClean:
				return
			}
		}
	}()

	// 优雅退出：Ctrl+C / SIGTERM 时先把阅读数落库再关 HTTP
	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, os.Interrupt, syscall.SIGTERM)
		<-quit
		slog.Info("正在关闭…")
		close(stopClean)
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(ctx)
		srv.vc.Flush()
	}()

	slog.Info("博客已启动", "addr", "http://localhost"+cfg.Server.Addr, "prod", cfg.IsProd())
	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
	slog.Info("已退出")
}

// seedIfEmpty 第一次启动且库里空空如也时，放一篇欢迎文章和几个示例项目，避免空白站。
func seedIfEmpty(st *Store) error {
	n := 0
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM posts`).Scan(&n); err != nil || n > 0 {
		return err
	}
	rd := RenderMarkdown(welcomePost)
	_, err := st.CreatePost(PostInput{Slug: "hello-world", Title: "你好，世界：这个博客是怎么搭的", Content: welcomePost, Status: "published",
		ContentHTML: string(rd.HTML), TOC: marshalTOC(rd.TOC), Minutes: rd.Minutes, Summary: rd.Summary, Tags: []string{"Go", "随笔"}})
	if err != nil {
		return err
	}
	for i, p := range []ProjectInput{
		{Name: "这个博客", Description: "Go 单二进制 + SQLite + 纯 CSS 动效的个人博客，部署在 2 核 2G。", Tech: "Go · SQLite · 原生 JS", Year: "2026", Featured: true},
		{Name: "base-gin", Description: "Gin 学习项目，RESTful API 练手。", Tech: "Go · Gin · GORM", Year: "2026"},
		{Name: "poststats", Description: "并发文章统计器：goroutine + channel + context 的综合练习。", Tech: "Go", Year: "2026"},
	} {
		p.Sort = i
		if err := st.SaveProject(0, p); err != nil {
			return err
		}
	}
	slog.Info("已写入初始示例数据（欢迎文章 + 3 个示例项目，可在后台修改）")
	return nil
}

const welcomePost = `大家好，这是自动生成的第一篇文章。

## 这个站是怎么搭的

- **后端**：Go 标准库 ` + "`net/http`" + `，一个二进制跑起来，没有 Node、没有框架
- **存储**：SQLite（WAL 模式），备份就是拷一个文件
- **登录**：邮箱验证码，免密码
- **部署**：2 核 2G 足够，内存占用几十 MB

## 开始写吧

用站长邮箱登录后进入 [后台](/admin) 就能写文章、管项目、审评论。支持 GFM 表格、任务列表和代码高亮：

` + "```go" + `
func main() {
    fmt.Println("hello, warm internet")
}
` + "```" + `

> 把这篇删掉或改掉，换成你自己的开场白。
`

// healthWrapper 给 CI 流水线提供 /healthz 探针，并用 BLOG_FORCE_DOWN 模拟故障注入。
func healthWrapper(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("BLOG_FORCE_DOWN") == "1" {
			http.Error(w, "forced down by chaos drill", http.StatusServiceUnavailable)
			return
		}
		if r.URL.Path == "/healthz" {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			hn, _ := os.Hostname()
			fmt.Fprintf(w, "%s %s\n", version, hn)
			return
		}
		next.ServeHTTP(w, r)
	})
}
