# 用 Cloudflare Tunnel 接入私人签到页

先完成 [VPS 安装](README.md)，并确认回环地址的 `/healthz` 返回 `version=2`。本页示例适合新建的专用隧道。已有共享隧道时只在原配置中添加对应主机规则，保留其他入口。`config update` 会替换完整配置。

```text
手机浏览器 → HTTPS 域名 → Cloudflare Tunnel → 127.0.0.1:18173
                                                └─ xmucli sign serve
```

程序内嵌页面与扫码识别库。服务器本地管理会话、设备和场次，Cloudflare 只需代理 HTTPS 并转给 Tunnel。无需创建 Pages、Worker、Durable Object、KV 或 Cron。请保留既有安全保护，避免对签到页和 API 强制缓存。若在整个域名加第二层登录，收到单场链接的未配对访客也会遇到该登录页。

## 1. 在本机检查目标

下面使用已登录的 `cf` CLI、`jq` 和 OpenSSH，以专用空闲域名为例。将示例值替换为自己的配置。在同一终端执行后续命令。示例按 `cf 1.0.0-rc.1` 的参数编写。

```sh
host=root@vps.example.org
zone=example.org
name=sign.example.org
cf dns records list --zone "$zone" --name "$name" | jq 'map({type,proxied})'
cf tunnels list --name xmucli-sign --is-deleted=false | jq 'map({name,status})'
```

先确认域名不属于其他服务。已有本项目隧道时复用其 ID。首次部署可创建一条专用的远程管理隧道，配置只转发精确匹配的请求，其他主机返回 404。

```sh
tid=$(cf tunnels create --name xmucli-sign --config-source cloudflare | jq -er '.id')
test -n "$tid"
body=$(jq -nc --arg h "$name" '{config:{ingress:[
  {hostname:$h,service:"http://127.0.0.1:18173"},
  {service:"http_status:404"}
], "warp-routing":{enabled:false}}}')
cf tunnels config update "$tid" --body "$body" --dry-run
cf tunnels config update "$tid" --body "$body" >/dev/null
cf tunnels config get "$tid" | jq '.config.ingress'
```

参考 [Cloudflare 的远程管理隧道说明](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/get-started/create-remote-tunnel-api/)。

## 2. 在 VPS 安装连接器

使用 [Cloudflare 官方下载](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/downloads/) 对应 Linux 架构的 `cloudflared`，核验发行版本和校验值。示例假定已经将可执行文件安装到 PATH。确认支持 `tunnel run --token-file`。模板把连接器放在专用目录，独立的动态用户与签到程序分离，不读取学校配置。

在本机的源码根目录或已解压的发布目录执行以下命令。已有其他同名服务时先核实归属。已有连接器不必重复安装。

```sh
ssh "$host" 'set -eu
  bin=$(command -v cloudflared)
  test ! -e /etc/systemd/system/xmucli-tunnel.service
  test ! -e /opt/xmucli-tunnel
  install -d -m 755 /opt/xmucli-tunnel
  install -m 755 "$bin" /opt/xmucli-tunnel/cloudflared
  install -m 644 /dev/stdin /etc/systemd/system/xmucli-tunnel.service
  systemctl daemon-reload' < deploy/xmucli-tunnel.service
```

以下命令在本机 Bash 或 zsh 中执行，传递专用隧道令牌。不要开启命令跟踪。令牌通过 SSH 标准输入传送，不写入命令行、仓库或环境变量。只在首次配置时使用，已有 `tunnel.cred` 时停止。命令兼容令牌为字符串或带 `token` 字段的结果。

```sh
(
  set +x
  set -eo pipefail
  credential=$(cf tunnels token get "$tid" | python3 -c '
import json,sys,re
value=sys.stdin.read().strip()
if value.startswith(("{",chr(34))):
    value=json.loads(value)
if isinstance(value,dict):
    value=value.get("token")
if not isinstance(value,str) or not re.fullmatch(r"[A-Za-z0-9_+/=-]{64,8192}",value):
    raise SystemExit("Unexpected tunnel token response")
sys.stdout.write(value)')
  test -n "$credential"
  printf '%s' "$credential" | ssh "$host" 'set -eu
    umask 077
    cd /etc/xmucli
    test ! -e tunnel.cred
    systemd-creds encrypt --with-key=host --name=tunnel.token - tunnel.cred
    chmod 600 tunnel.cred
    systemd-analyze verify /etc/systemd/system/xmucli-tunnel.service
    systemctl enable --now xmucli-tunnel.service'
)
cf tunnels list --name xmucli-sign --is-deleted=false | jq 'map({name,status,connections:(.connections|length)})'
```

连接器自身的指标端口也只在本机 `127.0.0.1:18176` 上。凭据保护及整机访问的局限见 [部署说明](README.md)。

## 3. 接入域名并验收

仅对确认空闲的域名新增记录。`--dry-run` 后核对名称、隧道和代理状态。已有同名记录时停止，先排查归属和迁移计划。参见 [Cloudflare 的 Tunnel DNS 记录说明](https://developers.cloudflare.com/cloudflare-one/networks/connectors/cloudflare-tunnel/routing-to-tunnel/dns/)。

```sh
dns=$(jq -nc --arg h "$name" --arg dest "$tid.cfargotunnel.com" \
  '{name:$h,content:$dest,type:"CNAME",proxied:true,ttl:1}')
cf dns records create --zone "$zone" --body "$dns" --dry-run
cf dns records create --zone "$zone" --body "$dns" >/dev/null
curl -fsS "https://$name/healthz" | jq -e '.service=="xmucli" and .ready and .version==2'
xmucli sign server status
xmucli sign pair
```

用本人手机确认配对，关闭标签页再打开首页，检查「立即刷新」和设备撤销。校方写入测试使用 `sign demo number`、`sign demo qr` 或 `sign demo radar` 演练交互，演练不会访问学校。若返回旧页面，核对 Worker 自定义域名、DNS、缓存和目标主机名。不要关闭证书验证。`404` 通常需核对 Host 与 `--url`，`502` 先在 VPS 检查主程序和回环监听。

## 4. 暂停或迁移

```sh
ssh "$host" 'systemctl disable --now xmucli-tunnel.service'   # 暂停公网入口
ssh "$host" 'systemctl enable --now xmucli-tunnel.service'    # 恢复公网入口
```

迁移前确认没有有效场次。先验证新服务，再调整对应的单条记录。只在旧实例已停止参与、无其他入口或消费者依赖时清理旧资源。回滚需同时核实主程序、隧道配置和域名指向。
