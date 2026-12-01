import { describe, expect, it } from 'vitest'
import { expandPortForwardGroups, parsePortForwardMappings } from './portForwardBatch'

describe('shared port mappings', () => {
  it('maps individual ports, ranges, and a repeated target to one address', () => {
    expect(parsePortForwardMappings('30001 443\n30002-30003 444-445\n30004-30005 446', '::1')).toEqual(
      [443, 444, 445, 446, 446].map((target_port, index) => ({ port: 30001 + index, target_address: '::1', target_port })),
    )
  })
  it('rejects overlapping ports, unequal range lengths, and oversized batches', () => {
    expect(() => parsePortForwardMappings('100-102 443\n102 445', '192.0.2.3')).toThrow(/重复/)
    expect(() => parsePortForwardMappings('100-102 443-444', '192.0.2.3')).toThrow(/长度/)
    expect(() => parsePortForwardMappings('100-200 443', '192.0.2.3')).toThrow(/100/)
  })
  it('maps a listening port range to the fixed protocol port', () => {
    expect(parsePortForwardMappings('30001-30002\n30004', 'landing.example.test', 30443)).toEqual(
      [30001, 30002, 30004].map(port => ({ port, target_address: 'landing.example.test', target_port: 30443 })),
    )
    expect(() => parsePortForwardMappings('30001 443', 'landing.example.test', 30443)).toThrow(/一个监听端口/)
  })
  it('expands strided ranges on both sides and keeps a single target fixed', () => {
    const groups = [
      { listen: '24310-24318', target: '24311-24319', step: 2 },
      { listen: '24400-24403', target: '443', step: 3 },
    ]
    expect(expandPortForwardGroups(groups, '127.0.0.1').map(row => [row.port, row.target_port])).toEqual([
      [24310, 24311], [24312, 24313], [24314, 24315], [24316, 24317], [24318, 24319], [24400, 443], [24403, 443],
    ])
    expect(expandPortForwardGroups(groups, '127.0.0.1', 80).every(row => row.target_port === 80)).toBe(true)
  })
  it('limits expanded rules and rejects repeated listeners and misaligned steps', () => {
    const group = { listen: '24310-24318', target: '443', step: 2 }
    expect(() => expandPortForwardGroups([group, { ...group, listen: '24318' }], 'test')).toThrow(/24318 重复/)
    expect(() => expandPortForwardGroups([{ ...group, step: 3 }], 'test')).toThrow(/末尾端口/)
    expect(() => expandPortForwardGroups([{ ...group, step: 0 }], 'test')).toThrow(/整数/)
    expect(() => expandPortForwardGroups([{ ...group, listen: '1000-1200' }], 'test')).toThrow(/100/)
  })
})
