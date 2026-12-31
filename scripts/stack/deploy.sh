#!/bin/bash
# =============================================================================
# deploy.sh -- 发版唯一入口 (Docker Swarm, 只保留 start/stop 两个动作)
#
# 用法(发版平台按此调用, 建议用 bash 而不是 ./):
#   cd /home/<username>/stack/<stack path> && bash /home/<username>/bin/deploy.sh start
#   cd /home/<username>/stack/<stack path> && bash /home/<username>/bin/deploy.sh start --dry-run
#   cd /home/<username>/stack/<stack path> && bash /home/<username>/bin/deploy.sh stop
#
# 三条硬约定(改脚本前先读):
#   1) 本脚本放在应用用户共享目录 /home/<username>/bin/, 执行时必须先 cd 到当前 stack
#      的部署目录(该目录只需 compose.yaml / env.sh)。stack 名取当前工作目录 /stack/ 之后
#      的部分并将 '/' 替换为 '-': .../stack/<name> -> <name>, .../stack/<module>/<app> ->
#      <module>-<app>(与 env.sh 的 stack_name 及平台从 Stack 名称到部署路径的规则一致)。
#      身份来自当前工作目录, 所以不能直接在 bin 目录或其它目录执行, 否则 stack 名会算错
#      (例如变成 bin), 且会"静默部署成功": compose 的 node.labels.stack 约束命中不到任何节点,
#      副本永远 0/1 但 exit 0。
#   2) TAG/TAG1/TAG2... 由发版平台写入 env.sh, 是镜像 tag 的唯一来源。set -u 管不到
#      compose.yaml 里的 ${TAG...}(缺值时 Compose 只往 stderr 打 WARN 并替换成空串
#      -> 非法镜像引用), 所以这里显式断言 compose 引用的每个 TAG 变量都非空。
#   3) 必须用 bash 执行(数组/pipefail 是 bash 特性)。推荐 bash deploy.sh 而非
#      ./deploy.sh, 这样不依赖打包保留执行位、也不依赖 shebang 是否写对。
#
# 依赖: bash, docker(需支持 stack config, 即 Compose v2), flock(util-linux)
# 说明: 脚本自身只硬性依赖 compose 中引用的 TAG/TAG<n> 变量; env.sh 里的其它变量只是导出给 Compose 做插值。
#       副本收敛(Running)校验不在本脚本 -> start 不等待, 由 verify 负责。
# 退出码: 0 成功; 非 0 失败(失败命令的行号与内容会写进 deploy.log)。
# 并发: 用 flock 串行化, 进程退出由内核自动释放, 因此 RUN-* 文件留着也无害(不会误判)。
# =============================================================================

if [ -z "${BASH_VERSION:-}" ]; then
  echo "[deploy][ERROR] 必须用 bash 执行: cd <stack目录> && bash /home/<username>/bin/deploy.sh {start|stop} [--dry-run]" >&2
  exit 1
fi

set -Eeuo pipefail
export LC_ALL=C

# ------------------------------ 定位(当前工作目录即身份) ------------------------------
APP_DIR="$(pwd)"
LOG_FILE="$APP_DIR/deploy.log"
COMPOSE="compose.yaml"      # 期望态唯一来源, 部署前由 docker stack config 渲染(不落临时文件)

# 该 manager 若已把运行用户加入 docker 组, 保持 (docker); 否则改成 (sudo -n docker)
# 用 sudo -n 而不是 sudo: 非交互环境绝不卡在密码提示, 权限不足就直接失败并可落日志
DOCKER=(docker)

# ------------------------------ 日志与错误(唯一出口) ------------------------------
log(){ printf '[%s][deploy][%s] %s\n' "$(date '+%F %T')" "$1" "${*:2}" | tee -a "$LOG_FILE" >&2; }
die(){ log ERROR "$*"; exit 1; }
# 只记命令、不改退出码: 平台按非 0 判失败
trap 'log ERROR "命令失败(L${LINENO}): ${BASH_COMMAND}"' ERR

dk(){ log INFO "docker $*"; "${DOCKER[@]}" "$@"; }      # 会改集群的命令: 先落命令再执行
dk_q(){ "${DOCKER[@]}" "$@"; }                         # 只查询: 不落日志, 避免噪音

# 取 stack 列表到 $STACK_LIST。失败就直接 die: 绝不能把"查不到"当成"不存在"(会静默假成功)
refresh_stack_list(){
  if ! STACK_LIST="$(dk_q stack ls --format '{{.Name}}' 2>>"$LOG_FILE")"; then
    die "无法获取 stack 列表(详见 $LOG_FILE), 不能据此判断 stack 是否存在"
  fi
}
stack_present(){ printf '%s\n' "$STACK_LIST" | grep -Fxq -- "$STACK_NAME"; }

# -------------------------------- 入参与前置检查 --------------------------------
ACTION="${1:-}"
case "$ACTION" in
  start|stop) ;;
  *) die "用法: cd <stack目录> && bash /home/<username>/bin/deploy.sh {start|stop} [--dry-run]" ;;
esac
DRY_RUN=0
shift
# 严格校验剩余参数: 否则 --dryrun 这种拼错会被静默忽略然后真的去部署
while [ "$#" -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=1 ;;
    *) die "未知参数: $1 (用法: cd <stack目录> && bash /home/<username>/bin/deploy.sh {start|stop} [--dry-run])" ;;
  esac
  shift
done
if [ "$DRY_RUN" = 1 ] && [ "$ACTION" != start ]; then
  die "--dry-run 只对 start 有效"
fi

[ -f "$APP_DIR/env.sh" ]         || die "缺少 $APP_DIR/env.sh"
[ -f "$APP_DIR/$COMPOSE" ]      || die "缺少 $APP_DIR/$COMPOSE"
command -v docker >/dev/null 2>&1 || die "docker 不在 PATH"
command -v flock  >/dev/null 2>&1 || die "缺少 flock(util-linux), 无法串行化发版"

# 先加载 env.sh(必须在断言 TAG 之前; env.sh 缺失/语法错在这里给出明确行)
if ! . ./env.sh; then
  die "加载 env.sh 失败(检查语法或文件权限): $APP_DIR/env.sh"
fi

# 断言 compose 引用的所有 TAG/TAG0/TAG1... 变量已由 env.sh 提供且非空(仅 start 需要)。
# 支持 ${TAG} / ${TAG1} / ${TAG:-default} 与 $TAG 写法; compose 完全未引用 TAG 变量时
# 仍保底要求 TAG 非空, 保持旧行为。用 die 而不是 ${VAR:?}: 后者不会进 deploy.log。
if [ "$ACTION" = start ]; then
  COMPOSE_TAG_VARS="$(grep -oE '\$\{TAG[0-9]*([:?+-][^}]*)?\}|\$TAG[0-9]*([^A-Za-z0-9_]|$)' "$COMPOSE" 2>/dev/null \
    | sed -E 's/^\$\{?([A-Za-z0-9_]+).*/\1/' | sort -u || true)"
  [ -n "$COMPOSE_TAG_VARS" ] || COMPOSE_TAG_VARS="TAG"
  while IFS= read -r tag_var; do
    [ -n "$tag_var" ] || continue
    if [ -z "${!tag_var:-}" ]; then
      die "$tag_var 未由发版平台注入, 拒绝部署(否则会渲染出空 tag 的非法镜像引用)"
    fi
  done <<< "$COMPOSE_TAG_VARS"
fi

# --dry-run: 只渲染 compose 到屏幕/日志, 不加锁、不校验 manager、不部署(替代原 test.sh 的排障用途)
if [ "$DRY_RUN" = 1 ]; then
  log INFO "docker stack config -c $COMPOSE (--dry-run 只渲染不部署)"
  "${DOCKER[@]}" stack config -c "$COMPOSE" | tee -a "$LOG_FILE" >&2 \
    || die "compose 渲染失败(原因见 $LOG_FILE 末尾)"
  exit 0
fi

# stack 名与 env.sh 的 stack_name 一致: 取 /stack/ 之后的相对路径, '/' 替换为 '-'
# 例: .../stack/gvnr -> gvnr; .../stack/comm/app -> comm-app
if [ -n "${stack_name:-}" ]; then
  STACK_NAME="$stack_name"
else
  STACK_REL="${APP_DIR#*/stack/}"
  STACK_NAME="${STACK_REL//\//-}"
fi
[ -n "$STACK_NAME" ] || die "无法从 $APP_DIR 推导 stack 名称(需位于 /stack/<name> 下)"
LOCK_FILE="$APP_DIR/RUN-$STACK_NAME"
WAIT_STOP=120        # stop 等待任务清干净的秒数; 端口是 host 模式, 不删干净就 start 会撞端口
POLL=3

# ---------------------------------- 串行化(锁) ----------------------------------
if ! : >>"$LOCK_FILE"; then
  die "无法写锁文件 $LOCK_FILE (检查 $APP_DIR 的权限)"
fi
exec 9>>"$LOCK_FILE" || die "打开锁文件失败: $LOCK_FILE"
flock -n 9 || die "已有发版动作在进行中, 锁: $LOCK_FILE"

# ------------------------- Swarm manager 断言(两个动作都需要) -------------------------
# 注意: 不用 `... || true` 吞错, 否则 daemon 不通也会被下面误判成"不是 manager"
if ! swarm_state="$(dk_q info --format '{{.Swarm.LocalNodeState}}' 2>>"$LOG_FILE")"; then
  die "无法连接 docker daemon(服务未启动? 或运行用户不在 docker 组): 详见 $LOG_FILE"
fi
[ "$swarm_state" = active ] || die "当前节点未加入 Swarm(state=$swarm_state), 请先 docker swarm init/join"

if ! control_ok="$(dk_q info --format '{{.Swarm.ControlAvailable}}' 2>>"$LOG_FILE")"; then
  die "无法读取 Swarm 控制面状态: 详见 $LOG_FILE"
fi
[ "$control_ok" = true ] || die "当前节点不是 Swarm manager, 发版必须在 manager 上执行"

# =================================== start ===================================
if [ "$ACTION" = start ]; then
  TAG_DISPLAY=""
  if [ "$COMPOSE_TAG_VARS" = "TAG" ] && [ -n "${TAG:-}" ]; then
    TAG_DISPLAY="${TAG:-}"
  else
    for _tag_var in $COMPOSE_TAG_VARS; do
      _tag_val="${!_tag_var:-}"
      TAG_DISPLAY="${TAG_DISPLAY:+$TAG_DISPLAY, }${_tag_var}=${_tag_val}"
    done
  fi
  log INFO "start: stack=$STACK_NAME tag=$TAG_DISPLAY 副本=${app_replicas:-?} 端口=${listenPort:-?} 版本(${appVersion:-无})"

  # 部署前判"同 tag 重发": 只比 tag, 不在脚本里复制 compose 的镜像仓库路径(仓库名以 compose 为唯一真相)。
  # 注: --filter name= 是前缀匹配; 若将来存在以 ${STACK_NAME}_ 开头的其它 stack, 判定会偏保守(最多多打一条 WARN)。
  if ! pre="$(dk_q service ls --filter "name=${STACK_NAME}_" --format '{{.Image}}' 2>>"$LOG_FILE" | sed -E 's/.*://' | sort -u)"; then
    log WARN "无法读取现有服务列表, 跳过无变更判定(详见 $LOG_FILE)"
  else
    n="$(printf '%s\n' "$pre" | grep -c . || true)"
    case "$n" in
      0)
        log INFO "stack $STACK_NAME 尚无服务, 本次为首次创建"
        ;;
      1)
        tag_matches=0
        for _tag_var in $COMPOSE_TAG_VARS; do
          if [ "$pre" = "${!_tag_var:-}" ]; then
            tag_matches=1
            break
          fi
        done
        if [ "$tag_matches" = 1 ]; then
          log WARN "运行中镜像 tag 已是 $pre: Swarm 视为无变更、不会滚动。需强制重来请 stop 后再 start(会有完整停机窗口)"
        else
          log INFO "本次将滚动: 运行中 tag=$pre -> $TAG_DISPLAY"
        fi
        ;;
      *)
        log WARN "该 stack 有多个服务或多个 tag, 跳过无变更判定: $(printf '%s' "$pre" | tr '\n' ' ')"
        ;;
    esac
  fi

  # 渲染 -> 直接部署(不留临时文件; 两侧 stderr 都落盘, 否则失败无因可查)。
  # pipefail 下管道取"最后一个非 0 阶段"的退出码, 所以末尾接 tee 不会掩盖 deploy 的失败。
  log INFO "docker stack config -c $COMPOSE | docker stack deploy --with-registry-auth -c - $STACK_NAME"
  if ! "${DOCKER[@]}" stack config -c "$COMPOSE" 2>>"$LOG_FILE" \
       | "${DOCKER[@]}" stack deploy --with-registry-auth -c - "$STACK_NAME" 2>>"$LOG_FILE" \
       | tee -a "$LOG_FILE" >&2; then
    die "stack deploy 失败(原因见 $LOG_FILE 末尾): stack=$STACK_NAME tag=$TAG_DISPLAY"
  fi

  dk_q stack services "$STACK_NAME" 2>>"$LOG_FILE" | tee -a "$LOG_FILE" >&2 || true
  log INFO "start 完成(未等待副本收敛, 收敛校验由 verify 负责)"
  exit 0
fi

# ==================================== stop ====================================
refresh_stack_list
if ! stack_present; then
  log INFO "stop: stack $STACK_NAME 不在列表里, 无需停止"
  exit 0
fi

dk stack services "$STACK_NAME" 2>>"$LOG_FILE" | tee -a "$LOG_FILE" >&2 || true
if ! dk stack rm "$STACK_NAME" 2>>"$LOG_FILE" | tee -a "$LOG_FILE" >&2; then
  die "docker stack rm 失败(原因见 $LOG_FILE 末尾): stack=$STACK_NAME"
fi

log INFO "等待 stack $STACK_NAME 的服务与任务清干净(上限 ${WAIT_STOP}s)..."
waited=0
while :; do
  refresh_stack_list
  if ! stack_present; then
    break
  fi
  if [ "$waited" -ge "$WAIT_STOP" ]; then
    die "stop 超时(${WAIT_STOP}s): stack $STACK_NAME 仍在列表里, 端口 ${listenPort:-?} 可能仍被旧任务占用"
  fi
  if [ $((waited % 15)) -eq 0 ] && [ "$waited" -gt 0 ]; then
    log INFO "仍在清理: 已等待 ${waited}s"
  fi
  sleep "$POLL"
  waited=$((waited + POLL))
done

log INFO "stop 完成: stack $STACK_NAME 已清干净"
exit 0