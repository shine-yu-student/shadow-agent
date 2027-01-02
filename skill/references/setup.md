# 环境与排错

## 快速定位

从当前包中解析 scripts/text_tools.py、scripts/instances.py 和 scripts/requirements.txt。若使用 shadow-agent 源码目录中的副本，从 skill/scripts/ 读取。旧版项目的 work/ 只提供基础发送器和依赖清单。若仅有云端资源，将本次需要的脚本和依赖清单按原名放入同一个新建私有临时目录。不要下载其他版本冒充。不需要旧的 WORK_KEY_FILE。不要在技能目录里放私钥或安装依赖。

在具备 Python 3.11+、cryptography 40+ 和 httpx 0.27 至 1.0 之前版本的环境（WebSocket 还需 websockets 15 或 16），直接使用系统 Python。确实缺少依赖时在允许安装依赖的环境运行以下命令，之后以新环境中的 python 替代 python3。

```sh
V="$(mktemp -d)"
python3 -m venv "$V"
"$V/bin/python" -m pip install -r "$(dirname "$S")/requirements.txt"
"$V/bin/python" -B "$S" doctor
```

## 中继配置

配对命令完全离线。新配对用 `--relay "$RELAY"`，或用发送端环境变量 `SHADOW_RELAY_URL`。前者优先。只用用户指定的 HTTPS 根地址，不带端口、账号、路径、查询或片段。没有配置时 `doctor` 仍可做离线自检并返回 `relay=null`，此时需先获取用户的公开地址再配对。

Vercel 部署使用 server/ 和 Private Blob，用户在 Vercel Production 及本机设置同一 PROBE_KEY。常规 SA1 配对不需要 WORK_PUBLIC_KEY。中继侧省略 SHADOW_RELAY_URL 时支持单层 *.vercel.app，设置后仅接受配置的地址。自定义域名需要在中继侧也设置此变量并重新部署。在 GTK 设置里保存相同地址。更改地址只影响新连接。现有连接按原地址继续。旧版 0.19.0 中继仍支持原地址的 SA1 配对。

若任务要求核对服务，检查所选中继的 /health.json，0.21.0 应返回 pairedReady=true、textTools=3、pairing=1。旧版无 pairedReady。此检查不代表设备在线。若需共享文档，先在 GTK「文件」页选择「共享副本」，再授权。

## 本机设置与后台

从应用菜单打开 Shadow Agent，左侧「设置」可切换跟随系统、浅色或深色，调整字号和紧凑布局、选择是否恢复上次选中的 Agent。恢复上次选择不会自动配对。设置和项目在重启后保留。从 0.20.0 升级需先确认中继地址并在本机重新输入一次旧版未绑定的口令，默认首次成功连接后保存，关闭记住口令会删除已保存的文件。

在本机「设置」里选择系统环境代理、直连或无凭据的 HTTP、HTTPS、SOCKS5 代理，修改后对新连接生效。最近保存的一组中继地址和 PROBE_KEY 默认以明文保存在 `~/.local/share/io.shadowagent.Shadow/probe.key`，文件权限为 0600，可在设置中替换或清除。全局设置和项目保存在默认路径 `~/.config/io.shadowagent.Shadow/settings.json`。自定义 XDG_DATA_HOME 或 XDG_CONFIG_HOME 时跟随相应目录。只在需要时说明位置，勿读取口令、索要或发送这些文件。

默认启动器位于 `~/.local/share/applications/io.shadowagent.Shadow.desktop`，指向工作树的 desktop/dist/shadow-agent。本机应用菜单可重开管理窗口。启动器打开的管理窗口与后台分离。可在本机工作树中用 `./desktop/dist/shadow-agent --status` 查看后台版本、活动连接数与托盘注册情况。隔离项目程序看不到桌面的托盘和控制套接字。提示等待托盘宿主时可检查桌面面板的 StatusNotifierItem 模块。窗口关闭期间需人工处理的请求仍可能超时。

## 无法继续时

| 现象 | 处理 |
| --- | --- |
| process 返回 3 | 程序仍在运行，保存 job.id 并用原目录查询 process status。 |
| admin 返回 3 | 等待本机处理，按原编号查询 admin status。 |
| 配对时 waiting 或退出码 3 | 本次状态尚未发现授权。保留它，等待本机完成。码过期且未激活时才需要换码。 |
| GTK 指纹不同、校验不符 | 不要授权。核对当前对话中的完整公码、所选中继地址和系统时间。 |
| 配对码已被使用 | 用本对话该指纹对应的 P 查询 status。已开启则用 check 核实设备签名，未确认的写入先核对结果。已结束的码不可复用，新增实例要单独配对。 |
| 外部目录不支持隐藏或敏感路径 | 只选择任务所需且受支持的普通目录。安装启动器用项目中的本机安装脚本，无需添加隐藏的应用目录。 |
| 自主运行拒绝隐藏配置目录 | 新版支持本机用户明确选择的普通应用配置子目录（例如 ~/.config/caelestia）；旧版需升级。不要授权整个 home、广泛的配置根或凭据目录。 |
| 重开窗口后显示未连接 | 确认选中了正确项目和 Agent。检查后台是否曾退出，勿覆盖仍在线的其他实例。 |
| 401、403 | 停止。检查版本和本机授权。不得索要或尝试其他凭据。 |
| 404 | 确认生产地址正确且支持 /api/text/v3。 |
| 等待重连 | 网络中断时，若桌面显示「等待重连」，保留该实例的私有状态和指纹。支持空闲自动重连的设备会在原租约内重试；用户也可选中该 Agent 并点「尝试重连」，旧版需要手动点击。恢复后用同一状态验签并重新查询 scope。未确认回执仍按原请求核对，禁止重放写入或重新启动任务。主动断开、授权过期或校验失败不能用重连恢复。 |
| 409、冲突或断线 | 串行操作，先读回最新版本。无法核实时报告结果未确认。 |
| 410、已撤销或会话过期 | 停止并清理本次状态。用户仍需连接时由用户重新授权。 |
| 503、504、超时 | 写入可能已经完成。发送器只会对读取超时重试同一条签名消息，不要自行重复写入。 |
| 状态文件丢失 | 不扫描其他目录找凭据，重新配对。 |

状态有效期与配对码有效期不同。设备已授权后即使 10 分钟已过，0.20.0 起只要后台在线就可续期，0.19.0 需保持 GTK 在线。设备断线后中继最多 5 分钟失效，手动断开立即停止本机处理。配对码和指纹不能直接充当凭据。

## v0.19.0 中继回执排查

记录设备提示的时间、块序号和 HTTP 状态。若有已授权的 Vercel 日志，按时间核对 `shadow_receipt` 的类别与块序号。不要收集口令、会话状态或原文。

| 设备端状态 | 含义 |
| --- | --- |
| 400 | 请求解析或字段检查失败，不能据此认定缓存丢失 |
| 503 | 原请求暂不可用或存储故障 |
| 428 / 412 | 原请求无效 / 标识不匹配 |
| 424 / 422 | 单块摘要不符 / 结果格式或内容无效 |
| 406 | 回执签名无效，停止操作 |

发送端超时与设备端的错误码可能不同。若会话仍可用且已授权核对，串行读回对应文件，与预期内容的 SHA-256 比较。无法确认时保留「结果未确认」状态，由用户核对 GTK 会话目录。不要自动重新写入或换码。

管理员请求要求本机有 /usr/bin/pkexec，桌面会话中有已注册的认证代理，例如 hyprpolkitagent。若未开启「允许管理员请求」或设备既未列出所需操作也不支持草稿，直接告知。认证失败或未出现弹窗时不要在聊天或终端收集密码。


## 可选 Cloudflare Workers / Pages

若用户已部署 Cloudflare 中继，使用他明确提供的 HTTPS 根地址。/health.json 须显示 pairedReady=true、ws=true、textTools=3。桌面端使用 WSS 长连接；在线发送端默认自动协商，SHADOW_TRANSPORT=http 可使用同一中继的兼容 HTTPS。若 WebSocket 发送后回执不明，不得改走 HTTP 重放写入。Pages 入口需绑定已部署的 Durable Object Worker；PROBE_KEY 仅由用户保存在 Worker 和本机。与 Vercel 的配对状态不能混用。自动协商遇到非对象 JSON、损坏的响应或缺少有效 WebSocket 声明时，继续使用同一地址的 HTTPS。强制验证 WSS 时使用 SHADOW_TRANSPORT=websocket。Worker 的 PROBE_KEY 不应写入 Pages、项目源码或聊天。Worker 和 Pages Production 的 SHADOW_RELAY_URL 必须匹配用户选定的正式根地址；Pages 变量在部署前设定，同名变量与 Secret 不能并存。若遇到 409 或中途断开，按上方规则核对未确认文件，不自动重放写入。
