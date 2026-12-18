# xmucli v0.2 · VPS 部署和维护

适用于 Debian 12 和具备 systemd 252、systemd-creds 的 Linux 主机。服务以独立的 `xmucli` 系统用户运行，不监听公网端口。SSH 只负责安装与管理。校历、登录、课表、场次请求和回执核实由 VPS 主动发起。Cloudflare 只提供网页和短时加密缓存。

## 已配对的电脑

无需重复安装。先从电脑确认服务状态、参与档案和当前入口。

```sh
xmucli remote status
xmucli remote group
xmucli sign links
xmucli remote next
```

- `remote next` 在场次开放时直接返回现有链接。没有场次时会预留一个最长两小时的等待入口。用手机提前扫码，电脑可以离线。打开页面即可查看下一批场次，多个场次由现场发起人选定。它不会连续订阅后续课堂。未交接前重复运行会得到同一个入口。
- `sign links` 与 `remote links` 都只显示当前仍有效的链接。正式输入窗口默认 3 分钟，校方结束签到会提前失效。临时课程或链接已过期时运行 `remote refresh`，等服务完成一次检查后再取链接。不会重放手机输入。
- `remote revoke` 撤销等待入口，不能撤回已经交给浏览器的正式场次链接，也不会撤销校方已经收到的提交。
- `remote results` 查看最近 20 场汇总，`remote receipts` 查看每个档案的写入记录。若结果待核实，先查课程中心，避免重复提交。
- 服务不会主动发送邮件或聊天消息。等待页只在前台检查，手机系统可能暂停后台标签页，回到页面后会重新检查。不要公开分享完整链接。

## 新增和撤销档案

仅添加明确授权、实际到场且课堂允许集中操作的档案。账号标识、密钥和位置不要写入仓库、Shell 命令、通知日志或 URL。

```sh
xmucli auth -p member2 --sync            # 交互登录后只同步这一份
xmucli remote group                      # 查看远端脱敏名单
xmucli sign group exclude member2         # 本机退出共享，保留个人查询
xmucli remote sync -p member2 --yes       # 同步该档案的参与设置
xmucli sign group include member2         # 本机恢复参与
xmucli remote sync -p member2 --yes
xmucli remote remove member2              # 删除 VPS 上该档案的凭据和会话
xmucli auth logout -p member2             # 单独移除本机副本
```

两端独立，普通 `auth` 只在本机登录，`auth logout` 不删除 VPS 副本。`remote sync --yes` 会逐一更新所有本机档案，也会重新添加本机仍然存在的档案。只想更新一个人时传 `-p`。同名异账号拒绝覆盖。已退出共享的档案仍可用 `--self`。相同学号的重复档案只选一个，按档案名排序。

同步前确认目标主机由自己控制。同步使用 SSH 加密标准输入，传输所选档案的学号、密码、可选位置、参与设置和独立的中继令牌。密钥文件、本机 Cookie、设备 ID、课表与成绩不会随同步复制。新账号在服务器独立核实身份，服务重新获取其课表。仅有扫码会话或自动续登已暂停的档案无法同步。换密码时再次运行 `xmucli auth -p 档案名 --sync`。

## 在新 VPS 安装

### 1. 准备环境

在可信网络核对 SSH 主机公钥指纹，将正确的主机记录存入本机 `~/.ssh/known_hosts`。可使用 root，也可以为管理员配置允许执行 `sudo -n /usr/local/sbin/xmucli-admin` 的权限。无需开放额外入站端口。出站需能访问学校 HTTPS 域名和自己的中继。系统钟须准确，排课计算固定使用北京时间。

确认本机已运行 `xmucli auth`，已按[中继说明](../relay/README.md)配对。新建的中继必须先部署支持 `reserve` 与 `handoff` 的 v0.2 网页。仅升级 VPS 不需要轮换已有令牌。

### 2. 安装 Linux 包

在电脑下载与目标 CPU 匹配的 [Release](https://github.com/lifuyue/xmu-cli/releases/latest) 和 `SHA256SUMS`。`uname -m` 为 `x86_64` 时用 `linux_amd64`，`aarch64` 时用 `linux_arm64`。下面的域名仅作示例，使用前请替换。

```sh
host=root@vps.example.org
pkg=xmucli_0.2.0_linux_amd64.tar.gz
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

在电脑任选一种方式。使用系统 SSH 时可以复用 SSH 别名、ssh-agent 和现有配置。使用 `--identity` 时请传实际的主机名或 IP、用户名和端口，可指定 PEM 或仅含一个 PEM 的 ZIP。内置客户端从内存读取 ZIP，不解包到磁盘，不调用远端 shell 执行用户提供的字符串。密钥文件须始终能在本机原路径读取。连接信息加密保存在本机，轮换中继密钥后需要重新 setup。

```sh
xmucli remote setup root@vps.example.org
# 或
xmucli remote setup root@vps.example.org --port 22 --identity /path/to/key.zip
```

```sh
xmucli remote sync --yes
xmucli remote group
ssh "$host" 'xmucli-admin doctor && xmucli-admin check'
ssh "$host" 'systemctl enable --now xmucli.service'
xmucli remote status --json
```

`check` 是只读检查，不创建手机链接或签到。服务第一次读取课表可能需要数秒，等首次状态落盘后再查。若绑定使用 ZIP 且系统 ssh 没有配置对应身份，系统管理命令需在 VPS 的管理员终端执行。配对后的日常操作直接使用 `xmucli remote`。

### 4. 参数和故障处理

默认每 6 小时刷新课表，上课前后各 5 分钟、窗口内每 15 秒查一次。启动先检查一次已有开放场次，课外仍可手动刷新。多个重叠课时会合并。调课生效以最新拉取的校方课表为准。日常监听使用每个账号独立的已认证客户端，不启动多个常驻进程。

需要修改时，将以下可选参数写入服务器 `/etc/xmucli/settings`，再执行 `systemctl restart xmucli.service`。

```ini
INTERVAL=15s
PAD=5m
TTL=3m
CALENDAR_REFRESH=6h
```

`INTERVAL` 支持 10 秒至 5 分钟，`PAD` 支持 0 至 1 小时，`TTL` 支持 30 秒至 5 分钟，`CALENDAR_REFRESH` 支持 30 分钟至 24 小时。页面等待入口和正式场次链接有不同的过期时间。

| 现象 | 检查和处理 |
| --- | --- |
| `idle` | 当前在课外，下一窗口边界为下次开始时间。 |
| `watching` | 课时内正常检查，观察 `last_check`、`checks` 和 `boundary`。 |
| `auth_required` | 验证码、会话冲突或身份异常。不要反复登录，先由本人处理，再用 `auth -p 档案名 --sync`。 |
| `calendar_error` | 检查教务连通性。短时故障回退到 24 小时内的可用课表，15 分钟后重试。 |
| `rate_limited` | 服务自动退避。不要用循环反复 refresh。 |
| 远端 SSH 失败 | 检查主机密钥、ZIP 路径、用户和管理员权限。切勿禁用主机校验。 |
| 服务状态过期 | 在服务器执行 `systemctl status xmucli` 和 `journalctl -u xmucli -n 30`。不要将私有日志公开。 |

### 5. 停止、升级和回滚

```sh
systemctl disable --now xmucli.service  # 立即停止并关闭自启
systemctl enable --now xmucli.service   # 重新启用
```

升级时使用新包重复安装步骤。已有配置时脚本重启服务，旧链接需要重新获取。若需回滚，在 VPS 上以 root 执行以下命令。请先确认上一版本与当前配置兼容。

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

应用使用 [systemd 加密服务凭据](https://manpages.debian.org/bookworm/systemd/systemd-creds.1.en.html)和主机密钥。服务器 root 仍可访问运行时密钥，无法抵御整台主机被接管。主机密钥存放在未加密磁盘时，连同该密钥复制整个磁盘也可能恢复数据。避免跨机复制整个密钥与状态目录。迁移到新机器应重新配对，核实新实例可用后停用旧实例，避免双机同时处理同一场次。
