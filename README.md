# xmu-cli

用 `xmucli` 查看厦门大学的课表、作业、课堂签到和考试安排。Go 单文件程序，日常查询直接访问学校，手机签到可选用独立部署的签到服务。

个人开发的学生工具，与厦门大学无隶属关系。只使用本人或已明确授权的账号，遵守学校的课堂和课程要求。

[下载最新版本](https://github.com/lifuyue/xmu-cli/releases/latest) · [手机签到](#课堂签到) · [Agent 使用约定](skills/xmucli/SKILL.md) · [验证说明](docs/verification-v0.2.md)

## 快速开始

从 [Releases](https://github.com/lifuyue/xmu-cli/releases) 下载对应平台的压缩包和 `SHA256SUMS`。macOS 选择 `darwin`，苹果芯片选 `arm64`，Intel 选 `amd64`。Linux 和 Windows 同样提供这两种架构。下面以 Apple Silicon 为例，在下载目录校验并安装。

```sh
archive=xmucli_0.2.3_darwin_arm64.tar.gz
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

**发起人输入一次，所有参与档案按同一场次处理。** 仅限已明确授权、实际到场且课堂允许集中操作的成员。程序同时核对课程 ID、场次 ID、签到方式和每个档案的状态，跳过重复学号、已签到、已退出和不匹配的档案。主账号只影响课表、作业、成绩等个人查询。

### 在手机上打开

已部署签到服务器的用户只需在电脑上完成一次配对。

```sh
xmucli sign pair                  # 本人的手机扫码，10 分钟内确认
xmucli sign home                  # 显示可以收藏的私人首页地址
xmucli sign devices               # 查看设备和待配对邀请
xmucli sign unpair 0123456789ab   # 使用上条命令列出的设备 ID 撤销
```

用手机相机扫描终端二维码，在常用浏览器点「确认配对」，收藏跳转后的首页。之后电脑可以关机。每台设备的授权有效期为 90 天，清理浏览器数据、换浏览器或撤销后需重新配对。在右上角「⋯」的「设备管理」里可以解除配对。已在 v0.2.1 或 v0.2.2 配对的手机可直接刷新。

| 暂无签到 | 同场选择 | 历史记录 |
| --- | --- | --- |
| ![下拉刷新](docs/phone-waiting.png) | ![可参与的课程](docs/phone-dashboard.png) | ![逐人核实](docs/phone-results.png) |

| 数字签到 | 雷达签到 | 扫码签到 |
| --- | --- | --- |
| ![保留前导零](docs/phone-number.png) | ![主动授权定位](docs/phone-radar.png) | ![本机识别二维码](docs/phone-scanner.png) |

以上均为模拟课堂。配对手机只显示同场人数、汇总和匿名编号，管理端可核对具体账号。

1. 主页显示正在进行的签到。下拉、点击空状态日历或左上角刷新图标可立即补查，回到前台也会更新列表。
2. 打开「去签到」，确认课程和参与人数。一次输入数字码、二维码或现场定位后点签到。其他同场成员无需逐一确认。每个账号独立登录、提交和回查，同时最多处理 4 个账号，其余自动接续。
3. 交给现场发起人时，点右上角分享图标，选择「复制本场一次性链接」。访客无需配对，只能操作这一场。本人和访客共用一次输入机会，链接默认 3 分钟有效。**配对邀请只给本人使用。**
4. 点「⋯ → 历史记录」展开逐人结果。部分失败时先核对学校回执，避免重复提交。

共享只处理通过本工具提交的输入。直接在学校客户端或其他程序中完成的签到不触发共享。已签账号会跳过。参与名单变化时，服务会为未使用的场次更新入口，请按最新人数核对。已接收的输入不会转发给新增成员。

### 管理签到服务

```sh
xmucli sign server                 # 课表窗口、心跳与上次检查
xmucli sign server group           # VPS 上的参与名单
xmucli sign links                  # 当前场次的手机链接和二维码
xmucli sign refresh                # 补查临时课程
xmucli sign results                # 最近 20 场汇总
xmucli sign server receipts        # VPS 上逐档案核实结果
```

同一个 Go 程序在 VPS 上以 `xmucli sign serve` 运行。每 6 小时刷新课表，启动检查一次。课前后各延伸 5 分钟，窗口内默认每 15 秒检查。Cloudflare Tunnel 连接回环端口，网页、设备验证、课表检查和短时加密消息都在 VPS 上。无需 Worker、Cloudflare 定时任务或独立数据库。手机端不提供成绩、作业、账号管理或通用命令接口。

从 v0.2.0 更新时，旧的 `remote status` 等脚本可继续调用。`remote next` 在有场次时给出已有链接，空闲时显示私人首页。提前等课请收藏已配对设备的首页。旧的匿名等待票据不再签发，未使用的旧链接需要重新获取。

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
- `xmucli config location "$LAT" "$LON"` 设置当前档案真实位置，`--clear` 清除。雷达直接传入的坐标或手机授权定位用于同场同地点成员。未传坐标时分别读取各档案的配置，缺失者跳过并返回失败。请随实际位置变化更新。命令行的 `--accuracy` 默认为 35 米。手机使用浏览器提供的精度，提交时保留小数。
- `sign share --json` 的第一行是带有效链接的 `ready`，下一行是逐人结果。成功看每一行记录的 `verified`，不能仅凭 HTTP 响应判断。部分失败会附带 `data`，退出码 6 需要先核对回执。不会自动重放写入。
- 只有持有完整链接的人可以提供当次输入。不要把 URL、二维码截图或原始 JSON 发到公共渠道。`xmucli sign demo number`、`qr`、`radar` 可演练中继，不访问学校。

### 账号与部署

```sh
xmucli sign add member2              # 交互登录并同步这一份凭据
xmucli sign group exclude member2    # 暂停本机共享
xmucli sign server sync -p member2 --yes
xmucli sign server remove member2    # 只移除 VPS 上该账号
```

`auth` 默认只在本机保存。`sign add` 和 `sign server sync` 会通过 SSH 向你控制的服务器发送指定档案的凭据、参与设置、可选位置及中继配置。两端的会话、设备标识和存储密钥各自独立。`sign server sync --yes` 未指定 `-p` 时同步所有可用档案。删除本机档案不会清除 VPS 副本。兼容原先的 `auth -p member2 --sync`。

详见 [VPS 部署和回滚](deploy/README.md)、[连接 Cloudflare Tunnel](deploy/tunnel.md) 和 [手机端开发与验证](web/README.md)。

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
