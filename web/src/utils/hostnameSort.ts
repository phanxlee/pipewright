export interface HostnameSortParts {
  prefix: string
  tail: string
  full: string
}

// 仅保留 hostname (去掉 FQDN 的域名后缀), 用于紧凑节点标签显示。
export function shortHostname(hostname: string): string {
  const value = (hostname || '').trim()
  const dot = value.indexOf('.')
  return dot > 0 ? value.slice(0, dot) : value
}

// 解析短 hostname: 从左到右最后一个 '-' 左边为前缀、右边为节点编号。
export function nodeHostnameParts(hostname: string): { short: string; prefix: string; number: string } {
  const short = shortHostname(hostname) || (hostname || '').trim()
  const idx = short.lastIndexOf('-')
  if (idx > 0 && idx < short.length - 1) {
    return { short, prefix: short.slice(0, idx), number: short.slice(idx + 1) }
  }
  return { short, prefix: '', number: short }
}

// hostname 排序规则:
//   - FQDN 取 '.' 分隔第一段作为 hostname;
//   - 若最后一个 '-' 前的部分一致, 则对 '-' 后的部分做自然排序(字母+数字时数字按数值比较,
//     如 dev2 < dev10、2 < 11); 纯数字/字母+数字均适用;
//   - 其余按字符串升序。
export function hostnameSortParts(hostname: string): HostnameSortParts {
  const short = (hostname || '').trim().split('.')[0]!.toLowerCase()
  const idx = short.lastIndexOf('-')
  if (idx >= 0) {
    return { prefix: short.slice(0, idx), tail: short.slice(idx + 1), full: short }
  }
  return { prefix: short, tail: '', full: short }
}

export function naturalCompare(a: string, b: string): number {
  const tokenize = (value: string): string[] => value.match(/\d+|\D+/g) ?? []
  const at = tokenize(a)
  const bt = tokenize(b)
  const len = Math.max(at.length, bt.length)
  for (let i = 0; i < len; i++) {
    const av = at[i]
    const bv = bt[i]
    if (av === undefined) return -1
    if (bv === undefined) return 1
    const aNum = /^\d+$/.test(av)
    const bNum = /^\d+$/.test(bv)
    if (aNum && bNum) {
      const an = Number(av)
      const bn = Number(bv)
      if (an !== bn) return an < bn ? -1 : 1
      if (av.length !== bv.length) return av.length < bv.length ? -1 : 1
    } else if (av !== bv) {
      return av < bv ? -1 : 1
    }
  }
  return 0
}

export function compareHostnames(a: string, b: string): number {
  const ap = hostnameSortParts(a)
  const bp = hostnameSortParts(b)
  if (ap.prefix !== bp.prefix) return ap.prefix < bp.prefix ? -1 : 1
  const byTail = naturalCompare(ap.tail, bp.tail)
  if (byTail !== 0) return byTail
  if (ap.full !== bp.full) return ap.full < bp.full ? -1 : 1
  return 0
}
