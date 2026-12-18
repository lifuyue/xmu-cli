# xmucli v0.2.3 · 部署和维护签到服务

日常教务查询和本机签到直接运行 `xmucli`。需要手机在电脑离线时主动访问，才部署这里的可选服务。同一 Go 程序在 Debian 12 / systemd 252 上以独立用户运行。进程只监听 `127.0.0.1:18173`。网页、设备验证、临时场次、学校会话和回执归 VPS 管理。HTTPS 入口通过 [Cloudflare Tunnel](tunnel.md) 连接。服务器不开放公网业务端口。

## 已连接服务器的电脑

```sh
xmucli sign server status
xmucli sign server group
xmucli sign pair 我的手机
xmucli sign home
```

手机在 10 分钟内扫码，点「确认配对」，收藏跳转后的首页。后续用同一浏览器访问，无需登录学校，电脑可离线。手机首页在前台每 15 秒读一次服务状态，切回前台也会更新。下拉或点击刷新让 VPS 读取校方当前场次，10 秒内的重复请求会合并。限流、认证退避仍然生效。没有后台消息推送。

| 任务 | 操作 |
| --- | --- |
| 邀请或移除设备 | `sign pair [设备名]` 签发一次性邀请，`sign devices` 查看列表，`sign unpair 设备ID` 立即撤销待用邀请或设备会话。最多 16 项，配对默认 90 天。 |
| 交给现场发起人 | 选课后点右上角的分享图标和「复制本场一次性链接」，或使用 `sign links`。只有这一场的输入权限。 |
| 补查临时课程 | `sign refresh`，稍后用 `sign links`。不会自动提交输入。 |
| 核实本次结果 | 「⋯ → 历史记录」显示最近 30 天内的 12 场匿名回执，`sign results` 显示最近 20 条汇总，`sign server receipts` 显示服务器逐档案记录。 |

签发邀请与日常分享是两种权限。请勿公开粘贴链接、邀请、原始 JSON 或二维码截图。解除设备配对会阻止后续设备请求。此前已主动分享的单场链接会按原时限失效。撤销不影响校方已经收到的操作。

## 增加和移除账号

仅为明确授权、实际到场且课堂允许集中操作的成员启用。同一位现场发起人提供一次输入，其余同场成员无需各自打开链接。每一端分别保存配置。

```sh
xmucli sign add member2                    # 本机交互登录并只同步这份档案
xmucli sign server group
xmucli sign group exclude member2          # 本机暂停参与
xmucli sign server sync -p member2 --yes   # 更新远端参与设置
xmucli sign group include member2
xmucli sign server sync -p member2 --yes
xmucli sign server remove member2          # 只删除 VPS 副本
xmucli auth logout -p member2              # 只删除本机副本
```

`auth` 默认只登录本机。`sign server sync --yes` 逐一更新所有可同步的本机档案，也会重新添加本机仍有的档案。仅更新一个人时用 `-p`。同名异账号拒绝覆盖，相同学号只处理一份。已退出共享者可使用本机 `--self`。同步时学号、密码、可选位置、参与设置和独立的签到中继令牌经 SSH 标准输入发送。密钥文件、本机 Cookie、设备 ID、课表和成绩不随同步复制。服务使用独立会话读取课表。扫码会话或自动续登已暂停的档案无法同步。换密码时可再次执行 `sign add 档案名`。

## 在新 VPS 安装

### 1. 准备

本机安装同版 CLI，运行 `xmucli auth`。预留一个自己的 HTTPS 子域名，先检查 DNS 和旧服务归属。示例中的 `vps.example.org`、`sign.example.org` 需要替换。使用可信渠道核对 SSH 主机公钥指纹，将正确记录存入本机 `~/.ssh/known_hosts`。安装需要管理员权限。日常操作可用 root，或给管理用户配置执行 `sudo -n /usr/local/sbin/xmucli-admin` 的权限。该权限允许管理签到账号和设备，仅授予可信用户。系统时钟须准确。服务器需要访问学校 HTTPS 和隧道网络。

### 2. 安装 Linux 包

在电脑下载与目标 CPU 匹配的 [Release](https://github.com/lifuyue/xmu-cli/releases/latest) 和 `SHA256SUMS`。`uname -m` 为 `x86_64` 时用 `linux_amd64`，`aarch64` 时用 `linux_arm64`。下面的域名仅作示例，使用前请替换。

```sh
host=root@vps.example.org
pkg=xmucli_0.2.3_linux_amd64.tar.gz
grep -F "  $pkg" SHA256SUMS | shasum -a 256 -c - &&
  ssh "$host" 'set -eu
    umask 077
    folder=$(mktemp -d)
    cd "$folder"
    tar -xzf -
    sh ./install.sh
    printf "安装包临时目录 %s\n" "$folder"' < "$pkg"
```

安装脚本会校验 `server.sha256`，只管理下表列出的专用路径。首次安装遇到已有同名用户或非本项目目录就停止。升级保留密钥、配置和上一版本。安装包不包含凭据，可在验证后清理命令显示的临时目录。

| 位置 | 用途 |
| --- | --- |
| `/opt/xmucli/releases/<SHA256>/` | 对应版本的二进制、管理程序和服务单元 |
| `/opt/xmucli/current`、`previous` | 当前与上一个版本的软链接 |
| `/usr/local/sbin/xmucli-admin` | 仅接受固定管理操作的入口 |
| `/etc/systemd/system/xmucli.service` | 服务单元 |
| `/etc/xmucli/vault.cred` | 由本机 systemd 保护的服务密钥 |
| `/etc/xmucli/settings` | 可选的轮询参数，无密码 |
| `/var/lib/xmucli/` | 0700 私有数据目录，配置与加密文件默认为 0600 |

如果从源码安装，在项目根目录构建同一程序，并使用 `deploy/package.sh` 生成服务器最小包。打包机需 Python 3 和 shasum。

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o ./bin/linux-xmucli ./cmd/xmucli
deploy/package.sh ./bin/linux-xmucli ./bin/server.tar.gz
```

### 3. 绑定并初始化

先配置服务，再开启 Tunnel。`--url` 首次使用会在本机建立独立的随机中继令牌。升级已有配对时保留原地址和令牌。使用 OpenSSH 时可以复用别名和 ssh-agent。也可以提供 PEM 或包含单个 PEM 的 ZIP。内置客户端在内存中读取 ZIP，需要真实主机、用户名和端口。该文件须始终能在原位置读取。连接目标和身份文件路径加密保存在本机。

```sh
# 下列两种方式任选一种
xmucli sign connect root@vps.example.org --url https://sign.example.org
# xmucli sign connect root@vps.example.org --identity /path/to/key.zip --url https://sign.example.org

xmucli sign server sync --yes
xmucli sign server group
ssh "$host" 'xmucli-admin check && systemctl enable --now xmucli.service'
xmucli sign server status --json
```

`check` 仅检查课表和当前场次，不生成链接或提交签到。若本机 OpenSSH 未配此身份，可在服务器管理员终端执行引号中的命令。启用后等首次状态落盘，再检查监听和校方连通性。

```sh
# 在 VPS 上运行，Host 换成与 --url 相同的主机名
curl -fsS -H 'Host: sign.example.org' http://127.0.0.1:18173/healthz
ss -lntp | grep 18173
```

按 [Tunnel 手册](tunnel.md) 配置公网，确认 HTTPS 健康检查返回 `version=2` 和 `ready=true`。这个版本号代表网页协议。再用 `xmucli sign pair` 配对自己的手机。

### 4. 参数和故障处理

默认每 6 小时刷新课表，上课前后各 5 分钟、窗口内每 15 秒查一次。启动先检查一次已有开放场次，课外仍可手动刷新。多个重叠课时会合并。调课生效以最新拉取的校方课表为准。日常监听使用每个账号独立的已认证客户端，不启动多个常驻进程。

需要修改时，将以下可选参数写入服务器 `/etc/xmucli/settings`，再执行 `systemctl restart xmucli.service`。

```ini
INTERVAL=15s
PAD=5m
TTL=3m
CALENDAR_REFRESH=6h
```

`INTERVAL` 支持 10 秒至 5 分钟，`PAD` 支持 0 至 1 小时，`TTL` 支持 30 秒至 5 分钟，`CALENDAR_REFRESH` 支持 30 分钟至 24 小时。过期的未使用链接不计为回执，仍开放的课内场次可在下一轮生成新链接。

| 现象 | 检查和处理 |
| --- | --- |
| `idle` | 当前在课外，下一窗口边界为下次开始时间。 |
| `watching` | 课时内正常检查，观察 `last_check`、`checks` 和 `boundary`。 |
| `auth_required` | 验证码、会话冲突或身份异常。不要反复登录，先由本人处理，再用 `sign add 档案名`。 |
| `calendar_error` | 检查教务连通性。短时故障回退到 24 小时内的可用课表，15 分钟后重试。 |
| `rate_limited` | 服务自动退避。不要用循环反复触发刷新。 |
| 远端 SSH 失败 | 检查主机密钥、ZIP 路径、用户和管理员权限。切勿禁用主机校验。 |
| 服务状态过期 | 在服务器执行 `systemctl status xmucli` 和 `journalctl -u xmucli -n 30`。不要将私有日志公开。 |

### 5. 从旧版本迁移

**从 v0.2.1 或 v0.2.2 更新到 v0.2.3** 可直接复用已有 URL、系统密钥、设备登记和隧道。确认当前没有待处理链接后，用新版 Linux 包重复安装步骤。升级本地 CLI。检查服务状态、`sign devices` 和 HTTPS 入口。手机用原浏览器刷新即可。如设备过期或已被撤销，再单独配对。

**从 v0.2.0 迁移** 还需处理入口切换。

先确认当前没有未处理的单场链接，保留原 CLI、配对密钥和旧版发布包。更新 Linux 包后检查回环服务。已有 Worker 自定义域名时先用独立测试域名核实 Tunnel，将正式域名从旧 Worker 解绑，添加指向该隧道的代理 CNAME。核验实际域名的 `/healthz`、设备配对和撤销、`sign demo` 三种输入和回执。确认旧 Worker 没有其他域名、消费者和待处理消息后，再清理项目专用的旧中继及其存储。勿删除仍在使用的正式域名和 Tunnel。

旧脚本保留 `remote status`、`remote group`、`remote sync` 等入口。最新 CLI 中 `remote next` 有场次时显示现有链接，空闲时指向本人设备首页。v0.2.0 客户端的同名操作只会列出有效场次。匿名等待入口已停发。旧链接无法跨迁移恢复，需重新获取。

### 6. 停止、升级和回滚

```sh
systemctl disable --now xmucli.service  # 立即停止并关闭自启
systemctl enable --now xmucli.service   # 重新启用
```

也可独立停止 `xmucli-tunnel.service` 关闭手机访问。升级时使用新包重复安装步骤。已有配置时脚本重启服务，旧链接需要重新获取。若需回滚，在 VPS 上以 root 执行以下命令。请先确认上一版本与当前配置兼容。

```sh
set -eu
cd /opt/xmucli
test -x previous/xmucli
ln -sfn "$(readlink previous)" rollback
mv -Tf rollback current
install -m 0644 current/xmucli.service /etc/systemd/system/xmucli.service
systemctl daemon-reload
systemctl restart xmucli.service
xmucli-admin version
```

回滚只切换 Go 二进制与服务单元。若退至 v0.2.0，还需恢复对应的旧中继和路由，才能恢复当时的手机能力。

应用使用 [systemd 加密服务凭据](https://manpages.debian.org/bookworm/systemd/systemd-creds.1.en.html)和主机密钥。服务器 root 仍可访问运行时密钥，无法抵御整台主机被接管。主机密钥存放在未加密磁盘时，连同该密钥复制整个磁盘也可能恢复数据。避免跨机复制整个密钥与状态目录。迁移到新机器应重新配对，核实新实例可用后停用旧实例，避免双机同时处理同一场次。
