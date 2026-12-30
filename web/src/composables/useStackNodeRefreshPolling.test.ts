import { afterEach, expect, it, vi } from 'vitest'
import {
  STACK_NODE_REFRESH_INTERVAL_MS,
  STACK_NODE_REFRESH_MAX,
  useStackNodeRefreshPolling,
} from './useStackNodeRefreshPolling'

afterEach(() => {
  vi.useRealTimers()
})

it('restarts the node refresh count when another owner triggers the same node', async () => {
  vi.useFakeTimers()
  const firstOwner = useStackNodeRefreshPolling()
  const secondOwner = useStackNodeRefreshPolling()
  const first = vi.fn()
  const second = vi.fn()

  firstOwner.start('node-a', first)
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 2)
  expect(first).toHaveBeenCalledTimes(2)

  secondOwner.start('node-a', second)
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 2)
  expect(first).toHaveBeenCalledTimes(2)
  expect(second).toHaveBeenCalledTimes(2)

  for (let i = 0; i < STACK_NODE_REFRESH_MAX - 2; i++) {
    await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS)
  }
  expect(second).toHaveBeenCalledTimes(STACK_NODE_REFRESH_MAX)
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 10)
  expect(first).toHaveBeenCalledTimes(2)
  expect(second).toHaveBeenCalledTimes(STACK_NODE_REFRESH_MAX)

  secondOwner.clearAll()
})

it('clears only the polling owned by the caller and isolates different nodes', async () => {
  vi.useFakeTimers()
  const firstOwner = useStackNodeRefreshPolling()
  const secondOwner = useStackNodeRefreshPolling()
  const first = vi.fn()
  const second = vi.fn()

  firstOwner.start('node-a', first)
  secondOwner.start('node-b', second)
  firstOwner.clearAll()
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 3)
  expect(first).not.toHaveBeenCalled()
  expect(second).toHaveBeenCalledTimes(3)

  secondOwner.clearAll()
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 3)
  expect(second).toHaveBeenCalledTimes(3)
})

it('does not clear a newer poll from another owner when the older owner clears the node', async () => {
  vi.useFakeTimers()
  const firstOwner = useStackNodeRefreshPolling()
  const secondOwner = useStackNodeRefreshPolling()
  const first = vi.fn()
  const second = vi.fn()

  firstOwner.start('node-a', first)
  secondOwner.start('node-a', second)
  firstOwner.clear('node-a')
  await vi.advanceTimersByTimeAsync(STACK_NODE_REFRESH_INTERVAL_MS * 3)
  expect(first).not.toHaveBeenCalled()
  expect(second).toHaveBeenCalledTimes(3)

  secondOwner.clear('node-a')
})
