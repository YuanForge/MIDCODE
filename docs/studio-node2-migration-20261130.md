# Studio 工作负载迁移 · 2026-11-30

预览网关 midcode-studio-preview-node2 监听回环端口 8198，使用 midcode-unified:preview-v1072-r3 和旧线上实例的 frontend/out。视频网关 midcode-video-node2 监听回环端口 8183，使用 midcode-video-gateway:s3-v1063，按需启动 midcode-toonflow:tenant20261101。视频网关由 midcode-video-node2.service 在 NFS 挂载后启动。新机本地配置和网关状态位于 /opt/midcode/studio，视频项目沿用共享 NFS。

两个入口的 Caddy 已切到新网关。旧机继续承接主站流量。已验证公开工作台入口、未登录视频租户访问拦截、图片健康接口以及新网关与本机 API 的连接。未提交生成任务。迁移期间工作台曾短暂不可用。

旧机已删除 midcode-return-preview-v1088、midcode-video-s3-v1063 和 midcode-video-user-3。旧机的 /root/fanapi-return-20261113/rollback-studio-node2 保存私有容器配置，预览回退镜像为 midcode-unified:rollback-pre-node2。回退时先暂停新网关及视频租户写入，将最新 preview-state 和 video-state 同步回旧机，再按保存的配置恢复实例、启用旧网关服务并恢复两端的 Caddyfile.before-studio-node2。保留共享视频数据卷。
