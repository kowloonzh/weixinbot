# weixinbot

[![CI](https://github.com/kowloonzh/weixinbot/actions/workflows/ci.yml/badge.svg)](https://github.com/kowloonzh/weixinbot/actions/workflows/ci.yml)

把**微信私聊**接到你本机的 AI coding agent 上。Agent 仍然跑在 [herdr](https://herdr.dev) 的
pane 里、保持完整的终端体验；你用手机微信给它发消息，它的回复通过 `weixinbot-ctl` 回到微信。

```
  微信私聊  ──────────>  weixinbot  ──herdr agent prompt──>  herdr pane 里的 agent
   (ilink 长轮询)           ▲                                      │ (codex / claude / dsh)
                          │                                      │
                          └──────── Unix socket ◄── weixinbot-ctl ┘
                                 （agent 用它把回复发回微信）
```

- **只做私聊**：没有群聊、没有 @、没有多群隔离，一个实例对应一个微信账号。
- **能主动发消息**：`weixinbot-ctl send` 不需要对方先说话。
- **自己拉 agent**：不需要你提前开 pane，按微信账号命名自动建 tab（`wx-<账号>`），重启复用；自动模式下运行中途若 agent 退出或 tab 被关闭，收到新微信消息时也会自动重新拉起并重新交代规则。
- **多实例**：`profile` 隔离，一个 profile 一个微信账号，互不干扰。

---

## 快速开始

### 0. 前置条件

| 依赖 | 说明 |
|---|---|
| Linux + systemd（user service） | 也支持手动前台运行 |
| Go 1.26+ | 编译用 |
| [herdr](https://herdr.dev) | `herdr` 在 PATH 里，且 server 在运行（`herdr status`） |
| 一个微信机器人通道账号 | 下面用 `weixinbot login` 扫码获取 |

### 1. 编译安装

```bash
git clone <this-repo> weixinbot && cd weixinbot
./install.sh --no-start     # 编译 + 安装到 ~/.local/bin + 生成 default.env
```

`install.sh` 会做四件事：编译、装二进制（`weixinbot` / `weixinbot-ctl`）、
生成 `~/.config/weixinbot/default.env`、安装 `weixinbot@.service` 模板。

### 2. 登录微信（拿凭据）

```bash
weixinbot login
```

终端会打印一个二维码链接，用手机微信打开/扫描并确认，成功后凭据写到
`~/.config/weixinbot/account.json`（0600）。

> 凭据等同于密码：不要提交、不要贴到聊天里、不要共享给他人。

### 3. 配置（可选）

```bash
$EDITOR ~/.config/weixinbot/default.env
```

**默认什么都不用改**：会自动用 `wx-<微信账号>` 作标签，找不到 tab 就新建并启动 `codex`。
需要定制时看下面的[配置参考](#配置参考)。

### 4. 启动

```bash
systemctl --user enable --now weixinbot@default
journalctl --user -u weixinbot@default -f      # 看日志
```

不登录时也想常驻：`loginctl enable-linger $USER`。

### 5. 验证

```bash
weixinbot --check        # 配置 + 通道连通性
weixinbot-ctl status     # agent 状态 + 队列长度
```

然后**在微信里给机器人发一条消息**，应看到：先出现「对方正在输入…」，几秒后收到回复。

---

## 日常使用

### 在微信里

直接发文字即可。Agent 收到的是带 `[微信]` 前缀的消息，它按 `AGENT.md` 的约定用
`weixinbot-ctl send` 回复你。

没有内置命令：你说的每一句话都会原样（加 `[微信]` 前缀）交给 agent 处理。

### 在终端里

```bash
weixinbot-ctl send "查完了，结果是……"        # 主动发给配置的私聊对象
weixinbot-ctl send -to <user_id> "……"        # 发给指定的人（对方没说过话也能发）
weixinbot-ctl status                         # agent 状态 + 队列
weixinbot-ctl bootstrap                      # 重新把规则文件交代给 agent
systemctl --user restart weixinbot@default   # 改配置后重启
```

### 多实例（多个微信账号）

```bash
./install.sh work                        # 生成 ~/.config/weixinbot/work.env
$EDITOR ~/.config/weixinbot/work.env     # 指定该账号的 account.json / pane / agent
./install.sh work                        # 启动 weixinbot@work
```

```bash
systemctl --user status 'weixinbot@*'          # 所有实例
weixinbot-ctl -profile work send "……"          # 只操作 work 实例
```

每个 profile 拥有独立的：配置文件、状态目录、ctl socket、systemd 实例、微信账号。
**同一个微信账号只能有一个长轮询客户端**，多实例必须用不同的 `account.json`。

---

## 配置参考

配置文件：`~/.config/weixinbot/<profile>.env`（0600），所有项都有默认值。

| 变量 | 默认 | 说明 |
|---|---|---|
| `WEIXINBOT_ACCOUNT_FILE` | `~/.config/weixinbot/account.json` | 微信凭据 JSON（`weixinbot login` 写入） |
| `WEIXINBOT_PROFILE` | `default` | 实例名（由 service 注入，一般不用手写） |
| `WEIXINBOT_MANAGER_PANE` | 空 | 直接指定 herdr pane（如 `w1:p1B7`）；配了就不自动建 |
| `WEIXINBOT_PANE_LABEL` | `wx-<账号>` | 自动模式的 tab 标签 |
| `WEIXINBOT_AGENT_CMD` | `codex` | 自动新建 pane 时启动的命令（可换 `claude`、`dsh`） |
| `WEIXINBOT_AGENT_CWD` | `~/workspace/weixin` | 自动新建 pane 的工作目录 |
| `WEIXINBOT_PEER` | 空 | 主动发消息的默认对象；空 = 最后一个联系人 |
| `WEIXINBOT_SESSION` | 空 | herdr session 名（非默认 session 时用） |
| `WEIXINBOT_QUIET_MS` | `3000` | 判定「人没在输入」所需画面静止时长 |
| `WEIXINBOT_POLL_TIMEOUT_MS` | `35000` | 长轮询超时 |
| `WEIXINBOT_STATE_DIR` | `~/.local/state/weixinbot` | 状态目录（多 profile 自动加子目录） |
| `WEIXINBOT_LOG_KEEP_HOURS` | `72` | 日志保留小时数，每小时裁剪 |
| `WEIXINBOT_RULES_FILE` | `~/.config/weixinbot/AGENT.md` | 给 agent 的规则文件 |
| `WEIXINBOT_MESSAGE_PREFIX` | `[微信] ` | 注入消息的前缀，用于区分来源 |

### 目标 agent 的三种指定方式（优先级从高到低）

1. `WEIXINBOT_MANAGER_PANE=w1:p1B7` —— 直接用这个 pane，不新建
2. `WEIXINBOT_PANE_LABEL=my-agent` —— 按 tab 标签找，有 agent 就复用
3. 都不配 —— 自动：按 `wx-<账号>` 找 tab；没有就新建并启动 `WEIXINBOT_AGENT_CMD`

pane id 用 `herdr agent list` 查（字段 `pane_id`）。

---

## 工作原理

1. **长轮询** `ilink/bot/getupdates` 收私聊消息，游标（`get_updates_buf`）持久化到
   `state.json`，重启不丢；`errcode -14`（sync session 过期）自动重置游标重连。
2. **去重**：每条消息按 `client_id`（或 发送者+时间+正文 的哈希）记录在 `state.json`，
   30 分钟窗口，游标回退或重启都不会重复注入。
3. **排队注入**：消息进串行队列；worker 等 agent 空闲（`idle`/`done` 且画面 3 秒无变化，
   避免打断正在输入的人）后，用 `herdr agent prompt` 注入，并加上 `[微信]` 前缀。
4. **正在输入**：注入前通过 `/ilink/bot/getconfig` 取 `typing_ticket`，
   `/ilink/bot/sendtyping` 显示指示；agent 回话后自动取消，最长 5 分钟。
5. **回话**：agent 执行 `weixinbot-ctl send "…"`，经 Unix socket 回到 bot，
   bot 用 `ilink/bot/sendmessage` 发到微信。
6. **规则交代**：每次启动把 `AGENT.md` 的路径和要求注入一次，告诉 agent
   「终端里打字对方看不到，必须用 weixinbot-ctl send」。
7. **日志**：按 `WEIXINBOT_LOG_KEEP_HOURS` 每小时裁剪一次，裁剪后写句柄自动重开。

---

## 故障排查

| 现象 | 排查 |
|---|---|
| 微信发消息没反应 | `weixinbot-ctl status` 看队列；`journalctl --user -u weixinbot@default -n 50` |
| 没有回复但有「正在输入」 | agent 没按规则回话：`weixinbot-ctl bootstrap` 重新交代；或看 pane：`herdr agent read <pane>` |
| 提示 pane 不存在 | `herdr agent list` 确认；改 `WEIXINBOT_MANAGER_PANE` 或删掉它让 bot 自动建 |
| 通道不可达 | `weixinbot --check`；检查网络/代理；凭据过期就重新 `weixinbot login` |
| 消息重复处理 | 检查 `state.json` 的 `recent` 是否可写；权限应是 0600 |
| 同一账号两个客户端 | 会有消息被抢走。停掉旧客户端（如 `wechat-bridge`） |
| agent 一直 busy | 队列会等；超 10 分钟放弃并微信通知你 |

---

## 文件与日志

| 路径 | 内容 |
|---|---|
| `~/.config/weixinbot/<profile>.env` | 实例配置（0600） |
| `~/.config/weixinbot/account.json` | 微信凭据（0600，**敏感**） |
| `~/.config/weixinbot/AGENT.md` | 给 agent 的规则 |
| `~/.local/state/weixinbot/` | `state.json`（游标/去重/联系人/context token）、`ctl.sock`、`weixinbot.log` |
| `~/.config/systemd/user/weixinbot@.service` | systemd 模板单元 |
| `~/.local/bin/weixinbot{, -ctl}` | 二进制 |

多 profile 时，状态目录为 `~/.local/state/weixinbot/<profile>/`。

---

## 隐私与安全

- **`account.json` 和 `state.json` 等同于凭据**：前者是 bot token，后者含
  `context_token`。已在 `.gitignore` 里排除，不要提交、不要外发。
- **没有群聊也就没有白名单**：能私聊到这个机器人账号的人都会触发 agent。
  如果要给别人用，先在微信侧控制可见范围。
- 建议 `~/.config/weixinbot/` 保持 0700、文件 0600（`install.sh` 已经这么做）。
- Agent 的写操作风险由它自己跑在什么模式下决定，本项目不额外加沙箱。

---

## 开发

```bash
go test -race ./...  # 单元测试（CI 也跑这个）
go test ./...        # 快速跑一遍
go vet ./...
gofmt -l .
./install.sh --build # 只编译，产物在 ./bin
```

目录：

```
cmd/weixinbot/        网关主程序
cmd/weixinbot-ctl/    agent 用的控制命令
internal/wechat/      微信 ilink 通道（长轮询 / 发送 / typing / 扫码登录）
internal/manager/     herdr agent 适配（状态 / 就绪 / 注入 / 建 tab）
internal/store/       状态持久化（游标 / 去重 / 联系人 / token）
internal/ctl/         Unix socket 控制通道
internal/bot/         编排：队列 / 注入 / 回话 / typing
internal/retain/      日志自动裁剪
agent/AGENT.md        给 agent 的规则模板
deploy/               env 模板 + systemd 模板
```

---

## License

与上游保持一致的私有/内部使用约定；如需开源请先确认依赖与协议合规。
