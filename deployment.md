# 上传页部署与监控说明

## 新增环境变量

- `UPLOAD_LISTEN_ADDR`：本地服务监听地址，默认 `:8080`
- `UPLOAD_TARGET_HOST`：目标服务器地址
- `UPLOAD_TARGET_PORT`：目标服务器 SSH 端口，默认 `22`
- `UPLOAD_TARGET_USER`：目标服务器 SSH 用户
- `UPLOAD_TARGET_PASS`：目标服务器 SSH 密码
- `UPLOAD_WEB_ROOT`：目标服务器 Web 根目录，默认 `/var/www`
- `UPLOAD_PUBLIC_BASE_URL`：返回给前端的访问域名或 IP，默认 `http://<UPLOAD_TARGET_HOST>`
- `UPLOAD_MAX_MB`：最大上传体积（MB），默认 `256`
- `SSH_DIAL_TIMEOUT_SEC`：SSH 建连超时秒数，默认 `5`
- `UPLOAD_MOCK`：测试模式，`true` 时不执行真实 SSH 上传

## 返回协议

- 成功响应：
  - `success: true`
  - `url` 与 `fileUrl`：可访问地址
  - `traceId`：链路标识
  - `timestamp`：UTC 时间
- 失败响应：
  - `success: false`
  - `error`：错误信息
  - `traceId`
  - `timestamp`

## CDN 配置建议

- 将 `UPLOAD_PUBLIC_BASE_URL` 指向 CDN 域名，如 `https://cdn.example.com`
- CDN 回源指向 Nginx 对应目录
- 开启 HTML/静态资源缓存分层
- 若文件需立即可见，设置相关路径低 TTL 或主动刷新缓存

## 队列与回调说明

- 当前项目未接入数据库、异步队列与对象存储回调
- 程序会输出 `callback` 结构化日志，标记为 `not_configured`
- 若后续接入队列，建议告警规则：
  - 队列积压条数 > 1000 持续 5 分钟告警
  - 消费失败率 > 1% 持续 5 分钟告警
  - 回调超时率 > 0.5% 持续 5 分钟告警

## 日志字段

- `traceId`
- `userId`
- `fileName`
- `timestamp`
- `event`（`pre_upload` / `post_upload` / `callback` / `*_failed`）
