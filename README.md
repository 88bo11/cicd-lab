# cicd-lab

把自己的 Go 博客搬到 3 台虚拟机上跑，并给它配一套自动发布流水线：代码 push 到 main 后自动跑测试、编译、先灰度一台、没问题再滚动到全部，发坏了自动切回旧版。

## 环境

- 3 台 VMware CentOS 7 虚拟机，1C1G/10G，IP 分别是 `192.168.229.11~13`（下称 node1/2/3）
- node1 上原本就有 MariaDB 和 Redis（跑别的项目在用），所以存储直接复用 node1，没有在每个节点装数据库
- WSL2 作为 Ansible 控制端，同时跑 GitHub Actions 的 self-hosted runner（装在 `~/actions-runner`，注册成了 systemd 服务）

## 整体结构

```
浏览器
  │
  ▼
http://192.168.229.11:8008   ← 独立跑的 Nginx 实例（服务名 blog-lb，配置在 /etc/nginx/blog-lb/）
  │
  ├── node1:18081 ─┐
  ├── node2:18081 ─┼─ 三个无状态副本（systemd 服务 blog-cicd）
  └── node3:18081 ─┘
         │
         ├── Redis  192.168.229.11:6379  DB 5（文章列表缓存）
         └── MariaDB 192.168.229.11:3306  blog_cicd 库
```

特意没动机器上原有的 80 端口 Nginx 和其他服务，负载均衡单独用 `/etc/nginx/blog-lb/nginx.conf` 起了个进程，监听 8008。

## 仓库里有什么

```
blog/                     博客源码（从本地博客项目拷过来的副本，改成了 MySQL + Redis）
blog-config.yaml          博客运行配置（监听 18081，不含密码）
deploy.yml                Ansible 发布剧本（核心）
inventory.ini / ansible.cfg   独立的清单配置，组名 web 指向三台机器
.github/workflows/deploy.yml  GitHub Actions 流水线
demo/                     早期验证二进制部署用的最小 Go 服务，后面被 blog 替代
```

密码、DSN 这类东西**不进仓库**。它们放在 WSL 的 `/home/fanshiyuan/code/cicd-lab-secrets/blog.env`（权限 600），发布时由 Ansible 拷到目标机的 `/etc/blog-cicd.env`，systemd unit 里用 `EnvironmentFile` 加载。

## 博客从 SQLite 改成 MySQL + Redis 动了哪些地方

代码主要在 `blog/store.go` 和 `blog/main.go`：

1. **换驱动和 SQL 方言**：`modernc.org/sqlite` 换成 `go-sql-driver/mysql`。`AUTOINCREMENT` 改成 `AUTO_INCREMENT`，TEXT 上的唯一索引改成 `VARCHAR(255)`，`ON CONFLICT` 换成 `INSERT IGNORE` 或 `ON DUPLICATE KEY UPDATE`。
2. **搜索**：去掉了 SQLite 的 FTS5（MySQL 这边没建全文索引），统一走 `LIKE`。这里有个坑是反斜杠转义，MariaDB 下 `ESCAPE` 子句在 Go 字符串里得写成 `ESCAPE '\\\\'`，不然报语法错误。
3. **Redis 缓存（Cache-Aside）**：文章列表先读 Redis，miss 再查库并回填（TTL 60s）。发文/改文/删文时不逐条删 key，而是对版本号 key 做 `INCR`，查询时把版本号拼进缓存 key，旧 key 自然就失效了。Redis 连不上会降级直查 MySQL，不影响页面打开。
4. **加了 `/healthz`**：返回 `<编译期注入的版本号> <hostname>`，方便看当前请求落到了哪台机器、跑的哪个 commit。另外在代码里留了一个故障注入手段（测试提交里直接改路由返回 503），用来演练回滚。
5. **数据库隔离**：在 node1 上单独建了 `blog_cicd`（运行）和 `blog_test`（跑测试用）两个库和专用账号，测试结束会清理测试库数据，不会碰机器上原有的库。

## 发布与回滚是怎么做的

流水线定义在 `.github/workflows/deploy.yml`，push 到 `main` 触发，共 4 步：

1. **拉代码**：在 runner 工作目录 clone 仓库并 checkout 到 `$GITHUB_SHA`。
2. **测试和编译**：`go vet ./...` → `go test ./...`（连 node1 的 `blog_test` 库和真实 Redis 跑）→ 交叉编译 Linux 二进制，用 `-ldflags "-X main.version=${GITHUB_SHA::7}"` 把 commit 短哈希刻进程序。
3. **灰度 node1**：`ansible-playbook deploy.yml --limit node1 -e tag=<commit短哈希> ...`
4. **全量滚动**：同一剧本不带 `--limit` 再跑一遍，剧本里写了 `serial: 1`，一台更完再更下一台。

`deploy.yml` 在每台机器上的逻辑（`/opt/blog-cicd/` 目录下）：

- 二进制按版本放在 `releases/<tag>/blog`，运行入口是软链接 `current`。
- 切换前先 `readlink -f` 记下旧的 `current` 指向哪里；新版本传完后，先建 `current.next` 再 `mv -Tf` 覆盖 `current`，保证切换是原子的。重启服务只走 `current/blog` 这个路径。
- 健康检查用 Ansible 的 `uri` 模块请求本机 `http://127.0.0.1:18081/healthz`，**不光看状态码 200，还要求返回的第一个字段等于本次的 `tag`**。避免进程没拉起来或者拉起的还是旧版本被误判成功。
- 重试 6 次（每次隔 2s）仍失败就进 `rescue`：把 `current` 软链接切回开头记下的 `prev_release`，重启再探一次活，最后用 `fail` 模块主动报错退出。
- 最后这个 `fail` 不能省：回滚成功不代表发布成功，必须让 playbook 返回非零退出码，GitHub Actions 才会把这一步标红并跳过后面的 `rollout`，把坏版本拦在 node1。

## 实测过的几次结果

- **负载均衡轮询**：连发 9 次请求 `http://192.168.229.11:8008/healthz`，返回按 `node1 → node2 → node3` 循环，机器名能对上。
- **坏版本拦截**：提交 `a15a0a5` 故意让博客返回 503。流水线只发了 node1，健康检查失败后自动切回旧版本，`rollout` 没执行，node2/3 一直是旧版好版本；GitHub 上该次 run 显示 failure，随后用 `git revert`（提交 `819aa0c`）恢复正常。
- **灰度期间用户侧是否断流**：演练 `a15a0a5` 时在外部持续每秒请求负载均衡入口 `http://192.168.229.11:8008/` 首页，node1 挂掉的窗口内请求全部被 Nginx 转到了 node2/3，首页响应全部 200。node1 重启那一下直连它本机端口会失败，但走 8008 入口感知不到。

## 踩过的坑（记下来免得再犯）

- **`_*.html` 把模板局部文件忽略了**：原项目的 `.gitignore` 里有条 `_*.html`，结果 `web/templates/` 下 `_header.html` 这类局部模板全没进 git。本地编译好好的，runner clone 出来就报 `pattern web/templates/*: no matching files found`。改成 `/_*.html` 锚定根目录解决。
- **SELinux 没关，踩了三个限制**：CentOS 默认 Enforcing。新起的 Nginx 实例一开始 pid 放 `/opt/blog-lb` 写不进去（标签不对），后来挪到 `/run/blog-lb`（`httpd_var_run_t`），日志放 `/var/log/blog-lb`（`httpd_log_t`），配置放 `/etc/nginx/blog-lb/` 后跑 `restorecon`。另外最初选 8088 端口启动报 `Permission denied`，是因为 8088 不在 SELinux 的 `http_port_t` 端口白名单里，改用白名单内的 8008 才起来。排障时 `cat /var/log/blog-lb/error.log` 比翻 journalctl 管用。
- **单测里 Like 通配符转义**：`%`、`_` 和 `\` 的转义在 MySQL 和 SQLite 下处理不完全一样，改完后跑测试才暴露出来，以真实数据库测过为准。
- **Ansible `uri` 重试必须写 `until`**：只写 `retries` 和 `delay` 不配 `until` 条件，遇到非 200 时重试行为和预期不一致。剧本里明确写了 `until: health_resp.status == 200 and health_resp.content.split()[0] == tag`，同时把重试次数卡死在 6 次，免得服务真挂了剧本一直卡着不进入 `rescue`。

## 目前的局限（还没做完的）

- **Runner 拉代码走的是本地路径**：workflow 里是 `git clone /home/fanshiyuan/code/cicd-lab src`，不是在线 checkout GitHub。原因是这台机器校园网走 `ssh.github.com:443` 拉 clone 包经常卡死。后果是**必须在 WSL 本地 `~/code/cicd-lab` 里 commit 再 push**，直接在 GitHub 网页改文件触发流水线拿不到新代码。
- **存储层还是单点**：MariaDB 和 Redis 都跑在 node1 上，解决的是应用层多副本和发布回滚，没解决 node1 整机宕机导致数据库不可用的问题。
- **Nginx 入口只有一台**：`blog-lb` 只在 node1 上，没有做 VIP 漂移。而且如果三台博客都写同一个库，后台管理功能本身没有做并发冲突的额外处理。

## 常用查看命令（在 WSL `~/code/cicd-lab` 下执行）

```bash
# 看三台当前跑的版本和落在哪台机器
for ip in 192.168.229.11 192.168.229.12 192.168.229.13; do
  echo -n "$ip: "; curl -s http://$ip:18081/healthz
done

# 看负载均衡轮询效果
for i in $(seq 1 6); do curl -s http://192.168.229.11:8008/healthz; done

# 看某台机器 current 软链接指向哪个 release
ansible node1 -m command -a "ls -l /opt/blog-cicd/current"

# 手动跑一遍发布（不走 GitHub，应急用）
ansible-playbook -i inventory.ini deploy.yml -e tag=manual-test -e bin_src=<本地编译的二进制路径>
```
