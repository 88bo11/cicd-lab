# blog-lb 双机高可用（Nginx + Keepalived）

## 部署位置

| 节点 | 角色 | 实际 IP | 优先级 |
|---|---|---|---|
| node2 | MASTER | 192.168.229.12 | 100（健康检查失败降到 75） |
| node3 | BACKUP | 192.168.229.13 | 90 |
| — | 虚拟 IP（VIP） | 192.168.229.100 | 由 MASTER 持有 |

流量入口：`http://192.168.229.100:8008`。
`nginx.conf` 的 upstream 包含 node2、node3 的 18081，并把 node1 的 18081 列为第三个后端（node1 恢复后自动加入轮询）。

## 与已有服务隔离

- 独立的 `blog-lb` Nginx 实例（systemd 服务名 `blog-lb`），监听 8008，配置文件在 `/etc/nginx/blog-lb/nginx.conf`，pid 在 `/run/blog-lb/`，日志在 `/var/log/blog-lb/`。
- 不修改系统原有 80 端口 Nginx，也不修改 `ops-v2` 相关文件。
- SELinux 保持 Enforcing：目录按 `httpd_config_t`、`httpd_var_run_t`、`httpd_log_t` 打标，布尔值 `httpd_can_network_connect=1`，防火墙仅放行 VRRP 协议 112 和局域网网段 `192.168.229.0/24` 的 8008 端口。
- Keepalived 采用**单播** `unicast_src_ip` / `unicast_peer` 通信，`virtual_router_id 88`，避免 VMware NAT 下组播异常，也不与本机其他 VRRP 实例冲突。

## 健康检查设计

`vrrp_script chk_nginx` 同时检查两件事：
1. `pidof nginx`（Nginx 进程存活）；
2. `curl -fsS http://127.0.0.1:8008/lb-health`（返回静态 `lb-ok`）。

`/lb-health` 是 Nginx 本地静态响应，**不依赖后端 MariaDB**，避免数据库抖动时两台同时丢弃 VIP。检测参数 `interval 1`、`fall 2`、`rise 2`、`weight -25`：连续 2 次失败（约 2 秒）后优先级降 25，低于备机 90 触发漂移。

## 实测演练结果（2026-12-28）

- 正态：VIP `192.168.229.100` 在 node2 上，`curl http://192.168.229.100:8008/lb-health` 返回 `lb-ok`。
- 反态：在 node2 执行 `systemctl stop blog-lb` → `chk_nginx` 连续失败 → node2 优先级降至 75 → node3 升为 MASTER 并发送免费 ARP 接管 VIP；日志可见 `Master received advert from 192.168.229.13 with higher priority 90, ours 75`。
- 恢复：`systemctl start blog-lb` → node2 优先级回到 100 → 抢占回 VIP，node3 退回 BACKUP。
- 全程每秒请求 VIP 探针 30 次：停主后有约 **5 秒**切换窗口出现连接失败（检测 + 免费 ARP 收敛），之后 25 次全部 200；恢复抢占阶段无失败请求。

该 5 秒窗口是真实测量值，简历和面试中按实测写，不写成"无感秒切"。
