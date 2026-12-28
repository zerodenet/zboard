<template>
  <ModalDialog
    :open="open"
    title="运行诊断"
    :description="nodeName ? `${nodeName} · 检查本机转发入口、协议落地、远程路由与 TCP 半关闭兼容性` : '检查本机转发入口、协议落地、远程路由与 TCP 半关闭兼容性'"
    size="lg"
    :busy="loading || traceLoading || halfCloseLoading"
    fixed-body
    @close="emit('close')"
  >
    <div class="diagnostic-stack">
      <UiTabs
        v-model="activeTab"
        label="诊断模式"
        :items="[
          { value: 'status', label: '服务状态' },
          { value: 'trace', label: '路由诊断 (trace_route)' },
          { value: 'half_close', label: 'TCP 半关闭检测' },
        ]"
      />

      <template v-if="activeTab === 'status'">
        <PageAlert v-if="error" tone="danger" title="运行诊断失败">{{ error }}</PageAlert>
        <PageAlert v-if="!canDiagnose" tone="warning" title="需要已验证的 SSH 或在线的 Zero 控制面">先完成节点 SSH 验证，或待节点建立 Zero 反向控制通道 / Connector 上报后再运行诊断。</PageAlert>

        <div class="diagnostic-options">
          <label class="diagnostic-checkbox">
            <UiCheckbox v-model="includeExternalProbe" :disabled="loading || !canDiagnose" aria-label="同时探测外部 TCP 连通性" />
            <span>同时探测外部 TCP 连通性（单独展示，不根据探测失败重启节点）</span>
          </label>
        </div>

        <div v-if="loading" class="diagnostic-loading">
          <UiIcon name="activity" />
          <div><strong>正在检查运行状态</strong><span>确认控制通道、Zero 与当前已发布的转发入口及协议落地本机监听状态。</span></div>
        </div>

        <template v-else-if="snapshot">
          <section class="diagnostic-summary">
            <div class="diagnostic-summary-main">
              <div class="diagnostic-summary-badges">
                <StatusBadge :tone="statusTone(snapshot.status)" :icon="statusIcon(snapshot.status)">
                  {{ statusLabel(snapshot.status) }}
                </StatusBadge>
                <StatusBadge v-if="snapshot.stale" tone="warning" icon="clock">数据已过期</StatusBadge>
              </div>
              <strong>{{ snapshot.summary || fallbackSummary(snapshot) }}</strong>
              <div class="diagnostic-meta-line">
                <span>证据来源：{{ evidenceSourceLabel(snapshot.evidence_source || snapshot.source) }}</span>
                <span>最近检测：<span class="mono">{{ snapshot.checked_at ? formatExactDateTime(snapshot.checked_at) : '未知' }}</span></span>
              </div>
              <p v-if="snapshot.next_step" class="diagnostic-next-step">下一步：{{ snapshot.next_step }}</p>
            </div>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!canDiagnose" @click="run">
              <UiIcon name="refresh" />重新诊断
            </UiButton>
          </section>

          <PageAlert v-if="snapshot.last_anomaly_summary" tone="warning" title="保留上次未清除异常（状态待核对）">
            {{ snapshot.last_anomaly_summary }}<template v-if="snapshot.last_anomaly_at">（发生于 {{ formatExactDateTime(snapshot.last_anomaly_at) }}）</template>；在收到新的有效监听证据前不会自动清除告警。
          </PageAlert>

          <PageAlert v-if="snapshot.legacy_isolation_without_details" tone="warning" title="有入口被隔离，具体端口待确认">
            当前节点内核仅上报了隔离入口数量（隔离 {{ snapshot.isolated_inbounds || 0 }} / 缺失 {{ snapshot.missing_inbounds || 0 }}），未提供逐入口监听状态。请升级 Zero 内核，或配置并验证 SSH 后重新诊断以定位具体端口。
          </PageAlert>

          <section class="diagnostic-facts" aria-label="节点运行状态">
            <div><span>SSH 复核</span><StatusBadge :tone="statusTone(snapshot.checks.ssh)" :icon="statusIcon(snapshot.checks.ssh)">{{ statusLabel(snapshot.checks.ssh) }}</StatusBadge></div>
            <div><span>Zero 控制</span><StatusBadge :tone="statusTone(snapshot.checks.zero)" :icon="statusIcon(snapshot.checks.zero)">{{ statusLabel(snapshot.checks.zero) }}</StatusBadge></div>
            <div v-if="snapshot.forwarding_ready !== undefined && snapshot.forwarding_ready !== null">
              <span>转发就绪</span>
              <StatusBadge :tone="snapshot.forwarding_ready ? 'success' : 'danger'" :icon="snapshot.forwarding_ready ? 'check' : 'alert'">
                {{ snapshot.forwarding_ready ? '可用' : '不可用' }}
              </StatusBadge>
            </div>
            <div v-if="(snapshot.isolated_inbounds || 0) > 0 || (snapshot.missing_inbounds || 0) > 0">
              <span>隔离 / 缺失入口</span>
              <strong>{{ snapshot.isolated_inbounds || 0 }} / {{ snapshot.missing_inbounds || 0 }}</strong>
            </div>
          </section>

          <section v-if="snapshot.degraded_reasons?.length" class="diagnostic-section">
            <header><div><strong>内核降级原因</strong><span>来自 Zero 控制通道健康帧的结构化脱敏原因码。</span></div></header>
            <div class="diagnostic-reason-chips">
              <span v-for="reason in snapshot.degraded_reasons" :key="reason" class="diagnostic-chip">{{ degradedReasonLabel(reason) }}</span>
            </div>
          </section>

          <section v-if="snapshot.external_probe?.attempted" class="diagnostic-section" data-testid="external-probe-section">
            <header>
              <div>
                <strong>外部连通性探测（独立展示）</strong>
                <span>仅反映面板侧到节点公开入口的 TCP 连通性，与本机监听状态分开展示，不会触发自动重启。</span>
              </div>
              <StatusBadge :tone="statusTone(snapshot.external_probe.status as NodeDiagnosticStatus)">
                {{ statusLabel(snapshot.external_probe.status as NodeDiagnosticStatus) }}
              </StatusBadge>
            </header>
            <dl class="trace-facts">
              <div><dt>探测结论</dt><dd>{{ snapshot.external_probe.summary || '—' }}</dd></div>
              <div><dt>连通 / 失败 / 跳过</dt><dd>{{ snapshot.external_probe.reachable_count }} / {{ snapshot.external_probe.failed_count }} / {{ snapshot.external_probe.skipped_count }}</dd></div>
              <div><dt>探测时间</dt><dd class="mono">{{ snapshot.external_probe.checked_at ? formatExactDateTime(snapshot.external_probe.checked_at) : '—' }}</dd></div>
              <div><dt>重启策略</dt><dd>绝不因外部探测失败重启节点</dd></div>
            </dl>
          </section>

          <section v-if="snapshot.control_link" class="diagnostic-section">
            <header><div><strong>反向控制链路遥测（已脱敏）</strong></div></header>
            <dl class="trace-facts">
              <div><dt>阶段</dt><dd>{{ snapshot.control_link.phase || '—' }}</dd></div>
              <div><dt>协议方案</dt><dd class="mono">{{ snapshot.control_link.active_scheme || '—' }}</dd></div>
              <div><dt>建连成功 / 尝试</dt><dd>{{ snapshot.control_link.successful_connects }} / {{ snapshot.control_link.connect_attempts }}</dd></div>
              <div><dt>断连 / 连续失败</dt><dd>{{ snapshot.control_link.disconnects }} / {{ snapshot.control_link.consecutive_failures }}</dd></div>
              <div v-if="snapshot.control_link.last_error"><dt>最近链路错误</dt><dd>{{ controlLinkErrorLabel(snapshot.control_link.last_error) }}</dd></div>
            </dl>
          </section>

          <section class="diagnostic-section">
            <header>
              <div>
                <strong>本机监听服务（转发入口与协议落地）</strong>
                <span>覆盖已发布且启用的托管转发入口、协议落地与端口转发；禁用项、远端逻辑目标和待发布变更不计为监听缺失，且不回传原始主机日志或完整监听表。</span>
              </div>
            </header>
            <DataTable v-if="snapshot.protocols.length" caption="当前节点已分配服务的本机监听与运行状态" :row-count="snapshot.protocols.length" :min-width="640">
              <thead>
                <tr>
                  <th class="table-primary-column">受影响线路 / 服务</th>
                  <th>类型 / 传输</th>
                  <th>状态</th>
                  <th>故障段</th>
                  <th data-column-priority="2">说明与下一步</th>
                </tr>
              </thead>
              <tbody>
                <tr v-for="(protocol, idx) in snapshot.protocols" :key="`${protocol.inbound_tag || protocol.name}-${protocol.protocol}-${idx}`">
                  <td class="table-primary-column">
                    <div class="route-cell">
                      <strong>{{ protocol.name || protocolLabel(protocol.protocol) }}</strong>
                      <span v-if="protocol.landing_name" class="route-sub">落地：{{ protocol.landing_name }}<template v-if="protocol.landing_protocol">（{{ protocolLabel(protocol.landing_protocol) }}）</template></span>
                    </div>
                  </td>
                  <td>
                    <div class="route-cell">
                      <span>{{ serviceKindLabel(protocol.service_kind) }} · {{ protocolLabel(protocol.protocol) }}</span>
                      <span class="route-sub">{{ transportLabel(protocol.transport) }}</span>
                    </div>
                  </td>
                  <td>
                    <StatusBadge :tone="statusTone(protocol.status)" :icon="statusIcon(protocol.status)">
                      {{ statusLabel(protocol.status) }}
                    </StatusBadge>
                  </td>
                  <td>{{ protocol.status === 'healthy' ? '无异常' : faultSegmentLabel(protocol.fault_segment) }}</td>
                  <td data-column-priority="2">
                    <div class="route-detail-cell">
                      <TableText :value="protocol.status === 'healthy' ? '本机监听正常' : reasonLabel(protocol.reason)" />
                      <span v-if="protocol.recovery_phase" class="route-sub">恢复进度：{{ recoveryPhaseLabel(protocol.recovery_phase) }}</span>
                      <span v-if="protocol.external_probe" class="route-sub">
                        外部探测：{{ protocol.external_probe.summary }}<template v-if="protocol.external_probe.latency_ms != null">（{{ protocol.external_probe.latency_ms }} ms）</template>
                      </span>
                      <span v-if="protocol.external_probe?.checked_at && protocol.external_probe.status !== 'skipped'" class="route-sub">
                        外探时间 {{ formatExactDateTime(protocol.external_probe.checked_at) }}
                      </span>
                      <details v-if="protocol.next_step || protocol.evidence_source || protocol.checked_at" class="route-expand">
                        <summary>查看诊断依据与下一步</summary>
                        <dl class="route-expand-facts">
                          <div v-if="protocol.evidence_source"><dt>证据来源</dt><dd>{{ evidenceSourceLabel(protocol.evidence_source) }}</dd></div>
                          <div v-if="protocol.checked_at"><dt>最近检测</dt><dd class="mono">{{ formatExactDateTime(protocol.checked_at) }}</dd></div>
                          <div v-if="protocol.next_step"><dt>下一步</dt><dd>{{ protocol.next_step }}</dd></div>
                        </dl>
                      </details>
                    </div>
                  </td>
                </tr>
              </tbody>
            </DataTable>
            <EmptyState
              v-else
              icon="activity"
              title="当前节点没有已发布的本机监听服务"
              description="空检查集合不会判定为全部正常；请先为该节点启用并发布托管转发入口或协议落地。"
            />
          </section>
        </template>

        <EmptyState v-else-if="canDiagnose && !error" icon="activity" title="尚未运行诊断" description="检查当前分配到该节点的转发入口与协议落地本机监听状态。">
          <template #actions><UiButton type="button" @click="run"><UiIcon name="activity" />运行诊断</UiButton></template>
        </EmptyState>
      </template>

      <template v-else-if="activeTab === 'trace'">
        <PageAlert v-if="!canDiagnose" tone="warning" title="需要反向控制通道或已验证的 SSH">路由诊断需要通过反向控制通道或 SSH 控制套接字调用 Zero <code>diagnostics.trace_route</code>。</PageAlert>

        <form ref="traceRoot" id="trace-route-form" class="form-grid" novalidate @submit.prevent="runTrace">
          <PageAlert v-if="traceErrors.formError.value" class="field-full" tone="danger" title="路由诊断失败">{{ traceErrors.formError.value }}</PageAlert>
          <FormField v-slot="{ controlAttrs }" label="目标域名 / 主机（host）" name="trace-host" :error="traceErrors.fields.host">
            <UiInput v-model.trim="traceForm.host" v-bind="controlAttrs" placeholder="api.example.com" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="目标端口（port）" name="trace-port" :error="traceErrors.fields.port">
            <UiInput v-model.trim="traceForm.port" v-bind="controlAttrs" type="number" min="1" max="65535" placeholder="443" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="网络协议（network）" name="trace-network" :error="traceErrors.fields.network">
            <UiSelect v-model="traceForm.network" v-bind="controlAttrs" :options="[{ label: 'TCP', value: 'tcp' }, { label: 'UDP', value: 'udp' }]" />
          </FormField>
          <FormField v-slot="{ controlAttrs }" label="入站标签（inbound）" name="trace-inbound" :error="traceErrors.fields.inbound">
            <UiInput v-model.trim="traceForm.inbound" v-bind="controlAttrs" placeholder="endpoint-1" />
          </FormField>

          <details class="field-full trace-optional" open>
            <summary>可选测试条件（SNI / 来源 MAC / 进程 / 零信任主体 / 解析 IP）</summary>
            <div class="form-grid" style="margin-top:10px">
              <FormField v-slot="{ controlAttrs }" label="SNI（sni）" name="trace-sni" :error="traceErrors.fields.sni">
                <UiInput v-model.trim="traceForm.sni" v-bind="controlAttrs" placeholder="payments.prod.internal" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="应用协议（app_protocol）" name="trace-app-protocol" :error="traceErrors.fields.app_protocol">
                <UiInput v-model.trim="traceForm.app_protocol" v-bind="controlAttrs" placeholder="tls / http / quic" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源 IP（source_ip）" name="trace-source-ip" :error="traceErrors.fields.source_ip">
                <UiInput v-model.trim="traceForm.source_ip" v-bind="controlAttrs" placeholder="192.168.1.50" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源端口（source_port）" name="trace-source-port" :error="traceErrors.fields.source_port">
                <UiInput v-model.trim="traceForm.source_port" v-bind="controlAttrs" type="number" min="1" max="65535" placeholder="54321" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="来源 MAC（source_mac）" name="trace-source-mac" :error="traceErrors.fields.source_mac">
                <UiInput v-model.trim="traceForm.source_mac" v-bind="controlAttrs" placeholder="aa:bb:cc:dd:ee:ff" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="已解析 IP（resolved_ips）" name="trace-resolved-ips" :error="traceErrors.fields.resolved_ips" hint="多个 IP 用逗号分隔。">
                <UiInput v-model.trim="traceForm.resolved_ips" v-bind="controlAttrs" placeholder="1.1.1.1, 2606:4700::1111" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程名称（process_name）" name="trace-process-name" :error="traceErrors.fields.process_name">
                <UiInput v-model.trim="traceForm.process_name" v-bind="controlAttrs" placeholder="curl" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程路径（process_path）" name="trace-process-path" :error="traceErrors.fields.process_path">
                <UiInput v-model.trim="traceForm.process_path" v-bind="controlAttrs" placeholder="/usr/bin/curl" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="进程 UID（process_uid）" name="trace-process-uid" :error="traceErrors.fields.process_uid">
                <UiInput v-model.trim="traceForm.process_uid" v-bind="controlAttrs" type="number" min="0" placeholder="1000" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="用户（user）" name="trace-user" :error="traceErrors.fields.user">
                <UiInput v-model.trim="traceForm.user" v-bind="controlAttrs" placeholder="alice" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="零信任主体（principal）" name="trace-principal" :error="traceErrors.fields.principal" full>
                <UiInput v-model.trim="traceForm.principal" v-bind="controlAttrs" placeholder="spiffe://prod.internal/ns/payments/sa/api" />
              </FormField>
            </div>
          </details>
        </form>

        <section v-if="traceResponse" class="diagnostic-section" data-testid="trace-route-result">
          <header>
            <div>
              <strong>路由诊断结果</strong>
              <span class="muted">执行通道：{{ traceResponse.source === 'control_link' ? '反向控制通道' : 'SSH 控制套接字' }}</span>
            </div>
            <StatusBadge tone="info">模式：{{ traceResponse.result.route_mode || '未知' }}</StatusBadge>
          </header>
          <dl class="trace-facts">
            <div><dt>路由模式（route_mode）</dt><dd class="mono">{{ traceResponse.result.route_mode || '—' }}</dd></div>
            <div><dt>命中动作 / 出站</dt><dd class="mono">{{ traceResponse.result.action || '—' }}<template v-if="traceResponse.result.outbound"> → {{ traceResponse.result.outbound }}</template></dd></div>
            <div><dt>是否命中 Bypass</dt><dd>{{ traceResponse.result.bypassed === true ? '是' : traceResponse.result.bypassed === false ? '否' : '—' }}</dd></div>
            <div><dt>命中规则索引</dt><dd>{{ traceResponse.result.matched_rule_index ?? '默认/未命中规则' }}</dd></div>
          </dl>
          <OutputBlock v-if="traceResponse.result.raw" :value="JSON.stringify(traceResponse.result.raw, null, 2)" label="原始诊断结果 JSON" :max-length="4000" />
        </section>
      </template>

      <template v-else>
        <PageAlert v-if="!canDiagnose" tone="warning" title="需要反向控制通道或已验证的 SSH">
          TCP 半关闭检测需要通过反向控制通道或 SSH 控制套接字先核对节点内核能力，再调用 Zero <code>diagnostics.probe_tcp_half_close</code>。
        </PageAlert>

        <div v-if="halfCloseOptionsLoading" class="diagnostic-loading" data-testid="half-close-options-loading">
          <UiIcon name="activity" />
          <div>
            <strong>正在核对节点内核能力与可选出站成员</strong>
            <span>确认目标节点是否具备 <code>diagnostic_tcp_half_close_v1</code> 能力，并读取当前具体出站成员列表。</span>
          </div>
        </div>

        <template v-else>
          <PageAlert v-if="halfCloseOptionsError" tone="danger" title="加载半关闭检测选项失败">
            {{ halfCloseOptionsError }}
          </PageAlert>

          <PageAlert
            v-if="halfCloseUnsupported"
            tone="warning"
            :title="TCP_HALF_CLOSE_UNSUPPORTED_TITLE"
            data-testid="half-close-unsupported-alert"
          >
            当前节点 Zero 内核未声明 <code>diagnostic_tcp_half_close_v1</code> 能力，无法执行 TCP 半关闭检测，面板不会降级使用普通测速代替。请升级该节点 Zero 内核后重试。
          </PageAlert>

          <section v-else-if="halfCloseOptions?.capability" class="diagnostic-summary" data-testid="half-close-capability-bar">
            <div class="diagnostic-summary-main">
              <div class="diagnostic-summary-badges">
                <StatusBadge
                  :tone="halfCloseOptions.capability.supported ? 'success' : 'warning'"
                  :icon="halfCloseOptions.capability.supported ? 'check' : 'minus'"
                >
                  {{ halfCloseOptions.capability.supported ? '内核支持半关闭检测' : '能力待确认' }}
                </StatusBadge>
                <StatusBadge v-if="halfCloseOptions.capability.source && halfCloseOptions.capability.source !== 'none'" tone="neutral">
                  {{ halfCloseOptions.capability.source === 'control_link' ? '反向控制通道' : 'SSH 控制套接字' }}
                </StatusBadge>
              </div>
              <strong>{{ halfCloseOptions.capability.summary }}</strong>
              <p class="diagnostic-next-step">
                仅按需经所选具体出站成员向部署方受控测试端发起普通对照 + 写端半关闭（EOF 后回包）两步检测，限定超时，绝不修改策略组选择、健康计数、避让状态或现有连接。
              </p>
            </div>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!canDiagnose || halfCloseLoading" @click="loadHalfCloseOptions">
              <UiIcon name="refresh" />刷新能力与成员
            </UiButton>
          </section>

          <form ref="halfCloseRoot" id="tcp-half-close-form" class="form-grid" novalidate @submit.prevent="runHalfClose">
            <PageAlert v-if="halfCloseErrors.formError.value" class="field-full" tone="danger" title="TCP 半关闭检测失败">
              {{ halfCloseErrors.formError.value }}
            </PageAlert>

            <FormField
              v-if="halfCloseOutboundSelectOptions.length > 0"
              v-slot="{ controlAttrs }"
              label="目标出站成员"
              name="half-close-outbound-select"
              :error="halfCloseUseManualTag ? '' : halfCloseErrors.fields.target_tag"
              hint="手动选择一个单一具体出站成员；不支持负载均衡组、中继链或 block。"
              full
            >
              <UiSelect
                v-model="halfCloseSelectedOutbound"
                v-bind="controlAttrs"
                :disabled="!canDiagnose || halfCloseLoading || halfCloseUnsupported"
                :options="halfCloseOutboundSelectOptions"
              />
            </FormField>

            <FormField
              v-if="halfCloseUseManualTag || halfCloseOutboundSelectOptions.length === 0"
              v-slot="{ controlAttrs }"
              :label="halfCloseOutboundSelectOptions.length > 0 ? '手动输入出站成员标签（target_tag）' : '出站成员标签（target_tag）'"
              name="half-close-target-tag"
              :error="halfCloseErrors.fields.target_tag"
              :hint="halfCloseOutboundSelectOptions.length === 0 ? '当前节点未发现已绑定的代理池或独立代理出站，可手动输入具体出站成员标签（如 pool-1/hk-01）。' : '填写该节点 Zero 运行配置中存在的具体出站成员标签。'"
              full
            >
              <UiInput
                v-model="halfCloseManualTag"
                v-bind="controlAttrs"
                :disabled="!canDiagnose || halfCloseLoading || halfCloseUnsupported"
                placeholder="pool-1/香港 01"
              />
            </FormField>
          </form>

          <section v-if="halfCloseResponse && halfClosePresentation" class="diagnostic-section" data-testid="tcp-half-close-result">
            <header>
              <div>
                <strong data-testid="tcp-half-close-title">{{ halfClosePresentation.title }}</strong>
                <span class="muted">
                  执行通道：{{ halfCloseResponse.source === 'control_link' ? '反向控制通道' : 'SSH 控制套接字' }}
                </span>
              </div>
              <StatusBadge
                :tone="tcpHalfCloseVerdictTone(halfClosePresentation.verdict)"
                :icon="tcpHalfCloseVerdictIcon(halfClosePresentation.verdict)"
                data-testid="tcp-half-close-verdict-badge"
              >
                {{ halfClosePresentation.verdict_label }}
              </StatusBadge>
            </header>

            <p class="diagnostic-next-step" data-testid="tcp-half-close-summary">{{ halfClosePresentation.summary }}</p>
            <p v-if="halfClosePresentation.next_step" class="diagnostic-next-step">建议：{{ halfClosePresentation.next_step }}</p>

            <dl class="trace-facts">
              <div>
                <dt>判定结论</dt>
                <dd>{{ halfClosePresentation.verdict_label }}</dd>
              </div>
              <div>
                <dt>实际出站路径</dt>
                <dd class="mono" data-testid="tcp-half-close-path">{{ formatTCPHalfClosePath(halfCloseResponse.result) }}</dd>
              </div>
              <div>
                <dt>受控测试目标</dt>
                <dd class="mono">{{ halfCloseResponse.result.probe_target || '未配置' }}</dd>
              </div>
              <div>
                <dt>检测时间</dt>
                <dd class="mono" data-testid="tcp-half-close-checked-at">
                  {{ halfCloseCheckedAt ? formatExactDateTime(halfCloseCheckedAt) : '未知' }}
                  <template v-if="halfCloseResponse.result.duration_ms != null">（耗时 {{ halfCloseResponse.result.duration_ms }} ms）</template>
                </dd>
              </div>
              <div>
                <dt>关键阶段</dt>
                <dd data-testid="tcp-half-close-stage">{{ halfClosePresentation.stage_label }}</dd>
              </div>
              <div>
                <dt>状态隔离</dt>
                <dd>
                  {{ !halfCloseResponse.result.affects_policy_selection && !halfCloseResponse.result.affects_outbound_health ? '不影响策略组选择、健康计数与现有连接' : '按内核返回状态执行' }}
                </dd>
              </div>
            </dl>

            <div
              v-if="halfCloseResponse.result.control || halfCloseResponse.result.half_close"
              class="half-close-steps"
              data-testid="tcp-half-close-steps"
            >
              <article v-if="halfCloseResponse.result.control" class="half-close-step-card">
                <div class="half-close-step-header">
                  <strong>步骤 1 · 普通对照（写端保持开放）</strong>
                  <StatusBadge :tone="tcpHalfCloseStepStatusTone(halfCloseResponse.result.control.status)">
                    {{ tcpHalfCloseStepStatusLabel(halfCloseResponse.result.control.status) }}
                  </StatusBadge>
                </div>
                <div class="half-close-step-meta">
                  <span v-if="halfCloseResponse.result.control.latency_ms != null">耗时：{{ halfCloseResponse.result.control.latency_ms }} ms</span>
                  <span>发送 / 接收：{{ halfCloseResponse.result.control.bytes_sent }} / {{ halfCloseResponse.result.control.bytes_received }} B</span>
                  <span v-if="halfCloseResponse.result.control.stage">阶段：{{ tcpHalfCloseStageLabel(halfCloseResponse.result.control.stage) }}</span>
                </div>
                <p v-if="halfCloseResponse.result.control.reason" class="half-close-step-reason">
                  现象：{{ halfCloseResponse.result.control.reason }}
                </p>
              </article>

              <article v-if="halfCloseResponse.result.half_close" class="half-close-step-card">
                <div class="half-close-step-header">
                  <strong>步骤 2 · 半关闭检测（写端 FIN 后等待确认 EOF 回执）</strong>
                  <StatusBadge :tone="tcpHalfCloseStepStatusTone(halfCloseResponse.result.half_close.status)">
                    {{ tcpHalfCloseStepStatusLabel(halfCloseResponse.result.half_close.status) }}
                  </StatusBadge>
                </div>
                <div class="half-close-step-meta">
                  <span v-if="halfCloseResponse.result.half_close.latency_ms != null">耗时：{{ halfCloseResponse.result.half_close.latency_ms }} ms</span>
                  <span>发送 / 接收：{{ halfCloseResponse.result.half_close.bytes_sent }} / {{ halfCloseResponse.result.half_close.bytes_received }} B</span>
                  <span v-if="halfCloseResponse.result.half_close.stage">阶段：{{ tcpHalfCloseStageLabel(halfCloseResponse.result.half_close.stage) }}</span>
                </div>
                <div v-if="halfClosePhenomena.length" class="diagnostic-reason-chips">
                  <span v-for="item in halfClosePhenomena" :key="item" class="diagnostic-chip">{{ item }}</span>
                </div>
                <p v-if="halfCloseResponse.result.half_close.reason" class="half-close-step-reason">
                  现象：{{ halfCloseResponse.result.half_close.reason }}
                </p>
              </article>
            </div>
          </section>
        </template>
      </template>
    </div>

    <template #footer="{ requestClose }">
      <UiButton variant="secondary" type="button" :disabled="loading || traceLoading || halfCloseLoading" @click="requestClose">关闭</UiButton>
      <UiButton v-if="activeTab === 'status'" type="button" :loading="loading" :disabled="!canDiagnose" @click="run"><UiIcon name="refresh" />{{ snapshot ? '重新诊断' : '运行诊断' }}</UiButton>
      <UiButton v-else-if="activeTab === 'trace'" form="trace-route-form" type="submit" :loading="traceLoading" :disabled="!canDiagnose" data-testid="submit-trace-route"><UiIcon name="search" />执行路由诊断</UiButton>
      <UiButton v-else form="tcp-half-close-form" type="submit" :loading="halfCloseLoading" :disabled="!canDiagnose || halfCloseOptionsLoading || halfCloseUnsupported" data-testid="submit-tcp-half-close"><UiIcon name="activity" />执行半关闭检测</UiButton>
    </template>
  </ModalDialog>
</template>

<script setup lang="ts">
import { useFormErrors } from '../composables/useFormState'
import TableText from './TableText.vue'
import { computed, reactive, ref, watch } from 'vue'
import {
  fetchNodeTCPHalfCloseOptions,
  runNodeDiagnostics,
  runNodeTCPHalfCloseProbe,
  runNodeTraceRoute,
  type NodeDiagnosticReason,
  type NodeDiagnosticSnapshot,
  type NodeDiagnosticStatus,
  type NodeTCPHalfCloseOptionsResponse,
  type NodeTCPHalfCloseProbeResponse,
  type TraceRouteParams,
  type TraceRouteResponse,
} from '../api/nodeDiagnostics'
import { normalizeApiErrorMessage } from '../utils/apiError'
import { formatExactDateTime } from '../utils/format'
import {
  TCP_HALF_CLOSE_UNSUPPORTED_TITLE,
  formatTCPHalfClosePath,
  resolveTCPHalfCloseCheckedAt,
  resolveTCPHalfClosePresentation,
  tcpHalfClosePhenomenonLabels,
  tcpHalfCloseStageLabel,
  tcpHalfCloseStepStatusLabel,
  tcpHalfCloseStepStatusTone,
  tcpHalfCloseVerdictIcon,
  tcpHalfCloseVerdictTone,
} from '../utils/tcpHalfCloseDiagnostics'
import {
  controlLinkErrorLabel,
  degradedReasonLabel,
  diagnosticReasonLabel,
  evidenceSourceLabel,
  faultSegmentLabel,
  recoveryPhaseLabel,
  runtimeHealthStatusLabel,
  runtimeHealthStatusTone,
  serviceKindLabel,
  transportLabel,
} from '../utils/nodeRuntimeHealth'
import { splitListInput } from '../utils/zeroRoutePolicy'
import DataTable from './DataTable.vue'
import EmptyState from './EmptyState.vue'
import FormField from './FormField.vue'
import ModalDialog from './ModalDialog.vue'
import OutputBlock from './OutputBlock.vue'
import PageAlert from './PageAlert.vue'
import StatusBadge from './StatusBadge.vue'
import UiButton from './UiButton.vue'
import UiCheckbox from './UiCheckbox.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'
import UiSelect from './UiSelect.vue'
import UiTabs from './UiTabs.vue'

const props = defineProps<{
  open: boolean
  nodeId: number
  nodeName?: string
  sshReady: boolean
  controlReady?: boolean
}>()
const emit = defineEmits<{ close: [] }>()
const canDiagnose = computed(() => Boolean(props.sshReady || props.controlReady))
const activeTab = ref<'status' | 'trace' | 'half_close'>('status')
const includeExternalProbe = ref(false)
const loading = ref(false)
const error = ref('')
const snapshot = ref<NodeDiagnosticSnapshot | null>(null)
let requestSequence = 0

const MANUAL_OUTBOUND_OPTION = '__manual__'
const halfCloseOptionsLoading = ref(false)
const halfCloseOptionsError = ref('')
const halfCloseOptions = ref<NodeTCPHalfCloseOptionsResponse | null>(null)
const halfCloseSelectedOutbound = ref('')
const halfCloseManualTag = ref('')
const halfCloseLoading = ref(false)
const halfCloseErrors = useFormErrors()
const halfCloseRoot = ref<HTMLFormElement | null>(null)
const halfCloseResponse = ref<NodeTCPHalfCloseProbeResponse | null>(null)
let halfCloseOptionsSequence = 0
let halfCloseSequence = 0

const halfCloseUnsupported = computed(() => halfCloseOptions.value?.capability?.status === 'unsupported')
const halfCloseUseManualTag = computed(() =>
  halfCloseSelectedOutbound.value === MANUAL_OUTBOUND_OPTION || (halfCloseOptions.value?.outbounds?.length || 0) === 0,
)
const halfCloseOutboundSelectOptions = computed(() => {
  const outbounds = halfCloseOptions.value?.outbounds || []
  if (outbounds.length === 0) return []
  return [
    ...outbounds.map(item => ({
      value: item.tag,
      label: item.binding ? `${item.label} · ${item.binding}` : item.label,
    })),
    { value: MANUAL_OUTBOUND_OPTION, label: '手动输入其他出站标签…' },
  ]
})
const halfClosePresentation = computed(() =>
  halfCloseResponse.value ? resolveTCPHalfClosePresentation(halfCloseResponse.value) : null,
)
const halfCloseCheckedAt = computed(() => resolveTCPHalfCloseCheckedAt(halfCloseResponse.value))
const halfClosePhenomena = computed(() =>
  tcpHalfClosePhenomenonLabels(halfCloseResponse.value?.result?.half_close, halfCloseResponse.value?.result),
)

const traceLoading = ref(false)
const traceErrors = useFormErrors()
const traceRoot = ref<HTMLFormElement | null>(null)
let traceSequence = 0
const traceResponse = ref<TraceRouteResponse | null>(null)
const traceForm = reactive({
  host: '',
  port: '443',
  network: 'tcp' as 'tcp' | 'udp',
  inbound: '',
  sni: '',
  source_ip: '',
  source_port: '',
  source_mac: '',
  app_protocol: '',
  process_name: '',
  process_path: '',
  process_uid: '',
  user: '',
  principal: '',
  resolved_ips: '',
})

for (const key of Object.keys(traceForm) as (keyof typeof traceForm)[]) {
  watch(() => traceForm[key], () => {
    traceErrors.clear(key)
    if (key === 'sni') traceErrors.clear('host')
    traceResponse.value = null
    traceSequence++
    traceLoading.value = false
  })
}

watch([halfCloseSelectedOutbound, halfCloseManualTag], () => {
  halfCloseErrors.clear()
  halfCloseResponse.value = null
  halfCloseSequence++
  halfCloseLoading.value = false
})

watch(activeTab, tab => {
  if (tab === 'half_close' && props.open && props.nodeId && canDiagnose.value && !halfCloseOptions.value && !halfCloseOptionsLoading.value) {
    void loadHalfCloseOptions()
  }
})

watch(() => [props.open, props.nodeId] as const, ([open, nodeId], previous) => {
  traceSequence++
  traceLoading.value = false
  halfCloseOptionsSequence++
  halfCloseSequence++
  halfCloseOptionsLoading.value = false
  halfCloseLoading.value = false
  if (!open || !nodeId) return
  if (!previous || !previous[0] || previous[1] !== nodeId) {
    activeTab.value = 'status'
    includeExternalProbe.value = false
    snapshot.value = null
    error.value = ''
    traceResponse.value = null
    traceErrors.clear()
    halfCloseOptions.value = null
    halfCloseOptionsError.value = ''
    halfCloseSelectedOutbound.value = ''
    halfCloseManualTag.value = ''
    halfCloseResponse.value = null
    halfCloseErrors.clear()
    if (canDiagnose.value) void run()
  }
}, { immediate: true })

async function run() {
  if (!props.nodeId || !canDiagnose.value || loading.value) return
  const sequence = ++requestSequence
  loading.value = true
  error.value = ''
  try {
    const result = await runNodeDiagnostics(props.nodeId, {
      include_external_probe: includeExternalProbe.value,
    })
    if (sequence === requestSequence) snapshot.value = result
  } catch (cause: any) {
    if (sequence === requestSequence) error.value = normalizeApiErrorMessage(cause, '节点运行诊断失败，请确认 SSH 和 Zero 服务。')
  } finally {
    if (sequence === requestSequence) loading.value = false
  }
}

async function runTrace() {
  if (!props.nodeId || !canDiagnose.value || traceLoading.value) return
  const sequence = ++traceSequence
  traceResponse.value = null
  const problems: Record<string, string> = {}
  if (!traceForm.host.trim() && !traceForm.sni.trim()) {
    problems.host = '请填写目标主机或 SNI。'
  }
  for (const key of ['port', 'source_port', 'process_uid'] as const) {
    const raw = traceForm[key].trim()
    const min = key === 'process_uid' ? 0 : 1
    const max = key === 'process_uid' ? 4294967295 : 65535
    if (raw && (!/^\d+$/.test(raw) || Number(raw) < min || Number(raw) > max)) {
      problems[key] = `请输入 ${min} 到 ${max} 之间的整数。`
    }
  }
  if (!await traceErrors.applyValidation(problems, traceRoot) || sequence !== traceSequence) return
  const params: TraceRouteParams = {}
  if (traceForm.host.trim()) params.host = traceForm.host.trim()
  if (traceForm.port.trim()) params.port = Number(traceForm.port)
  if (traceForm.network) params.network = traceForm.network
  if (traceForm.inbound.trim()) params.inbound = traceForm.inbound.trim()
  if (traceForm.sni.trim()) params.sni = traceForm.sni.trim()
  if (traceForm.source_ip.trim()) params.source_ip = traceForm.source_ip.trim()
  if (traceForm.source_port.trim()) params.source_port = Number(traceForm.source_port)
  if (traceForm.source_mac.trim()) params.source_mac = traceForm.source_mac.trim()
  if (traceForm.app_protocol.trim()) params.app_protocol = traceForm.app_protocol.trim()
  if (traceForm.process_name.trim()) params.process_name = traceForm.process_name.trim()
  if (traceForm.process_path.trim()) params.process_path = traceForm.process_path.trim()
  if (traceForm.process_uid.trim()) params.process_uid = Number(traceForm.process_uid)
  if (traceForm.user.trim()) params.user = traceForm.user.trim()
  if (traceForm.principal.trim()) params.principal = traceForm.principal.trim()
  const resolved = splitListInput(traceForm.resolved_ips)
  if (resolved.length) params.resolved_ips = resolved

  traceLoading.value = true
  try {
    const result = await runNodeTraceRoute(props.nodeId, params)
    if (sequence === traceSequence) traceResponse.value = result
  } catch (cause: any) {
    if (sequence === traceSequence) await traceErrors.applyApiError(cause, '远程路由诊断失败，请检查参数或节点控制通道状态。', traceRoot)
  } finally {
    if (sequence === traceSequence) traceLoading.value = false
  }
}

async function loadHalfCloseOptions() {
  if (!props.nodeId || !canDiagnose.value) return
  const sequence = ++halfCloseOptionsSequence
  halfCloseOptionsLoading.value = true
  halfCloseOptionsError.value = ''
  try {
    const data = await fetchNodeTCPHalfCloseOptions(props.nodeId)
    if (sequence !== halfCloseOptionsSequence) return
    halfCloseOptions.value = data
    const outbounds = data?.outbounds || []
    if (outbounds.length > 0) {
      const stillExists = outbounds.some(item => item.tag === halfCloseSelectedOutbound.value)
      if (!stillExists && halfCloseSelectedOutbound.value !== MANUAL_OUTBOUND_OPTION) {
        halfCloseSelectedOutbound.value = outbounds[0].tag
      }
    } else {
      halfCloseSelectedOutbound.value = MANUAL_OUTBOUND_OPTION
    }
  } catch (cause: any) {
    if (sequence === halfCloseOptionsSequence) {
      halfCloseOptionsError.value = normalizeApiErrorMessage(cause, '读取节点半关闭检测能力与出站成员失败。')
    }
  } finally {
    if (sequence === halfCloseOptionsSequence) halfCloseOptionsLoading.value = false
  }
}

async function runHalfClose() {
  if (!props.nodeId || !canDiagnose.value || halfCloseLoading.value || halfCloseUnsupported.value) return
  const sequence = ++halfCloseSequence
  halfCloseResponse.value = null
  const targetTag = (halfCloseUseManualTag.value ? halfCloseManualTag.value : halfCloseSelectedOutbound.value).trim()
  const problems: Record<string, string> = {}
  if (!targetTag) {
    problems.target_tag = '请选择或填写一个具体的出站成员标签。'
  } else if (Array.from(targetTag).length > 256 || /[\u0000-\u001f\u007f]/.test(targetTag)) {
    problems.target_tag = '出站成员标签不能包含控制字符，且长度不能超过 256。'
  }
  if (!await halfCloseErrors.applyValidation(problems, halfCloseRoot) || sequence !== halfCloseSequence) return

  halfCloseLoading.value = true
  try {
    const result = await runNodeTCPHalfCloseProbe(props.nodeId, { target_tag: targetTag })
    if (sequence === halfCloseSequence) {
      halfCloseResponse.value = result
    }
  } catch (cause: any) {
    if (sequence === halfCloseSequence) {
      await halfCloseErrors.applyApiError(cause, '执行 TCP 半关闭检测失败，请检查节点控制通道状态。', halfCloseRoot)
    }
  } finally {
    if (sequence === halfCloseSequence) halfCloseLoading.value = false
  }
}

function statusLabel(value: NodeDiagnosticStatus) {
  return runtimeHealthStatusLabel(value)
}

function statusTone(value: NodeDiagnosticStatus): 'success' | 'warning' | 'danger' | 'neutral' {
  return runtimeHealthStatusTone(value)
}

function statusIcon(value: NodeDiagnosticStatus): 'check' | 'alert' | 'clock' | 'minus' {
  if (value === 'healthy') return 'check'
  if (value === 'skipped' || value === 'unknown') return 'minus'
  if (value === 'pending' || value === 'stale') return 'clock'
  return 'alert'
}

function fallbackSummary(snap: NodeDiagnosticSnapshot) {
  if (snap.status === 'healthy') return '当前已发布本机监听服务运行正常'
  if (snap.status === 'unknown') return '尚缺有效运行监听证据，无法确认正常'
  if (snap.status === 'stale') return '运行检测数据已过期，请重新诊断'
  return '发现需要检查的服务监听状态'
}

function protocolLabel(value: string) {
  const labels: Record<string, string> = {
    direct: 'L4 转发',
    shadowsocks: 'Shadowsocks',
    hysteria2: 'Hysteria2',
    anytls: 'AnyTLS',
    tuic: 'TUIC v5',
    trojan: 'Trojan',
    vless: 'VLESS',
    vmess: 'VMess',
    mieru: 'Mieru',
  }
  return labels[value?.toLowerCase()] || value || '未知协议'
}

function reasonLabel(reason?: NodeDiagnosticReason) {
  return diagnosticReasonLabel(reason)
}
</script>

<style scoped>
.diagnostic-stack{display:grid;gap:14px;min-width:0}
.diagnostic-options{display:flex;align-items:center;justify-content:space-between;gap:10px}
.diagnostic-checkbox{display:inline-flex;align-items:center;gap:8px;font-size:12px;color:var(--text-secondary);cursor:pointer}
.diagnostic-loading{min-height:150px;display:flex;align-items:center;justify-content:center;gap:12px;color:var(--muted)}
.diagnostic-loading>.ui-icon{width:26px;height:26px;color:var(--primary)}
.diagnostic-loading>div{display:grid;gap:4px}.diagnostic-loading strong{color:var(--text-strong);font-size:12px}.diagnostic-loading span{max-width:520px;font-size: 12px;line-height:1.55}
.diagnostic-summary{display:flex;align-items:flex-start;justify-content:space-between;gap:14px;padding:13px;border:1px solid var(--line);border-radius:10px;background:var(--surface-soft)}
.diagnostic-summary-main{display:grid;justify-items:start;gap:6px}.diagnostic-summary strong{color:var(--text-strong);font-size:12px}
.diagnostic-summary-badges{display:flex;flex-wrap:wrap;gap:6px}
.diagnostic-meta-line{display:flex;flex-wrap:wrap;gap:12px;font-size:12px;color:var(--muted)}
.diagnostic-next-step{margin:0;font-size:12px;color:var(--text-body)}
.diagnostic-facts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px}
.diagnostic-facts>div{display:flex;align-items:center;justify-content:space-between;gap:10px;padding:11px;border:1px solid var(--line);border-radius:9px;background:var(--surface)}
.diagnostic-facts span{color:var(--muted);font-size: 12px}
.diagnostic-section{display:grid;gap:10px}.diagnostic-section>header{display:flex;align-items:flex-start;justify-content:space-between;gap:10px;padding-bottom:8px;border-bottom:1px solid var(--line)}
.diagnostic-section>header>div{display:grid;gap:3px}.diagnostic-section>header strong{color:var(--text-strong);font-size:11px}.diagnostic-section>header span{color:var(--muted);font-size: 12px;line-height:1.5}
.diagnostic-reason-chips{display:flex;flex-wrap:wrap;gap:6px}
.diagnostic-chip{font-size:11px;padding:2px 8px;border-radius:999px;border:1px solid var(--border);background:var(--surface-soft);color:var(--text-strong)}
.route-cell,.route-detail-cell{display:grid;gap:3px}
.route-sub{font-size:11px;color:var(--muted)}
.route-expand{margin-top:4px;font-size:11px}
.route-expand summary{cursor:pointer;color:var(--primary);font-weight:500}
.route-expand-facts{display:grid;gap:4px;margin:6px 0 0;padding:8px;border:1px solid var(--border);border-radius:8px;background:var(--surface-soft)}
.route-expand-facts>div{display:grid;grid-template-columns:64px minmax(0,1fr);gap:6px}
.route-expand-facts dt{color:var(--muted)}.route-expand-facts dd{margin:0;color:var(--text-strong)}
.trace-optional{padding:10px 12px;border:1px solid var(--line);border-radius:9px;background:var(--surface-soft)}
.trace-optional summary{cursor:pointer;font-size:12px;font-weight:600;color:var(--text-strong)}
.trace-facts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:8px;margin:0}
.trace-facts>div{display:grid;gap:2px;padding:9px 11px;border:1px solid var(--line);border-radius:8px;background:var(--surface)}
.trace-facts dt{font-size:11px;color:var(--muted)}.trace-facts dd{margin:0;font-size:12px;color:var(--text-strong);word-break:break-all}
.half-close-steps{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:10px}
.half-close-step-card{display:grid;gap:6px;padding:10px 12px;border:1px solid var(--line);border-radius:9px;background:var(--surface-soft);align-content:start}
.half-close-step-header{display:flex;align-items:center;justify-content:space-between;gap:8px;font-size:12px;color:var(--text-strong)}
.half-close-step-meta{display:flex;flex-wrap:wrap;gap:10px;font-size:11px;color:var(--muted)}
.half-close-step-reason{margin:0;font-size:12px;color:var(--text-body);line-height:1.5;word-break:break-word}
@media(max-width:640px){.diagnostic-summary{align-items:stretch;flex-direction:column}.diagnostic-facts,.trace-facts,.half-close-steps{grid-template-columns:1fr}}
</style>
