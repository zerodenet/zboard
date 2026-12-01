import { describe, expect, it } from 'vitest'
import { parsePortForwardMappings } from './portForwardBatch'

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
})
