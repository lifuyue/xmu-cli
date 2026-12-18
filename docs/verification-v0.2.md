# v0.2.3 验证范围

已在 Apple Silicon macOS、Debian 12 amd64 和经 Cloudflare Tunnel 接入的正式域名验证。其他平台完成交叉编译和归档检查。更早的教务、课程查询与作业说明见 [v0.1 验证记录](verification.md)。

## 真实环境

- 使用一份已授权的真实档案。Mac 查询两站、自动续登和读取当天教务课表成功。VPS 通过独立会话获取课表与当前场次。实际观察到课后自动转为空闲，计数保持不变，下一上课窗口自动恢复 15 秒检查。
- 用经过主机指纹校验的 SSH 配对，测试在内存中读取 ZIP 内的 PEM。主程序和隧道分别运行，均未暴露公网业务监听端口。实际验证升级、重启、系统凭据、服务自启、校验和及回退版本的留存。
- 在正式手机入口验证一次性邀请、设备 Cookie、关闭标签页后访问、手动刷新、经 CLI 撤销和撤销后无法继续读取场次。测试设备已移除。测试不展示学号、密码、校方 Cookie、设备令牌和可用链接。
- 新旧两版 CLI 的 `sign demo` 均通过数字、二维码、雷达、密文回执、并发首份输入、拒绝重放和取消演练。旧 Worker 专用缓存已由 VPS 内存中的短时状态取代。页面没有跨站脚本请求，二维码库按需载入。

## v0.2.3 签到请求

三种签到都向 `/api/rollcall/{场次 ID}/` 下的接口发出一次 `PUT`，地址不带查询串。请求体为 `application/json`，均包含字符串 `deviceId`。查询和回查当前场次仍使用 `GET /api/radar/rollcalls?api_version=1.1.0`。

| 方式 | 路径末段 | 除 `deviceId` 外的 JSON 字段 |
| --- | --- | --- |
| 数字 | `answer_number_rollcall` | `numberCode` 为字符串，保留前导零 |
| 雷达 | `answer` | `latitude`、`longitude` 和 `accuracy` 为数值，`altitude` 为数值 `0`，`altitudeAccuracy`、`heading` 和 `speed` 显式为 `null` |
| 二维码 | `answer_qr_rollcall` | `data` 为解析出的字符串，不含原始链接或场次信息 |

- `TestSignHTTPContract` 让真实 CLI 使用临时档案和模拟会话，唯一目标为本机 HTTPS 服务器。验收完整请求地址、方法、会话 Cookie、请求头、字段集合、类型和空值。每个用例按选场、写前复查、单次提交、读回确认的顺序执行。命令行分别测试默认精度 35 米和显式精度 7.5 米。
- 每个档案的 `deviceId` 为独立 UUIDv4，同一档案重新登录时保留。`TestEncryptedProfilesAndLogout` 校验格式、跨档案隔离和重新登录。手机配对凭据与校方请求的 `deviceId` 分开管理。
- 三种方式复用课程中心客户端的请求头。每个档案只使用自己的校方会话。模拟验收能验证客户端如何发出请求，真实课堂是否接受仍以校方记录为准。

## 多账号模拟课堂

所有新增验收均使用隔离数据，未向学校真实提交考勤。模拟传输层没有访问真实校方的后备路径。

- `TestConcurrentSameSessionFanout` 使用三个同场账号和多个干扰档案。模拟学校需等到三份不同请求全部到达才作答，因此串行调用无法通过。数字码、扫码数据及经纬度和精度分别验收。每种输入均触发三份独立请求，且每人有唯一 Cookie、设备标识和肯定回执。已签到、异课、异场、异方式、已退出与重复学号不产生写入。
- `TestMoreMembersThanWorkers` 用七个同场账号验证四路并发上限。七个账号各自完成一次提交与回查。
- `TestRefreshRosterBeforeInput` 模拟首轮只看到一人，下一轮才出现同场另一人。未使用的入口按新名单重新生成，既有票据不会扩大权限。`TestOnlyUnclaimedRosterCanBeWithdrawn` 并发测试已接收的输入不会被更新名单的操作撤回。
- `TestLiveQRFlags` 和 `TestScannerJumpLinks` 覆盖兼容的双布尔标志、压缩二维码和 `_p` 跳转参数。类型不明确、显式手动点名和目标不一致的输入不提交。

`npm run test:local` 在本机 HTTPS 环境启动真实 Go 服务的调度与 Web 组件。用移动尺寸 Chromium 测试配对、撤销、下拉刷新、访客权限、链接重复使用、深浅模式和窄屏。以下每次均由同场两个账号各写一次。

| 场次 | 输入 | 确认结果 |
| --- | --- | --- |
| 访客数字 | 单场链接输入 `0018` | 两人成功，链接不能重复使用 |
| 本人数字 | 已配对设备输入 `0018` | 两人成功，保留前导零 |
| 相册扫码 | 合成的 JSON 二维码图片 | 两人使用同一份签到参数 |
| 相机扫码 | 本地模拟视频流中的压缩二维码 | 两人成功，识别后关闭视频流 |
| 雷达 | 合成定位和 18.375 米精度 | 页面显示约 18 米，两个账号均提交 18.375 米 |
| 部分失败 | 模拟学校拒绝第二个账号 | 一人核实，一人未确认，历史记录可展开 |

六场共 12 次预期写入，无额外提交。尚未用多名真实学生、真实课堂动态码、实体相机或 GPS 验收。实际结果以学校回查为准。

## 回归与排障

```sh
go mod verify
go test -race -count=1 ./...
go vet ./...
go build -trimpath -o ./bin/xmucli ./cmd/xmucli
cd web
npm ci
npm test
npm run test:local
npm run scanner
git diff --exit-code -- ../internal/signweb/public/jsQR.min.js
```

演练和浏览器测试的运行条件见 [手机端开发说明](../web/README.md)。单元测试还覆盖不同课程、同名异场、重复学号、身份变更、退出共享、已签、场次关闭、超时、校方限流、档案锁及设备授权撤销。

- `--dry-run`、`demo`、`event=ready` 和成功交付手机输入均不能证明真实签到成功。使用 `--json` 时核对每条 `verified` 及 `meta.warnings`。
- `PARTIAL_CHECKIN` 或 `UNVERIFIED` 可返回退出码 6，错误响应附带已知逐人结果。VPS 使用 `sign server receipts`，本机使用 `sign receipts`。对不确定的结果先核对学校记录。
- 保存写入意图后若程序中断，保留 `sending` 或 `unverified` 防止再次自动写入。后续读到肯定的校方记录时更新。本机和 VPS 的写入锁与回执互相独立，每次只选一个执行端。
