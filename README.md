# cicd-lab

独立 CI/CD 演练项目：二进制部署 + systemd + 健康检查 + 失败自动回滚 + GitHub Actions 灰度发布。

与 `ops-v2` 完全隔离：
- 独立目录 `~/code/cicd-lab`
- 独立 `inventory.ini` / `ansible.cfg`
- 服务名 `cicd-demo`，安装目录 `/opt/cicd-demo`
- 监听端口 `18080`（健康检查接口 `/version`）
- trigger run 1798303814
