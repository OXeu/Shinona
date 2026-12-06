<p align="center">
  <img src="web/public/shinona-logo.webp" width="64" height="64" alt="Shinona 标志" />
</p>
<h3 align="center">Shinona</h3>
<p align="center">Shinona 是一款可自托管的 Web 应用，用于在沙箱工作区中运行 <a href="https://github.com/sky-valley/pi">pi</a> 智能体。</p>

<p align="center">
  <a href="README.md">English</a> · <a href="README_zh.md">简体中文</a>
</p>

<p align="center">
  <a href="docs/guide.md">使用指南（英文）</a> · <a href="#快速开始">快速开始</a> · <a href="CONTRIBUTING.md">贡献指南（英文）</a>
</p>

<p align="center">
  <a href="go.mod"><img src="https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go&amp;logoColor=white" alt="Go 1.27.4" /></a>
  <a href="web/package.json"><img src="https://img.shields.io/badge/Vue-3-42b883?logo=vuedotjs&amp;logoColor=white" alt="Vue 3" /></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-Apache_2.0-blue" alt="Apache 2.0 许可证" /></a>
</p>

## 预览

![Shinona 的会话侧栏、智能体对话和工作区面板](docs/assets/preview.webp)

## 功能

- 按项目管理多轮会话，实时查看智能体回复和工具输出，并从已保存的步骤恢复中断的运行。
- 同一项目的会话共享 E2B 沙箱或 SSH 主机上的 Docker 容器，可使用交互式终端、浏览文件和查看 Git 变更。
- 接入 OpenAI 兼容的模型接口，并在输入区选择 MCP 服务。
- 使用 OpenID Connect 登录，界面提供英语、简体中文和香港繁体中文。

## 快速开始

安装 Go 1.27.4 或更高版本、Make、默认启用 SQLite 的构建所需的 C 编译器，以及带 npm 的 Node.js 24.11 或更高的 24.x 版本。也支持 Node.js 22.18+ 的 22.x 版本和 Node.js 26+。

1. 注册 OpenID Connect 客户端，回调地址设为 `http://127.0.0.1:5173/auth/oauth/callback`。在仓库根目录的 `.env` 中设置 `SHINONA_OAUTH_ISSUER`、`SHINONA_OAUTH_CLIENT_ID` 和 `SHINONA_OAUTH_CLIENT_SECRET`，然后启动 API。

   ```sh
   make common
   go run ./cmd/shinona
   ```

2. 在另一个终端中安装前端依赖并启动前端。

   ```sh
   make bootstrap
   npm --prefix web run dev
   ```

3. 打开 [http://127.0.0.1:5173](http://127.0.0.1:5173) 并登录。全新安装时，首位成功登录的用户自动获得管理员权限。
4. 在**设置 → 模型**中填写 OpenAI 兼容的 API 地址和密钥。获取模型列表后，选择默认模型。
5. 使用 E2B 时，在**设置 → 沙箱**中填写 API 密钥。自托管 E2B 还需填写控制平面地址。使用 SSH 时，在**设置 → SSH 服务器**中添加 Docker 主机，然后在项目的**管理沙箱**菜单中选择该主机。

OIDC 账号预建、旧版升级、局域网预览、MCP 和工作区配置见[使用指南（英文）](docs/guide.md)。启动环境变量见 [.env.example](.env.example)。

## 部署

Shinona 在同一进程中提供 HTTP 服务并运行内嵌的步骤工作程序。[Dockerfile](Dockerfile) 使用 `CGO_ENABLED=1` 和 `-tags embedweb` 构建支持 SQLite 的 Linux amd64 二进制文件。
使用 Docker 部署时，可通过 [docker-compose.ab.yml](docker-compose.ab.yml) 接入 router-ab。`SHINONA_DATABASE` 默认为 `/data/shinona.db`，存储在 `shinona-data:/data` 卷中。
配置 router-ab 的 `volumeCopies` 和 `sqliteCopies`，可在 A/B 槽位之间在线创建 SQLite 快照。`SHINONA_DATABASE` 也支持外部 MySQL 或 PostgreSQL 数据库 URL。详见[部署指南（英文）](docs/guide.md#deploy)。

## 星标历史

[![Shinona 的 GitHub 星标历史](https://api.star-history.com/svg?repos=OXeu/shinona&type=Date)](https://www.star-history.com/#OXeu/shinona&Date)

## 许可证

Shinona 采用 [Apache License 2.0](LICENSE)。
