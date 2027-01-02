# Shadow Agent Cloudflare WebSocket relay（可选）

Vercel 中继保持原样。此目录提供 Cloudflare Durable Objects + WebSocket 的新中继以及可选 Pages Functions 入口。Worker 和 Pages 共享同一个 Durable Object 类与签名协议。它们不需要 Vercel Blob、R2、KV、外部 Redis 或额外数据库。

## 架构与资源

- 本机桌面端发现中继返回 ws=true 时，使用长期 WSS 连接。监听请求保存在 WebSocket attachment 中；空闲时 Durable Object 可以休眠，不需要每 12 秒启动 HTTP 长轮询。
- 在线发送端默认自动尝试 WSS。仅能使用 HTTPS 的在线环境可走同一 Durable Object 的兼容 HTTP discover/call 入口，设置 SHADOW_TRANSPORT=http 强制使用 HTTPS。设置 SHADOW_TRANSPORT=websocket 可强制测试 WSS（连接失败不自动发送命令）。
- 每 Agent 公钥和规范化中继域名有独立 Durable Object 命名空间。握手、请求、回执仍进行 Ed25519 签名与校验；设备使用本机 PROBE_KEY 完成开启，随后使用受限会话 bearer。所有数据帧仍沿用 v3 签名的 JSON/Base64 格式，并未宣称 P2P 或端到端加密。
- SQLite 仅保存会话、序号、已签名请求的摘要和最近回执元数据，不保存文件正文、图像、stdout 或完整数据块。已执行但回执不明的请求仍占用原序号，不会自动执行第二次；休眠后若旧回执缓存丢失，按未确认处理。真正的连接断开时需要按协议恢复或重配对。
- Hibernation 不承担无限免费保证：Durable Objects 每日请求、duration、SQLite rows read/write 都有免费层配额，依实际工作量观测；不要从命中配额的中继无缝转移未确认写入。
- 对外请求由 Worker/Pages 路由到 Durable Object，所有路由/消息异常返回有界、无正文日志的错误，避免把未捕获异常直接交给 Cloudflare。/health.json 会报告 pairedReady、ws、textTools。
- Pages 只能绑定 Durable Object，不能部署其类，因此底层仍需部署一次 Worker。选择一个正式 HTTPS 域名，不能在同一配对中切换 workers.dev 与 pages.dev。

官方文档：[Pages DO 绑定](https://developers.cloudflare.com/pages/functions/bindings/)、[WebSocket Hibernation](https://developers.cloudflare.com/durable-objects/best-practices/websockets/)、[Durable Objects 计费](https://developers.cloudflare.com/durable-objects/platform/pricing/)、[1101 与异常排查](https://developers.cloudflare.com/workers/observability/errors/)。

## 会话保活参数与免费额度

- `wrangler.toml` 的 `[vars] SHADOW_LEASE_MINUTES` 控制中继允许的滚动租期（整数 5–1440 分钟，默认 30；无效值回退默认）。修改后重新部署现有 Worker 即可，Pages 入口无需重建。初始租约仍为 5 分钟以兼容旧桌面端，配对码仍有 10 分钟有效期。
- 仅已认证设备在当前序号监听时可续租；剩余不足配置租期的 2/3 时续期。设备每次收到新的有效续租期限后，在断线恢复时以此期限为准；旧中继仍使用旧的恢复上限。退出、撤销或明确过期均不会自动恢复授权。 为兼容旧在线发送器，工作端 discover / status 返回最多约 13 分 45 秒的可刷新观察期，而不是实际租期；本机设备收到的已认证续租确认返回真正的续租期限。
- 桌面设置的「自动重连间隔」为 5–300 秒（默认 60 秒），仅在连接故障后生效，正常在线不会不断创建 WebSocket。协议 Ping 不产生计算请求。空闲时约每 14 秒一次监听，全天每 Agent 约 6171 条周期监听消息；30 分钟租期的续租确认会触发约 144 次额外订阅，合计约 6315 条入站消息（约 316 次计费请求）；30 分钟租期约每 10 分钟写一次状态和 Alarm。实际用量还取决于文件操作、Agent 数量、执行时间、重连及其他 Workers。请以 Cloudflare 计费面板为准。
- 不建议将租期设为极长值或将重试间隔设为过短值；长租期意味设备断开后原授权状态被保留更久。收到 401/403/410 时仍会停止重连。

## 本地离线配置和测试

需要 Node.js 和 npm。以下命令只构建和测试，不登录、不部署：

    cd server/cloudflare
    npm ci
    npm test

测试会用 Wrangler dry-run 构建 Worker 和 Pages，再使用 Miniflare / workerd 验证两条入口的签名、隔离、去重、数据传输、休眠后的订阅与撤销。运行测试时会使用随机测试口令，不接触你的生产 PROBE_KEY。中间产物在 build/。

## 部署方式 A：直接 Worker

1. 在 Cloudflare Dashboard 登录，确认使用 Workers Free 并开通 SQLite Durable Objects。或者在本机执行 npx wrangler login。
2. 在 server/cloudflare 下运行 npx wrangler deploy --config wrangler.toml。记录 Worker 的正式 HTTPS 根地址（例如 https://your-relay.account.workers.dev）。
3. 交互执行 npx wrangler secret put PROBE_KEY --config wrangler.toml，填写随机生成的 64 位小写十六进制口令。若沿用自己的已知口令，只在本机输入，勿写入源码。执行 npx wrangler secret put SHADOW_RELAY_URL --config wrangler.toml，输入步骤 2 的 HTTPS 根地址。
4. 打开该根地址的 /health.json，须看到 version 0.21.0、pairedReady true、ws true。然后在本机 Shadow Agent 设置中保存这个根地址并输入匹配口令，为该新中继生成新配对码（原 Vercel 配对不复用）。

## 部署方式 B：Pages 入口（推荐给偏好 Pages 的用户）

1. 仍先在 server/cloudflare 部署上述 Worker，这次只为提供独立 SQLite Durable Object 类 Relay，保持脚本名 shadow-agent-relay。将 Worker 的 PROBE_KEY 设置为你的口令。
2. 在 Cloudflare Pages 创建项目 shadow-agent-pages（或改用自己的名，并同步调整 pages/wrangler.toml）。正式域名例如 https://shadow-agent-pages.pages.dev。将 Worker 的 SHADOW_RELAY_URL 设置为这个 **Pages** 根地址，而不是 workers.dev 地址。
3. 进入 pages/。使用 Dashboard 或 Wrangler CLI 部署 public/ 与 functions/。例如：

       ../node_modules/.bin/wrangler pages deploy public --project-name shadow-agent-pages

   pages/wrangler.toml 已将 RELAY 绑定到 shadow-agent-relay 的 Relay 类。若使用 Dashboard，请在 Production 的绑定中添加同名 Durable Object。还需要设置 Pages Production 变量 SHADOW_RELAY_URL 为和 Worker 相同的 Pages HTTPS 根地址（Dashboard 或 wrangler pages secret put SHADOW_RELAY_URL --project-name shadow-agent-pages）。Pages 不必保存 PROBE_KEY。
4. 检查 Pages 域名的 /health.json；HTTP 200 且 pairedReady/ ws true 后才进行配对。若选用 Preview 域名，也必须在 Worker 和 Preview 配置相同 HTTPS 根地址；不要把 Preview 与 Production 混在一个会话。
5. 该功能不要求修改或关闭旧 Vercel 部署。若 WSS 被在线运行环境的代理拒绝，在线发送端可使用 HTTPS；本机端需要能够建立到该 Cloudflare 域名的 WSS。不要把不同的中继当作同一个配对。

## 故障排查

- 403 wrong_origin：两端保存的 HTTPS 根地址必须和 Worker/Pages SHADOW_RELAY_URL 完全一致；不能有端口、路径、尾随斜杠或另一域名。
- 503 relay_binding_missing：Pages Production 尚未绑定 RELAY，或 Worker 尚未部署 Durable Object。
- 503 not_configured：Worker 的 PROBE_KEY 或根地址未配置。
- 409 device_not_waiting / busy：设备未订阅或正在处理上一条请求；先核对签名会话状态，不重新发送未确认的写入。
- 1101：先使用 Wrangler logs / Cloudflare Dashboard 查看 Worker 日志；记录错误标签和时间，不记录凭据或文件内容。优先运行 npm test；不通过不要部署。
- WebSocket 在服务部署或网络变动后可能断开。先查原会话状态，若有未确认写入，检查实际状态再决定。禁止自动改用另一个中继重放命令。
