# v0.2.0 验证说明

验证覆盖 Apple Silicon macOS 客户端、Debian 12 x86-64 常驻服务和 Cloudflare 自定义域名。完整业务范围和退出码见 [v0.1 验证说明](verification.md)。其余打包目标经过交叉编译及归档检查，没有在每一种目标硬件上运行。

## 实测范围

| 检查 | 结果 |
| --- | --- |
| 主机连接 | 使用已有 SSH 主机指纹和内存中的 ZIP 密钥连接。独立服务账号能解密 systemd 下发的 32 字节密钥。状态目录中没有明文主密钥文件。 |
| 真实学校账号 | 使用一份已授权档案，VPS 独立完成统一认证，读取课表和当前场次。监听期间实测 10 分钟内包含起点的 41 次检查，课后缓冲结束自动进入空闲，计数保持不变。 |
| 多档案 | 合成账号验证数字、二维码和雷达，一次输入，匹配到相同课程、场次和方式的档案各执行一次。验证同名异场、已签、关闭、错误身份、重复档案、名单变更与退出共享。 |
| 失败处理 | 多个并发客户端争用同一档案时只写一次。模拟学校拒绝、超时、部分成功、被限流和已签状态晚到。没有自动重放未知结果。 |
| 手机实测 | 在真实 HTTPS 中继与移动尺寸 Chrome 中测试等待、撤销、单场直达和多场选择。通过本地模拟校方响应完成两档案联合演练，前导零保持不变，逐账号回查后手机收到合计人数。真实定位硬件和真实课堂动态码未验收。 |
| 持久化 | 重新配对时保留账号范围，未变化的凭据不反复触发登录。替换系统密钥后，旧密文无法解密。启用、重启和服务状态读取正常。 |

**没有向学校真实提交考勤。** 多账号测试不会使用其他学生的账号。浏览器测试中只有中继上线，身份、场次和考勤写入由模拟服务响应。截图中的课程和数字均为合成数据。真实课堂是否接受输入以学校回查结果为准。

## 离线回归

```sh
go mod verify
go test -race -count=1 ./...
go vet ./...
go build -trimpath -o bin/xmucli ./cmd/xmucli
cd relay
npm ci
npm test
XMUCLI_RELAY_HOST=sign.example.org npm run build
```

## 可选公网演练

以下测试需要本机已配对的中继。只做模拟业务，产生少量中继请求。需要 Node 22.23 或 cf 支持的新版本，浏览器测试还需已安装 Chrome。命令在仓库根目录运行。

```sh
XMUCLI_BIN="$PWD/bin/xmucli" node relay/test/live.mjs
go test -race -tags stage -count=1 -run 'TestProductionRelayWithTwoLocalFixtures|TestPhoneHandOff' ./internal/checkin ./internal/relay
```

公网测试使用本机已有的配对站点。可用 `CHROME_BIN` 指定浏览器路径。需要截图时先创建私有目录并设置 `XMUCLI_SCREENSHOTS`，不要记录有效 URL。

## 结果与恢复

- `--dry-run`、`demo`、`event=ready` 以及等待页面都不能证明考勤成功。
- `--json` 成功时查看每条 `data[].verified`，并检查 `meta.warnings`。场次发现时未能查询的账号会出现在警告中。
- `PARTIAL_CHECKIN` 和 `UNVERIFIED` 均可能返回退出码 6，错误响应的 `data` 中会附有已知结果。优先检查 `sign receipts` 或 `remote receipts`，再按档案查校方历史。
- 保存提交意图后若程序被中断，状态保持 `sending` 或 `unverified`，防止自动再次写入。后续查到当前场次的肯定回执时更新。若场次已从当前列表消失，需查看学校历史记录。
- 本机与 VPS 的写入锁和回执存储独立。每次选定其中一个执行端，避免从两个执行端同时提交。
