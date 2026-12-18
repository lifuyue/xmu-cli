# 签到中继

这个目录部署一个 Cloudflare Worker 和一个 SQLite Durable Object 类。生产域名在构建时从环境变量读取。同域提供页面和短时消息接口，浏览器不需要认识任何厦大 API。

## 现有电脑

本机中继由 `xmucli config show` 的 `relay` 字段确认。可用以下命令检查连接。

```sh
xmucli doctor
xmucli sign demo
xmucli sign demo qr
xmucli sign demo radar
```

在终端保持活动时，用手机扫描终端二维码或打开整条链接。演练模式的数字输入可用 `0012`，扫码演练可粘贴 `{"courseId":1,"rollcallId":1,"data":"sample"}`。演练只验证设备之间的传输，永远不会调用校方签到接口。

使用本机分享时先运行 `xmucli sign list`，再执行 `xmucli sign share --id 场次ID`。未开放时可以在已部署的 VPS 上提前预留等待入口。CLI 不需要开放本地端口。

## v0.2 常驻服务与等待入口

见 [VPS 部署指南](../deploy/README.md)。已绑定机器可以执行 `xmucli sign links` 获取当前场次或 `xmucli remote next` 提前预留一次等待入口。标准分享和等待入口都由 VPS 持有主机权限，Cloudflare 无需登录课程中心，也不需要 Cron 触发器。

等待入口的 `reserve` 由持有令牌的执行端发起，最长保留 2 小时。等待阶段只保存状态和截止时间。网页可用限时票据读取状态，不能直接发送输入。VPS 发现新场次时通过 `handoff` 一次性交接加密的场次入口，网页解密后直达输入页，有多场时先选场。正式会话仍独立验证有效期，只接受一份输入。等待入口不能被重复交接或延长正式会话。

网页仅在前台时每 5 秒检查等待状态。服务端对已经生成的正式链接每 1.1 秒检查输入，到期停止。过期仍无输入时不会循环创建新房间。可用 `remote refresh` 手动补查，用 `remote revoke` 撤销尚未交接的入口。不要公开分享等待链接。

## 初次自托管

已有服务无需重新执行。仅在你控制的空闲域名上操作。使用独立的中继令牌，不能用学校密码、Cookie 或 Cloudflare API Token 代替。

1. 安装 Node.js 22.23+、24.22+ 或其他受本项目 `cf` 版本支持的运行时。进入 `relay/`，执行 `npm ci`。用 `cf` 登录拥有目标域名的 Cloudflare 账号。
2. 执行 `export XMUCLI_RELAY_HOST=sign.example.org`，将示例域名替换为自有主机名（不含协议）。可选 `XMUCLI_WORKER_NAME`，默认 `xmucli-sign`。用 `cf dns records list --zone 你的域名 --name 你的子域名` 排除现有记录冲突。域名绑定由 [Workers Custom Domains](https://developers.cloudflare.com/workers/configuration/routing/custom-domains/) 完成。
3. 运行 `npm test`、`npm run build` 和 `npx cf deploy --prebuilt --dry-run`。核对 Worker、域名、Room、可观测性以及关闭的开发域名配置。
4. 初次部署使用下面的命令生成独立随机令牌，写入 Worker Secret，再将同一令牌通过管道送入本机 CLI。将示例地址替换为自己的地址。脚本依赖 POSIX shell、Node.js 及 PATH 中的 `xmucli`，不输出令牌。

```sh
(
  set -eu
  umask 077
  endpoint="https://$XMUCLI_RELAY_HOST"
  secret_dir=$(mktemp -d)
  trap 'rm -f "$secret_dir/relay.json"; rmdir "$secret_dir"' EXIT
  node -e 'console.log(JSON.stringify({HOST_TOKEN:require("node:crypto").randomBytes(32).toString("hex")}))' > "$secret_dir/relay.json"
  npx cf deploy --prebuilt --secrets-file "$secret_dir/relay.json"
  node -e 'process.stdout.write(require(process.argv[1]).HOST_TOKEN)' "$secret_dir/relay.json" |
    xmucli config relay --url "$endpoint" --token-stdin
)
```

更新现有代码时也要设置相同的 `XMUCLI_RELAY_HOST` 和服务名，再运行 `npm run deploy`，无需重新生成密钥。若需多设备创建链接，使用自己的密码管理器保存中继令牌，在各设备通过标准输入配对。令牌丢失时可轮换并重新配对，旧链接随之失效。密钥与登录档案独立，`auth logout` 不会撤销 Worker。

## 协议和限制

1. 本机随机生成 256 位内容密钥，取其 SHA-256 前 16 字节作为房间 ID。密钥随 URL fragment 传给手机。浏览器在读入后移除地址栏中的 fragment。持有链接即有当次输入权限，不能贴进公开日志。
2. `start` 只接受持有创建令牌的 CLI。Worker 返回带时限、绑定房间的签名票据。手机的票据只可调用 `view`、`send`，不能访问主机的 `inbox`、`finish`、`cancel`。
3. 目标、输入、回执各用独立随机 nonce，以 AES-256-GCM 加密。附加认证数据区分版本、房间和方向。服务器只接收密文、时效和路由信息。手机在本地识别二维码，不上传相机画面或截图。使用雷达时需要主动授权定位。
4. 输入窗口为 30 至 300 秒。Durable Object 串行处理状态转移，第一份输入成功后拒绝重复提交。交付后最多再保留 60 秒，生成回执后最多 45 秒。所有读取都检查截止时间，过期状态由 [Durable Object Alarm](https://developers.cloudflare.com/durable-objects/api/alarms/) 清除。
5. 本机或 VPS 在提交前按档案重新检查课程、场次和方式，然后分别发起学校请求。中继不接触学校账号、密码、参与者名单或 Cookie。移动端只展示同场人数与合计结果。端到端加密无法防止已被篡改的前端读取表单，请使用自己信任的部署。Cloudflare 仍可处理网络请求的 IP、时间和房间标识等元数据。

`npm run test:live` 仅在已经连接中继的机器上手工运行，使用本机 `xmucli sign demo` 测试三种输入和取消。可用 `XMUCLI_BIN` 指定二进制。测试会产生少量 Cloudflare 请求，不访问学校。解码器使用 [jsQR](https://github.com/cozmo/jsQR)，许可见 [NOTICE.txt](NOTICE.txt)。
