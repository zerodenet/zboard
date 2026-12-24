import type { FlowRecord } from '../api/nodeDiagnostics'

export function subscriptionKey(flow: FlowRecord) {
  const id = flow.identity
  if (!id?.subscription_id || !['resolved', 'revoked'].includes(id.status)) return
  return [id.user_id, id.subscription_id].join('/')
}

export function inboundKey(flow: FlowRecord) {
  return flow.inbound_tag?.trim() || flow.route?.inbound_tag?.trim()
}

export function groupFlows(flows: FlowRecord[], mode: string) {
  const groups = new Map<string, FlowRecord[]>()
  for (const flow of flows) {
    const subscription = subscriptionKey(flow)
    const inbound = inboundKey(flow)
    // A shared source address never establishes account ownership.
    let key = 'flow/' + flow.flow_id
    if (mode === 'route' && inbound) key = 'route/' + inbound
    if (mode === 'subscription') {
      if (subscription) key = 'subscription/' + subscription
      else if (inbound && (flow.identity?.status === 'unauthenticated_forward' ||
        (!flow.identity && /^(entry|port-forward)-\d+$/.test(inbound)))) key = 'forward/' + inbound
    }
    const group = groups.get(key)
    if (group) group.push(flow)
    else groups.set(key, [flow])
  }

  const rows = Array.from(groups, ([key, members]) => {
    const subscriptions = new Set(members.map(subscriptionKey).filter(Boolean))
    const ips = new Set(members.map(flow => flow.source?.ip).filter(Boolean))
    const routes = new Set(members.map(inboundKey))
    const exits = new Set(members.map(flow => flow.route?.outbound_label || flow.outbound_tag || flow.rule_action))
    const credentialStates = new Set(members.map(flow => flow.identity?.credential_state))
    const complete = members.every(flow => flow.traffic != null)
    return {
      key, members, first: members[0], subscriptions: subscriptions.size, sources: ips.size,
      routes: routes.size, credentialStates, firstIP: ips.values().next().value,
      multipleExits: exits.size > 1,
      ruleMissing: members.some(flow => flow.route?.rule_missing),
      landingMissing: members.some(flow => flow.route?.landing_missing),
      up: complete ? members.reduce((sum, flow) => sum + flow.traffic!.bytes_up, 0) : undefined,
      down: complete ? members.reduce((sum, flow) => sum + flow.traffic!.bytes_down, 0) : undefined,
    }
  })
  return mode === 'single' ? rows : rows.sort((a, b) => b.members.length - a.members.length)
}
