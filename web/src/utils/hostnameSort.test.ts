import { describe, expect, it } from 'vitest'
import { compareHostnames } from './hostnameSort'

describe('compareHostnames', () => {
  it('filters before the last hyphen by numeric tail', () => {
    const list = ['node-dev10.foo.com', 'node-dev2.foo.com', 'node-dev1.foo.com']
    expect(list.slice().sort(compareHostnames)).toEqual([
      'node-dev1.foo.com',
      'node-dev2.foo.com',
      'node-dev10.foo.com',
    ])
  })
  it('compares FQDN only by its first segment', () => {
    expect(compareHostnames('node-dev2.a.example', 'node-dev10.b.example')).toBeLessThan(0)
    expect(compareHostnames('node-dev10.a.example', 'node-dev2.b.example')).toBeGreaterThan(0)
  })
  it('sorts different prefixes lexically', () => {
    expect(compareHostnames('alpha-9', 'beta-1')).toBeLessThan(0)
  })
})
