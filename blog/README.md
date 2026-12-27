# v3 · 可以上线的个人博客

> 一个 Go 二进制，零外部服务，暖色调 + ASCII + 动效。2 核 2G 跑得飞起（实测 3 ms/页、60 MB 内存）。

```
myblog/
├── v1/      旧版：零依赖教学版（net/http + md 文件）
├── v2/      你自己手写的重构版（学习用，继续写）
└── v3/      ← 这个：AI 直接做好的「能上线」版（独立 go.mod，和 v1/v2 互不影响）
```

## 技术栈（全 Go，无 Node）

| 层 | 选型 | 为什么 |
|---|---|---|
| HTTP | 标准库 `net/http`（Go 1.22+ 路由） | 零框架开销，够用 |
| 渲染 | `html/template`，`go:embed` 把模板/CSS/JS 全打进二进制 | 部署就一个文件 |
| 数据库 | SQLite（`modernc.org/sqlite`，纯 Go）+ WAL | 单文件、免运维、读写微秒级 |
| 全文搜索 | SQLite FTS5（中文按字预切分） | 不用 Elasticsearch，`并发` 也能搜到 |
| Markdown | goldmark + chroma 代码高亮 | 写入时渲染一次存 HTML，读取零开销 |
| 登录 | 邮箱 6 位验证码（HMAC 存储、10 分钟过期、限流） | 无密码，无第三方 |
| 邮件 | go-mail（支持 465/587） | 开发模式不发信，验证码直接显示 |
| 前端 | 原生 CSS + ~300 行 JS，无打包 | View Transitions、滚动显现、余烬粒子、⌘K 搜索 |

## 功能

- 首页 / 博客列表（标签、分页、搜索）/ 文章页（目录、阅读进度、上一篇下一篇、相关文章、表情反应、评论回复）
- 项目页 / 留言墙 / RSS / Sitemap / robots / 深色暖色主题 / ⌘K 命令面板
- 后台：Markdown 编辑器（实时预览、粘贴图片上传、自动草稿）、项目管理、评论审核、数据总览
- 安全：XSS（Markdown 禁原始 HTML）、CSRF、SameSite Cookie、Origin 校验、限流、CSP、SQL 全参数化
- 测试：19 个自动化测试（纯函数 + SQLite 集成 + httptest 端到端），`go test ./...` 全绿

## 本地开发

```bash
cd myblog/v3
go run . -config config.yaml            # http://localhost:8080
go run . -config config.yaml import ../v1/posts -tag Go   # 导入旧文章（幂等）
go test ./... ; go vet ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o blog .   # 服务器二进制
```

**文档**：
- `INDEX.md` — **文件索引 / 路由表 / 数据表 / 配置项 / 流程导读 / 常见改动配方**
- `DEPLOY.md` — 上线人工待办清单（服务器、域名备案、SMTP、密钥）与运维
- `config.example.yaml` — 配置模板（含每个字段的说明）

## 目录

```
main.go              启动、子命令（import / gen-secret）、优雅退出
config.go            YAML 配置 + 环境变量覆盖
server.go            路由、模板引擎、阅读数攒批落库
middleware.go        recover / 日志 / 安全头 / gzip / 会话 / CSRF / 守卫
store.go             所有 SQL（文章、标签、评论、反应、项目、用户、会话）
auth.go              验证码登录、设置页、头像
handlers_public.go   前台所有页面 + RSS/sitemap
handlers_admin.go    后台所有页面 + 预览/上传
markdown.go          goldmark 配置、目录、摘要、字数、中英混排加空格
mailer.go            SMTP、登录邮件模板、通知
ratelimit.go         滑动窗口限流
ascii.go             5x5 点阵字体 → ASCII 横幅
identicon.go         邮箱哈希 → 像素头像 SVG
web/templates        页面模板（_ 开头是部件，admin/ 是后台）
web/static           style.css / app.js / admin.js / boot.js
migrations/          SQL 迁移（启动自动跑，幂等）
deploy/              systemd unit
Dockerfile · docker-compose.yml · Caddyfile
```
