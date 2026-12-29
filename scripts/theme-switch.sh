#!/usr/bin/env bash
# 在「调整前源码」与「调整版(.1 副本)源码」之间切换。
#   theme-switch.sh adjusted  -> 原文件改名 .0 备份，.1 副本变为原文件（使用调整版）
#   theme-switch.sh original  -> 当前调整版改名为 .1 副本，.0 备份恢复为原文件
# 状态:
#   original : 原文件存在，.1 副本存在，.0 备份不存在
#   adjusted : 原文件存在(当前为调整版内容)，.1 不存在，.0 备份存在
# 所有文件状态必须一致，否则拒绝切换，避免半切换状态破坏源码。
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
  else
    echo "invalid(o=$ho,c=$hc,b=$hb)"
  fi
}

states=()
first_state=""
for i in "${!origins[@]}"; do
  orig="${origins[$i]}"
  copy="${copies[$i]}"
  if [[ ! -f "$ROOT/$orig" && ! -f "$ROOT/$orig.0" ]]; then
    echo "缺少源文件: $orig" >&2
    exit 1
  fi
  st="$(file_state "$ROOT/$orig" "$ROOT/$copy")"
  states+=("$st")
  if [[ "$st" == invalid* ]]; then
    echo "文件状态异常: $orig ($st)" >&2
    exit 1
  fi
  if [[ -z "$first_state" ]]; then
    first_state="$st"
  elif [[ "$st" != "$first_state" ]]; then
    echo "主题文件状态不一致，拒绝切换(避免半切换):" >&2
    for j in "${!origins[@]}"; do
      echo "  ${origins[$j]} => ${states[$j]}" >&2
    done
    exit 1
  fi
done

if [[ "$MODE" == "$first_state" ]]; then
  echo "当前已是 ${MODE} 状态，无需切换"
  exit 0
fi

if [[ "$MODE" == "adjusted" ]]; then
  echo "切换到调整版源码(.1 副本生效)..."
  for i in "${!origins[@]}"; do
    orig="${origins[$i]}"
    copy="${copies[$i]}"
    mv -- "$ROOT/$orig" "$ROOT/$orig.0"
    mv -- "$ROOT/$copy" "$ROOT/$orig"
  done
  echo "已切换到调整版（原文件备份为 *.0）"
else
  echo "恢复到调整前源码..."
  for i in "${!origins[@]}"; do
    orig="${origins[$i]}"
    copy="${copies[$i]}"
    mv -- "$ROOT/$orig" "$ROOT/$copy"
    mv -- "$ROOT/$orig.0" "$ROOT/$orig"
  done
  echo "已恢复到调整前（调整版保存为 *.1）"
fi
