#!/usr/bin/env bash
# 编译安装 weixinbot / weixinbot-ctl，并为指定 profile 部署 systemd user service。
#
# 用法：
#   ./install.sh                 # 默认实例（profile=default）
#   ./install.sh work            # 实例 work：~/.config/weixinbot/work.env，服务 weixinbot@work
#   ./install.sh --no-start      # 装好、生成 env，但不启动服务（先看配置再改）
#   ./install.sh --build         # 只编译，不安装
#
# 多实例：换一个 profile 名再执行一次即可，每个实例对接一个微信账号，
# 状态目录、ctl socket、service 都是独立的。
set -euo pipefail

cd "$(dirname "$0")"

BIN_DIR="$HOME/.local/bin"
ENV_DIR="$HOME/.config/weixinbot"
UNIT_DIR="$HOME/.config/systemd/user"

if [[ "${1:-}" == "--build" ]]; then
  echo "==> 编译"
  mkdir -p bin
  go build -o bin/ ./cmd/...
  go test ./... >/dev/null
  echo "==> 只编译，产物在 ./bin"
  exit 0
fi

NO_START=0
PROFILE="default"
for arg in "$@"; do
  case "$arg" in
    --no-start|--prepare) NO_START=1 ;;
    -*) echo "未知参数: $arg" >&2; exit 2 ;;
    *) PROFILE="$arg" ;;
  esac
done
if [[ ! "$PROFILE" =~ ^[a-zA-Z0-9_-]+$ ]]; then
  echo "profile 只能包含字母、数字、下划线和短横线：$PROFILE" >&2
  exit 2
fi
UNIT="weixinbot@${PROFILE}.service"

echo "==> 编译（profile=$PROFILE）"
mkdir -p bin
go build -o bin/ ./cmd/...
go test ./... >/dev/null

echo "==> 安装二进制到 $BIN_DIR"
mkdir -p "$BIN_DIR"
install -m 0755 bin/weixinbot "$BIN_DIR/weixinbot"
install -m 0755 bin/weixinbot-ctl "$BIN_DIR/weixinbot-ctl"

echo "==> 准备配置 $ENV_DIR/$PROFILE.env"
mkdir -p "$ENV_DIR"
chmod 0700 "$ENV_DIR"
ENV_FILE="$ENV_DIR/$PROFILE.env"
if [[ -f "$ENV_FILE" ]]; then
  echo "    已存在，保持不动"
else
  install -m 0600 deploy/env.example "$ENV_FILE"
  echo "    已按模板创建（默认值可用，按需取消注释修改）"
fi

echo "==> 部署 agent 规则文件到 $ENV_DIR/AGENT.md"
install -m 0600 agent/AGENT.md "$ENV_DIR/AGENT.md"

echo "==> 安装 systemd 模板单元"
mkdir -p "$UNIT_DIR"
install -m 0644 deploy/weixinbot@.service "$UNIT_DIR/weixinbot@.service"
systemctl --user daemon-reload

missing=()
# 凭据文件必须存在（默认路径由程序自己解析；这里只做存在性预检）
ACCT="$(grep -E '^export WEIXINBOT_ACCOUNT_FILE=' "$ENV_FILE" | sed -E 's/^export WEIXINBOT_ACCOUNT_FILE=//; s/^"//; s/"$//' || true)"
if [[ -n "$ACCT" && ! -f "$ACCT" ]]; then
  missing+=("WEIXINBOT_ACCOUNT_FILE(文件不存在)")
fi
if [[ ${#missing[@]} -gt 0 ]]; then
  echo
  echo "缺少配置：${missing[*]}"
  echo "请编辑 $ENV_FILE 填写后，重新执行：./install.sh $PROFILE"
  exit 0
fi

# 凭据不存在时提示先登录（login 会写 ~/.config/weixinbot/account.json）
if [[ ! -f "$HOME/.config/weixinbot/account.json" ]]; then
  echo
  echo "还没有微信凭据，先执行：weixinbot login"
  exit 0
fi

if [[ "$NO_START" == "1" ]]; then
  echo
  echo "==> 已装好但未启动（--no-start）"
  echo "配置：$ENV_FILE"
  echo "看完/改完后启动：systemctl --user enable --now $UNIT"
  exit 0
fi

echo "==> 启动 $UNIT"
systemctl --user enable --now "$UNIT"
sleep 1
systemctl --user --no-pager status "$UNIT" | head -12

echo
echo "常用命令（profile=$PROFILE）："
echo "  systemctl --user restart $UNIT     # 改 env 后重启"
echo "  journalctl --user -u $UNIT -f      # 看日志"
echo "  weixinbot-ctl -profile $PROFILE status"
echo "  weixinbot-ctl -profile $PROFILE send \"...\""
if ! loginctl show-user "$USER" -p Linger --value 2>/dev/null | grep -q yes; then
  echo
  echo "提示：未登录时也想让它运行，执行：loginctl enable-linger $USER"
fi
