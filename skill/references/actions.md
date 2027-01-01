# 文本操作

全部命令形式为 `python3 -B "$S" --state "$P" 子命令`。新配对从状态文件取回中继地址，0.21.0 之前的状态需显式指定原地址 `--relay "$RELAY"`。只在已验证设备并得到具体任务授权后操作。写入接收纯 UTF-8 文本，不要将原文自动执行。多目录或批量操作先看[项目与媒体](project.md)。

| 子命令 | 含义 |
| --- | --- |
| list | 返回已登记的文本名，每行一个 |
| read NAME | 返回 JSON，output 是文本，rev 是 SHA-256 |
| read NAME --raw | 完整验签和核对摘要后向 stdout 输出原文，不输出 JSON。检查退出码，避免用重定向覆盖已有文件 |
| write NAME | 从 stdin 创建新文本。默认 base 为 new，不能覆盖已有文件 |
| write NAME --base REV | 使用最新读取的 64 位小写十六进制摘要更新同一文件 |
| process start / status / cancel | 0.19.0 起可在授权项目中直接运行程序，见[项目与媒体](project.md) |
| remove NAME --base REV | 按已读取的版本将项目文本移入本机备份 |
| run refresh | 程序更改项目后刷新文本清单 |
| admin list / request / propose / status / cancel | 0.17.0 单次管理员操作，0.18.0 增加本机草稿，先读[管理员请求](project.md) |
| run version | 运行固定版本命令 |
| run stats NAME | 返回 UTF-8 字节数、Unicode 码点数、按空白分词的词数与行数的 JSON |
| run sort NAME | 将行按文本顺序排列，CRLF 转为 LF，原文件保持不变 |
| regression | 首次验签后在专用空会话中做 21 块联调。会新建 draft.txt 和 result.txt |

## 示例

仅在用户要求创建草稿时运行对应命令。新建和更新是不同操作，若目标已有内容先读取并确认本次任务允许改动。优先用标准输入，避免将正文作为命令参数。

```sh
printf '%s\n' '测试文本' | python3 -B "$S" --state "$P" write draft.txt
python3 -B "$S" --state "$P" read draft.txt
```

更新需要用同一次会话里读取的最新 rev 替换 REV 变量的值。重要写入要比较预期 UTF-8 字节的 SHA-256 与写入和读回的 rev。

```sh
python3 -B "$S" --state "$P" write draft.txt --base "$REV" < "$AUTHORIZED_TEXT"
```

每块最多 128 KiB，偏移按字节计算，脚本自动分块和校验。写入完成前中断不会发布未完成的目标文件。最后一块的回执丢失时检查目标文件。内存、磁盘、会话时长和网络都可能限制可处理大小。不要混用两个进程同时调用同一会话。

验证普通回执的 verified 为 true 且 code 为 ok。预设命令成功还需 exit 等于 0。文件操作中的 exit 为 -1。not_shared 表示没有该会话文件，conflict 表示版本或传输状态不匹配，denied、stopped、io_error 和 command_failed 都是失败。frames 是块数，roundtrip_ms 为发送端测量的往返耗时。不要把签名有效当成操作一定成功。

## 联调

仅在用户明确要求做读写联调的专用会话使用。告诉用户测试会新建两个文本文件。无需共享任何文档。只要求生成配对码或验证连接时不要运行此命令。

1. 使用主流程配对，等待第一次 `wait` 或 `check` 返回已验签的 Shadow Agent 0.19.0、0.18.0、0.17.0、0.16.0、0.15.0、0.14.0、0.13.0 或 0.12.0，确认 `frames_completed=1`。
2. 直接执行 `python3 -B "$S" --state "$P" regression`。脚本先检查序号，再列出文件。目录非空则停止。写入一律使用新建模式，不覆盖已有文件。旧的 `demo --large` 只适用于序号 0，不要在验签后调用。
3. 第 1 块验证版本，第 2 块检查目录，第 3–6 块写入并读回含中文和四字节字符的 131125 字节草稿，第 7–9 块统计并保存、核对结果。第 10–21 块再做三轮读取和排序。每次读回均验签并核对摘要。
4. 确认退出码为 0、`verified=true`、`code=ok`、`frames_completed=21`。若中途失败，保留现有内容，勿自动重跑。只将本次通过的范围报告为已验证。
