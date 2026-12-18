# xmu-cli

用 `xmucli` 查看厦门大学的课表、作业、课堂签到和考试安排。Go 单文件程序，日常查询直接访问学校，手机签到可选用独立的 Cloudflare 中继。

个人开发的学生工具，与厦门大学无隶属关系。请仅操作自己的账号，并遵守学校的课堂和课程要求。

[下载最新版本](https://github.com/lifuyue/xmu-cli/releases/latest) · [手机签到](#课堂签到) · [Agent 使用约定](skills/xmucli/SKILL.md) · [验证说明](docs/verification.md)

## 快速开始

从 [Releases](https://github.com/lifuyue/xmu-cli/releases) 下载对应平台的压缩包和 `SHA256SUMS`。macOS 选择 `darwin`，苹果芯片选 `arm64`，Intel 选 `amd64`。Linux 和 Windows 同样提供这两种架构。下面以 Apple Silicon 为例，在下载目录校验并安装。

```sh
archive=xmucli_0.1.0_darwin_arm64.tar.gz
grep "  ${archive}$" SHA256SUMS | shasum -a 256 -c - &&
  tar -xzf "$archive" xmucli &&
  mkdir -p "$HOME/.local/bin" &&
  install -m 755 xmucli "$HOME/.local/bin/xmucli"
```

确保安装目录在 PATH 中。也可以在仓库根目录运行 `go build -trimpath -o ./bin/xmucli ./cmd/xmucli`。项目指定 Go 1.27.5 工具链，Go 1.26+ 可自动获取。日常使用无需 Node.js、Python 或常驻服务。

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

```sh
xmucli sign                        # 查看当前场次和本人状态
xmucli sign 0123 --dry-run         # 保留前导零，只校验输入和场次
xmucli sign 0123                   # 单一匹配场次直接提交
xmucli sign number 0123 --id 123   # 显式指定场次
xmucli sign qr --image ./qr.png    # 本地识别 PNG 或 JPEG
xmucli sign radar --lat "$LAT" --lon "$LON" --accuracy 20
xmucli sign share 高等数学          # 手机输入、扫码或提供真实位置
xmucli sign history 高等数学
```

- 数字、扫码、雷达均需本人主动发起。若有多场，先用 `sign list` 核实，再指定 `--id`。不会猜码、代选课程或后台自动签到。
- 可用 `xmucli config location "$LAT" "$LON"` 设置本人当前位置，`xmucli config location --clear` 清除。直接传入经纬度优先。位置变化后请更新，手机端可按次授权定位。
- `sign share` 需选定课程或场次。保持终端在线，在手机打开限时链接或扫描终端二维码。链接只接受一次输入，默认 3 分钟，`--ttl` 可设为 30 秒至 5 分钟。Ctrl+C 主动撤销。任何持有完整链接的人均可发送一次输入，请勿转发。
- 已配对的电脑可以直接使用 [sign.dsbdunk.com](https://sign.dsbdunk.com)。须从终端生成链接，单独打开首页无法签到。中继只处理短时密文。学校凭据和提交动作留在电脑上。请仅使用自己信任的中继，首次部署与配对见 [中继说明](relay/README.md)。`xmucli sign demo [number|qr|radar]` 可演练真实链路，演练不连接学校。
- `sign share --json` 逐行返回事件，首条 `ready` 包含链接。收到 `result` 且 `verified=true` 时才表示学校已确认。签到提交后会回查本人考勤。结果不确定时先查 `sign history`，避免重复提交。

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

更多细节见 [产品与接口边界](docs/design.md)、[Agent 使用约定](skills/xmucli/SKILL.md) 和 [验证说明](docs/verification.md)。
