#!/usr/bin/env bash
set -euo pipefail

# UpstreamOps 一键 Docker 部署 / 更新脚本
# 支持直接通过 curl | bash 运行，也可带命令与参数：
#   curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash
#   curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- update
#   curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- update --tag v0.5.2
#   curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- check

REPO_SLUG="${UPSTREAM_OPS_REPO:-weandy/upstream-ops}"
REPO_RAW_BASE="${UPSTREAM_OPS_RAW_BASE:-https://raw.githubusercontent.com/${REPO_SLUG}/main}"
API_BASE="${UPSTREAM_OPS_API_BASE:-https://api.github.com/repos/${REPO_SLUG}}"
SCRIPT_URL="${REPO_RAW_BASE}/scripts/install-docker.sh"

DEFAULT_DIR="/opt/upstream-ops"
if [[ "${EUID:-$(id -u)}" -ne 0 ]]; then
  DEFAULT_DIR="${HOME}/upstream-ops"
fi

INSTALL_DIR="${UPSTREAM_OPS_DIR:-$DEFAULT_DIR}"
DIR_EXPLICIT="false"
if [[ -n "${UPSTREAM_OPS_DIR:-}" ]]; then
  DIR_EXPLICIT="true"
fi

ACTION="auto" # auto | install | update | check
AUTO_YES="false"
FORCE_UPDATE="false"
SYNC_COMPOSE="false"
DEPLOY_MODE="${DEPLOY_MODE:-}"
HTTP_BIND_IP="${HTTP_BIND_IP:-}"
HTTP_PORT="${HTTP_PORT:-}"
IMAGE_TAG="${IMAGE_TAG:-}"
DB_MODE="${DB_MODE:-}"
DB_MODE_EXPLICIT="false"
if [[ -n "${DB_MODE}" ]]; then
  DB_MODE_EXPLICIT="true"
fi
TRUSTED_PROXIES="${SERVER_TRUSTED_PROXIES:-}"
TRUSTED_PROXIES_SET="false"
if [[ -n "${SERVER_TRUSTED_PROXIES+x}" ]]; then
  TRUSTED_PROXIES_SET="true"
fi
SKIP_PULL="false"
TMP_STAGE=""

# 检测结果全局状态
EXISTING_INSTALLED="false"
CUR_DB_MODE="sqlite"
CUR_TAG="latest"
CUR_BIND_IP="0.0.0.0"
CUR_PORT="8418"
CUR_CONTAINER_ID=""
CUR_CONTAINER_NAME=""
CUR_CONTAINER_STATE="not_found"
CUR_CONTAINER_HEALTH=""
CUR_CONTAINER_IMAGE=""
CUR_CONTAINER_IMAGE_ID=""
CUR_COMPOSE_CONFIG_FILES=""
CURRENT_VERSION=""
LATEST_VERSION=""
VERSION_CMP="unknown"
TARGET_TAG=""
DISCOVERED_DIRS=()
OTHER_COMPOSE_DIRS=()
STANDALONE_CONTAINERS=()

cleanup() {
  if [[ -n "${TMP_STAGE:-}" && -d "$TMP_STAGE" ]]; then
    rm -rf "$TMP_STAGE"
  fi
}
trap cleanup EXIT

usage() {
  cat <<'EOF'
UpstreamOps 一键 Docker 部署 / 更新脚本

用法:
  install-docker.sh [命令] [选项]

命令:
  (默认)                    自动检测：未安装时执行全新部署；已安装时检测版本并引导更新
  update                    一键更新已有部署（保留 .env 与 data/ 数据，无需交互确认）
  check                     仅检测本地部署状态与远程最新版本（只读，不做任何修改）
  install                   显式执行部署（如检测到已有安装，仍会安全引导至更新流程）

选项:
  --update                  等同于 update 命令（非交互一键更新）
  --check                   等同于 check 命令（仅检测版本与状态）
  -y, --yes                 非交互自动确认（检测到已安装时直接执行更新）
  --force                   即使本地与远程版本一致，也强制重新拉取镜像并刷新容器
  --sync-compose            更新时同步最新 Compose 编排模板（会先备份本地旧文件）
  --dir <路径>              安装与数据目录（root 默认 /opt/upstream-ops，普通用户默认 ~/upstream-ops）
  --mode <模式>             绑定模式：direct（新安装默认，绑定 0.0.0.0）| reverse-proxy（绑定 127.0.0.1）
  --bind <IP>               宿主机监听 IP（覆盖 --mode 默认值，支持 IPv4 / IPv6）
  --port <端口>             宿主机对外 HTTP 端口（新安装默认 8418）
  --tag <标签>              Docker 镜像标签（如 latest、v0.5.2、edge；新安装默认 latest）
  --db <类型>               数据库类型：sqlite（新安装默认）| mysql | postgres（更新时默认沿用现有配置）
  --trusted-proxies <列表>  逗号分隔的受信反代 IP/CIDR（写入 SERVER_TRUSTED_PROXIES）
  --no-pull                 跳过镜像拉取，直接启动/切换容器
  -h, --help                显示帮助信息

示例:
  # 首次部署或交互式检测更新
  curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash

  # 非交互一键更新到最新版本
  curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- update

  # 一键更新并锁定到指定版本
  curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- update --tag v0.5.2

  # 仅检查当前部署与版本状态（只读）
  curl -fsSL https://raw.githubusercontent.com/weandy/upstream-ops/main/scripts/install-docker.sh | bash -s -- check
EOF
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    update)
      ACTION="update"
      shift
      ;;
    check)
      ACTION="check"
      shift
      ;;
    install)
      ACTION="install"
      shift
      ;;
    --update)
      ACTION="update"
      shift
      ;;
    --check)
      ACTION="check"
      shift
      ;;
    -y|--yes)
      AUTO_YES="true"
      shift
      ;;
    --force)
      FORCE_UPDATE="true"
      shift
      ;;
    --sync-compose)
      SYNC_COMPOSE="true"
      shift
      ;;
    --dir)
      INSTALL_DIR="${2:?--dir 需要传入目录路径}"
      DIR_EXPLICIT="true"
      shift 2
      ;;
    --mode)
      DEPLOY_MODE="${2:?--mode 需要传入 direct 或 reverse-proxy}"
      shift 2
      ;;
    --bind)
      HTTP_BIND_IP="${2:?--bind 需要传入 IP 地址}"
      shift 2
      ;;
    --port)
      HTTP_PORT="${2:?--port 需要传入端口号}"
      shift 2
      ;;
    --tag)
      IMAGE_TAG="${2:?--tag 需要传入镜像标签}"
      shift 2
      ;;
    --db)
      DB_MODE="${2:?--db 需要传入 sqlite|mysql|postgres}"
      DB_MODE_EXPLICIT="true"
      shift 2
      ;;
    --trusted-proxies)
      TRUSTED_PROXIES="${2-}"
      TRUSTED_PROXIES_SET="true"
      shift 2
      ;;
    --no-pull)
      SKIP_PULL="true"
      shift
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "未知参数: $1" >&2
      usage >&2
      exit 1
      ;;
  esac
done

log() {
  printf '[upstream-ops] %s\n' "$*"
}

warn() {
  printf '[upstream-ops] 警告: %s\n' "$*" >&2
}

die() {
  echo "错误: $*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1
}

validate_port() {
  local p="$1"
  [[ "$p" =~ ^[0-9]+$ ]] && (( p >= 1 && p <= 65535 ))
}

validate_tag() {
  local t="$1"
  [[ -n "$t" && "${#t}" -le 128 && "$t" =~ ^[A-Za-z0-9_][A-Za-z0-9._-]*$ ]]
}

normalize_ip() {
  local raw="$1"
  raw="${raw#[}"
  raw="${raw%]}"
  printf '%s' "$raw"
}

validate_ip() {
  local ip
  ip="$(normalize_ip "$1")"
  [[ -n "$ip" ]] || return 1
  if [[ "$ip" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}$ ]]; then
    local o1 o2 o3 o4
    IFS='.' read -r o1 o2 o3 o4 <<<"$ip"
    for o in "$o1" "$o2" "$o3" "$o4"; do
      (( 10#$o >= 0 && 10#$o <= 255 )) || return 1
    done
    return 0
  fi
  if [[ "$ip" == *:* && "$ip" =~ ^[0-9a-fA-F:]+$ ]]; then
    return 0
  fi
  return 1
}

probe_host_for_bind() {
  local ip
  ip="$(normalize_ip "$1")"
  case "$ip" in
    ""|"0.0.0.0")
      printf '127.0.0.1'
      ;;
    "::")
      printf '[::1]'
      ;;
    *:*)
      printf '[%s]' "$ip"
      ;;
    *)
      printf '%s' "$ip"
      ;;
  esac
}

strip_v_prefix() {
  local v="${1:-}"
  printf '%s' "${v#v}"
}

is_strict_semver() {
  local v
  v="$(strip_v_prefix "${1:-}")"
  [[ "$v" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]
}

# 比较两个三段语义化版本号（允许带 v 前缀），输出 lt / eq / gt / unknown
compare_semver() {
  local a b
  a="$(strip_v_prefix "${1:-}")"
  b="$(strip_v_prefix "${2:-}")"
  if ! [[ "$a" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || ! [[ "$b" =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]]; then
    printf 'unknown'
    return 0
  fi
  local a1 a2 a3 b1 b2 b3
  IFS='.' read -r a1 a2 a3 <<<"$a"
  IFS='.' read -r b1 b2 b3 <<<"$b"
  if (( 10#$a1 < 10#$b1 )); then printf 'lt'; return 0; fi
  if (( 10#$a1 > 10#$b1 )); then printf 'gt'; return 0; fi
  if (( 10#$a2 < 10#$b2 )); then printf 'lt'; return 0; fi
  if (( 10#$a2 > 10#$b2 )); then printf 'gt'; return 0; fi
  if (( 10#$a3 < 10#$b3 )); then printf 'lt'; return 0; fi
  if (( 10#$a3 > 10#$b3 )); then printf 'gt'; return 0; fi
  printf 'eq'
}

can_prompt() {
  if [[ "$AUTO_YES" == "true" ]]; then
    return 1
  fi
  if [[ "${UPSTREAM_OPS_INTERACTIVE:-}" == "false" ]]; then
    return 1
  fi
  if [[ "${UPSTREAM_OPS_INTERACTIVE:-}" == "true" ]]; then
    return 0
  fi
  if [[ -t 0 && -t 1 ]]; then
    return 0
  fi
  if [[ -r /dev/tty && -w /dev/tty ]] && ( : </dev/tty ) 2>/dev/null; then
    return 0
  fi
  return 1
}

prompt_read() {
  local prompt_msg="$1"
  local var_name="$2"
  local reply=""
  printf '%s' "$prompt_msg"
  if [[ "${UPSTREAM_OPS_INTERACTIVE:-}" == "true" ]]; then
    IFS= read -r reply || true
  elif [[ -t 0 ]]; then
    IFS= read -r reply || true
  else
    IFS= read -r reply </dev/tty || true
  fi
  printf -v "$var_name" '%s' "$reply"
}

# 规范化 INSTALL_DIR（去掉末尾斜杠，根目录 / 除外）
while [[ "$INSTALL_DIR" != "/" && "$INSTALL_DIR" == */ ]]; do
  INSTALL_DIR="${INSTALL_DIR%/}"
done

if [[ -n "$DEPLOY_MODE" ]]; then
  case "$DEPLOY_MODE" in
    direct|reverse-proxy) ;;
    *)
      die "不支持的 --mode 类型: $DEPLOY_MODE（仅支持 direct / reverse-proxy）"
      ;;
  esac
fi

if [[ -n "$HTTP_BIND_IP" ]]; then
  validate_ip "$HTTP_BIND_IP" || die "无效的 --bind IP 地址: $HTTP_BIND_IP"
  HTTP_BIND_IP="$(normalize_ip "$HTTP_BIND_IP")"
fi

if [[ -n "$HTTP_PORT" ]]; then
  validate_port "$HTTP_PORT" || die "无效的 --port 端口号: $HTTP_PORT（须为 1-65535 整数）"
fi

if [[ -n "$IMAGE_TAG" ]]; then
  validate_tag "$IMAGE_TAG" || die "无效的 --tag 镜像标签: $IMAGE_TAG"
fi

if [[ -n "$DB_MODE" ]]; then
  case "$DB_MODE" in
    sqlite|mysql|postgres) ;;
    *)
      die "不支持的 --db 类型: $DB_MODE（仅支持 sqlite / mysql / postgres）"
      ;;
  esac
fi

need_cmd docker || die "未检测到 docker，请先安装 Docker（例如: curl -fsSL https://get.docker.com | sh）。"

COMPOSE_CMD=()
if docker compose version >/dev/null 2>&1; then
  COMPOSE_CMD=(docker compose)
elif need_cmd docker-compose; then
  COMPOSE_CMD=(docker-compose)
else
  die "未检测到 docker compose 插件或 docker-compose，请先安装 Docker Compose。"
fi

if ! need_cmd curl && ! need_cmd wget; then
  die "需要 curl 或 wget 来下载编排文件并检查服务状态。"
fi

http_get_text() {
  local url="$1"
  local timeout="${2:-8}"
  if need_cmd curl; then
    curl -fsSL --max-time "$timeout" -H "User-Agent: upstream-ops-installer" "$url" 2>/dev/null
  else
    wget -qO- -T "$timeout" "$url" 2>/dev/null
  fi
}

download_file() {
  local rel="$1"
  local dst="$2"
  local url="${REPO_RAW_BASE}/${rel}"
  if need_cmd curl; then
    curl -fsSL --max-time 30 "$url" -o "$dst"
  else
    wget -q -T 30 -O "$dst" "$url"
  fi
  [[ -s "$dst" ]] || die "下载文件为空或失败: $url"
}

extract_json_string() {
  local json="$1"
  local key="$2"
  local matched
  matched="$(printf '%s' "$json" | tr -d '\r\n' | grep -oE "\"${key}\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -n 1 || true)"
  if [[ -z "$matched" ]]; then
    return 0
  fi
  printf '%s' "$matched" | sed -E 's/^[^:]*:[[:space:]]*"([^"]*)"$/\1/'
}

fetch_latest_version() {
  if [[ -n "${UPSTREAM_OPS_LATEST_VERSION:-}" ]]; then
    local ov="${UPSTREAM_OPS_LATEST_VERSION}"
    [[ "$ov" == v* ]] || ov="v${ov}"
    printf '%s' "$ov"
    return 0
  fi

  local body="" best=""
  # 1) 优先从 GitHub Tags API 获取最高 semver 标签（与 publish.yml 的 v*.*.* 触发条件一致）
  if body="$(http_get_text "${API_BASE}/tags?per_page=30" 8)"; then
    best="$(
      {
        printf '%s\n' "$body" \
          | grep -oE '"name"[[:space:]]*:[[:space:]]*"v[0-9]+\.[0-9]+\.[0-9]+"' \
          | sed -E 's/.*"v([0-9]+\.[0-9]+\.[0-9]+)"/\1/' \
          | awk -F. '{ printf "%09d.%09d.%09d %s\n", $1, $2, $3, $0 }' \
          | LC_ALL=C sort -r \
          | head -n 1 \
          | awk 'NF >= 2 { print "v" $2 }'
      } 2>/dev/null || true
    )"
  fi

  # 2) 回退到 GitHub Releases latest
  if [[ -z "$best" ]]; then
    if body="$(http_get_text "${API_BASE}/releases/latest" 8)"; then
      local rel_tag=""
      rel_tag="$(extract_json_string "$body" "tag_name" || true)"
      if is_strict_semver "$rel_tag"; then
        best="v$(strip_v_prefix "$rel_tag")"
      fi
    fi
  fi

  # 3) 回退到 raw 仓库的 backend/global/version.go（适配 API 限流或镜像源）
  if [[ -z "$best" ]]; then
    if body="$(http_get_text "${REPO_RAW_BASE}/backend/global/version.go" 8)"; then
      local raw_ver=""
      raw_ver="$(
        printf '%s\n' "$body" \
          | sed -nE 's/.*const[[:space:]]+VERSION[[:space:]]*=[[:space:]]*"([0-9]+\.[0-9]+\.[0-9]+)".*/\1/p' \
          | head -n 1 || true
      )"
      if [[ -n "$raw_ver" ]]; then
        best="v${raw_ver}"
      fi
    fi
  fi

  printf '%s' "$best"
}

gen_hex_bytes() {
  local nbytes="$1"
  if need_cmd openssl; then
    openssl rand -hex "$nbytes"
  elif [[ -r /dev/urandom ]] && need_cmd od; then
    LC_ALL=C od -An -tx1 -N"$nbytes" /dev/urandom | tr -d ' \r\n'
  else
    die "无法安全生成随机密钥（需要 openssl 或 /dev/urandom + od）。"
  fi
}

gen_secret() {
  gen_hex_bytes 32
}

gen_password() {
  gen_hex_bytes 12
}

is_placeholder_secret() {
  local s="${1:-}"
  local lower
  lower="$(printf '%s' "$s" | tr '[:upper:]' '[:lower:]')"
  [[ -z "$s" || "${#s}" -lt 32 || "$lower" == *"please-change-me"* || "$lower" == *"replace-with-"* || "$lower" == *"change-me"* ]]
}

set_env_kv() {
  local file="$1"
  local key="$2"
  local val="$3"
  local tmp="${file}.tmp.$$"
  if grep -qE "^${key}=" "$file"; then
    UPSTREAM_OPS_VAL="$val" awk -v k="$key" '
      BEGIN { FS="="; OFS="=" }
      $1 == k { print k, ENVIRON["UPSTREAM_OPS_VAL"]; next }
      { sub(/\r$/, ""); print }
    ' "$file" >"$tmp" && mv "$tmp" "$file"
  else
    printf '%s=%s\n' "$key" "$val" >>"$file"
  fi
}

get_env_val() {
  local file="$1"
  local key="$2"
  [[ -f "$file" ]] || return 0
  awk -v k="$key" -F= '$1 == k { sub(/^[^=]*=/, ""); sub(/\r$/, ""); print; exit }' "$file"
}

infer_db_mode() {
  local dir="$1"
  local env_file="$dir/.env"
  if [[ -f "$env_file" ]]; then
    local saved_mode
    saved_mode="$(get_env_val "$env_file" "DB_MODE" || true)"
    case "$saved_mode" in
      sqlite|mysql|postgres)
        printf '%s' "$saved_mode"
        return 0
        ;;
    esac
    local saved_driver
    saved_driver="$(get_env_val "$env_file" "DATABASE_DRIVER" || true)"
    case "$saved_driver" in
      mysql|postgres)
        printf '%s' "$saved_driver"
        return 0
        ;;
    esac
  fi

  local has_mysql="false"
  local has_postgres="false"
  [[ -f "$dir/docker-compose.mysql.yml" ]] && has_mysql="true"
  [[ -f "$dir/docker-compose.postgres.yml" ]] && has_postgres="true"

  if [[ "$has_mysql" == "true" && "$has_postgres" == "true" ]]; then
    die "同时检测到 docker-compose.mysql.yml 与 docker-compose.postgres.yml，请显式传入 --db sqlite|mysql|postgres。"
  elif [[ "$has_mysql" == "true" ]]; then
    printf 'mysql'
    return 0
  elif [[ "$has_postgres" == "true" ]]; then
    printf 'postgres'
    return 0
  fi

  printf 'sqlite'
}

is_upstream_ops_image() {
  local img="${1:-}"
  [[ -n "$img" ]] || return 1
  # 去掉 @sha256:... 摘要
  img="${img%%@*}"
  # 仅去掉最后一个 / 之后的 :tag，避免误截 registry:5000 中的端口
  local last_seg="${img##*/}"
  if [[ "$last_seg" == *:* ]]; then
    img="${img%:*}"
  fi
  local repo_lower slug_lower
  repo_lower="$(printf '%s' "$img" | tr '[:upper:]' '[:lower:]')"
  slug_lower="$(printf '%s' "$REPO_SLUG" | tr '[:upper:]' '[:lower:]')"
  [[ "$repo_lower" == "ghcr.io/${slug_lower}" || "$repo_lower" == "${slug_lower}" || "$repo_lower" == */upstream-ops || "$repo_lower" == "upstream-ops" ]]
}

dir_compose_references_upstream_ops() {
  local dir="$1"
  [[ -f "$dir/docker-compose.yml" ]] && grep -qiE 'upstream-ops' "$dir/docker-compose.yml"
}

dir_is_unrelated_compose() {
  local dir="$1"
  [[ -f "$dir/docker-compose.yml" ]] && ! dir_compose_references_upstream_ops "$dir" && [[ ! -f "$dir/data/upstream-ops.db" ]]
}

# 用于自动发现目录的严格判定：必须有指向 upstream-ops 的 compose 文件或数据库文件
dir_is_upstream_ops_dir() {
  local dir="$1"
  dir_compose_references_upstream_ops "$dir" || [[ -f "$dir/data/upstream-ops.db" ]]
}

dir_has_install() {
  local dir="$1"
  if dir_is_unrelated_compose "$dir"; then
    return 1
  fi
  [[ -f "$dir/docker-compose.yml" || -f "$dir/.env" || -f "$dir/data/upstream-ops.db" || -f "$dir/data/config.yaml" ]]
}

array_contains() {
  local needle="$1"
  shift
  local item
  for item in "$@"; do
    [[ "$item" == "$needle" ]] && return 0
  done
  return 1
}

reset_container_state() {
  CUR_CONTAINER_ID=""
  CUR_CONTAINER_NAME=""
  CUR_CONTAINER_STATE="not_found"
  CUR_CONTAINER_HEALTH=""
  CUR_CONTAINER_IMAGE=""
  CUR_CONTAINER_IMAGE_ID=""
  CUR_COMPOSE_CONFIG_FILES=""
}

# 扫描本机全部 UpstreamOps 容器（严格按 .Config.Image 镜像仓库名与 Compose 标签识别，不按容器名匹配）
# - 匹配 target_dir 的 Compose 容器直接填充 CUR_CONTAINER_*
# - 其他合法 UpstreamOps Compose 目录记录到 DISCOVERED_DIRS
# - 非 Compose（docker run）运行的 UpstreamOps 容器记录到 STANDALONE_CONTAINERS
scan_upstream_ops_containers() {
  local target_dir="$1"
  reset_container_state
  DISCOVERED_DIRS=()
  STANDALONE_CONTAINERS=()

  local raw_ids=""
  raw_ids="$(docker ps -aq 2>/dev/null || true)"
  [[ -n "$raw_ids" ]] || return 0

  local all_ids=() cid
  while IFS= read -r cid; do
    cid="${cid%$'\r'}"
    [[ -n "$cid" ]] && all_ids+=("$cid")
  done <<<"$raw_ids"
  (( ${#all_ids[@]} > 0 )) || return 0

  local inspect_out=""
  inspect_out="$(docker inspect --format '{{.Id}}|{{.Name}}|{{.State.Status}}|{{if .State.Health}}{{.State.Health.Status}}{{end}}|{{.Config.Image}}|{{.Image}}|{{index .Config.Labels "com.docker.compose.project.working_dir"}}|{{index .Config.Labels "com.docker.compose.service"}}|{{index .Config.Labels "com.docker.compose.project.config_files"}}' "${all_ids[@]}" 2>/dev/null || true)"
  [[ -n "$inspect_out" ]] || return 0

  local line c_id c_name c_state c_health c_image c_image_id c_workdir c_service c_cfg
  while IFS= read -r line; do
    line="${line%$'\r'}"
    [[ -n "$line" ]] || continue
    IFS='|' read -r c_id c_name c_state c_health c_image c_image_id c_workdir c_service c_cfg <<<"$line"
    c_name="${c_name#/}"
    while [[ "$c_workdir" != "/" && "$c_workdir" == */ ]]; do
      c_workdir="${c_workdir%/}"
    done

    # 严格按容器实际镜像校验，排除 mysql / postgres 及其他同名不相关容器
    if ! is_upstream_ops_image "$c_image"; then
      continue
    fi
    if [[ -n "$c_service" && "$c_service" != "app" ]]; then
      continue
    fi

    # 非 Compose（docker run）独立容器
    if [[ -z "$c_workdir" ]]; then
      local standalone_desc="${c_name} (${c_state:-unknown}, ${c_image})"
      if (( ${#STANDALONE_CONTAINERS[@]} == 0 )) || ! array_contains "$standalone_desc" "${STANDALONE_CONTAINERS[@]}"; then
        STANDALONE_CONTAINERS+=("$standalone_desc")
      fi
      continue
    fi

    if [[ "$c_workdir" == "$target_dir" ]]; then
      if [[ -z "$CUR_CONTAINER_ID" || "$c_state" == "running" ]]; then
        CUR_CONTAINER_ID="$c_id"
        CUR_CONTAINER_NAME="$c_name"
        CUR_CONTAINER_STATE="${c_state:-unknown}"
        CUR_CONTAINER_HEALTH="$c_health"
        CUR_CONTAINER_IMAGE="$c_image"
        CUR_CONTAINER_IMAGE_ID="$c_image_id"
        CUR_COMPOSE_CONFIG_FILES="$c_cfg"
      fi
      continue
    fi

    if [[ -d "$c_workdir" ]] && dir_is_upstream_ops_dir "$c_workdir"; then
      if (( ${#DISCOVERED_DIRS[@]} == 0 )) || ! array_contains "$c_workdir" "${DISCOVERED_DIRS[@]}"; then
        DISCOVERED_DIRS+=("$c_workdir")
      fi
    fi
  done <<<"$inspect_out"
}

extract_verified_version() {
  local body="$1"
  local app_name="" ver=""
  app_name="$(extract_json_string "$body" "name" || true)"
  if [[ -n "$app_name" && "$app_name" != "upstream-ops" ]]; then
    return 0
  fi
  ver="$(extract_json_string "$body" "version" || true)"
  printf '%s' "$ver"
}

probe_running_version() {
  local bind_ip="$1"
  local port="$2"
  local cid="${3:-}"

  local host url body ver=""
  host="$(probe_host_for_bind "$bind_ip")"
  url="http://${host}:${port}/api/version"
  if body="$(http_get_text "$url" 5)"; then
    ver="$(extract_verified_version "$body" || true)"
  fi

  if [[ -z "$ver" && -n "$cid" ]]; then
    if body="$(docker exec "$cid" wget -qO- -T 4 http://127.0.0.1:8418/api/version 2>/dev/null || true)"; then
      ver="$(extract_verified_version "$body" || true)"
    fi
  fi

  printf '%s' "$ver"
}

load_existing_dir_metadata() {
  CUR_DB_MODE="$(infer_db_mode "$INSTALL_DIR")"
  CUR_TAG="latest"
  CUR_BIND_IP="0.0.0.0"
  CUR_PORT="8418"
  CURRENT_VERSION=""

  if [[ -f "$INSTALL_DIR/.env" ]]; then
    local env_tag env_bind env_port
    env_tag="$(get_env_val "$INSTALL_DIR/.env" "IMAGE_TAG" || true)"
    env_bind="$(get_env_val "$INSTALL_DIR/.env" "HTTP_BIND_IP" || true)"
    env_port="$(get_env_val "$INSTALL_DIR/.env" "HTTP_PORT" || true)"
    [[ -n "$env_tag" ]] && CUR_TAG="$env_tag"
    [[ -n "$env_bind" ]] && CUR_BIND_IP="$env_bind"
    [[ -n "$env_port" ]] && CUR_PORT="$env_port"
  fi

  if [[ "$CUR_CONTAINER_STATE" == "running" ]]; then
    CURRENT_VERSION="$(probe_running_version "$CUR_BIND_IP" "$CUR_PORT" "$CUR_CONTAINER_ID" || true)"
  fi
  if [[ -z "$CURRENT_VERSION" && -n "$CUR_CONTAINER_IMAGE_ID" ]]; then
    local img_ver=""
    img_ver="$(docker image inspect --format '{{index .Config.Labels "org.opencontainers.image.version"}}' "$CUR_CONTAINER_IMAGE_ID" 2>/dev/null || true)"
    if is_strict_semver "$img_ver"; then
      CURRENT_VERSION="$(strip_v_prefix "$img_ver")"
    fi
  fi
}

print_standalone_warning() {
  if (( ${#STANDALONE_CONTAINERS[@]} == 0 )); then
    return 0
  fi
  echo ""
  warn "检测到非 Docker Compose（docker run）方式运行的 UpstreamOps 容器:"
  local sc
  for sc in "${STANDALONE_CONTAINERS[@]}"; do
    echo "  - ${sc}" >&2
  done
}

select_multi_instance_dir() {
  echo ""
  echo "============================================================"
  echo "检测到本机存在多个 UpstreamOps 部署目录"
  echo "============================================================"
  local i=1 d
  for d in "${DISCOVERED_DIRS[@]}"; do
    echo "  [${i}] ${d}"
    i=$((i + 1))
  done
  echo "  [0] 退出"
  echo "============================================================"

  if [[ "$ACTION" == "check" ]]; then
    echo "请使用 --dir <路径> 指定要检查或更新的实例，例如:"
    echo "  curl -fsSL ${SCRIPT_URL} | bash -s -- check --dir ${DISCOVERED_DIRS[0]}"
    echo "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --dir ${DISCOVERED_DIRS[0]}"
    exit 0
  fi

  if [[ "$ACTION" == "update" ]] || ! can_prompt; then
    echo "错误: 检测到多个 UpstreamOps 部署目录，为避免更新错实例，请显式传入 --dir <路径>。" >&2
    for d in "${DISCOVERED_DIRS[@]}"; do
      echo "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --dir ${d}" >&2
    done
    exit 1
  fi

  local choice=""
  prompt_read "请选择要操作的实例编号 [1]: " choice
  choice="${choice:-1}"
  if [[ "$choice" == "0" || "$choice" == "q" || "$choice" == "Q" ]]; then
    log "已退出，未做任何修改。"
    exit 0
  fi
  if ! [[ "$choice" =~ ^[0-9]+$ ]] || (( choice < 1 || choice > ${#DISCOVERED_DIRS[@]} )); then
    die "无效选项: $choice"
  fi

  INSTALL_DIR="${DISCOVERED_DIRS[$((choice - 1))]}"
  scan_upstream_ops_containers "$INSTALL_DIR"
  OTHER_COMPOSE_DIRS=()
  if (( ${#DISCOVERED_DIRS[@]} > 0 )); then
    OTHER_COMPOSE_DIRS=("${DISCOVERED_DIRS[@]}")
  fi
  EXISTING_INSTALLED="true"
  load_existing_dir_metadata
}

detect_existing_installation() {
  if dir_is_unrelated_compose "$INSTALL_DIR"; then
    die "目录 ${INSTALL_DIR} 已存在非 UpstreamOps 的 docker-compose.yml，已中止操作以避免覆盖其他项目；请使用 --dir 指定专用目录。"
  fi

  scan_upstream_ops_containers "$INSTALL_DIR"
  OTHER_COMPOSE_DIRS=()

  if dir_has_install "$INSTALL_DIR"; then
    EXISTING_INSTALLED="true"
    if (( ${#DISCOVERED_DIRS[@]} > 0 )); then
      OTHER_COMPOSE_DIRS=("${DISCOVERED_DIRS[@]}")
    fi
    load_existing_dir_metadata
    return 0
  fi

  if [[ "$DIR_EXPLICIT" != "true" ]]; then
    if (( ${#DISCOVERED_DIRS[@]} == 1 )); then
      INSTALL_DIR="${DISCOVERED_DIRS[0]}"
      scan_upstream_ops_containers "$INSTALL_DIR"
      EXISTING_INSTALLED="true"
      load_existing_dir_metadata
      return 0
    elif (( ${#DISCOVERED_DIRS[@]} > 1 )); then
      select_multi_instance_dir
      return 0
    fi
  fi
}

format_container_status() {
  if [[ -z "$CUR_CONTAINER_ID" || "$CUR_CONTAINER_STATE" == "not_found" ]]; then
    printf '未创建/未运行'
    return 0
  fi
  if [[ -n "$CUR_CONTAINER_HEALTH" ]]; then
    printf '%s (%s) [%s]' "$CUR_CONTAINER_STATE" "$CUR_CONTAINER_HEALTH" "$CUR_CONTAINER_NAME"
  else
    printf '%s [%s]' "$CUR_CONTAINER_STATE" "$CUR_CONTAINER_NAME"
  fi
}

compute_default_target_tag() {
  local cur_tag="$1"
  local latest="$2"
  if [[ -n "$IMAGE_TAG" ]]; then
    printf '%s' "$IMAGE_TAG"
    return 0
  fi
  if is_strict_semver "$cur_tag" && [[ -n "$latest" ]]; then
    local cmp
    cmp="$(compare_semver "$cur_tag" "$latest")"
    if [[ "$cmp" == "lt" ]]; then
      if [[ "$cur_tag" == v* ]]; then
        printf '%s' "$latest"
      else
        printf '%s' "$(strip_v_prefix "$latest")"
      fi
      return 0
    fi
  fi
  printf '%s' "$cur_tag"
}

print_detection_summary() {
  local cur_ver_display="未知（容器未运行或接口不可达）"
  if [[ -n "$CURRENT_VERSION" ]]; then
    cur_ver_display="$CURRENT_VERSION"
  fi

  local latest_display="获取失败（网络受限或 API 限流）"
  local status_hint="将按目标镜像标签尝试拉取更新"
  if [[ -n "$LATEST_VERSION" ]]; then
    latest_display="$LATEST_VERSION"
    case "$VERSION_CMP" in
      lt)
        status_hint="发现新版本可更新（${CURRENT_VERSION} -> ${LATEST_VERSION}）"
        ;;
      eq)
        if [[ "$CUR_TAG" == "edge" ]]; then
          status_hint="当前跟踪 edge 分支镜像（最新稳定版 ${LATEST_VERSION}），可拉取最新提交构建"
        elif [[ "$CUR_CONTAINER_STATE" != "running" ]]; then
          status_hint="版本号一致 (${LATEST_VERSION})，但容器当前未运行"
        else
          status_hint="当前已是最新版本 (${LATEST_VERSION})"
        fi
        ;;
      gt)
        status_hint="当前运行版本 (${CURRENT_VERSION}) 高于远程最新稳定版 (${LATEST_VERSION})"
        ;;
      *)
        status_hint="未能读取当前运行版本，建议执行更新或检查容器状态"
        ;;
    esac
  fi

  cat <<EOF

============================================================
检测到本地已安装 UpstreamOps
============================================================
安装目录: ${INSTALL_DIR}
数据库模式: ${CUR_DB_MODE}
容器状态: $(format_container_status)
当前镜像标签: ${CUR_TAG}
当前运行版本: ${cur_ver_display}
远程最新版本: ${latest_display}
版本判断: ${status_hint}
============================================================
EOF
}

has_explicit_update_overrides() {
  [[ -n "$IMAGE_TAG" || -n "$HTTP_PORT" || -n "$HTTP_BIND_IP" || -n "$DEPLOY_MODE" || "$DB_MODE_EXPLICIT" == "true" || "$TRUSTED_PROXIES_SET" == "true" || "$SYNC_COMPOSE" == "true" || "$FORCE_UPDATE" == "true" ]]
}

build_compose_files_for_update() {
  local use_db="$1"
  COMPOSE_FILES=()

  # 当未切换数据库且未同步模板时，优先复用原容器记录的 compose 文件组合（保留自定义扩展）
  if [[ "$DB_MODE_EXPLICIT" != "true" && "$SYNC_COMPOSE" != "true" && -n "$CUR_COMPOSE_CONFIG_FILES" ]]; then
    local all_exist="true"
    local parsed=()
    local f
    IFS=',' read -r -a parsed <<<"$CUR_COMPOSE_CONFIG_FILES"
    for f in "${parsed[@]}"; do
      if [[ -z "$f" || ! -f "$f" ]]; then
        all_exist="false"
        break
      fi
    done
    if [[ "$all_exist" == "true" && "${#parsed[@]}" -gt 0 ]]; then
      for f in "${parsed[@]}"; do
        COMPOSE_FILES+=(-f "$f")
      done
      return 0
    fi
  fi

  COMPOSE_FILES=(-f "$INSTALL_DIR/docker-compose.yml")
  if [[ "$use_db" == "mysql" ]]; then
    COMPOSE_FILES+=(-f "$INSTALL_DIR/docker-compose.mysql.yml")
  elif [[ "$use_db" == "postgres" ]]; then
    COMPOSE_FILES+=(-f "$INSTALL_DIR/docker-compose.postgres.yml")
  fi
}

validate_compose_with_env() {
  local env_file="$1"
  shift
  local compose_args=("$@")
  if "${COMPOSE_CMD[@]}" --help 2>&1 | grep -q -- '--env-file'; then
    (cd "$INSTALL_DIR" && "${COMPOSE_CMD[@]}" --env-file "$env_file" "${compose_args[@]}" config -q)
  else
    (cd "$INSTALL_DIR" && "${COMPOSE_CMD[@]}" "${compose_args[@]}" config -q)
  fi
}

backup_file_if_exists() {
  local f="$1"
  local ts="$2"
  if [[ -f "$f" ]]; then
    local bak="${f}.bak.${ts}"
    cp -p "$f" "$bak"
    log "已备份原文件: $bak"
  fi
}

wait_for_healthz() {
  local bind_ip="$1"
  local port="$2"
  local probe_host probe_url ready="false"
  probe_host="$(probe_host_for_bind "$bind_ip")"
  probe_url="http://${probe_host}:${port}/healthz"

  log "等待宿主机端口健康检查就绪 (${probe_url})..."
  for _ in $(seq 1 30); do
    if need_cmd curl; then
      if curl -fsS --max-time 5 "$probe_url" >/dev/null 2>&1; then
        ready="true"
        break
      fi
    elif need_cmd wget; then
      if wget -qO- -T 5 "$probe_url" >/dev/null 2>&1; then
        ready="true"
        break
      fi
    fi
    sleep 2
  done

  if [[ "$ready" != "true" ]]; then
    echo "错误: 服务在预期时间内未通过健康检查 (${probe_url})。" >&2
    echo "请运行以下排查命令查看容器状态与日志:" >&2
    echo "  cd ${INSTALL_DIR} && ${COMPOSE_CMD[*]} ${COMPOSE_FILES[*]} ps" >&2
    echo "  cd ${INSTALL_DIR} && ${COMPOSE_CMD[*]} ${COMPOSE_FILES[*]} logs --tail=100 app" >&2
    exit 1
  fi
}

run_update_flow() {
  local effective_db="$CUR_DB_MODE"
  if [[ -n "$DB_MODE" ]]; then
    effective_db="$DB_MODE"
  fi

  TARGET_TAG="$(compute_default_target_tag "$CUR_TAG" "$LATEST_VERSION")"
  validate_tag "$TARGET_TAG" || die "无效的目标镜像标签: $TARGET_TAG"

  # 保护 sha-* 不可变提交快照标签，除非用户显式指定 --tag 或 --force
  if [[ -z "$IMAGE_TAG" && "$CUR_TAG" == sha-* && "$FORCE_UPDATE" != "true" && "$SYNC_COMPOSE" != "true" ]]; then
    log "当前镜像标签为固定提交快照 (${CUR_TAG})，未自动更改。"
    log "如需切换到最新版本，请显式指定标签，例如:"
    if [[ -n "$LATEST_VERSION" ]]; then
      log "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --tag ${LATEST_VERSION}"
    else
      log "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --tag latest"
    fi
    exit 0
  fi

  # 判断是否需要执行更新
  local need_update="false"
  if [[ "$FORCE_UPDATE" == "true" || "$SYNC_COMPOSE" == "true" ]]; then
    need_update="true"
  elif [[ "$TARGET_TAG" != "$CUR_TAG" ]]; then
    need_update="true"
  elif [[ "$TARGET_TAG" == "edge" ]]; then
    need_update="true"
  elif [[ -n "$HTTP_PORT" || -n "$HTTP_BIND_IP" || -n "$DEPLOY_MODE" || "$DB_MODE_EXPLICIT" == "true" || "$TRUSTED_PROXIES_SET" == "true" ]]; then
    need_update="true"
  elif [[ "$CUR_CONTAINER_STATE" != "running" || ( -n "$CUR_CONTAINER_HEALTH" && "$CUR_CONTAINER_HEALTH" != "healthy" ) ]]; then
    need_update="true"
  elif [[ -z "$CURRENT_VERSION" || -z "$LATEST_VERSION" || "$VERSION_CMP" == "lt" ]]; then
    need_update="true"
  fi

  if [[ "$need_update" != "true" ]]; then
    log "当前已是最新版本 (${CURRENT_VERSION}，镜像标签: ${CUR_TAG})，无需更新。"
    log "如需强制重新拉取当前标签镜像，请追加 --force；如需切换版本标签，请使用 --tag <标签>。"
    exit 0
  fi

  mkdir -p "$INSTALL_DIR/data"
  cd "$INSTALL_DIR"

  local has_existing_data="false"
  if [[ -f "$INSTALL_DIR/data/upstream-ops.db" || -f "$INSTALL_DIR/data/config.yaml" ]]; then
    has_existing_data="true"
  fi

  if [[ ! -f "$INSTALL_DIR/.env" ]]; then
    if [[ "$has_existing_data" == "true" ]]; then
      die "检测到已有 $INSTALL_DIR/data 数据但缺少 .env。请先恢复原有的 .env（特别是 APP_SECRET），再重新运行更新。"
    fi
    die "更新模式下未找到 $INSTALL_DIR/.env；如需全新初始化，请改用不带 update 参数的安装流程。"
  fi

  TMP_STAGE="$(mktemp -d)"
  umask 077
  cp "$INSTALL_DIR/.env" "$TMP_STAGE/.env"
  chmod 600 "$TMP_STAGE/.env"

  local cur_secret
  cur_secret="$(get_env_val "$TMP_STAGE/.env" "APP_SECRET" || true)"
  if is_placeholder_secret "$cur_secret"; then
    if [[ "$has_existing_data" == "true" ]]; then
      die "检测到已有数据但 .env 中的 APP_SECRET 为空或占位值。为防止既有加密数据无法解密，已中止自动覆盖；请核实原 APP_SECRET 后手动修复 .env。"
    fi
    set_env_kv "$TMP_STAGE/.env" "APP_SECRET" "$(gen_secret)"
    log "检测到 .env 中 APP_SECRET 为空或占位值（且无存量数据），已自动替换为随机密钥。"
  fi

  local need_download_base="false"
  local need_download_db="false"
  if [[ "$SYNC_COMPOSE" == "true" || ! -f "$INSTALL_DIR/docker-compose.yml" ]]; then
    need_download_base="true"
  fi
  if [[ "$effective_db" == "mysql" && ( "$SYNC_COMPOSE" == "true" || ! -f "$INSTALL_DIR/docker-compose.mysql.yml" ) ]]; then
    need_download_db="true"
  elif [[ "$effective_db" == "postgres" && ( "$SYNC_COMPOSE" == "true" || ! -f "$INSTALL_DIR/docker-compose.postgres.yml" ) ]]; then
    need_download_db="true"
  fi

  if [[ "$TARGET_TAG" != "$CUR_TAG" || -n "$IMAGE_TAG" ]]; then
    set_env_kv "$TMP_STAGE/.env" "IMAGE_TAG" "$TARGET_TAG"
    if [[ "$SYNC_COMPOSE" != "true" && -f "$INSTALL_DIR/docker-compose.yml" ]] && ! grep -q 'IMAGE_TAG' "$INSTALL_DIR/docker-compose.yml"; then
      warn "检测到本地 docker-compose.yml 未引用 IMAGE_TAG 变量，--tag 变更可能不会生效；如需同步标准模板请追加 --sync-compose。"
    fi
  fi
  if [[ "$DB_MODE_EXPLICIT" == "true" ]]; then
    set_env_kv "$TMP_STAGE/.env" "DB_MODE" "$effective_db"
  fi
  if [[ -n "$HTTP_BIND_IP" ]]; then
    set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "$HTTP_BIND_IP"
  elif [[ "$DEPLOY_MODE" == "reverse-proxy" ]]; then
    set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "127.0.0.1"
  elif [[ "$DEPLOY_MODE" == "direct" ]]; then
    set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "0.0.0.0"
  fi
  if [[ -n "$HTTP_PORT" ]]; then
    set_env_kv "$TMP_STAGE/.env" "HTTP_PORT" "$HTTP_PORT"
  fi
  if [[ "$TRUSTED_PROXIES_SET" == "true" ]]; then
    set_env_kv "$TMP_STAGE/.env" "SERVER_TRUSTED_PROXIES" "$TRUSTED_PROXIES"
  fi

  if [[ "$effective_db" == "mysql" ]]; then
    local cur_pw cur_root_pw
    cur_pw="$(get_env_val "$TMP_STAGE/.env" "MYSQL_PASSWORD" || true)"
    cur_root_pw="$(get_env_val "$TMP_STAGE/.env" "MYSQL_ROOT_PASSWORD" || true)"
    if [[ -z "$cur_pw" || "$cur_pw" == "change-me" || -z "$cur_root_pw" || "$cur_root_pw" == "change-me-root" ]]; then
      if [[ "$has_existing_data" == "true" ]] && docker volume ls -q 2>/dev/null | grep -q 'mysql-data'; then
        die "检测到已有 MySQL 数据卷且 .env 中仍为空或占位密码（change-me），请先在 MySQL 内修改密码并手动写入 .env 后再升级。"
      fi
      [[ -z "$cur_pw" || "$cur_pw" == "change-me" ]] && set_env_kv "$TMP_STAGE/.env" "MYSQL_PASSWORD" "$(gen_password)"
      [[ -z "$cur_root_pw" || "$cur_root_pw" == "change-me-root" ]] && set_env_kv "$TMP_STAGE/.env" "MYSQL_ROOT_PASSWORD" "$(gen_password)"
    fi
  elif [[ "$effective_db" == "postgres" ]]; then
    local cur_pg_pw
    cur_pg_pw="$(get_env_val "$TMP_STAGE/.env" "POSTGRES_PASSWORD" || true)"
    if [[ -z "$cur_pg_pw" || "$cur_pg_pw" == "change-me" ]]; then
      if [[ "$has_existing_data" == "true" ]] && docker volume ls -q 2>/dev/null | grep -q 'postgres-data'; then
        die "检测到已有 PostgreSQL 数据卷且 .env 中仍为空或占位密码（change-me），请先在 PostgreSQL 内修改密码并手动写入 .env 后再升级。"
      fi
      set_env_kv "$TMP_STAGE/.env" "POSTGRES_PASSWORD" "$(gen_password)"
    fi
  fi

  if [[ "$need_download_base" == "true" || "$need_download_db" == "true" ]]; then
    log "下载最新 Docker Compose 编排模板..."
    local staged_files=()
    if [[ "$need_download_base" == "true" ]]; then
      download_file "docker-compose.yml" "$TMP_STAGE/docker-compose.yml"
      download_file ".env.example" "$TMP_STAGE/.env.example"
      staged_files+=(-f "$TMP_STAGE/docker-compose.yml")
    else
      staged_files+=(-f "$INSTALL_DIR/docker-compose.yml")
    fi
    if [[ "$effective_db" == "mysql" ]]; then
      if [[ "$need_download_db" == "true" ]]; then
        download_file "docker-compose.mysql.yml" "$TMP_STAGE/docker-compose.mysql.yml"
        staged_files+=(-f "$TMP_STAGE/docker-compose.mysql.yml")
      else
        staged_files+=(-f "$INSTALL_DIR/docker-compose.mysql.yml")
      fi
    elif [[ "$effective_db" == "postgres" ]]; then
      if [[ "$need_download_db" == "true" ]]; then
        download_file "docker-compose.postgres.yml" "$TMP_STAGE/docker-compose.postgres.yml"
        staged_files+=(-f "$TMP_STAGE/docker-compose.postgres.yml")
      else
        staged_files+=(-f "$INSTALL_DIR/docker-compose.postgres.yml")
      fi
    fi

    log "校验新编排模板与配置..."
    validate_compose_with_env "$TMP_STAGE/.env" "${staged_files[@]}"

    local ts
    ts="$(date +%Y%m%d-%H%M%S)"
    if [[ "$need_download_base" == "true" ]]; then
      [[ "$SYNC_COMPOSE" == "true" ]] && backup_file_if_exists "$INSTALL_DIR/docker-compose.yml" "$ts"
      mv "$TMP_STAGE/docker-compose.yml" "$INSTALL_DIR/docker-compose.yml"
      mv "$TMP_STAGE/.env.example" "$INSTALL_DIR/.env.example"
    fi
    if [[ "$need_download_db" == "true" ]]; then
      if [[ "$effective_db" == "mysql" ]]; then
        [[ "$SYNC_COMPOSE" == "true" ]] && backup_file_if_exists "$INSTALL_DIR/docker-compose.mysql.yml" "$ts"
        mv "$TMP_STAGE/docker-compose.mysql.yml" "$INSTALL_DIR/docker-compose.mysql.yml"
      elif [[ "$effective_db" == "postgres" ]]; then
        [[ "$SYNC_COMPOSE" == "true" ]] && backup_file_if_exists "$INSTALL_DIR/docker-compose.postgres.yml" "$ts"
        mv "$TMP_STAGE/docker-compose.postgres.yml" "$INSTALL_DIR/docker-compose.postgres.yml"
      fi
    fi
  fi

  build_compose_files_for_update "$effective_db"

  if ! cmp -s "$TMP_STAGE/.env" "$INSTALL_DIR/.env"; then
    log "校验更新后的 .env 配置..."
    validate_compose_with_env "$TMP_STAGE/.env" "${COMPOSE_FILES[@]}"
    mv "$TMP_STAGE/.env" "$INSTALL_DIR/.env"
    chmod 600 "$INSTALL_DIR/.env"
    log "已更新 .env（现有 APP_SECRET 与其他密钥已完整保留）。"
  else
    log "保留现有 .env 与本地 Compose 配置不变。"
  fi

  local final_tag final_bind_ip final_port
  final_tag="$(get_env_val "$INSTALL_DIR/.env" "IMAGE_TAG" || echo latest)"
  final_tag="${final_tag:-latest}"
  final_bind_ip="$(get_env_val "$INSTALL_DIR/.env" "HTTP_BIND_IP" || echo 0.0.0.0)"
  final_bind_ip="${final_bind_ip:-0.0.0.0}"
  final_port="$(get_env_val "$INSTALL_DIR/.env" "HTTP_PORT" || echo 8418)"
  final_port="${final_port:-8418}"

  if [[ "$SKIP_PULL" != "true" ]]; then
    log "拉取应用镜像 ghcr.io/${REPO_SLUG}:${final_tag}..."
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" pull app
  fi

  log "平滑切换容器（保留 ./data 与数据库数据）..."
  if "${COMPOSE_CMD[@]}" up --help 2>&1 | grep -q -- '--wait'; then
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" up -d --wait --wait-timeout 90
  else
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" up -d
  fi

  wait_for_healthz "$final_bind_ip" "$final_port"

  local new_cid="" new_version=""
  new_cid="$("${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" ps -q app 2>/dev/null | head -n 1 || true)"
  new_version="$(probe_running_version "$final_bind_ip" "$final_port" "$new_cid" || true)"

  local tag_summary="$final_tag"
  if [[ "$CUR_TAG" != "$final_tag" ]]; then
    tag_summary="${CUR_TAG} -> ${final_tag}"
  fi

  local ver_summary="${new_version:-未知}"
  if [[ -n "$CURRENT_VERSION" && -n "$new_version" && "$CURRENT_VERSION" != "$new_version" ]]; then
    ver_summary="${CURRENT_VERSION} -> ${new_version}"
  elif [[ -n "$new_version" ]]; then
    ver_summary="${new_version}"
  fi

  cat <<EOF

============================================================
UpstreamOps 更新完成
============================================================
安装目录: ${INSTALL_DIR}
数据库模式: ${effective_db}
镜像标签: ${tag_summary}
运行版本: ${ver_summary}
数据目录: ${INSTALL_DIR}/data（已完整保留）
健康检查: 已就绪 (/healthz ok)
EOF

  if [[ -n "$CURRENT_VERSION" && -n "$new_version" && "$CURRENT_VERSION" != "$new_version" ]] && is_strict_semver "$CURRENT_VERSION"; then
    cat <<EOF
回滚提示: 如需退回上一版本，可执行:
  curl -fsSL ${SCRIPT_URL} | bash -s -- update --dir ${INSTALL_DIR} --tag v$(strip_v_prefix "$CURRENT_VERSION")
EOF
  fi

  echo "============================================================"
}

prompt_existing_install_menu() {
  local default_target
  default_target="$(compute_default_target_tag "$CUR_TAG" "$LATEST_VERSION")"
  local is_up_to_date="false"
  if [[ "$VERSION_CMP" == "eq" && "$CUR_TAG" != "edge" && "$CUR_CONTAINER_STATE" == "running" && ( -z "$CUR_CONTAINER_HEALTH" || "$CUR_CONTAINER_HEALTH" == "healthy" ) ]]; then
    is_up_to_date="true"
  fi

  local choice="" custom_tag=""
  if [[ "$is_up_to_date" == "true" ]]; then
    echo "请选择操作:"
    echo "  [1] 强制重新拉取当前镜像 (${CUR_TAG}) 并刷新容器"
    echo "  [2] 切换到指定镜像标签（如 ${LATEST_VERSION:-v0.5.2} / latest / edge）"
    echo "  [3] 同步最新 Compose 编排模板并刷新容器（自动备份旧文件）"
    echo "  [0] 退出，不做任何修改（默认）"
    prompt_read "请输入选项 [0]: " choice
    choice="${choice:-0}"
    case "$choice" in
      1)
        FORCE_UPDATE="true"
        run_update_flow
        ;;
      2)
        prompt_read "请输入目标镜像标签（如 ${LATEST_VERSION:-v0.5.2} / latest / edge）: " custom_tag
        [[ -n "$custom_tag" ]] || die "未输入镜像标签，已取消。"
        validate_tag "$custom_tag" || die "无效的镜像标签: $custom_tag"
        IMAGE_TAG="$custom_tag"
        FORCE_UPDATE="true"
        run_update_flow
        ;;
      3)
        SYNC_COMPOSE="true"
        FORCE_UPDATE="true"
        run_update_flow
        ;;
      0|q|Q)
        log "已退出，未做任何修改。"
        exit 0
        ;;
      *)
        die "无效选项: $choice"
        ;;
    esac
    return 0
  fi

  # 有新版本 / 版本未知 / 容器未运行 / 跟踪 edge
  echo "请选择操作:"
  if [[ "$CUR_TAG" == "latest" && -n "$LATEST_VERSION" ]]; then
    echo "  [1] 立即更新（沿用 IMAGE_TAG=latest 拉取最新镜像，保留全部数据）[默认]"
    echo "  [2] 更新并锁定版本为 ${LATEST_VERSION}（改写 .env 的 IMAGE_TAG=${LATEST_VERSION}）"
    echo "  [3] 指定其他镜像标签更新（如 v0.5.1 / edge）"
    echo "  [4] 立即更新并同步最新 Compose 模板（自动备份旧文件）"
    echo "  [0] 退出，不做任何修改"
    prompt_read "请输入选项 [1]: " choice
    choice="${choice:-1}"
    case "$choice" in
      1)
        run_update_flow
        ;;
      2)
        IMAGE_TAG="$LATEST_VERSION"
        run_update_flow
        ;;
      3)
        prompt_read "请输入目标镜像标签（如 ${LATEST_VERSION} / latest / edge）: " custom_tag
        [[ -n "$custom_tag" ]] || die "未输入镜像标签，已取消。"
        validate_tag "$custom_tag" || die "无效的镜像标签: $custom_tag"
        IMAGE_TAG="$custom_tag"
        FORCE_UPDATE="true"
        run_update_flow
        ;;
      4)
        SYNC_COMPOSE="true"
        run_update_flow
        ;;
      0|q|Q)
        log "已退出，未做任何修改。"
        exit 0
        ;;
      *)
        die "无效选项: $choice"
        ;;
    esac
  else
    local label_opt1="立即更新（保留现有配置与数据）"
    if [[ "$default_target" != "$CUR_TAG" ]]; then
      label_opt1="立即更新到 ${default_target}（IMAGE_TAG: ${CUR_TAG} -> ${default_target}，保留全部数据）"
    elif [[ -n "$LATEST_VERSION" ]]; then
      label_opt1="立即更新当前镜像标签 ${CUR_TAG}（最新稳定版 ${LATEST_VERSION}，保留全部数据）"
    fi
    echo "  [1] ${label_opt1}[默认]"
    echo "  [2] 指定其他镜像标签更新（如 ${LATEST_VERSION:-v0.5.2} / latest / edge）"
    echo "  [3] 立即更新并同步最新 Compose 模板（自动备份旧文件）"
    echo "  [0] 退出，不做任何修改"
    prompt_read "请输入选项 [1]: " choice
    choice="${choice:-1}"
    case "$choice" in
      1)
        if [[ "$CUR_TAG" == sha-* ]]; then
          FORCE_UPDATE="true"
        fi
        run_update_flow
        ;;
      2)
        prompt_read "请输入目标镜像标签（如 ${LATEST_VERSION:-v0.5.2} / latest / edge）: " custom_tag
        [[ -n "$custom_tag" ]] || die "未输入镜像标签，已取消。"
        validate_tag "$custom_tag" || die "无效的镜像标签: $custom_tag"
        IMAGE_TAG="$custom_tag"
        FORCE_UPDATE="true"
        run_update_flow
        ;;
      3)
        SYNC_COMPOSE="true"
        run_update_flow
        ;;
      0|q|Q)
        log "已退出，未做任何修改。"
        exit 0
        ;;
      *)
        die "无效选项: $choice"
        ;;
    esac
  fi
}

run_fresh_install_flow() {
  log "准备部署目录: $INSTALL_DIR"
  mkdir -p "$INSTALL_DIR/data"
  cd "$INSTALL_DIR"

  if [[ -z "$DB_MODE" ]]; then
    DB_MODE="$(infer_db_mode "$INSTALL_DIR")"
  fi
  log "数据库模式: $DB_MODE"

  TMP_STAGE="$(mktemp -d)"
  log "下载并校验 Docker Compose 编排文件..."
  download_file "docker-compose.yml" "$TMP_STAGE/docker-compose.yml"
  download_file ".env.example" "$TMP_STAGE/.env.example"
  STAGED_COMPOSE_FILES=(-f "$TMP_STAGE/docker-compose.yml")
  if [[ "$DB_MODE" == "mysql" ]]; then
    download_file "docker-compose.mysql.yml" "$TMP_STAGE/docker-compose.mysql.yml"
    STAGED_COMPOSE_FILES+=(-f "$TMP_STAGE/docker-compose.mysql.yml")
  elif [[ "$DB_MODE" == "postgres" ]]; then
    download_file "docker-compose.postgres.yml" "$TMP_STAGE/docker-compose.postgres.yml"
    STAGED_COMPOSE_FILES+=(-f "$TMP_STAGE/docker-compose.postgres.yml")
  fi

  local has_existing_data="false"
  if [[ -f "$INSTALL_DIR/data/upstream-ops.db" || -f "$INSTALL_DIR/data/config.yaml" ]]; then
    has_existing_data="true"
  fi

  local created_new_env="false"
  local generated_admin_password="false"
  umask 077
  if [[ ! -f "$INSTALL_DIR/.env" ]]; then
    if [[ "$has_existing_data" == "true" ]]; then
      die "检测到已有 $INSTALL_DIR/data 数据但缺少 .env。请先恢复原有的 .env（特别是 APP_SECRET），再重新运行升级。"
    fi
    cp "$TMP_STAGE/.env.example" "$TMP_STAGE/.env"
    chmod 600 "$TMP_STAGE/.env"
    set_env_kv "$TMP_STAGE/.env" "APP_SECRET" "$(gen_secret)"
    set_env_kv "$TMP_STAGE/.env" "ADMIN_PASSWORD" "$(gen_password)"
    set_env_kv "$TMP_STAGE/.env" "DB_MODE" "$DB_MODE"
    set_env_kv "$TMP_STAGE/.env" "SERVER_REQUIRE_SECURE_AUTH" "true"
    if [[ -z "$HTTP_BIND_IP" ]]; then
      if [[ "$DEPLOY_MODE" == "reverse-proxy" ]]; then
        HTTP_BIND_IP="127.0.0.1"
      else
        HTTP_BIND_IP="0.0.0.0"
      fi
    fi
    set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "$HTTP_BIND_IP"
    set_env_kv "$TMP_STAGE/.env" "HTTP_PORT" "${HTTP_PORT:-8418}"
    set_env_kv "$TMP_STAGE/.env" "IMAGE_TAG" "${IMAGE_TAG:-latest}"
    if [[ "$TRUSTED_PROXIES_SET" == "true" ]]; then
      set_env_kv "$TMP_STAGE/.env" "SERVER_TRUSTED_PROXIES" "$TRUSTED_PROXIES"
    fi
    created_new_env="true"
    generated_admin_password="true"
    log "已生成 .env（权限 0600），并创建随机 APP_SECRET 与随机管理员初始密码。"
  else
    cp "$INSTALL_DIR/.env" "$TMP_STAGE/.env"
    chmod 600 "$TMP_STAGE/.env"

    local cur_secret
    cur_secret="$(get_env_val "$TMP_STAGE/.env" "APP_SECRET" || true)"
    if is_placeholder_secret "$cur_secret"; then
      if [[ "$has_existing_data" == "true" ]]; then
        die "检测到已有数据但 .env 中的 APP_SECRET 为空或占位值。为防止既有加密数据无法解密，已中止自动覆盖；请核实原 APP_SECRET 后手动修复 .env。"
      fi
      set_env_kv "$TMP_STAGE/.env" "APP_SECRET" "$(gen_secret)"
      log "检测到 .env 中 APP_SECRET 为空或占位值（且无存量数据），已自动替换为随机密钥。"
    else
      log "检测到已有 .env，保留现有 APP_SECRET 与核心配置。"
    fi

    local cur_admin_pw
    cur_admin_pw="$(get_env_val "$TMP_STAGE/.env" "ADMIN_PASSWORD" || true)"
    if [[ ! -f "$INSTALL_DIR/data/config.yaml" ]]; then
      if [[ -z "$cur_admin_pw" || "$cur_admin_pw" == "admin_ops" ]]; then
        set_env_kv "$TMP_STAGE/.env" "ADMIN_PASSWORD" "$(gen_password)"
        generated_admin_password="true"
        log "尚未生成 data/config.yaml，已为首次启动写入随机管理员强密码。"
      fi
    fi

    set_env_kv "$TMP_STAGE/.env" "DB_MODE" "$DB_MODE"
    if [[ -n "$HTTP_BIND_IP" ]]; then
      set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "$HTTP_BIND_IP"
    elif [[ "$DEPLOY_MODE" == "reverse-proxy" ]]; then
      set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "127.0.0.1"
    elif [[ "$DEPLOY_MODE" == "direct" ]]; then
      set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "0.0.0.0"
    elif [[ -z "$(get_env_val "$TMP_STAGE/.env" "HTTP_BIND_IP" || true)" ]]; then
      set_env_kv "$TMP_STAGE/.env" "HTTP_BIND_IP" "0.0.0.0"
    fi
    if [[ -n "$HTTP_PORT" ]]; then
      set_env_kv "$TMP_STAGE/.env" "HTTP_PORT" "$HTTP_PORT"
    fi
    if [[ -n "$IMAGE_TAG" ]]; then
      set_env_kv "$TMP_STAGE/.env" "IMAGE_TAG" "$IMAGE_TAG"
    fi
    if [[ "$TRUSTED_PROXIES_SET" == "true" ]]; then
      set_env_kv "$TMP_STAGE/.env" "SERVER_TRUSTED_PROXIES" "$TRUSTED_PROXIES"
    fi
    if [[ -z "$(get_env_val "$TMP_STAGE/.env" "SERVER_REQUIRE_SECURE_AUTH" || true)" ]]; then
      set_env_kv "$TMP_STAGE/.env" "SERVER_REQUIRE_SECURE_AUTH" "true"
    fi
  fi

  if [[ "$DB_MODE" == "mysql" ]]; then
    local cur_pw cur_root_pw
    cur_pw="$(get_env_val "$TMP_STAGE/.env" "MYSQL_PASSWORD" || true)"
    cur_root_pw="$(get_env_val "$TMP_STAGE/.env" "MYSQL_ROOT_PASSWORD" || true)"
    if [[ -z "$cur_pw" || "$cur_pw" == "change-me" || -z "$cur_root_pw" || "$cur_root_pw" == "change-me-root" ]]; then
      if [[ "$has_existing_data" == "true" ]] && docker volume ls -q 2>/dev/null | grep -q 'mysql-data'; then
        die "检测到已有 MySQL 数据卷且 .env 中仍为空或占位密码（change-me），请先在 MySQL 内修改密码并手动写入 .env 后再升级。"
      fi
      [[ -z "$cur_pw" || "$cur_pw" == "change-me" ]] && set_env_kv "$TMP_STAGE/.env" "MYSQL_PASSWORD" "$(gen_password)"
      [[ -z "$cur_root_pw" || "$cur_root_pw" == "change-me-root" ]] && set_env_kv "$TMP_STAGE/.env" "MYSQL_ROOT_PASSWORD" "$(gen_password)"
      log "已为 MySQL 生成随机密码并写入 .env。"
    fi
  elif [[ "$DB_MODE" == "postgres" ]]; then
    local cur_pg_pw
    cur_pg_pw="$(get_env_val "$TMP_STAGE/.env" "POSTGRES_PASSWORD" || true)"
    if [[ -z "$cur_pg_pw" || "$cur_pg_pw" == "change-me" ]]; then
      if [[ "$has_existing_data" == "true" ]] && docker volume ls -q 2>/dev/null | grep -q 'postgres-data'; then
        die "检测到已有 PostgreSQL 数据卷且 .env 中仍为空或占位密码（change-me），请先在 PostgreSQL 内修改密码并手动写入 .env 后再升级。"
      fi
      set_env_kv "$TMP_STAGE/.env" "POSTGRES_PASSWORD" "$(gen_password)"
      log "已为 PostgreSQL 生成随机密码并写入 .env。"
    fi
  fi

  log "校验 Compose 配置..."
  (cd "$TMP_STAGE" && "${COMPOSE_CMD[@]}" "${STAGED_COMPOSE_FILES[@]}" config -q)

  mv "$TMP_STAGE/docker-compose.yml" "$INSTALL_DIR/docker-compose.yml"
  mv "$TMP_STAGE/.env.example" "$INSTALL_DIR/.env.example"
  if [[ "$DB_MODE" == "mysql" ]]; then
    mv "$TMP_STAGE/docker-compose.mysql.yml" "$INSTALL_DIR/docker-compose.mysql.yml"
  elif [[ "$DB_MODE" == "postgres" ]]; then
    mv "$TMP_STAGE/docker-compose.postgres.yml" "$INSTALL_DIR/docker-compose.postgres.yml"
  fi
  mv "$TMP_STAGE/.env" "$INSTALL_DIR/.env"
  chmod 600 "$INSTALL_DIR/.env"

  COMPOSE_FILES=(-f "$INSTALL_DIR/docker-compose.yml")
  if [[ "$DB_MODE" == "mysql" ]]; then
    COMPOSE_FILES+=(-f "$INSTALL_DIR/docker-compose.mysql.yml")
  elif [[ "$DB_MODE" == "postgres" ]]; then
    COMPOSE_FILES+=(-f "$INSTALL_DIR/docker-compose.postgres.yml")
  fi

  local final_tag final_bind_ip final_port probe_host access_hint
  final_tag="$(get_env_val "$INSTALL_DIR/.env" "IMAGE_TAG" || echo latest)"
  final_tag="${final_tag:-latest}"

  if [[ "$SKIP_PULL" != "true" ]]; then
    log "拉取镜像 ghcr.io/${REPO_SLUG}:${final_tag}..."
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" pull
  fi

  log "启动容器..."
  if "${COMPOSE_CMD[@]}" up --help 2>&1 | grep -q -- '--wait'; then
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" up -d --wait --wait-timeout 90
  else
    "${COMPOSE_CMD[@]}" "${COMPOSE_FILES[@]}" up -d
  fi

  final_bind_ip="$(get_env_val "$INSTALL_DIR/.env" "HTTP_BIND_IP" || echo 0.0.0.0)"
  final_bind_ip="${final_bind_ip:-0.0.0.0}"
  final_port="$(get_env_val "$INSTALL_DIR/.env" "HTTP_PORT" || echo 8418)"
  final_port="${final_port:-8418}"
  wait_for_healthz "$final_bind_ip" "$final_port"

  probe_host="$(probe_host_for_bind "$final_bind_ip")"
  access_hint="http://${probe_host}:${final_port}"
  if [[ "$final_bind_ip" == "0.0.0.0" || "$final_bind_ip" == "::" ]]; then
    access_hint="http://<服务器公网IP>:${final_port}  (本机测试: http://${probe_host}:${final_port})"
  fi

  cat <<EOF

============================================================
UpstreamOps 部署完成
============================================================
访问地址: ${access_hint}
监听绑定: ${final_bind_ip}:${final_port}
安装目录: ${INSTALL_DIR}
数据目录: ${INSTALL_DIR}/data
镜像标签: ${final_tag}
默认鉴权: 已强制开启（admin + 独立强密码）
EOF

  if [[ "$generated_admin_password" == "true" ]]; then
    cat <<EOF
初始密码: 已安全写入 ${INSTALL_DIR}/.env（未在终端明文回显）
查看密码: grep '^ADMIN_PASSWORD=' ${INSTALL_DIR}/.env
EOF
  elif [[ "$created_new_env" == "false" ]]; then
    echo "后台账号: 沿用现有配置（${INSTALL_DIR}/data/config.yaml）"
  fi

  if [[ "$final_bind_ip" == "0.0.0.0" || "$final_bind_ip" == "::" ]]; then
    echo "安全提示: 当前以 HTTP 直连绑定在 ${final_bind_ip}:${final_port}，建议配合防火墙放行或后续套 HTTPS 反代。"
  else
    echo "反代提示: 当前仅绑定本机回环 ${final_bind_ip}:${final_port}，由反代转发时请核对 SERVER_TRUSTED_PROXIES。"
  fi

  cat <<EOF
健康检查: 已就绪 (/healthz ok)

常用运维命令:
  cd ${INSTALL_DIR}
  ${COMPOSE_CMD[*]} logs -f app                                          # 查看日志
  curl -fsSL ${SCRIPT_URL} | bash -s -- update                           # 一键检测并更新
  curl -fsSL ${SCRIPT_URL} | bash -s -- check                            # 仅检查当前版本状态
  ${COMPOSE_CMD[*]} down                                                 # 停止并移除容器（保留 data 数据）
============================================================
EOF
}

# ==================== 主流程 ====================

detect_existing_installation

if [[ "$ACTION" == "check" || "$ACTION" == "update" || "$EXISTING_INSTALLED" == "true" ]]; then
  log "正在检查远程最新版本..."
  LATEST_VERSION="$(fetch_latest_version || true)"
  if [[ -n "$CURRENT_VERSION" && -n "$LATEST_VERSION" ]]; then
    VERSION_CMP="$(compare_semver "$CURRENT_VERSION" "$LATEST_VERSION")"
  fi
fi

if [[ "$ACTION" == "check" ]]; then
  if [[ "$EXISTING_INSTALLED" != "true" ]]; then
    cat <<EOF

============================================================
未检测到 Docker Compose 方式部署的 UpstreamOps
============================================================
检查目录: ${INSTALL_DIR}
远程最新版本: ${LATEST_VERSION:-获取失败}
EOF
    if (( ${#STANDALONE_CONTAINERS[@]} > 0 )); then
      echo "发现非 Compose（docker run）容器:"
      for _sc in "${STANDALONE_CONTAINERS[@]}"; do
        echo "  - ${_sc}"
      done
      echo "说明: 该脚本仅自动管理 Docker Compose 部署；如需更新 docker run 容器，请先拉取新镜像后沿用原 data 挂载与 APP_SECRET 重建。"
    else
      cat <<EOF
首次部署命令:
  curl -fsSL ${SCRIPT_URL} | bash
EOF
    fi
    echo "============================================================"
    exit 0
  fi

  print_detection_summary
  if (( ${#OTHER_COMPOSE_DIRS[@]} > 0 )); then
    log "提示: 本机还在其他目录发现 UpstreamOps 实例: ${OTHER_COMPOSE_DIRS[*]}（如需操作请显式传 --dir）。"
  fi
  print_standalone_warning
  if [[ "$VERSION_CMP" == "lt" || "$CUR_CONTAINER_STATE" != "running" ]]; then
    echo "一键更新命令:"
    echo "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --dir ${INSTALL_DIR}"
  fi
  exit 0
fi

if [[ "$ACTION" == "update" ]]; then
  if [[ "$EXISTING_INSTALLED" != "true" ]]; then
    if (( ${#STANDALONE_CONTAINERS[@]} > 0 )); then
      print_standalone_warning
      die "仅检测到非 Compose（docker run）运行的容器，无法自动执行 Compose 更新；请手动 docker pull 并沿用原 data 挂载与 APP_SECRET 重建，或先迁移为 Docker Compose 部署。"
    fi
    die "未检测到已安装的 UpstreamOps（检查目录: ${INSTALL_DIR}）。如需首次安装，请去掉 update 参数直接运行脚本。"
  fi
  print_detection_summary
  if (( ${#OTHER_COMPOSE_DIRS[@]} > 0 )); then
    log "提示: 本机还在其他目录发现 UpstreamOps 实例: ${OTHER_COMPOSE_DIRS[*]}（本次仅更新 ${INSTALL_DIR}）。"
  fi
  print_standalone_warning
  run_update_flow
  exit 0
fi

# auto / install 模式
if [[ "$EXISTING_INSTALLED" == "true" ]]; then
  print_detection_summary
  if (( ${#OTHER_COMPOSE_DIRS[@]} > 0 )); then
    log "提示: 本机还在其他目录发现 UpstreamOps 实例: ${OTHER_COMPOSE_DIRS[*]}（本次仅操作 ${INSTALL_DIR}）。"
  fi
  print_standalone_warning
  if [[ "$AUTO_YES" == "true" ]] || has_explicit_update_overrides; then
    log "已进入一键更新流程..."
    run_update_flow
    exit 0
  fi
  if can_prompt; then
    prompt_existing_install_menu
    exit 0
  fi
  log "检测到当前为非交互终端，未自动执行更新。"
  log "如需非交互一键更新，请携带 update 或 -y 参数运行:"
  log "  curl -fsSL ${SCRIPT_URL} | bash -s -- update --dir ${INSTALL_DIR}"
  exit 0
fi

if (( ${#STANDALONE_CONTAINERS[@]} > 0 )); then
  print_standalone_warning
  warn "直接执行新的 Docker Compose 部署可能与上述容器发生端口或数据冲突。"
  if can_prompt; then
    STANDALONE_CONFIRM=""
    prompt_read "是否仍要在 ${INSTALL_DIR} 继续新建 Docker Compose 部署？[y/N]: " STANDALONE_CONFIRM
    case "${STANDALONE_CONFIRM:-N}" in
      y|Y|yes|YES)
        ;;
      *)
        log "已取消新建部署。如需迁移，建议先备份数据并停止旧的 docker run 容器。"
        exit 0
        ;;
    esac
  elif [[ "$FORCE_UPDATE" != "true" ]]; then
    die "检测到已有 docker run 方式运行的 UpstreamOps 容器，非交互模式下已中止新建部署；请先停止/迁移旧容器，或显式传入 --force（建议同时用 --port 指定不同端口）。"
  fi
fi

run_fresh_install_flow
