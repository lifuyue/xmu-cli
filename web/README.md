# 私人签到页

手机在配对后直接访问自己的 HTTPS 首页。访客只打开现场发起人提供的单场链接。两类访问共用一份页面，生产运行时不需要 Node.js。HTML、样式、脚本和扫码库都由 Go 的 `embed` 从 [internal/signweb/public](../internal/signweb/public) 打包。

手机界面参考[厦门大学学生端签到操作图](https://metc.xmu.edu.cn/info/1048/2181.htm)与 [TronClass 学生端使用指南第 14 页](https://project.cgust.edu.tw/var/file/29/1029/img/59/824235742.pdf#page=14)。使用自绘日历、雷达与状态图标。空状态支持下拉和点按刷新，历史记录与设备管理放入右上角菜单。没有嵌入原应用的系统状态栏。

## 入口与权限

| 入口 | 授权 | 范围 |
| --- | --- | --- |
| `/` | 已配对设备 | 查看开放场次、刷新当前列表、选择和分享场次、输入一次、核对近期匿名回执、解除本设备 |
| `/#pair.…` | 一次性邀请，仅本人使用 | 10 分钟内点「确认配对」，服务端随即消费邀请，签发 90 天设备 Cookie |
| `/#…` | 专属单场票据 | 查看该场、提供一份输入、读取简短合计回执。不能访问设备管理和其他场次 |

![首次配对示意，未包含有效邀请](../docs/phone-invite.png)

- 只有本机管理员可经 SSH 签发邀请。设备登记由服务器加密保存，只有令牌摘要长期保留。设备 Cookie 对 JavaScript 不可读。所有写入使用同源 JSON 请求，设备操作还需指定请求头并核对来源。配对和刷新有频率限制。
- 手机不接收校方密码、Cookie、学号、档案名或账号名单。本人可展开按编号显示的核实结果，实名档案映射由管理员经 CLI 核对。访客界面只显示课程、方式、待签人数和合计结果。
- 访客内容密钥保存在 URL 片段中，读取后立即清理地址栏。发送前在浏览器以 AES-GCM 加密，服务端验票并只接收首次合法交付。访客输入、等待回执、已完成状态分别有时限。重启丢弃临时房间，不能从新进程重放旧链接。
- 相机画面与相册原图由本机的 jsQR 处理。只有本次扫码结果进入输入。使用定位时先请求浏览器授权，展示精度后再由发起人提交。
- 页面禁止嵌入和第三方脚本。响应带 `no-store` 和 `no-transform`，避免代理改写登录及签到页，参考 [Cloudflare Web Analytics 说明](https://developers.cloudflare.com/web-analytics/get-started/)。使用者仍需信任自有服务器和 TLS 终止代理。

## 开发

在本目录使用 Node.js 22+。已提交可直接编译的浏览器资源。仅在维护解码器时需要重新生成压缩文件。扫码库许可证见 [NOTICE.txt](../internal/signweb/public/NOTICE.txt)。

```sh
npm ci
npm test
npm run scanner
git diff --exit-code -- ../internal/signweb/public/jsQR.min.js
```

`test/relay.mjs` 只运行 `sign demo`。在已经绑定自己的服务时执行 `npm run test:demo`，会发送少量 HTTPS 演练请求，不会读写学校。可用 `XMUCLI_BIN` 指定待测二进制。

### 本机完整模拟

在本目录安装依赖后，使用以下命令。需要 Go 和已安装的 Chrome。无需真实账号、域名、Tunnel 或公网测试服务。测试启动临时 HTTPS 回环服务器，测试浏览器只为该进程的证书设置公钥指纹。校方请求由测试传输层接收，真实硬件由合成二维码视频流、图片及浏览器定位模拟。

```sh
npm run test:local
```

六场包括访客数字、本人数字、相册扫码、模拟摄像头扫码、现场定位和部分失败。每一场由两份独立测试档案处理。测试结束会检查收到的 12 份请求是否分别匹配期望的身份、设备、场次和输入。

### 可选外部测试域名

`test/phone.mjs` 也可用于 [TestPhoneStage](../internal/signweb/fixture_test.go)。请在隔离环境部署临时测试进程。不要把生产邀请或真实凭据交给浏览器测试。测试需要本地 Chrome，也可通过 `CHROME_BIN` 指定浏览器。下面的命令在同一台测试机上使用，预先将单独的测试域名通过 HTTPS 代理至 `127.0.0.1:18174`。在公网测试时请对入口做必要的访问保护。

```sh
set -eu
umask 077
dir=$(mktemp -d)
export XMUCLI_TEST_ORIGIN=https://sign-test.example.org
export XMUCLI_TEST_INVITES="$dir/invites"
go test -count=1 -timeout=13m -run '^TestPhoneStage$' ../internal/signweb &
pid=$!
trap 'touch "$XMUCLI_TEST_INVITES.stop"' EXIT
for i in $(seq 1 90); do
  if test -s "$XMUCLI_TEST_INVITES"; then break; fi
  sleep 1
done
test -s "$XMUCLI_TEST_INVITES"
node test/phone.mjs < "$XMUCLI_TEST_INVITES"
touch "$XMUCLI_TEST_INVITES.stop"
wait "$pid"
trap - EXIT
unlink "$XMUCLI_TEST_INVITES.stop"
rmdir "$dir"
```

测试使用完全模拟的课表、身份、场次、登录会话、位置和写入回执。输入从私有文件经标准输入读取，日志不打印完整链接。仅在演练环境设置 `XMUCLI_SCREENSHOTS`，指定已有的私有截图目录。
