# uload_go

`uload_go` 是一个面向产品经理与内容团队的网页部署工具：  
把 AI 生成的 HTML Demo、需求文档、活动页素材，通过单一入口持续发布给局域网同事；也支持连接远程服务器进行统一上传与目录管理。

## 核心能力

- 单页 Web 工作台：上传、目录树、文件浏览器、连接设置集中在一个界面
- 多种上传方式：点击选择、拖拽上传、粘贴截图/图片/附件
- 两种服务器模式：
  - 当前机器（本机）模式：无需 VPS，直接使用本机目录
  - 远程服务器（SSH）模式：上传到远程 Web 根目录并管理目录结构
- 目录树管理：新建、重命名、删除、拖拽移动
- 文件浏览器：按名称/大小/修改时间排序，支持实时刷新
- 链接生成：基于 `publicBaseURL + webRoot` 自动拼接可访问链接

## 适用场景

- 产品经理把 AI 生成的原型/PRD HTML 快速共享给同事评审
- 设计/运营团队在内网持续迭代静态页面
- 需要同时支持“本机交付 + VPS 托管”的小团队

## 快速开始

### 方式一：直接运行

```bash
go run main.go
```

默认访问地址：

```text
http://localhost:8080
```

### 方式二：构建后运行

```bash
go build -o deploy_tool main.go
./deploy_tool
```

### 方式三：macOS 一键脚本

```bash
./start_upload_page.command
```

## 环境变量

- `UPLOAD_LISTEN_ADDR`：服务监听地址，默认 `:8080`
- `UPLOAD_TARGET_HOST`：远程服务器主机，默认 `192.168.3.99`
- `UPLOAD_TARGET_PORT`：远程 SSH 端口，默认 `22`
- `UPLOAD_TARGET_USER`：远程 SSH 用户，默认 `root`
- `UPLOAD_TARGET_PASS`：远程 SSH 密码
- `UPLOAD_WEB_ROOT`：上传根目录，默认 `/var/www`
- `UPLOAD_PUBLIC_BASE_URL`：对外访问基础地址（如 `http://192.168.3.99`）
- `UPLOAD_MOCK`：是否使用 mock 上传模式，默认 `false`

示例：

```bash
UPLOAD_LISTEN_ADDR=:8080 \
UPLOAD_TARGET_HOST=192.168.1.20 \
UPLOAD_TARGET_PORT=22 \
UPLOAD_TARGET_USER=root \
UPLOAD_TARGET_PASS=your_password \
UPLOAD_WEB_ROOT=/var/www \
UPLOAD_PUBLIC_BASE_URL=http://192.168.1.20 \
go run main.go
```

## 前端使用说明

1. 右上角进入“连接设置”
2. 选择服务器类型：
   - 当前机器（本机）：适合没有 VPS 的团队
   - 远程服务器（SSH）：适合集中托管
3. 配置根目录与访问地址
4. 通过上传区添加文件并部署
5. 在左侧目录树中管理结构，在文件浏览器中检查结果

## API 概览

- `POST /upload`：上传文件
- `GET /api/settings`、`POST /api/settings`：读取/保存连接设置
- `GET /api/tree`：获取目录树
- `POST /api/tree/folder`：新建目录
- `POST /api/tree/rename`：重命名节点
- `POST /api/tree/delete`：删除节点
- `POST /api/tree/move`：移动节点
- `GET /api/files`：读取文件列表

## 测试

```bash
go test ./...
go vet ./...
```

## 版本

当前版本：`v0.6.1`
