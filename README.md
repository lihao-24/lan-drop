# 文件传输助手 · lan-drop

在同一局域网的 Mac、Windows 和 iPhone 之间传文字、截图及文件。一个 Go 容器同时提供网页、API 和 WebSocket，SQLite 保存消息索引。

## 启动

```sh
docker compose up -d --build
```

访问 `http://192.168.3.7:8090`。在本机也可用 `http://127.0.0.1:8090`，右上角「扫码连接」仍会显示局域网地址。将 `.env.example` 复制为 `.env` 可按需覆盖配置。

| 配置 | 默认值 | 用途 |
| --- | --- | --- |
| `LAN_HOST` | `192.168.3.7` | 本机打开时，用于生成扫码地址的局域网 IP 或主机名 |
| `RETENTION_DAYS` | `7` | 未置顶消息保留天数 |
| `MAX_STORAGE_BYTES` | `21474836480` | 已发布附件的容量上限，超出后从最旧的未置顶消息开始清理 |
| `ACCESS_PIN` | 空 | 设置后，设备须输入 PIN 才能读取或发送消息 |

消息和文件持久化在 `./data`。上传的临时文件独立计量，未完成的上传在 24 小时后清理。容量不足时先检查置顶附件占用。默认地址使用 HTTP，供家庭局域网使用。

## 使用

- 输入文字后按 Enter 发送，Shift+Enter 换行。
- 粘贴图片或用按钮选择附件后，可一起填写说明再发送。设备设置可开启粘贴图片直接发送。
- 拖入多个文件会立即开始分片上传并合为一条消息。多附件可逐个下载，也可打包下载 ZIP。
- 置顶可保留消息。删除会同步到其他设备，并移除原文件和缩略图。

## 开发

```sh
go test ./...
cd web
npm ci
npm run build
```

可在项目根目录运行 `go run .`，默认从 `web/dist` 提供网页。前端开发可在 `web/` 运行 `npm run dev`，Vite 将 `/api` 代理到本机 `8090`。

后端逻辑位于 `internal/drop/`。前端 API 和上传协议位于 `web/src/api/`，实时同步及输入行为位于 `hooks/`，界面位于 `components/` 和 `App.tsx`，主题变量位于 `styles/tokens.css`。
