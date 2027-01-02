# zteplus-plugin-easytier（v0.1.6）

> 本插件使用 TeleAgent 开发（DeepSeek Flash 模型），基于开源项目 [EasyTier](https://github.com/EasyTier/EasyTier)（v2.7.2，LGPL-3.0）开发。
> 插件本体（控制器/页面/脚本）为独立实现，不修改 EasyTier 源码，仅随包分发未修改的官方 arm64 内核二进制。

面向 ZTEPlus（RPKG v1）的 EasyTier **客户端侧**组网插件：Go 控制器（纯标准库）托管界面与配置，
由宿主以 `privileged: true` 启动，拉起官方 EasyTier 客户端二进制（linux/arm64，静态 musl），
通过 `net_up.sh` / `net_down.sh` 只做接口级转发与本次插件专属的 iptables 链。

> 状态：**已在 ZTEPlus 2.3.7 / 2.4.7 真机完成端到端验证**（BE5100 Pro+ / SR7110）。
>
> 真机验证记录（BE5100 Pro+ / SR7110，ZTEPlus 2.3.7 及升级后的 2.4.7）：
> - 插件安装 → 启动 → 面板保存配置 → 核心/TUN 拉起 → 转发规则下发 → 对端建连全链路通过；
> - 修复 `bin/run.sh` 中 `decompress_xz` 覆盖外层 `dst` 导致 `mv` 自移、`exec` 报 `not found`（exit 2）；
> - `scripts/net_up.sh` 在首次尚未配置（无 `easytier0`）时不再让插件启动失败，改由控制器在
>   `easytier-core` 每次启动/停止时调用 `net_up` / `net_down` 钩子；
> - 面板嵌入修复（v0.1.3）：页面脚本改用相对路径 `api/...`，避免在
>   `/api/v1/rpkg-ui/easytier/` 反向代理下把请求发到 ZTEPlus 主控而不是插件自身；
> - 局域网设备访问远程子网（v0.1.4）：`policy_sync.sh` 把 easytier0 上的代理路由镜像到专用表 91，
>   并在双 WAN 负载均衡的 fwmark 规则之前为 `iif br0` 增加 `pref 40` 查表规则（否则局域网来源的
>   包会被原厂策略路由直接送 WAN）；控制器在核心运行期间每 5 秒同步一次，停止时 `net_down` 清理；
>   `FWD` 链同时显式放行 `br0 -> easytier0` 的新建连接；
> - 实测：手机（同一虚拟网络）经虚拟网访问路由器 LAN 管理地址与远程节点的子网代理网段均通；
>   路由器下 LAN 设备访问远程网段主机 0% 丢包、往返约 7–10 ms；路由器重启后按已保存配置自动恢复。
> - DHCP 虚拟 IPv4（v0.1.6，2027-01-02，ZTEPlus 2.4.7）：页面勾选「使用 DHCP 自动获取虚拟 IPv4」保存 →
>   运行时 TOML 写入 `dhcp = true`（无静态 `ipv4`）→ 核心日志出现
>   `dhcp ip changed old=None new=Some(10.126.126.x/24)`，`easytier0` 自动获得虚拟 IP；
>   代理路由与策略表 91 自动跟随新地址，NAT 链按设计为空；对端 3 节点在线（3–26 ms）。
>
> 本地离线验证：`go vet`、`go test` 全部通过；`GOOS=linux GOARCH=arm64` 交叉编译通过；
> `tools/verify_rpkg.py` 校验通过（mini 包 4.0 MiB）；GitHub Actions `CI` 通过。

## 客户端形态与体积

EasyTier 没有独立的“服务端/客户端”两个核心程序：`easytier-core` 一个二进制既能发起连接也能监听。
通常说的“服务端”指 `easytier-web` 控制台（配置下发/网页管理）或自己部署的公共共享节点，
本插件**都不打包**（已排除 `easytier-web` 8.4 MiB、`easytier-web-embed` 9.6 MiB、`easytier-cli` 2.0 MiB）。

打包变体（`EASYTIER_VARIANT`）：

| 变体 | 内核 | 原始体积 | 包内形态 | 能力 |
| --- | --- | --- | --- | --- |
| `mini`（默认） | 官方 `easytier-mini` | 5.1 MiB | `bin/easytier-core.xz`（启动时解压到 tmpfs） | TOML 配置、tcp/udp 隧道、TUN、子网代理、出口节点、STUN/UDP 打洞、中继；无 WS/QUIC/WireGuard 隧道、Magic DNS、SOCKS5、端口转发 |
| `full` | 官方 `easytier-core`（UPX） | 6.0 MiB | `bin/easytier-core`（原样） | 完整能力；额外约 +2 MiB 闪存与更多内存 |

`mini` 只接受 `-c <toml>`（我们本来就是生成 TOML），本地 RPC 固定在 `127.0.0.1:15888` 且只读；
控制器会根据 `--version` 输出里是否含 `mini` 自动调整启动参数。若勾选 `private_mode`，
本节点不会替未知网络中继流量；监听端口仍保留用于 NAT 打洞，不是“服务端模式”。

## 组成

| 路径 | 说明 |
| --- | --- |
| `manifest.json` | RPKG 清单：`kind: service`、`arm64`、`auto_port`、`healthcheck`、`mcp.expose_status` |
| `applet/` | Go 控制器：设置存储、TOML 渲染、进程守护（64 KiB 内存日志环）、HTTP API + 内嵌页面 |
| `cmd/easytier-ui/` | 3 行薄壳入口，调用 `applet.Main()` |
| `applet/web/` | 原生风格页面（外置 JS，无内联脚本/事件，符合严格 CSP） |
| `bin/run.sh` | 宿主入口：解压控制器 `.xz` 到 tmpfs、定位核心、`exec` 控制器 |
| `scripts/net_up.sh` `net_down.sh` | TUN 就绪检查、接口级转发、`ZTEPLUS_PLUG_EASYTIER_*` 过滤/NAT 链；调用/清理 `policy_sync.sh` |
| `scripts/policy_sync.sh` | 把 easytier0 上当前路由同步到专用表 91 + `pref 40 iif br0 lookup 91`，让 LAN 设备访问对端代理网段 |
| `scripts/br0_fwd.sh` | 与 wireguard / tailscale 共享的 `br0/forwarding` 快照与恢复（owner: `easytier`） |
| `scripts/status.sh` | `actions.status`：调用控制器 `--status` 输出中文摘要 |
| `pack.sh` | 构建控制器、下载/校验 EasyTier 核心、`rpkg lint` / `pack` / `verify` + Python 离线校验 |
| `tools/verify_rpkg.py` `tools/ed25519_pure.py` | 来自官方 MIT 仓库 `zteplus-plugin-tailscale` 的只读离线 RPKG 校验器，`pack.sh` 自动调用 |
| `.github/workflows/ci.yml` | gofmt / vet / test / arm64 交叉编译 / shell 与 JS 语法检查 |

## 配置到 EasyTier TOML 的映射

控制器把 `data/settings.json` 渲染为 `$RPKG_RUNTIME_DIR/easytier.toml`，并启动：

```
mini：easytier-core -c <runtime>/easytier.toml
full：easytier-core -c <runtime>/easytier.toml --console-log-level info --rpc-portal 127.0.0.1:15888
```

| 页面字段 | TOML |
| --- | --- |
| 实例名称 / 设备名称 | `instance_name` / `hostname` |
| 虚拟 IPv4 | 静态：`ipv4 = "10.126.126.10/24"`（必须带前缀）；DHCP：`dhcp = true`（页面勾选「DHCP 自动获取」，由 EasyTier 网络自动分配，与官方客户端一致） |
| 监听地址 | `listeners = ["tcp://0.0.0.0:11010", "udp://0.0.0.0:11010"]` |
| 网络名称 / 网络密钥 | `[network_identity] network_name / network_secret` |
| 引导节点 | 每个 `[[peer]] uri = "udp://..."` |
| 子网代理 | 每个 `[[proxy_network]] cidr = "192.168.5.0/24"` |
| 出口节点 IP | `exit_nodes = ["..."]`（可选） |
| MTU、出口节点开关、私有模式、延迟优先、禁用 P2P | `[flags]` 下 `mtu`、`enable_exit_node`、`private_mode`、`latency_first`、`disable_p2p` |
| 固定写入 | `[flags] dev_name = "easytier0"`、`no_tun = false`、`accept_dns = false` |

- 字段名依据 EasyTier v2.7.2 源码：`easytier-core/src/config/toml.rs`（`Config` 结构）、
  `easytier-core/src/config/dhcp.rs`（`dhcp` 接受 bool 或可用 IPv4 CIDR）与 `easytier-proto/proto/common.proto`（`Flags`）。
- **DHCP**：上游 v2.7.2 支持 `dhcp = true` 自动分配虚拟 IPv4（`easytier-mini` 已编入 `dhcp-ipv4` feature）；
  勾选 DHCP 时控制器不写静态 `ipv4`，`net.env` 的 `VIRTUAL_CIDR` 留空（对应的虚拟网段 MASQUERADE 规则跳过）。
- **不启用 `accept_dns` / Magic DNS**，避免改写 `/etc/resolv.conf` 与 ZTEPlus 加密 DNS（`:1054`）冲突。
- 控制器同时写出只读数据文件 `$RPKG_RUNTIME_DIR/net.env`（`VIRTUAL_CIDR=` / `LAN_CIDR=` / `DEV_NAME=`）
  供 `net_up.sh` 做可选 MASQUERADE；脚本只读该文件，不 `source` 执行。

## 构建与打包

需要：Go 1.24、bash、xz、curl、python3（无 go.min.js 依赖；无第三方 Go 模块）。

```bash
# 1) 默认：mini 精简客户端（体积最小，推荐）
bash pack.sh

# 2) 完整核心变体
EASYTIER_VARIANT=full bash pack.sh easytier-arm64-full.rpkg

# 3) 指定本地 core 二进制、复用已有 zteplus 源码、签名打包：
EASYTIER_CORE=/path/to/easytier-mini ZTEPLUS_ROOT=/path/to/zteplus \
RPKG_SIGN_KEY=dev.key RPKG_PUB_KEY=dev.pub bash pack.sh easytier-arm64.rpkg
```

首次提交仓库时请确认脚本带可执行位（Windows 检出常见缺失）：

```bash
git update-index --chmod=+x bin/run.sh scripts/net_up.sh scripts/net_down.sh scripts/br0_fwd.sh scripts/status.sh pack.sh
```

`pack.sh` 会：

1. 从 `MiohalationM/zteplus` 的 `src/zteplus` 构建 `rpkg`（或用 `RPKG_BIN`）；
2. 交叉编译 `easytier-ui`（`linux/arm64`）并 `xz --lzma2=dict=2MiB` 压缩；
3. 按变体下载 EasyTier `v2.7.2` 的 aarch64 发布包并只取客户端二进制：
   - `mini`：`easytier-mini-linux-aarch64-v2.7.2.zip` 的 `easytier-mini`（未压缩 5.1 MiB），
     再 `xz --lzma2=dict=2MiB` 放进 `bin/easytier-core.xz`；
   - `full`：`easytier-linux-aarch64-v2.7.2.zip` 的 `easytier-core`（官方 UPX，6.0 MiB），原样放入；
   两者都会校验 ELF linux/arm64；
4. `rpkg lint` 后按资产清单打包；
5. `rpkg verify` 校验产物。

60;生产包产物（实际打包，经 `tools/verify_rpkg.py` 校验）：
`mini` 包 **4,014,080 B**（`easytier-core.xz` 2,114,676 B + `easytier-ui.xz` 1,857,828 B + 脚本/清单；
控制器 arm64 原始二进制 `-s -w` 编译 6,160,568 B），展开后约 4.0 MiB；`full` 预计约 7.8–8.2 MiB。

## 安装前提（真机检查）

- 机型：ZTEPlus 完整版 ARM64 且 `/Plugin` 空间充足的机型（**BE5100 Pro+ / SR7110 已实测**；
  BE5100 / BE6800 Pro+ / SR1010 / BE7200 Pro+ 同属支持列表）。
  `mini` 变体包体约 3.8 MiB、运行期在 tmpfs 解压约 12 MiB；SR7011（256 MiB 紧凑档）理论可尝试但**未经实测**；Lite 单槽（≤ 4 MiB、RAM ≤ 32 MiB）不适用。
- 设备需存在可用的 `/dev/net/tun`（BE5100 Pro+ / SR7110 实测存在，权限由插件以 `privileged: true` 运行使用）。
- `/Plugin` 挂载若为 `noexec`，`mini` 的 xz 载荷会解压到 `$RPKG_RUNTIME_DIR`（tmpfs）执行（5.1 MiB 内存）；
  `full` 的 UPX 核心同样会被复制到 tmpfs 执行（6.0 MiB 内存）。

## 构建与验证环境

仓库已推送到 GitHub，`.github/workflows/ci.yml` 在每次 push / PR 时于 `ubuntu-latest` 运行
`gofmt`、`go vet`、`go test`、arm64 交叉编译、`sh -n`、`node --check`、JSON 校验（当前 main 已通过）。

- `.github/workflows/pack.yml`（Actions → Pack → Run workflow，或推送 `v*` 标签触发）：
  - 在两个 job 中分别构建 `mini` 与 `full`；
  - `pack.sh` 自动 `git clone` zteplus 并构建 `rpkg`，下载官方 EasyTier arm64 zip，`rpkg lint / pack / verify`
    + `tools/verify_rpkg.py` 校验；
  - 产物为 `easytier-arm64-mini.rpkg` 与 `easytier-arm64-full.rpkg`，作为 workflow artifact 上传。
- 本地 Windows 环境（Go 1.24 交叉编译控制器 + Python `tarfile`/`lzma` 按原 USTAR 布局重新打包）同样可以出包：
  替换 `manifest.json` / `bin/run.sh` / `bin/easytier-ui.xz` / `scripts/*` 后用 `tools/verify_rpkg.py --current <旧包>` 校验，
  本次 0.1.1–0.1.5 即由此方式产出。

## 已知限制 / 待办

- [x] 真机核心链路验证（BE5100 Pro+ / SR7110）：插件启动、TUN 创建、面板配置保存、`net_up`/`net_down` 钩子、
  子网代理（手机 → 路由器 LAN 管理地址 / 远程网段）、LAN → 远程子网（LAN 设备 → 远程网段主机）均已通过。
- [ ] 尚未实测：与 tailscale / wireguard 插件同时运行时的 `br0/forwarding` 快照共存、FFE 硬件加速吞吐对比。
- [ ] 控制器尚未对接 EasyTier 本地 RPC（`127.0.0.1:15888`）展示 peer / route 明细；当前只显示进程与配置状态。
  接入时注意 `mini` 的 RPC 只读且端口固定（不接受 `--rpc-portal` 覆盖）。
- [ ] `mini` 变体不支持 WS/WSS/QUIC/WireGuard 隧道、Magic DNS、SOCKS5、端口转发；需要这些能力时改用 `full` 变体。
- [ ] `host_api` 的 `notify` / `summary:write` 尚未写入逻辑；`events:sub` 的 `wan_changed` 重连未接入。
- [ ] `net_up.sh` 的 NAT 仅覆盖 `VIRTUAL_CIDR` 出口 masquerade；网段变更后需等下次 net_up 重新生成规则。
- [ ] `LAN_CIDR` 按 `/24` 假定（`lanCIDRFromIP`），非常见 LAN 掩码需改由宿主 `ZTEPlusSDK.context()` 获取。
- [x] 已补齐 LGPL-3.0 全文至 `THIRD_PARTY_LICENSES.txt`；待办：市场发布时填写 Topics（`zteplus-plugin`、`zteplus-cat-network` 等）。
- [x] 本地验证：`go vet`、`go test`、`GOOS=linux GOARCH=arm64 go build`、`tools/verify_rpkg.py` 全部通过；
  GitHub Actions `CI` 通过（`rpkg lint / pack` 完整构建走 `Pack` workflow）。

## 公开测试说明（Beta）

- 适用环境：ZTEPlus 完整版（非 Lite）ARM64 机型，已实测 **BE5100 Pro+ / SR7110**；其他机型请先确认 `/dev/net/tun` 存在、`/Plugin` 剩余空间约 ≥ 8 MiB。
- 安装：ZTEPlus 面板 → 插件 → 导入 `.rpkg`（可从 Actions → **Pack** → Run workflow 构建，或使用仓库 Release 附件）→ 启动 → 打开 EasyTier 页面填写并保存配置。
- 安全提示：插件以 `privileged: true` 运行（需要创建 TUN 与接口级 iptables 规则，不改全局 `ip_forward`/FFE）；当前 RPKG 包为**未签名（unsigned）**，请只使用本仓库 Actions/Release 产物，并在测试前备份路由器原厂配置（ZTEPlus-Tool 冷备）。
- 反馈：请通过本仓库 Issues 提交，附上机型/固件、ZTEPlus 版本、插件版本、`router_status(include_plugins=true)` 的插件项、页面提示或 `/api/status`（密钥自动脱敏）、复现步骤；**请勿在 Issue 中粘贴网络密钥、公网 IP 或任何账号凭据**。

## 许可

- 插件代码：MIT（见 `LICENSE`）。
- 基于 [EasyTier](https://github.com/EasyTier/EasyTier) 项目（v2.7.2）开发：EasyTier 著作权归其原作者所有，遵循 LGPL-3.0；
  本仓库不分发 EasyTier 源码，仅随包附带未修改的官方内核二进制。
- 捆绑的 `easytier-core`（`full` 变体）或 `easytier-mini`（`mini` 变体）：LGPL-3.0，未修改的官方二进制（见 `THIRD_PARTY_LICENSES.txt`）。