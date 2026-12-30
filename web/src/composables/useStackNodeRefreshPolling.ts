export const STACK_NODE_REFRESH_INTERVAL_MS = 2000
export const STACK_NODE_REFRESH_MAX = 60

interface NodeRefreshPoll {
  owner: symbol
  token: number
  attempts: number
  timer: ReturnType<typeof setTimeout> | undefined
}

// 按 Docker Swarm 节点(serverId)共享轮询:任意入口再次触发同一节点时,取消旧轮询并重新从 1 计次。
const activePolls = new Map<string, NodeRefreshPoll>()
let pollSequence = 0

function stopPoll(serverId: string, poll: NodeRefreshPoll): void {
  if (poll.timer !== undefined) {
    clearTimeout(poll.timer)
    poll.timer = undefined
  }
  if (activePolls.get(serverId) === poll) activePolls.delete(serverId)
}

export interface StackNodeRefreshPolling {
  start(serverId: string, refresh: () => Promise<void> | void): void
  clear(serverId: string): void
  clearAll(): void
}

export function useStackNodeRefreshPolling(): StackNodeRefreshPolling {
  const owner = Symbol('stack-node-refresh-poll')

  function start(serverId: string, refresh: () => Promise<void> | void): void {
    const previous = activePolls.get(serverId)
    if (previous) stopPoll(serverId, previous)

    const token = ++pollSequence
    const poll: NodeRefreshPoll = { owner, token, attempts: 0, timer: undefined }
    activePolls.set(serverId, poll)

    const isCurrent = (): boolean => activePolls.get(serverId) === poll && poll.token === token

    const schedule = (): void => {
      if (!isCurrent()) return
      poll.timer = setTimeout(() => {
        poll.timer = undefined
        void tick()
      }, STACK_NODE_REFRESH_INTERVAL_MS)
    }

    const tick = async (): Promise<void> => {
      if (!isCurrent()) return
      poll.attempts++
      try {
        await refresh()
      } catch {
        // 轮询期间单次刷新失败不中断后续定时刷新
      }
      if (!isCurrent()) return
      if (poll.attempts >= STACK_NODE_REFRESH_MAX) {
        activePolls.delete(serverId)
        return
      }
      schedule()
    }

    schedule()
  }

  function clear(serverId: string): void {
    const poll = activePolls.get(serverId)
    if (!poll || poll.owner !== owner) return
    stopPoll(serverId, poll)
  }

  function clearAll(): void {
    for (const [serverId, poll] of [...activePolls.entries()]) {
      if (poll.owner === owner) stopPoll(serverId, poll)
    }
  }

  return { start, clear, clearAll }
}
