# xmu-cli

用 `xmucli` 查看厦门大学的课表、作业、课堂签到和考试安排。Go 单文件程序，日常查询直接访问学校，手机签到可选用独立的 Cloudflare 中继。

个人开发的学生工具，与厦门大学无隶属关系。只使用本人或已明确授权的账号，遵守学校的课堂和课程要求。

[下载最新版本](https://github.com/lifuyue/xmu-cli/releases/latest) · [手机签到](#课堂签到) · [Agent 使用约定](skills/xmucli/SKILL.md) · [验证说明](docs/verification-v0.2.md)

## 快速开始

从 [Releases](https://github.com/lifuyue/xmu-cli/releases) 下载对应平台的压缩包和 `SHA256SUMS`。macOS 选择 `darwin`，苹果芯片选 `arm64`，Intel 选 `amd64`。Linux 和 Windows 同样提供这两种架构。下面以 Apple Silicon 为例，在下载目录校验并安装。

```sh
archive=xmucli_0.2.0_darwin_arm64.tar.gz
grep "  ${archive}$" SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf "$archive" xmucli &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 755 xmucli "$HOME/.local/bin/xmucli"
```

确保安装目录在 PATH 中。也可以在仓库根目录运行 `go build -trimpath -o ./bin/xmucli ./cmd/xmucli`。项目指定 Go 1.27.5 工具链，Go 1.26+ 可自动获取。本机业务命令无需 Node.js、Python 或常驻服务。远程监听按需部署。

```sh
xmucli auth                     # 交互输入学号和密码，密码不回显
xmucli today                    # 今天的课、考试、截止项及近期未读消息摘要
xmucli todo --within 7d         # 七天内截止
xmucli todo --overdue           # 补查本学期逾期未交和状态待核实的作业
xmucli schedule next            # 下一节课与教室
xmucli exam upcoming            # 已排定且尚未结束的考试
xmucli grade gpa                # 当前有效成绩的学分加权估算
```

第一次登录会核实学校返回的身份。后续命令优先复用本地会话，失效后由 CLI 在本机解密凭据并向厦大统一认证续登。Agent 只调用命令，无需读取密码、Cookie 或配置文件。

`xmucli auth status` 本身不会提交密码。看到“待自动续登”时可直接运行普通查询。遇到验证码、凭据被拒或身份不匹配，CLI 会暂停自动尝试，请本人处理后重新运行 `xmucli auth`。修改统一认证密码后也用这条命令更新。

## 按任务使用

| 目标 | 常用命令 |
| --- | --- |
| 今天与本周 | `today` · `tomorrow` · `week` · `inbox --unread` |
| 课程与章节 | `course` · `course semesters` · `course overview 高等数学` · `course chapters 123` |
| 作业与反馈 | `hw list -c 高等数学` · `hw get 12345` · `hw history 12345` · `hw download 12345 -d ./files` |
| 资料与检索 | `material search 复习` · `material sync -c 高等数学 -d ./files --dry-run` · `search 期末` |
| 公告与课堂测试 | `notice list` · `quiz list` · `quiz history 123` · `quiz review 123 456` |
| 课表 | `schedule week 15` · `schedule changes` · `schedule free` · `calendar` |
| 考试与日历 | `exam seat` · `exam pending` · `exam export -o exams.ics` · `schedule export -o classes.ics` |
| 成绩 | `grade list --semester current` · `grade rank` · `grade target --average 85 --credits 30` |
| 培养进度 | `academic credits` · `academic remaining` · `academic courses` · `academic certificates` |
| 教务大厅 | `apps` · `apps 评教`，按当前账号列出官方应用和对应命令 |
| 变化提醒 | `changes all` · `watch sign` · `grade watch --interval 5m`，仅在前台运行 |
| 命令发现 | `services` · `commands sign` · `schema hw.get --json` · `examples grade` · `doctor` |

表中各项前加 `xmucli`。课程可以用 ID、代码或可唯一识别的名称，重名时请选择 ID。时间均按北京时间处理。LNT 可用 `course semesters` 的 ID，教务学期可用 `20261` 或 `2026-2027-1`。

默认表格使用中文。脚本与 Agent 使用稳定的英文字段名，`schema` 可查询位置参数、选项与默认表格字段。

```sh
xmucli commands sign --json
xmucli schema sign.share --json
xmucli todo --pending --sort due --fields course,title,due,status --json
xmucli grade --format csv -o grades.csv
xmucli schedule today --no-cache
```

课程目录和学期缓存 5 分钟，课表缓存 2 分钟。缓存按档案加密，命中时返回 `meta.cached_at`。用 `--no-cache` 强制在线刷新。待办回执、签到状态、考试和成绩实时查询。提交、日历导出、变化检查和监听也会跳过缓存。

## 课堂签到

v0.2 支持同场协作和可选的 VPS 服务。**默认签到范围覆盖所有参与档案，主账号仍用于课表、成绩等个人查询。** 数字码、二维码或现场定位由发起人输入一次，其他参与档案不必各自打开网页。仅限已获授权、实际到场且符合课堂要求的成员使用。同场不代表同名课程，CLI 同时核对课程 ID、场次 ID、签到方式和每个档案的本人状态。

| 提前获取下一场入口 | 多场时选择课程 | 一次确认同场人数 |
| --- | --- | --- |
| ![等待入口](docs/phone-wait.png) | ![选择场次](docs/phone-select.png) | ![模拟课堂两人输入](docs/phone-group.png) |

图中使用合成场次和模拟学校，演示界面不会向学校提交数据。

### 已部署 VPS 时

```sh
xmucli remote status              # 课表窗口、心跳与上次检查
xmucli remote group               # VPS 上的参与名单
xmucli sign links                 # 获取当前场次的手机链接和二维码
xmucli remote next                # 课前提前扫码，等待下一场
xmucli remote refresh             # 手动补查临时课程或已过期的链接
xmucli remote results             # 最近 20 场汇总
xmucli remote receipts            # 逐账号核实结果
```

手机无需网页登录。VPS 常驻，电脑可以关机。没有场次时，`remote next` 生成最长 2 小时的等待入口。页面在前台时每 5 秒检查临时中继，交接后只显示本批场次。可用 `remote revoke` 撤销等待入口。正式链接默认 3 分钟，实际截止时间以校方状态为准。

默认每 6 小时刷新课表。启动先检查当前开放场次，随后在北京时间课前 5 分钟到课后 5 分钟内每 15 秒读取列表。重叠时段合并，网络错误和限流对各账号分别退避。VPS 全程只向外发起请求。Cloudflare 提供网页和临时加密缓存，不保存学校身份，也没有学校轮询任务。

### 本机直接使用

```sh
xmucli sign                        # 汇总所有参与档案当前场次
xmucli sign group                  # 查看本机参与范围
xmucli sign 0123 --dry-run         # 逐个验证，不提交
xmucli sign 0123                   # 唯一匹配的数字场次，保留前导零
xmucli sign 0123 --self            # 只处理当前档案
xmucli sign 0123 --self -p member2 # 只处理指定档案
xmucli sign share --id 123         # 现场手机输入，本机进程要保持在线
xmucli sign qr --image ./qr.png    # 本地识别 PNG 或 JPEG
xmucli sign radar --lat "$LAT" --lon "$LON" --accuracy 20
xmucli sign history 高等数学        # 个人校方记录
xmucli sign receipts               # 本机写入结果
```

- 多场匹配时必须选场，先运行 `sign list`。仅 `-p` 不改变批量范围，单人操作请带 `--self`。签名前请核对人数。若收到授权撤销，请从两端删除对应档案。
- `xmucli config location "$LAT" "$LON"` 设置当前档案真实位置，`--clear` 清除。雷达直接传入的坐标或手机授权定位用于同场同地点成员。未传坐标时分别读取各档案的配置，缺失者跳过并返回失败。请随实际位置变化更新。
- `sign share --json` 的第一行是带有效链接的 `ready`，下一行是逐人结果。成功看每一行记录的 `verified`，不能仅凭 HTTP 响应判断。部分失败会附带 `data`，退出码 6 需要先核对回执。不会自动重放写入。
- 只有持有完整链接的人可以提供当次输入。不要把 URL、二维码截图或原始 JSON 发到公共渠道。`xmucli sign demo number`、`qr`、`radar` 可演练中继，不访问学校。

### 账号与部署

```sh
xmucli auth -p member2 --sync       # 在本机登录并同步该账号至已配对 VPS
xmucli sign group exclude member2   # 暂停本机共享
xmucli remote sync -p member2 --yes # 将档案和参与范围更新到 VPS
xmucli remote remove member2        # 只移除远端档案
```

`auth` 默认只在本机保存。同步会经 SSH 向你控制的主机发送所选档案的凭据、可选位置和中继配置。电脑和服务器的会话、设备标识以及存储密钥互相独立。`remote sync --yes` 未指定 `-p` 时会同步所有可用档案。删除本机档案不会清除 VPS 上的副本，移除成员时请核对两端名单。

详见 [VPS 安装、配对和回滚](deploy/README.md) 与 [Cloudflare 部署](relay/README.md)。

## 作业和成绩口径

`todo` 保留平台的待办来源，结合课程作业和本人提交历史。正式提交、草稿、待交和无法确认分别为 `submitted`、`draft`、`pending`、`unknown`。小组作业缺少本人回执时不推断整组漏交。`--pending` 和 `--overdue` 会额外检查当前课程，`--full` 也纳入已交作业。

```sh
xmucli hw submit 12345 --file report.pdf         # 默认仅预览，未上传
xmucli hw submit 12345 --file report.pdf --yes   # 确认后上传并核实回执
```

`hw draft`、`hw resubmit` 也需 `--yes`。首版仅处理个人作业。小组作业和特殊提交方式请在官网处理。下载尊重教师设置，文件名加上 ID，不覆盖已有文件。

`grade gpa` 使用教务返回的课程绩点按学分加权，`average` 仅使用可见的百分制分数。两者分别报告分母，不把通过制或未公布成绩当成零分。估算不代替教务结论，`grade rank` 只读取已有报告。培养方案中的父组和子组不能简单求和，已选学分也不计为已完成。

## 本机配置与 Agent

- `auth status` 检查两站，`auth status --local` 只看本地，`auth refresh` 用现有凭据重新登录，`auth logout` 删除该档案的本地密钥、凭据、会话、缓存和变化快照。
- 使用 `--profile 名称` 隔离账号，`auth switch 名称` 切换默认档案。需要临时登录时用 `auth login --session-only` 或 `auth login --qr`，仅保存会话。
- 默认配置路径为 `~/.config/xmucli/`，支持 `XDG_CONFIG_HOME` 和绝对路径 `XMUCLI_HOME`。账号和可选默认位置存于私有配置，密码、会话、缓存、变化快照和中继令牌用 AES-GCM 分别加密。macOS 用登录钥匙串，Windows 用 DPAPI，Linux 用 Secret Service 的 `secret-tool`。无钥匙串环境可明确选择 `--store file`，该模式的密钥与密文同机同目录，保护依赖文件权限。
- `--json` 产生含 `ok`、`command`、`data[]`、`meta` 的结果。命令失败时返回非零退出码及 `error`。`watch` 和 `sign share` 等长命令按行发送事件。支持 `--fields`、`--filter`、`--sort`、`--limit` 和 `--format csv`。
- 运行 `xmucli doctor` 检查站点可达性。遇到统一认证的人工验证或单处登录提示时，CLI 会停止，不会自行挤掉其他设备。

`--json` 中的 `data` 可能含有更多业务字段。多个来源仅部分成功时检查 `meta.partial` 和 `meta.warnings`。`--format jsonl` 适合逐条处理。导出文件默认拒绝覆盖同名文件。

更多细节见 [产品与接口边界](docs/design.md)、[Agent 使用约定](skills/xmucli/SKILL.md) 和 [验证说明](docs/verification-v0.2.md)。
