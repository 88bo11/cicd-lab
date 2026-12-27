# cicd-lab

面向 3 台 CentOS 节点的 Go 博客多副本部署与持续交付系统。存储层使用共享 MariaDB 与 Redis，应用层为 3 个无状态副本，入口由双 Nginx + Keepalived VIP 提供高可用负载均衡；发布链路基于 GitHub Actions（Self-hosted Runner）与 Ansible，实现自动测试、灰度发布、全量滚动及失败自动回滚。

## 链路图

```mermaid
flowchart TD
    U[客户端请求] --> VIP[Keepalived VIP<br>192.168.229.100:8008]
    VIP -->|MASTER / BACKUP 漂移| LB1[node2 blog-lb Nginx]
    VIP -->|MASTER / BACKUP 漂移| LB2[node3 blog-lb Nginx]

    LB1 -->|轮询 / 异常自动转发| N1[node1 blog-cicd :18081]
    LB1 -->|轮询 / 异常自动转发| N2[node2 blog-cicd :18081]
    LB1 -->|轮询 / 异常自动转发| N3[node3 blog-cicd :18081]
    LB2 -->|轮询 / 异常自动转发| N1
    LB2 -->|轮询 / 异常自动转发| N2
    LB2 -->|轮询 / 异常自动转发| N3

    N1 --> R[(Redis DB 5<br>文章列表缓存)]
    N2 --> R
    N3 --> R
    R --> DB[(MariaDB blog_cicd<br>共享存储)]
    N1 --> DB
    N2 --> DB
    N3 --> DB

    DEV[本地修改源码] -->|git push| GH[GitHub Actions]
    GH --> RUN[WSL Self-hosted Runner]
    RUN --> T[go vet / go test / 编译注入版本号]
    T --> ANS[Ansible deploy.yml]
    ANS -->|1. 灰度发布 --limit node1| N1
    ANS -->|2. 通过后全量滚动 serial=1| N2
    ANS -->|2. 通过后全量滚动 serial=1| N3
    ANS -.->|探针失败切回旧软链接并阻断全量| N1
```

## 运行环境

- 3 台 VMware CentOS Stream 9 虚拟机（1C1G/10G），IP 为 `192.168.229.11`、`192.168.229.12`、`192.168.229.13`，对应主机别名 node1、node2、node3。
- MariaDB 与 Redis 复用 node1 上已有的服务，所有博客实例统一连接 node1，不在业务节点单独安装数据库。
- Ansible 控制端与 GitHub Actions Self-hosted Runner 均运行在 WSL2 中，Runner 以 systemd 服务方式常驻。

## 仓库结构

```text
blog/                         博客服务源码（存储层为 MySQL，缓存层为 Redis）
blog-config.yaml              博客运行配置（监听 18081，不含数据库密码）
deploy.yml                    Ansible 部署剧本
inventory.ini / ansible.cfg   Ansible 清单与配置，主机组 web 包含 3 台节点
.github/workflows/deploy.yml  GitHub Actions 流水线定义
keepalived/                   Keepalived 主备配置、独立 Nginx 配置与故障切换记录
demo/                         早期验证二进制部署流程的最小服务，当前发布流程不使用
```

数据库密码与连接串不纳入版本控制。凭据保存在控制端 `/home/fanshiyuan/code/cicd-lab-secrets/blog.env`（权限 600），部署时由 Ansible 下发至目标机 `/etc/blog-cicd.env`（权限 600），并通过 systemd unit 中的 `EnvironmentFile` 加载。

## 存储与缓存改造

`blog/` 目录中的代码相对原 SQLite 版本做了以下调整，改动集中在 `store.go`、`config.go` 与 `main.go`：

- **SQL 方言与表结构**：驱动由 `modernc.org/sqlite` 替换为 `go-sql-driver/mysql`；主键自增改为 `AUTO_INCREMENT`；原 TEXT 列上的唯一约束改为 `VARCHAR(255)`；冲突处理改为 `INSERT IGNORE` 或 `ON DUPLICATE KEY UPDATE`；外键统一在表级声明。搜索去掉 SQLite FTS5，统一使用 `LIKE`，反斜杠转义在 Go 字符串中写为 `ESCAPE '\\\\'`。
- **Redis 列表缓存（Cache-Aside）**：文章列表查询优先读取 Redis（DB 5），未命中时查询 MariaDB 并回填缓存（TTL 60 秒）。写操作（发布、更新、删除文章）通过 `INCR` 递增缓存版本号，缓存 key 中携带该版本号，使历史缓存自然失效，保证多实例间的数据一致性。Redis 不可达时自动降级为直接查询 MySQL。
- **健康检查接口**：新增 `/healthz`，返回 `<编译期版本号> <hostname>`，用于核对负载均衡落点与当前运行版本。
- **数据库隔离**：node1 上单独创建运行库 `blog_cicd`、测试库 `blog_test` 及专用账号，不访问同实例上的其他业务数据库。

## 发布与回滚机制

流水线由 `.github/workflows/deploy.yml` 定义，`push` 到 `main` 或手动触发，包含 4 个步骤：

1. **同步代码**：在 Runner 工作目录检出本次提交对应的代码。
2. **静态检查、单测与编译**：依次执行 `go vet ./...`、`go test ./...`（连接 node1 的 `blog_test` 库与真实 Redis），通过后交叉编译 Linux 二进制，并通过 `-ldflags "-X main.version=${GITHUB_SHA::7}"` 注入 commit 短哈希作为版本号。
3. **灰度发布**：执行 `ansible-playbook deploy.yml --limit node1` 仅发布到 node1。
4. **全量滚动**：灰度步骤通过后执行不带 `--limit` 的同一剧本，剧本内 `serial: 1` 保证逐台更新。

`deploy.yml` 的单机部署逻辑（根目录 `/opt/blog-cicd/`）：

- 制品按版本存放于 `releases/<tag>/blog`，运行路径为软链接 `current`，systemd 服务 `blog-cicd` 的启动命令固定指向 `current/blog`。
- 发布前记录旧 `current` 指向的真实目录 `prev_release`。新版本下发后，先创建 `current.next` 软链接，再通过 `mv -Tf` 原子替换 `current`，随后重启服务。
- 健康检查请求本机 `http://127.0.0.1:18081/healthz`，判定条件为 HTTP 200 且返回内容首个字段等于本次 `tag`，最多重试 6 次（间隔 2 秒）。版本一致性校验用于避免旧进程未退出或新进程未就绪造成的误判。
- 健康检查失败进入 `rescue` 分支：将 `current` 软链接切回 `prev_release`，重启服务并复验健康状态，最后通过 `fail` 模块返回非零退出码。
- `fail` 退出使 GitHub Actions 的灰度步骤判定失败并终止后续 `rollout` 步骤，确保异常版本不会扩散到其余节点。

## 负载均衡配置

- 负载均衡由独立 Nginx 实例承担（systemd 服务 `blog-lb`），监听端口 `8008`，与系统 80 端口上的已有 Nginx 完全隔离；node2 与 node3 各运行一份，通过 Keepalived 共用虚拟 IP `192.168.229.100`。
- Keepalived 采用单播 `unicast_src_ip` / `unicast_peer` 通信（适配 VMware NAT），`virtual_router_id 88`；node2 为 MASTER（priority 100），node3 为 BACKUP（90）。`vrrp_script chk_nginx` 每 1 秒检测本机 Nginx 进程及静态 `/lb-health` 端点（不依赖后端数据库），连续 2 次失败后优先级降 25，触发 VIP 漂移到备机并发送免费 ARP。
- upstream 配置 `max_fails=3 fail_timeout=10s`，并在 `location` 中配置 `proxy_next_upstream error timeout http_500 http_503`，后端实例连接异常或返回 5xx 时请求自动转发至下一可用副本。
- 所有配置文件、PID 与日志路径按 SELinux 上下文规范打标（`httpd_config_t` / `httpd_var_run_t` / `httpd_log_t`），systemd unit 在启动时自动创建 `/run/blog-lb` 并重置标签，避免重启后 PID 目录丢失；端口选用 `http_port_t` 允许的 8008，防火墙仅放行 VRRP 协议 112 及 `192.168.229.0/24` 网段的 8008 端口，SELinux 保持 Enforcing。

## 故障演练记录

- **负载均衡分发**：连续请求 `http://192.168.229.11:8008/healthz` 9 次，返回结果严格按 `node1 → node2 → node3` 循环，各实例状态码均为 200。
- **异常版本注入与自动拦截**：提交 `a15a0a5` 使服务全站返回 HTTP 503。流水线在 node1 灰度阶段健康检查失败，自动切回旧版本软链接，`rollout` 未执行，node2、node3 保持原版本不变；该次 GitHub Actions 运行结果为 failure。随后提交 `819aa0c`（`git revert`）触发正常发布，三台恢复至相同版本。
- **故障窗口负载均衡可用性**：在 `a15a0a5` 发布演练期间，外部持续请求负载均衡入口首页，node1 不可用窗口内的请求被 Nginx 转发至 node2/3，首页响应状态码全部为 200。
- **滚动发布节奏**：`819aa0c` 全量发布过程中观测到各节点完成更新时间依次相差约 24 秒（`serial: 1` 逐台重启所致），其余副本在此期间正常对外提供服务。
- **入口 VIP 故障切换**：在 node2 执行 `systemctl stop blog-lb` 停掉主 Nginx 后，node2 优先级降为 75、node3 接管 VIP `192.168.229.100` 并发送免费 ARP；连续 30 秒每秒探测 VIP `/lb-health`，故障切换窗口约 5 秒（5 次连接失败），其余全部 200；恢复 node2 的 Nginx 后 VIP 抢占回 node2，恢复阶段无失败请求。

## 问题与解决记录

- **模板局部文件未入库导致编译失败**：原项目 `.gitignore` 中的 `_*.html` 规则递归忽略了 `web/templates/` 下以 `_` 开头的模板局部文件，导致 Runner 检出代码后 `go:embed` 报错 `no matching files found`。将该规则改为锚定根目录的 `/_*.html` 后解决。
- **MariaDB 反斜杠转义差异**：SQLite 下的 `ESCAPE '\'` 在 MariaDB 中会触发语法错误，改为双反斜杠后通过查询测试。
- **SELinux 限制 Nginx 启动**：Enforcing 模式下新实例因 PID 目录标签非 `httpd_var_run_t`、监听端口 8088 不属于 `http_port_t` 而启动失败。将运行文件迁移至对应标签目录并改用白名单端口 8008 后正常启动，SELinux 保持开启。

## 已知限制

- **代码检出依赖控制端本地仓库**：workflow 当前通过 `git clone /home/fanshiyuan/code/cicd-lab src` 获取代码（规避校园网访问 GitHub SSH 443 链路不稳定导致的在线 clone 超时）。因此提交必须在 WSL 本地仓库完成 `git commit` 后再 push；仅在 GitHub 网页端修改文件不会进入本地仓库，流水线将无法获取对应提交。
- **存储层单点**：MariaDB 与 Redis 集中部署在 node1，本方案覆盖应用层高可用与发布回滚，不包含数据库层的故障自动切换。

## 常用命令

在 WSL 的 `~/code/cicd-lab` 目录下执行：

```bash
# 查看三台节点的运行版本与主机名
for ip in 192.168.229.11 192.168.229.12 192.168.229.13; do
  echo -n "$ip: "; curl -s http://$ip:18081/healthz
done

# 验证 VIP 入口与三副本轮询效果
for i in $(seq 1 6); do curl -s http://192.168.229.100:8008/healthz; done

# 查看 current 软链接当前指向的 release 目录
ansible node1 -m command -a "ls -l /opt/blog-cicd/current"

# 手动执行发布（需提前编译好 Linux 二进制）
ansible-playbook -i inventory.ini deploy.yml -e tag=<版本标识> -e bin_src=<二进制绝对路径>
```
