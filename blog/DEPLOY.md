# 上线清单（需要你本人解决的事）

对照 cali.so 那篇教程：他用 Vercel / Sanity / Clerk / Neon / Resend / Upstash 六个外部服务，
这套全部用 **一个 Go 二进制 + SQLite** 替代了（后台 CMS、登录、数据库、发邮件、计数都在进程里）。
所以需要「人」去做的事，只剩下面这些——都是账号、钱、合规层面的，代码帮不了。

## 0. 先本地跑通（10 分钟）

```bash
cd myblog/v3
go run . -config config.yaml          # 已导入 9 篇旧文章，直接看 http://localhost:8080
```

- 登录用验证码：`smtp.dev: true` 时不发邮件，验证码直接显示在页面上 + 打到终端日志
- 用 `auth.owner_email` 那个邮箱登录 → 右上角头像 → 「后台」

## 1. 服务器 + 域名（必须，要花钱）

| 事项 | 说明 | 预估 |
|---|---|---|
| 云服务器 2 核 2G | 腾讯云 / 阿里云轻量即可，**这个站内存占用 30–60 MB，2G 绰绰有余** | 约 ¥100/年（学生机更便宜） |
| 域名 | 任意注册商，`.com` / `.dev` / `.me` 都行 | ¥50–100/年 |
| 系统 | 推荐 Ubuntu 24.04 / Debian 12（x86 或 ARM 都行，已验证交叉编译） | — |

**机器选哪里？这是最关键的一个决定：**

- **大陆服务器** → 域名**必须 ICP 备案**（个人备案 1–3 周，需要身份证、拍照核验），不备案 80/443 直接被拦
- **中国香港 / 新加坡 / 海外** → 不用备案，当天能上；延迟略高（30–80ms），但博客场景无感
- 没备案又想用大陆机器：不行，别折腾

备案通过后把备案号填进 `config.yaml` 的 `site.icp_number`，页脚会自动显示（合规要求）。

## 2. 发信邮箱（必须，登录验证码靠它）

选一个，拿到 **SMTP host / port / 用户名 / 密码（授权码）**：

| 方案 | 怎么拿 | 备注 |
|---|---|---|
| QQ 邮箱 | 设置 → 账户 → 开启 SMTP → 生成授权码 | `smtp.qq.com:465`，ssl: true，**密码填授权码不是 QQ 密码** |
| 163 邮箱 | 设置 → POP3/SMTP → 开启 → 授权码 | `smtp.163.com:465`，ssl: true |
| Gmail | 开两步验证 → 生成「应用专用密码」 | `smtp.gmail.com:465`，需服务器能访问 Google |
| Resend / 阿里云邮件推送 | 注册拿 API 密钥 | 发信量大时更稳，有免费额度 |

然后在**服务器上**设环境变量（不要写进文件、不要进 git）：

```bash
export BLOG_SMTP_PASS='你的授权码'
```

本地开发不用配，`smtp.dev: true` 就行。

## 3. 密钥（必须，1 条命令）

`BLOG_SECRET` 用来签名验证码和会话，泄露 = 别人能伪造登录。生产**必须**显式给：

```bash
./blog gen-secret          # 或 openssl rand -hex 32
export BLOG_SECRET='上一步输出的那串'
```

## 4. 改配置并部署

```bash
cp config.example.yaml config.yaml
```

只改这几项，别的保持默认：

| 字段 | 改成 |
|---|---|
| `site.title` / `author` / `owner.*` | 你的名字、介绍、社交链接、`banner`（首页 ASCII 横幅） |
| `site.base_url` | `https://你的域名`（**不要结尾 /**） |
| `site.icp_number` | 备案号（没备案就留空并选境外服务器） |
| `server.production` | `true` |
| `server.trust_proxy` | `true`（放在 Caddy 后面） |
| `auth.owner_email` | **你自己的邮箱**，用它登录就是站长 |
| `smtp.dev` | `false`，并填 `host/port/user/from` |
| `database.path` | 保持 `data/blog.db` |

### 方式 A：Docker Compose（推荐，自动 HTTPS）

服务器上装好 docker，把 `myblog/v3` 整个目录传上去（不含 `data/`），然后：

```bash
export BLOG_SECRET=$(openssl rand -hex 32) BLOG_SMTP_PASS='授权码'
sed -i 's/your.domain.com/你的域名/' Caddyfile
docker compose up -d --build
docker compose logs -f blog
```

打开域名，Caddy 自动签证书。完事。

### 方式 B：裸机 + systemd

在你的电脑上编译（不用在服务器装 Go）：

```bash
# 服务器是 x86：
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o blog .
# 服务器是 ARM（比如某些便宜款）：
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o blog .
```

传 `blog` + `config.yaml` + `deploy/blog.service` 上去，按 `deploy/blog.service` 顶部注释安装。
HTTPS 另装一个 Caddy 反代到 `:8080`（三行配置），或者直接用宝塔/Nginx 也行。

## 5. 上线后第一次要手动做的

1. 用 `owner_email` 登录 → 确认右上角能进 `/admin`
2. `/admin/projects` 把示例项目换成你自己的
3. 把自动生成的《你好，世界》那篇删掉或改成你的开场白
4. 跑一下这条，把 v1 的旧文章导进来（如果还没导）：`./blog -config config.yaml import ../v1/posts -tag Go`
5. 去 Google Search Console / Bing Webmaster 提交 `https://你的域名/sitemap.xml`（sitemap 已自动生成）
6. 想要访问统计：以后可以接 Umami（自托管、无 cookie）；现在默认**零第三方脚本**

## 6. 日常维护

- **备份**：整个站就是 `data/blog.db` 一个文件（加 `data/uploads/`）。`sqlite3 data/blog.db ".backup backup.db"` 或直接 `cp`（WAL 模式下建议用 `.backup`），每周拷到别处一次
- **更新**：重新编译 → 替换二进制 → `systemctl restart blog`（或 `docker compose up -d --build`）。数据库迁移启动时自动跑
- **日志**：`journalctl -u blog -f`；5xx 会打 ERROR，正常请求是 DEBUG 级（生产默认只打 INFO 以上）
- **被刷验证码**：内置限流（同 IP 10 次/小时、同邮箱 5 次/小时），够用；真被盯上再上 Cloudflare

## 7. 现在还没做、以后可以加的

- 评论邮件里带「一键隐藏」链接（现在要去后台点）
- Newsletter 订阅（邮箱登录体系已经在了，加一张订阅表 + 群发即可）
- OG 分享卡片图（现在没图，各平台会显示站点描述文字）
- 图片压缩 / WebP 转换（现在原图保存）
- 多语言（现在只有中文界面）
