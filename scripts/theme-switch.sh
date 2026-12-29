#!/usr/bin/env bash
# 在「调整前源码」与「调整版(.1 副本)源码」之间切换。
#   theme-switch.sh adjusted  -> 使用 .1 调整版（原文件内容备份为 .0）
#   theme-switch.sh original  -> 使用调整前源码（调整版保存为 .1，.0 备份恢复为原文件）
# 状态:
#   original : 原文件存在，.1 副本存在，.0 备份不存在
#   adjusted : 原文件存在(当前为调整版内容)，.1 不存在，.0 备份存在
#   both     : 原文件、.1 副本、.0 备份同时存在（典型：切换后执行 git pull 又把仓库中的 .1 拉回来了）
#              此时按目标模式选择权威来源：adjusted 以 .1 为准，original 以 .0 为准。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
MANIFEST="$ROOT/theme-override.files"
MODE="${1:-original}"

case "$MODE" in
  original|adjusted) ;;
  *) echo "用法: $0 [original|adjusted]" >&2; exit 2 ;;
esac

if [[ ! -f "$MANIFEST" ]]; then
  echo "找不到主题副本清单: $MANIFEST" >&2
  exit 1
fi

origins=()
copies=()
while IFS='|' read -r orig copy || [[ -n "$orig" ]]; do
  orig="${orig%$'\r'}"
  copy="${copy%$'\r'}"
  [[ -z "$orig" || "$orig" == \#* ]] && continue
  if [[ -z "$copy" ]]; then
    echo "清单格式错误(应为 原文件|副本): $orig" >&2
    exit 1
  fi
  origins+=("$orig")
  copies+=("$copy")
done < "$MANIFEST"

if [[ ${#origins[@]} -eq 0 ]]; then
  echo "主题副本清单为空: $MANIFEST" >&2
  exit 1
fi

file_state() {
  local orig="$1" copy="$2" backup="$1.0"
  local ho=0 hc=0 hb=0
  [[ -f "$orig" ]] && ho=1
  [[ -f "$copy" ]] && hc=1
  [[ -f "$backup" ]] && hb=1
  if [[ $ho -eq 1 && $hc -eq 1 && $hb -eq 0 ]]; then
    echo original
  elif [[ $ho -eq 1 && $hc -eq 0 && $hb -eq 1 ]]; then
    echo adjusted
  elif [[ $ho -eq 1 && $hc -eq 1 && $hb -eq 1 ]]; then
    echo both
  else
    echo "invalid(o=$ho,c=$hc,b=$hb)"
  fi
}

states=()
need_work=0
both_count=0
for i in "${!origins[@]}"; do
  orig="${origins[$i]}"
  copy="${copies[$i]}"
  st="$(file_state "$ROOT/$orig" "$ROOT/$copy")"
  if [[ "$st" == invalid* ]]; then
    echo "文件状态异常: $orig ($st)" >&2
    exit 1
  fi
  states+=("$st")
  [[ "$st" == "both" ]] && both_count=$((both_count + 1))
  if [[ "$st" != "$MODE" ]]; then
    need_work=1
  fi
done

if [[ $need_work -eq 0 ]]; then
  echo "当前已是 ${MODE} 状态，无需切换"
  exit 0
fi

if [[ $both_count -gt 0 ]]; then
  echo "检测到 $both_count 个文件同时存在原文件/.0/.1（常见于切换后 git pull 拉回了 .1），按 ${MODE} 目标状态自动整理..."
fi

if [[ "$MODE" == "adjusted" ]]; then
  echo "切换到调整版源码(.1 副本生效)..."
  for i in "${!origins[@]}"; do
    orig="${origins[$i]}"
    copy="${copies[$i]}"
    backup="$orig.0"
    st="${states[$i]}"
    case "$st" in
      original)
        mv -- "$ROOT/$orig" "$ROOT/$backup"
        mv -- "$ROOT/$copy" "$ROOT/$orig"
        ;;
      both)
        # .1 是权威调整版；丢弃可能滞后的原文件内容，保留 .0 作为调整前备份。
        mv -f -- "$ROOT/$copy" "$ROOT/$orig"
        ;;
      adjusted)
        ;;
    esac
  done
  echo "已切换到调整版（原文件备份为 *.0）"
else
  echo "恢复到调整前源码..."
  for i in "${!origins[@]}"; do
    orig="${origins[$i]}"
    copy="${copies[$i]}"
    backup="$orig.0"
    st="${states[$i]}"
    case "$st" in
      adjusted)
        mv -- "$ROOT/$orig" "$ROOT/$copy"
        mv -- "$ROOT/$backup" "$ROOT/$orig"
        ;;
      both)
        # .0 是权威调整前源码；保留 .1 作为调整版副本。
        mv -f -- "$ROOT/$backup" "$ROOT/$orig"
        ;;
      original)
        ;;
    esac
  done
  echo "已恢复到调整前（调整版保存为 *.1）"
fi
