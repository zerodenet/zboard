export interface PortForwardMapping {
  port: number
  target_address: string
  target_port: number
}

function portRange(text: string): [number, number] | undefined {
  const match = /^(\d{1,5})(?:-(\d{1,5}))?$/.exec(text)
  if (!match) return undefined
  const start = Number(match[1]), end = Number(match[2] ?? match[1])
  return start >= 1 && end <= 65535 && start <= end ? [start, end] : undefined
}

export function parsePortForwardMappings(text: string, targetAddress: string): PortForwardMapping[] {
  const mappings: PortForwardMapping[] = []
  const seen = new Set<number>()
  for (const [index, line] of text.split(/\r?\n/).entries()) {
    if (!line.trim()) continue
    const columns = line.trim().split(/\s+/)
    const listen = portRange(columns[0] || ''), target = portRange(columns[1] || '')
    if (columns.length !== 2 || !listen || !target || (target[1] !== target[0] && listen[1] - listen[0] !== target[1] - target[0])) {
      throw new Error(`第 ${index + 1} 行请填写监听端口和目标端口。两边都是端口段时，长度必须一致。`)
    }
    if (mappings.length + listen[1] - listen[0] + 1 > 100) throw new Error('单次最多创建 100 条转发。')
    for (let port = listen[0]; port <= listen[1]; port++) {
      if (seen.has(port)) throw new Error(`监听端口 ${port} 重复。`)
      seen.add(port)
      mappings.push({ port, target_address: targetAddress, target_port: target[0] + (target[1] === target[0] ? 0 : port - listen[0]) })
    }
  }
  if (!mappings.length) throw new Error('请填写至少一条端口映射。')
  return mappings
}
