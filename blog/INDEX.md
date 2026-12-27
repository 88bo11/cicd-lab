# v3 索引 & 说明文档

> 一页查清：**文件在哪、路由是什么、表里存什么、配置怎么填、流程怎么走、测试怎么跑**。
> 面向改代码时定位 / 上线时核对。产品概览看 `README.md`，人工待办看 `DEPLOY.md`。

---

## 1. 30 秒速查

```bash
cd D:/AI coding/GO 学习/myblog/v3

go run . -config config.yaml                       # 本地起站 → http://localhost:8080
go run . -config config.yaml import ../v1/posts -tag Go   # 导入旧文章（幂等）
go test ./...                                      # 19 个测试，当前全绿
go vet ./...                                       # 静态检查
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o blog .  # 服务器二进制
```

| 目录 | 一句话 |
|---|---|
| `v1/`（上一级） | 旧教学版：net/http + md 文件，已归档，端口 8888 |
| `v2/`（上一级） | 自己手写的重构学习区，端口 8896，**不在这里改** |
| `v3/` | 本目录：AI 直接做好的上线版，独立 `go.mod`，端口 8080 |

---

## 2. 文件索引

### Go 后端（14 个实现文件 + 3 个测试文件，实现约 3800 行）

| 文件 | 行数 | 职责 | 关键符号 |
|---|---:|---|---|
| `main.go` | 200 | 启动、子命令、种子数据、优雅退出 | `main`, `seedIfEmpty`, `ImportPosts` |
| `config.go` | 192 | YAML 配置 + 环境变量覆盖 + 路径锚定 | `Config`, `LoadConfig`, `ResolvePath` |
| `server.go` | 379 | 全部路由、模板预编译、阅读数攒批 | `Server.routes`, `LoadTemplates`, `viewCounter` |
| `middleware.go` | 309 | recover / 日志 / 安全头 / gzip / 会话 / CSRF / 守卫 / 上传静态 | `withSession`, `checkCSRF`, `requireOwner` |
| `store.go` | 910 | **所有 SQL** 集中处：文章/标签/评论/反应/项目/用户/会话/统计/FTS | `Store`, `PostFilter`, `scanPost`, `cjkTokenize` |
| `auth.go` | 227 | 邮箱验证码登录、登出、设置、头像 | `loginStart`, `loginVerify`, `startSession` |
| `handlers_public.go` | 502 | 首页/列表/详情/项目/留言/评论/反应/搜索/RSS/sitemap | `home`, `postPage`, `commentPost`, `apiSearch` |
| `handlers_admin.go` | 359 | 后台首页/文章 CRUD/预览/图片上传/项目/评论审核 | `postForm`, `adminPreview`, `adminUpload` |
| `markdown.go` | 260 | goldmark 渲染、目录、摘要、字数、中英加空格、中文标题 id | `RenderMarkdown`, `headingIDs`, `spaceCJK` |
| `mailer.go` | 167 | SMTP 发信、登录邮件模板、站长通知、随机数/HMAC | `Mailer`, `SendLoginCode`, `hmacHex` |
| `ratelimit.go` | 57 | 进程内滑动窗口限流 | `RateLimiter.Allow` |
| `ascii.go` | 95 | 5×5 点阵字库 → ASCII 横幅 | `ASCIIBanner`, `DefaultASCII` |
| `identicon.go` | 38 | 邮箱哈希 → 对称像素头像 SVG | `identiconSVG` |
| `import.go` | 102 | 导入 v1 的 md 文章（幂等） | `ImportPosts`, `parseLegacyPost` |
| `util_test.go` | 161 | 纯函数单测（slug/FTS/渲染/XSS/ASCII/限流…） | 11 tests |
| `store_test.go` | 209 | SQLite 集成测试（CRUD/搜索/评论/会话/迁移幂等） | 4 tests |
| `server_test.go` | 311 | httptest 端到端（页面/登录/后台/评论/CSRF/gzip/404） | 4 tests |

### 非 Go 资源

| 路径 | 职责 |
|---|---|
| `web/templates/layout.html` | 全站骨架（head/nav/footer/toast/⌘K 面板 + `{{block "content"}}`） |
| `web/templates/_nav.html` / `_footer.html` | 导航、页脚、文章卡片、分页器、区块标题、评论表单（部件） |
| `web/templates/{home,blog,post,projects,guestbook,login,verify,settings,error}.html` | 9 个前台页面 |
| `web/templates/admin/{home,posts,editor,projects,comments}.html` | 5 个后台页面 |
| `web/static/style.css` | 531 行：暖色令牌、深浅主题、卡片/终端/代码块、动效、响应式 |
| `web/static/app.js` | 238 行：主题切换、乱码 hover、滚动显现、余烬粒子、进度条/目录、复制代码、反应、⌘K |
| `web/static/admin.js` | 129 行：编辑器工具栏、实时预览、草稿自动保存、粘贴上传 |
| `web/static/boot.js` | 首屏前恢复主题，防闪烁 |
| `migrations/001_init.sql` | 11 张表（含 FTS5 虚表）；启动自动按 `schema_migrations` 去重执行 |
| `Dockerfile` / `docker-compose.yml` / `Caddyfile` | 容器化 + 自动 HTTPS |
| `deploy/blog.service` | systemd 单元（限内存 300MiB、只读系统目录） |
| `config.example.yaml` → `config.yaml` | 配置模板 → 你的配置（后者 gitignore） |
| `INDEX.md` / `README.md` / `DEPLOY.md` | 本文件 / 产品概览 / 上线人工清单 |

---

## 3. 路由索引

权限：`公开` / `登录` / `站长`（`requireOwner`）。写请求另有 Origin + CSRF 校验。

| 方法 | 路径 | 作用 | 权限 | handler |
|---|---|---|---|---|
| GET | `/` | 首页：ASCII hero、统计、最新文章、项目、标签 | 公开 | `home` |
| GET | `/blog` | 列表（支持 `?q=` `?tag=` `?page=`） | 公开 | `blogList` |
| GET | `/blog/{slug}` | 文章详情 + 评论 | 公开 | `postPage` |
| POST | `/blog/{slug}/comments` | 发评论 / 回复（`parent`） | 登录 | `commentPost` |
| GET | `/tag/{slug}` | 标签筛选 | 公开 | `tagPage` |
| GET | `/projects` | 项目列表 | 公开 | `projectsPage` |
| GET/POST | `/guestbook` | 留言墙 / 写留言 | GET 公开 / POST 登录 | `guestbookPage/Post` |
| POST | `/api/reactions` | 表情反应切换（JSON） | 公开（匿名 cookie） | `reactionToggle` |
| GET | `/api/search` | ⌘K 搜索（JSON） | 公开 | `apiSearch` |
| GET/POST | `/login` | 邮箱 → 发验证码 | 公开 | `loginPage/loginStart` |
| GET/POST | `/verify` | 验证码 → 建会话 | 公开 | `verifyPage/loginVerify` |
| POST | `/logout` | 销毁会话 | 公开 | `logout` |
| GET/POST | `/settings` | 改昵称 | 登录 | `settingsPage/Post` |
| GET | `/avatar/{seed}` | 像素头像 SVG | 公开 | `avatar` |
| GET | `/feed.xml` `/sitemap.xml` `/robots.txt` `/healthz` | RSS / 站点地图 / 爬虫规则 / 探活 | 公开 | 同名 handler |
| GET | `/admin` | 数据总览 | 站长 | `adminHome` |
| GET/POST | `/admin/posts` `/admin/posts/new` | 文章列表 / 新建 | 站长 | `adminPosts/PostNew/Create` |
| GET/POST | `/admin/posts/{id}` | 编辑 / 保存 / 删除 | 站长 | `adminPostEdit/Update/Delete` |
| POST | `/admin/preview` | Markdown → HTML（编辑器预览） | 站长 | `adminPreview` |
| POST | `/admin/upload` | 图片上传（≤5 MB） | 站长 | `adminUpload` |
| GET/POST | `/admin/projects` | 项目列表 / 增删改 | 站长 | `adminProjects/…` |
| GET | `/admin/comments` | 评论 + 留言（含隐藏） | 站长 | `adminComments` |
| POST | `/admin/comments/{id}/{action}` | `hide` / `show` / `delete` | 站长 | `adminCommentAction` |
| GET | `/static/` `/uploads/` | 嵌入静态资源 / 上传图片 | 公开 | 静态 handler |

---

## 4. 数据模型（`migrations/001_init.sql`）

```
posts ──< post_tags >── tags          posts ──< comments ──> users
  │                                      ▲
  ├── posts_fts (FTS5, rowid = posts.id) └── guestbook = comments.post_id IS NULL
  ├── reactions (post_id, emoji, voter)
  └── views 计数（内存攒批 → UPDATE posts.views）

users ──< sessions (csrf, expires_at)
users ──< login_codes (code_hash HMAC, attempts, expires_at)
projects 独立表（featured / sort）
```

| 表 | 关键点 |
|---|---|
| `posts` | `slug` 唯一；`content` 原文 + `content_html` 渲染结果 + `toc` JSON（写入时算一次）；`status` draft/published；`published_at` 首次发布锁定、转草稿清空 |
| `tags` / `post_tags` | 多对多；中文标签保留原名，URL 走百分号编码 |
| `posts_fts` | FTS5 虚表；中文入索引时按字拆开，查询同样拆字后组成短语 → `"并发"` 能命中 |
| `comments` | `post_id IS NULL` = 留言墙；`parent_id` = 回复（只展示两级）；`status` visible/hidden |
| `reactions` | 主键 `(post_id, emoji, voter)` → 一人一表情一个，再点一次取消；`voter` = 登录用户 id 或匿名 cookie 哈希 |
| `users` / `sessions` | 邮箱免密码；`role` = reader/owner，决定能否进 `/admin` |
| `login_codes` | 只存 HMAC 哈希，10 分钟过期，最多试 5 次 |
| `projects` | `featured` + `sort` 控制首页展示顺序 |

---

## 5. 配置索引

`config.example.yaml` 是模板；`config.yaml` 是你的实际配置（已 gitignore）。以下环境变量优先：

| 环境变量 | 覆盖字段 | 用途 |
|---|---|---|
| `BLOG_SECRET` | `auth.secret` | 验证码/会话 HMAC 密钥，**生产必填** |
| `BLOG_SMTP_PASS` | `smtp.pass` | 邮箱授权码，不落盘 |
| `BLOG_OWNER_EMAIL` | `auth.owner_email` | 用哪个邮箱登录即站长 |
| `BLOG_BASE_URL` | `site.base_url` | 生成 RSS/通知链接 |
| `BLOG_ADDR` | `server.addr` | 监听端口 |
| `BLOG_DB_PATH` | `database.path` | 数据库文件位置 |
| `BLOG_SMTP_DEV` | `smtp.dev` | `1` = 不发信，验证码显示在页面上 |

必改项（上线前）：`site.base_url` / `author` / `owner.*` / `server.production: true` / `trust_proxy: true` / `smtp.dev: false` + SMTP 信息 / `site.icp_number`（大陆服务器必填）。详见 `DEPLOY.md`。

相对路径（`database.path`、`uploads_dir`）**锚定在配置文件所在目录**，不随启动目录变化——避免踩 v1 的坑。

---

## 6. 关键流程（源码导读）

1. **一次请求**：`recover` → `accessLog` → `securityHeaders(CSP)` → `gzip` → `withSession`(匿名 id/会话/Origin) → `mux` → handler → `render`。
2. **邮箱登录**：`POST /login` → 限流 → 6 位码 HMAC 入库 → 发信(dev 直接显示) → `POST /verify` → 比对 → 建用户/会话 → cookie 30 天。`owner_email` 命中即 `role=owner`。
3. **写文章**：`/admin/posts/new` 填写 → `postForm` 校验 → `RenderMarkdown` 一次算出 HTML/TOC/摘要/字数 → `CreatePost` 事务内写 posts + tags + FTS。
4. **搜索**：中文按字切分写入 FTS5 → 查询串也按字切分并加引号成短语 → `posts_fts MATCH ?` + `JOIN posts` → 按 rank 排序。FTS5 不可用时自动回退 `LIKE`。
5. **阅读数**：`viewCounter.Record` 内存去重（同一访客 30 分钟只算一次）→ 15 秒一次 `UPDATE posts SET views=views+n`；退出时 `Flush`。
6. **上线**：`Dockerfile` 编译静态二进制 → `alpine` 运行 → `Caddyfile` 反代 + 自动 HTTPS；或裸机 + `deploy/blog.service`。数据库迁移启动自动跑，幂等。

---

## 7. 测试索引

| 文件 | 覆盖 |
|---|---|
| `util_test.go` | Slugify/中文标签、FTS 查询串安全、Markdown 渲染 + XSS 过滤 + 中英加空格、代码块保护、中文标题 id、ASCII 横幅、v1 文章解析、开放重定向、头像、邮箱/验证码/HMAC、限流 |
| `store_test.go` | 建表迁移幂等、文章 CRUD + 标签 + 中英文搜索、草稿前台隐藏/后台可见、发布时间保留、评论回复/隐藏、留言墙、项目、会话、验证码、阅读数落库 |
| `server_test.go` | 15 条路由 200/404、登录全流程、后台写文章 + 渲染验证、评论/回复/留言、表情切换、预览/项目/审核、未登录跳转、CSRF 403、跨站 Origin 403、CSP/安全头、gzip、静态缓存 |

```bash
go test ./...        # ok blog 0.636s（19 tests 全绿）
go vet ./...         # 无告警
go test -count=2 ./...  # 连跑两遍稳定
```

测试用 `httptest` + 临时目录 SQLite，不联网、不发邮件、不留数据。

---

## 8. 常见改动配方

| 想改什么 | 去哪里 |
|---|---|
| 主题色 / 动画 | `web/static/style.css` 顶部 `:root` 与 `[data-theme="dark"]` |
| 首页 ASCII 横幅 / 咖啡杯 | `config.yaml` 的 `owner.banner` / `owner.ascii_art` |
| 导航项 / 页脚 | `web/templates/_nav.html`、`_footer.html` |
| 加数据库字段 | 新建 `migrations/002_xxx.sql` → `store.go` 的 `Post`/`PostInput`/`postCols`/`scanPost`/写入 SQL |
| 加路由 | `server.go routes()` 注册 → 写 handler → 加模板 → 本索引第 3 节补一行 |
| 改 Markdown 渲染 | `markdown.go`（注意 `safeHTML` 只包渲染器自己产出的 HTML） |
| 改限流阈值 | `auth.go`（登录/评论/留言）与 `ratelimit.go` |
| 改发信模板 | `mailer.go` 的 `loginCodeTpl` |

---

## 9. 已知边界（不是 bug，是取舍）

- 单进程内存限流：多实例部署阈值会各算各的（2C2G 单机场景无影响）。
- 评论只展示两级；更多层级会平铺。
- 阅读数最多丢 15 秒（批处理），SIGTERM 时会强制 flush；`kill -9` 不保证。
- 无 OG 分享图、无 Newsletter、无访问统计脚本——`DEPLOY.md` 末尾列为后续项。
- `go.mod` 要求 Go ≥ 1.26，编译机需对齐。
