export interface PortForwardMapping {
  port: number
  target_address: string
  target_port: number
}

export interface PortForwardGroup {
  listen: string
  target: string
  step: number
}

function portRange(text: string): [number, number] | undefined {
  const match = /^(\d{1,5})(?:\s*-\s*(\d{1,5}))?$/.exec(text.trim())
  if (!match) return undefined
  const start = Number(match[1]), end = Number(match[2] ?? match[1])
  return start >= 1 && end <= 65535 && start <= end ? [start, end] : undefined
}

export function parsePortForwardMappings(text: string, targetAddress: string, targetPort?: number): PortForwardMapping[] {
  const groups = text.split(/\r?\n/).map((line, index) => {
    if (!line.trim()) return null
    const columns = line.trim().split(/\s+/)
    if (targetPort !== undefined && columns.length !== 1) {
      throw new Error(`第 ${index + 1} 行请填写一个监听端口或端口段。`)
    }
    if (targetPort === undefined && columns.length !== 2) {
      throw new Error(`第 ${index + 1} 行请填写监听端口和目标端口。`)
    }
    return { listen: columns[0], target: columns[1] ?? '', step: 1 }
  })
  return expandPortForwardGroups(groups, targetAddress, targetPort)
}

export function expandPortForwardGroups(groups: readonly (PortForwardGroup | null)[], targetAddress: string, targetPort?: number): PortForwardMapping[] {
  const fixedTarget = targetPort === undefined ? undefined : portRange(String(targetPort))
  if (targetPort !== undefined && !fixedTarget) throw new Error('目标协议端口无效。')
  const mappings: PortForwardMapping[] = []
  const seen = new Set<number>()
  for (const [index, group] of groups.entries()) {
    if (!group) continue
    const listen = portRange(group.listen)
    const target = fixedTarget ?? portRange(group.target)
    if (!listen) throw new Error(`第 ${index + 1} 行请填写一个有效的监听端口或端口段。`)
    if (!target) throw new Error(`第 ${index + 1} 行请填写一个有效的目标端口或端口段。`)
    const { step } = group
    if (!Number.isInteger(step) || step < 1 || step > 65535) {
      throw new Error(`第 ${index + 1} 行的步长必须是 1–65535 的整数。`)
    }
    const listenSpan = listen[1] - listen[0]
    const targetSpan = target[1] - target[0]
    if (targetSpan && listenSpan !== targetSpan) {
      throw new Error(`第 ${index + 1} 行两边都是端口段时，长度必须一致。`)
    }
    if (listenSpan % step !== 0) {
      throw new Error(`第 ${index + 1} 行的端口段无法按这个步长到达末尾端口。`)
    }
    if (mappings.length + listenSpan / step + 1 > 100) throw new Error('单次最多创建 100 条转发。')
    for (let port = listen[0]; port <= listen[1]; port += step) {
      if (seen.has(port)) throw new Error(`监听端口 ${port} 重复。`)
      seen.add(port)
      mappings.push({ port, target_address: targetAddress, target_port: target[0] + (targetSpan ? port - listen[0] : 0) })
    }
  }
  if (!mappings.length) throw new Error('请填写至少一条端口映射。')
  return mappings
}
