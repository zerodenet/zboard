<template>
  <section class="standard-page">
    <PageHeader title="服务器管理">
      <template #description>
        <span v-if="total > 0" class="nodes-header-summary">共 {{ formatNumber(total) }} 台 · 上报在线 {{ formatNumber(pageOnlineCount) }} · 控链在线 {{ formatNumber(pageControlOnlineCount) }}<template v-if="pageAttentionCount"> · 异常 {{ formatNumber(pageAttentionCount) }}</template> · 合计流量 {{ formatBytes(pageTotalTrafficBytes) }}</span>
      </template>
      <template #actions>
        <UiButton variant="ghost" type="button" @click="observationQueueOpen = true">观察队列</UiButton>
        <PageRefreshButton label="刷新节点资产" :loading="loading" @click="refresh" />
        <UiButton  type="button" @click="openCreate"><UiIcon name="plus" />添加服务器</UiButton>
      </template>
    </PageHeader>
    <PageAlert v-if="assetDraftRecovery.message.value" tone="info" title="登录后草稿恢复">{{ assetDraftRecovery.message.value }}<template #actions><UiButton variant="ghost" type="button" @click="assetDraftRecovery.restore()">重新检查草稿恢复</UiButton></template></PageAlert>
    <NodeObservationQueue :open="observationQueueOpen" @close="observationQueueOpen = false" />

    <TransientFeedback :success="message" :error="error" success-title="节点操作已完成" error-title="节点操作失败" />

    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing" :density="density" show-density @update:density="setDensity">
      <template #filters>
        <WorkbenchFilterBar :active="Boolean(filters.q || filters.lifecycle || filters.connector || filters.kernelVersion)" :active-count="[filters.q, filters.lifecycle, filters.connector, filters.kernelVersion].filter(Boolean).length" :loading="loading" @clear="resetFilters">
          <WorkbenchFilterInput v-model="filters.q" inline shortcut label="搜索" placeholder="搜索名称、区域或 IP" @apply="applyFilters" />
          <WorkbenchFilterInput v-model="filters.kernelVersion" label="内核版本" placeholder="如 v0.0.4-dev..." @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="filters.lifecycle" label="服务器状态" :options="lifecycleFilterOptions" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="filters.connector" label="连接状态" :options="connectorFilterOptions" @apply="applyFilters" />
        </WorkbenchFilterBar>
      </template>
      <template #selection>
        <div v-if="filters.lifecycle !== 'archived' && (selectedNodeIDs.length || selectionAllMatching)" class="bulk-action-bar">
          <div><strong>已选择 {{ selectedNodeCount }} 个节点</strong><span v-if="selectionAllMatching">范围：当前全部筛选结果</span><span v-else>范围：已勾选行</span><UiButton v-if="canSelectAllMatching" variant="ghost" size="sm" type="button" @click="selectAllMatching">选择全部 {{ total }} 条筛选结果</UiButton></div>
          <div><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'detect'" @click="runBatch('detect')"><UiIcon name="search" />批量检测</UiButton><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'reconcile'" @click="openBatchKernelRollout"><UiIcon name="play" />批量升级 Zero</UiButton><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'maintenance'" @click="runBatch('maintenance')">设为维护</UiButton><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'activate'" @click="runBatch('activate')">恢复启用</UiButton><UiButton variant="danger" size="sm" type="button" :loading="bulkBusy === 'disable'" @click="runBatch('disable')">批量禁用</UiButton><UiButton variant="ghost" size="sm" type="button" @click="clearSelection">清除</UiButton></div>
        </div>
      </template>
      <TableSkeleton v-if="initialLoading && !nodes.length" label="正在加载节点资产" :columns="9" />
      <DataTable v-else-if="nodes.length" caption="节点资产列表；可按节点、区域和最近心跳排序，点击行或节点名称打开详情" :row-count="total" :density="density" :min-width="640" selectable table-class="workbench-table">
          <thead><tr>
            <th class="selection-column"><UiCheckbox :model-value="allPageNodesSelected" :indeterminate="pageNodeSelectionIndeterminate" :disabled="selectionAllMatching || filters.lifecycle === 'archived'" aria-label="选择当前页全部节点" @update:model-value="toggleCurrentNodePage" /></th>
            <SortableHeader field="name" label="节点" :sort-field="sortField" :direction="sortDirection" pinned="start" @sort="setSort" />
            <SortableHeader field="region" label="区域" :sort-field="sortField" :direction="sortDirection" :priority="3" @sort="setSort" />
            <th>连接</th>
            <th data-column-priority="2">版本</th>
            <th class="numeric-column" data-column-priority="3" title="启用的协议服务总数">服务数</th>
            <th class="numeric-column" data-column-priority="2" title="Zero 上报的上下行流量合计">消耗流量</th>
            <SortableHeader field="last_seen_at" label="最近心跳" :sort-field="sortField" :direction="sortDirection" :priority="3" @sort="setSort" />
            <th class="table-action-column">操作</th>
          </tr></thead>
          <tbody>
            <tr v-for="node in nodes" :key="node.id" class="clickable-row" :class="{ selected: selectedNode?.id === node.id || selectedNodeID === node.id, 'batch-selected': isNodeSelected(node.id) }" @click="onNodeRowClick(node, $event)">
              <td class="selection-column"><UiCheckbox :model-value="isNodeSelected(node.id)" :disabled="selectionAllMatching || node.lifecycle_status === 'archived'" :aria-label="`选择节点 ${node.name}`" @update:model-value="toggleNodeSelection(node.id, $event)" /></td>
              <td class="table-primary-column">
                <div class="cell-title">
                  <div class="node-name-line">
                    <EntityDetailButton @click="selectNode(node)">{{ node.name }}</EntityDetailButton>
                    <StatusBadge
                      v-if="node.lifecycle_status !== 'active' || !node.is_enabled"
                      :tone="lifecycleTone(node)"
                      :icon="node.lifecycle_status === 'maintenance' ? 'settings' : undefined"
                    >{{ !node.is_enabled && !['archived', 'deleting', 'maintenance'].includes(node.lifecycle_status) ? '已禁用' : lifecycleLabel(node.lifecycle_status) }}</StatusBadge>
                  </div>
                  <EndpointAddress v-if="node.address" :address="node.address" /><span v-else>未设置地址</span>
                </div>
              </td>
              <td data-column-priority="3"><TableText :value="node.region" /></td>
              <td>
                <NodeConnectionStrip :node="node" @open-detail="selectNode(node, $event)" />
              </td>
              <td data-column-priority="2">
                <NodeVersionCell
                  :node="node"
                  :operation-log-to="adminContextLink('/admin/operation-logs', { source: 'node_kernel', node_id: String(node.id) })"
                  @filter-version="filterByKernelVersion"
                  @open-kernel="selectNode(node, 'kernel')"
                  @open-diagnostics="openQuickDiagnostics(node)"
                />
              </td>
              <td class="numeric-column" data-column-priority="3"><UiButton variant="ghost" size="sm" type="button" :aria-label="`查看 ${node.name} 的协议服务`" :disabled="detailLoadingID === node.id" @click="selectNode(node, 'protocols')">{{ formatNumber(node.enabled_protocol_count) }}<UiIcon name="chevron" /></UiButton></td>
              <td class="numeric-column" data-column-priority="2"><span :aria-label="node.traffic_usage ? undefined : '暂无流量采样'">{{ node.traffic_usage ? formatBytes(node.traffic_usage.used_bytes) : '—' }}</span></td>
              <td data-column-priority="3"><TimeBadge :value="node.connector_last_seen_at" kind="heartbeat" /></td>
              <td class="table-action-column">
                <RowActions :label="`${node.name} 更多操作`" :trigger-key="`node-actions-${node.id}`">
                  <template #primary>
                    <Tooltip v-if="node.lifecycle_status !== 'archived' && node.ssh_configured" text="打开终端">
                      <UiButton
                        variant="ghost"
                        size="sm"
                        icon
                        type="button"
                        :loading="openingTerminalID === node.id"
                        :aria-label="`打开 ${node.name} 的 SSH 终端`"
                        @click="openTerminalFromList(node)"
                      ><UiIcon name="terminal" /></UiButton>
                    </Tooltip>
                    <Tooltip v-if="node.lifecycle_status !== 'archived'" text="快速诊断">
                      <UiButton
                        variant="ghost"
                        size="sm"
                        icon
                        type="button"
                        :disabled="!node.ssh_verified_at && !node.connector_online && !node.control_link_online"
                        :aria-label="`快速诊断 ${node.name}`"
                        @click="openQuickDiagnostics(node)"
                      ><UiIcon name="activity" /></UiButton>
                    </Tooltip>
                  </template>
                  <UiButton variant="ghost" size="sm" type="button" :loading="detailLoadingID === node.id" @click="selectNode(node)"><UiIcon name="info" />查看详情</UiButton>
                  <UiButton v-if="node.lifecycle_status !== 'archived'" variant="ghost" size="sm" type="button" @click="selectNode(node, 'flows')"><UiIcon name="network" />连接与设备</UiButton>
                  <UiButton v-if="node.lifecycle_status !== 'archived'" variant="ghost" size="sm" type="button" @click="selectNode(node, 'kernel')"><UiIcon name="settings" />内核管理</UiButton>
                  <UiButton v-if="node.lifecycle_status !== 'archived'" variant="ghost" size="sm" type="button" :loading="openingEditID === node.id" @click="openEditFromList(node)"><UiIcon name="edit" />编辑服务器</UiButton>
                  <UiButton v-if="node.lifecycle_status !== 'archived'" variant="ghost" size="sm" type="button" @click="openBootstrap(node, false)"><UiIcon name="download" />一键安装命令</UiButton>
                  <UiButton v-if="node.lifecycle_status !== 'archived'" variant="danger" size="sm" type="button" @click="removeNode(node)"><UiIcon name="trash" />删除节点</UiButton>
                </RowActions>
              </td>
            </tr>
          </tbody>
      </DataTable>
      <EmptyState v-else-if="!initialLoading && !error" icon="nodes" :title="filters.q || filters.lifecycle || filters.connector || filters.kernelVersion ? '没有匹配节点' : '还没有 VPS'" :description="filters.q || filters.lifecycle || filters.connector || filters.kernelVersion ? '调整或清除筛选条件后重试。' : '先登记主机资产，协议和套餐可以稍后配置。'" />
      <template #footer><TablePager :total="total" :offset="offset" :limit="limit" :loading="loading" @change="changePage" /></template>
    </DataWorkbench>

    <DetailDrawer :open="Boolean(selectedNodeID)" :title="selectedNode?.name || '节点详情'" :description="selectedNode ? `${selectedNode.region || '未设置区域'} · ${selectedNode.address || '未设置地址'}` : ''" :has-prev="selectedNodeIndex > 0" :has-next="selectedNodeIndex >= 0 && selectedNodeIndex < nodes.length - 1" :position-label="selectedNodePositionLabel" @prev="stepSelectedNode(-1)" @next="stepSelectedNode(1)" @close="closeDetail">
      <RemoteReadStatus label="节点详情" :phase="detailResource.phase.value" :error="detailResource.error.value" :last-success-at="detailResource.lastSuccessAt.value" @retry="detailResource.load()" />
      <main v-if="selectedNode" class="stack node-detail">
        <TransientFeedback :success="detailMessage" :error="detailError" success-title="节点操作已完成" error-title="节点操作失败" />
        <div class="node-detail-toolbar">
          <div class="node-summary-main"><StatusBadge :tone="lifecycleTone(selectedNode)">{{ !selectedNode.is_enabled && !['archived', 'deleting', 'maintenance'].includes(selectedNode.lifecycle_status) ? '已禁用' : lifecycleLabel(selectedNode.lifecycle_status) }}</StatusBadge><span v-if="selectedNode.remark" class="node-remark">{{ selectedNode.remark }}</span></div>
          <div v-if="selectedNode.lifecycle_status !== 'archived'" class="node-actions">
            <UiButton variant="secondary" size="sm" type="button" :disabled="!selectedNode.ssh_host || !selectedNode.ssh_user" @click="openTerminal(selectedNode)"><UiIcon name="terminal" />终端</UiButton>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!selectedNode.ssh_verified_at && !selectedNode.connector_online && !selectedNode.control_link_online" @click="diagnosticsOpen = true"><UiIcon name="activity" />诊断</UiButton>
            <UiButton variant="secondary" size="sm" type="button" aria-label="编辑服务器信息" @click="openEdit(selectedNode)"><UiIcon name="edit" />编辑</UiButton>
            <RowActionMenu label="服务器更多操作" :trigger-key="`node-detail-${selectedNode.id}`">
              <UiButton variant="ghost" size="sm" type="button" @click="openBootstrap(selectedNode, false)"><UiIcon name="download" />一键安装命令</UiButton>
              <UiButton variant="ghost" size="sm" type="button" @click="openSSH(selectedNode)"><UiIcon name="key" />SSH 连接</UiButton>
              <UiButton variant="ghost" size="sm" type="button" :loading="testingNode === selectedNode.id" @click="testSSH(selectedNode.id)"><UiIcon name="activity" />验证 SSH</UiButton>
              <UiButton v-if="selectedNode.ssh_host_key_fingerprint" variant="danger" size="sm" type="button" @click="resetSSHHostKey(selectedNode)"><UiIcon name="shield" />重新信任主机</UiButton>
              <UiButton v-if="selectedNode.traffic_usage && selectedNode.lifecycle_status !== 'deleting'" variant="ghost" size="sm" type="button" :disabled="resettingTraffic" @click="resetTraffic(selectedNode)"><UiIcon name="refresh" />重置流量</UiButton>
              <UiButton variant="danger" size="sm" type="button" @click="removeNode(selectedNode)"><UiIcon name="trash" />删除节点</UiButton>
            </RowActionMenu>
          </div>
        </div>

        <PageAlert v-if="selectedNode.lifecycle_status === 'archived'" tone="info" title="节点已删除">
          <p>节点配置和管理关联已删除，历史计费数据保留。需要再次接入时，请登记新节点。</p>
          <p v-if="selectedNode.archived_at">删除时间 <TimeBadge :value="selectedNode.archived_at" /></p>
          <RouterLink :to="adminContextLink('/admin/operation-logs', { node_id: String(selectedNode.id) })">查看历史运行记录</RouterLink>
        </PageAlert>
        <template v-else>
        <UiTabs v-model="detailSection" :items="nodeDetailTabs" label="节点详情分区" />

        <section v-if="detailSection === 'overview'" class="node-overview-stack" aria-label="节点状态概览">
          <PageAlert v-if="selectedNode.ssh_verified_at && !selectedNode.control_link_online && effectiveKernelState && effectiveKernelState.status !== 'healthy' && effectiveKernelState.status !== 'reconciling'" tone="info" title="下一步：安装或启动 Zero 内核">
            SSH 已验证，前往「内核」分区即可安装并校准 Zero 运行时。
            <template #actions><UiButton variant="secondary" size="sm" type="button" @click="detailSection = 'kernel'">前往安装内核</UiButton></template>
          </PageAlert>
          <PageAlert v-else-if="effectiveKernelState?.status === 'healthy' && !selectedNode.enabled_protocol_count" tone="success" title="Zero 内核已就绪">
            当前节点还没有启用的协议服务，可直接为此节点创建第一条协议。
            <template #actions><UiButton as-child variant="secondary" size="sm"><RouterLink :to="adminContextLink('/admin/protocols', { node: String(selectedNode.id), create: '1' })"><UiIcon name="plus" />创建协议服务</RouterLink></UiButton></template>
          </PageAlert>

          <div class="node-overview-kpis">
            <div class="node-kpi-item">
              <div class="node-kpi-head"><span class="node-kpi-label">连接状态</span></div>
              <strong class="node-kpi-value">
                <i class="node-kpi-dot" :class="selectedNode.connector_online ? 'is-online' : selectedNode.connector_last_seen_at ? 'is-warn' : 'is-muted'" aria-hidden="true" />
                {{ selectedNode.connector_online ? '在线' : selectedNode.connector_last_seen_at ? '离线' : '未连接' }}
              </strong>
              <span class="node-kpi-sub">
                <template v-if="selectedNode.connector_last_seen_at">上报 <TimeBadge :value="selectedNode.connector_last_seen_at" kind="heartbeat" /></template>
                <template v-else>尚未收到上报</template>
              </span>
            </div>

            <div class="node-kpi-item">
              <div class="node-kpi-head">
                <span class="node-kpi-label">Zero 内核</span>
                <UiButton variant="ghost" size="sm" type="button" @click="detailSection = 'kernel'">管理</UiButton>
              </div>
              <strong class="node-kpi-value mono">{{ compactZeroVersion(effectiveKernelState?.installed_version || selectedNode.control_link_version || selectedNode.version || '') || '未检测' }}</strong>
              <span class="node-kpi-sub">{{ kernelStatusLabel }}</span>
            </div>

            <div class="node-kpi-item">
              <div class="node-kpi-head"><span class="node-kpi-label">消耗流量</span></div>
              <strong class="node-kpi-value">{{ selectedNode.traffic_usage ? formatBytes(selectedNode.traffic_usage.used_bytes) : '—' }}</strong>
              <span class="node-kpi-sub">
                <template v-if="selectedNode.traffic_usage?.reset_at">重置于 <TimeBadge :value="selectedNode.traffic_usage.reset_at" /></template>
                <template v-else>暂无周期记录</template>
              </span>
            </div>

            <div class="node-kpi-item">
              <div class="node-kpi-head">
                <span class="node-kpi-label">启用协议</span>
                <UiButton variant="ghost" size="sm" type="button" @click="detailSection = 'protocols'">查看</UiButton>
              </div>
              <strong class="node-kpi-value">{{ formatNumber(selectedNode.enabled_protocol_count) }} 条</strong>
              <span class="node-kpi-sub">
                <template v-if="selectedNode.runtime_health">{{ selectedNode.runtime_health.error_count + selectedNode.runtime_health.degraded_count > 0 ? `${selectedNode.runtime_health.error_count + selectedNode.runtime_health.degraded_count} 条异常` : `${selectedNode.runtime_health.healthy_count} 条监听正常` }}</template>
                <template v-else>无实时监听数据</template>
              </span>
            </div>
          </div>

          <article v-if="selectedNode.runtime_health" class="node-overview-card" data-testid="node-runtime-health-card">
            <header class="node-overview-card-header">
              <div class="node-overview-card-title">
                <strong>监听与转发</strong>
                <StatusBadge :tone="runtimeHealthStatusTone(selectedNode.runtime_health.status)">
                  {{ runtimeHealthStatusLabel(selectedNode.runtime_health.status) }}
                </StatusBadge>
                <span class="node-overview-card-meta">
                  {{ evidenceSourceLabel(selectedNode.runtime_health.evidence_source) }}
                  <template v-if="selectedNode.runtime_health.checked_at"> · <TimeBadge :value="selectedNode.runtime_health.checked_at" /></template>
                </span>
              </div>
              <UiButton
                variant="ghost"
                size="sm"
                type="button"
                :disabled="!selectedNode.ssh_verified_at && !selectedNode.connector_online && !selectedNode.control_link_online"
                @click="diagnosticsOpen = true"
              ><UiIcon name="activity" />运行诊断</UiButton>
            </header>
            <p v-if="selectedNode.runtime_health.last_anomaly_summary || selectedNode.runtime_health.next_step" class="node-overview-note">
              <template v-if="selectedNode.runtime_health.last_anomaly_summary">上次异常：{{ selectedNode.runtime_health.last_anomaly_summary }}　</template>
              <template v-if="selectedNode.runtime_health.next_step">{{ selectedNode.runtime_health.next_step }}</template>
            </p>
            <ul v-if="selectedNode.runtime_health.routes?.length" class="node-runtime-route-list">
              <li v-for="(route, idx) in selectedNode.runtime_health.routes" :key="`${route.inbound_tag || route.name}-${idx}`" class="node-runtime-route-item">
                <div class="node-runtime-route-head">
                  <div class="node-runtime-route-main">
                    <strong>{{ route.name || route.protocol }}</strong>
                    <span class="muted">{{ serviceKindLabel(route.service_kind) }} · {{ transportLabel(route.transport) }}<template v-if="route.landing_name"> → {{ route.landing_name }}</template></span>
                  </div>
                  <StatusBadge :tone="runtimeHealthStatusTone(route.status)">{{ runtimeHealthStatusLabel(route.status) }}</StatusBadge>
                </div>
                <div v-if="route.status !== 'healthy'" class="node-runtime-route-detail">
                  <span>故障段：{{ faultSegmentLabel(route.fault_segment) }}</span>
                  <span>原因：{{ diagnosticReasonLabel(route.reason) }}</span>
                  <span v-if="route.next_step">建议：{{ route.next_step }}</span>
                </div>
              </li>
            </ul>
          </article>

          <article class="node-overview-card node-overview-status-strip">
            <StatusOverviewItem
              icon="wifi"
              label="节点连接"
              :status="selectedNode.connector_online ? '在线' : selectedNode.connector_last_seen_at ? '离线' : '未连接'"
              :tone="selectedNode.connector_online ? 'success' : selectedNode.connector_last_seen_at ? 'warning' : 'neutral'"
            >
              <template #description>
                <template v-if="selectedNode.connector_last_seen_at">最近上报 <TimeBadge :value="selectedNode.connector_last_seen_at" kind="heartbeat" /></template>
                <template v-else>尚未收到节点上报</template>
              </template>
            </StatusOverviewItem>
            <StatusOverviewItem
              icon="kernel"
              label="Zero 内核"
              :status="kernelStatusLabel"
              :tone="effectiveKernelState?.status === 'healthy' ? 'success' : effectiveKernelState?.status === 'failed' ? 'danger' : 'neutral'"
              :description="compactZeroVersion(effectiveKernelState?.installed_version || selectedNode.control_link_version || selectedNode.version || '') || '未检测版本'"
            />
          </article>

          <SystemLoadPanel :key="selectedNode.id" :node-id="selectedNode.id">
            <article class="node-overview-card node-load-summary">
              <header class="node-overview-card-header">
                <div class="node-overview-card-title">
                  <strong>主机资源</strong>
                  <span v-if="!nodeLoad && selectedNode.control_link_online && !(selectedNode.ssh_host && selectedNode.ssh_user)" class="node-overview-card-meta">等待 Zero 自动上报</span>
                  <span v-else-if="!nodeLoad" class="node-overview-card-meta">页面不会自动采样，点击右侧刷新</span>
                </div>
                <UiButton v-if="selectedNode.ssh_host && selectedNode.ssh_user" variant="secondary" size="sm" type="button" :loading="nodeLoadLoading" @click="loadNodeLoad(selectedNode.id)"><UiIcon name="refresh" />刷新资源</UiButton>
              </header>
              <RemoteReadStatus label="主机资源" :phase="loadResource.phase.value" :error="nodeLoadError" :last-success-at="loadResource.lastSuccessAt.value" @retry="loadNodeLoad(selectedNodeID)" />
              <div v-if="nodeLoad" class="node-load-grid">
                <div><span>系统负载（1 / 5 / 15m）</span><strong>{{ nodeLoad.load_average_1.toFixed(2) }} / {{ nodeLoad.load_average_5.toFixed(2) }} / {{ nodeLoad.load_average_15.toFixed(2) }}</strong><small>{{ formatNumber(nodeLoad.cpu_core_count) }} 核 · {{ formatLoadRatio(nodeLoad) }}</small></div>
                <div><span>内存</span><strong>{{ formatBytes(nodeLoad.memory_total_bytes - nodeLoad.memory_available_bytes) }} / {{ formatBytes(nodeLoad.memory_total_bytes) }}</strong><small>可用 {{ formatBytes(nodeLoad.memory_available_bytes) }}</small></div>
                <div><span>根文件系统</span><strong>{{ formatBytes(nodeLoad.root_total_bytes - nodeLoad.root_available_bytes) }} / {{ formatBytes(nodeLoad.root_total_bytes) }}</strong><small>可用 {{ formatBytes(nodeLoad.root_available_bytes) }}</small></div>
                <div><span>运行时间</span><strong>{{ formatUptime(nodeLoad.uptime_seconds) }}</strong><small>采样 <TimeBadge :value="nodeLoad.sampled_at" mode="relative" /> · SSH {{ nodeLoad.latency_ms }} ms</small></div>
              </div>
            </article>
          </SystemLoadPanel>

          <article class="node-overview-card node-overview-channels">
            <header class="node-overview-card-header">
              <strong>连接通道与凭证</strong>
              <UiButton variant="ghost" size="sm" type="button" @click="detailSection = 'credentials'">管理凭证</UiButton>
            </header>
            <dl class="node-channel-list">
              <div class="node-channel-row">
                <dt>反向控制</dt>
                <dd>
                  <StatusBadge :tone="selectedNode.control_link_online ? 'success' : 'neutral'">{{ selectedNode.control_link_online ? (selectedNode.control_link?.phase || '在线') : '未连接' }}</StatusBadge>
                  <span v-if="selectedNode.control_link_online" class="node-channel-meta">{{ controlLinkSummary(selectedNode) }}</span>
                </dd>
              </div>
              <div class="node-channel-row">
                <dt>SSH 通道</dt>
                <dd>
                  <StatusBadge :tone="selectedNode.ssh_verified_at ? 'success' : selectedNode.control_link_online ? 'neutral' : 'warning'">{{ selectedNode.ssh_verified_at ? '已验证' : selectedNode.control_link_online ? '备用' : '待验证' }}</StatusBadge>
                  <span class="node-channel-meta">{{ sshDescription(selectedNode) }}</span>
                </dd>
              </div>
              <div class="node-channel-row">
                <dt>可信计量</dt>
                <dd>
                  <StatusBadge :tone="selectedNode.traffic_secret_prefix && !selectedNode.traffic_secret_revoked_at ? 'success' : 'neutral'">{{ selectedNode.traffic_secret_prefix && !selectedNode.traffic_secret_revoked_at ? '已配置' : '未配置' }}</StatusBadge>
                  <span v-if="selectedNode.traffic_secret_prefix" class="node-channel-meta mono">{{ selectedNode.traffic_secret_prefix }}…</span>
                </dd>
              </div>
            </dl>
            <details class="node-technical-details node-overview-extra">
              <summary>统计观察与遥测详情</summary>
              <NodeCounterObservation :observation="selectedNode.observation" />
              <dl v-if="selectedNode.control_link" class="node-properties control-link-telemetry" data-testid="control-link-telemetry">
                <div><dt>链路阶段</dt><dd class="mono">{{ selectedNode.control_link.phase || '—' }}</dd></div>
                <div><dt>协议方案</dt><dd class="mono">{{ selectedNode.control_link.active_scheme || '—' }}</dd></div>
                <div><dt>已连地址</dt><dd class="mono">{{ selectedNode.control_link.connected_url || '—' }}</dd></div>
                <div><dt>建连时间</dt><dd><TimeBadge v-if="selectedNode.control_link.connected_since_unix_ms" :value="new Date(selectedNode.control_link.connected_since_unix_ms).toISOString()" /><span v-else>—</span></dd></div>
                <div><dt>建连尝试 / 成功</dt><dd>{{ formatNumber(selectedNode.control_link.connect_attempts) }} / {{ formatNumber(selectedNode.control_link.successful_connects) }}</dd></div>
                <div><dt>断连 / 连续失败</dt><dd>{{ formatNumber(selectedNode.control_link.disconnects) }} / {{ formatNumber(selectedNode.control_link.consecutive_failures) }}</dd></div>
                <div><dt>事件订阅</dt><dd class="mono">{{ formatControlLinkSubscription(selectedNode.control_link.active_subscription) }}</dd></div>
                <div><dt>重连退避</dt><dd>{{ selectedNode.control_link.next_backoff_ms != null ? `${selectedNode.control_link.next_backoff_ms} ms` : '—' }}</dd></div>
                <div v-if="selectedNode.control_link.last_error" style="grid-column:1/-1"><dt>最近错误</dt><dd class="node-exception">{{ controlLinkErrorLabel(selectedNode.control_link.last_error) }}</dd></div>
              </dl>
            </details>
          </article>
        </section>

        <div v-else-if="detailSection === 'kernel'" class="node-maintenance">
          <UiSection title="Zero 内核" variant="outlined">
            <template #meta><StatusBadge :tone="kernelTone">{{ kernelStatusLabel }}</StatusBadge></template>
            <div class="kernel-body">
              <PageAlert v-if="effectiveKernelState?.status === 'reconciling'" tone="warning" title="配置结果待核对">
                <p>{{ effectiveKernelState.last_error || '正在核对节点实际运行状态和发布回执。' }}</p>
                <p>后台会自动复查；核对完成后按最新设置同步配置。期间保留当前运行配置和连接凭据。</p>
                <UiButton as-child variant="secondary" size="sm"><RouterLink :to="adminContextLink('/admin/runtime-jobs', { queue: 'node_publish' })">查看配置发布任务</RouterLink></UiButton>
              </PageAlert>
              <PageAlert v-else-if="effectiveKernelState?.phase === 'outcome_unknown'" tone="warning" title="维护结果待核对（unknown）">
                <p>{{ effectiveKernelState.last_error || '升级通知 ACK 丢失、连接中断或验收尚未完成；系统已保留原操作号与计划，禁止自动换号重做。' }}</p>
              </PageAlert>
              <PageAlert v-else-if="effectiveKernelState?.status === 'rollback_failed'" tone="danger" title="自动回滚未确认，需人工介入修复">
                <p>{{ effectiveKernelState.last_error || '升级失败且自动回滚未能确认恢复健康，已暂停新的维护任务。请先在宿主机完成实际修复并执行 sudo zboard-zero-manage repair-confirm（或 rollback）解除本机锁定，再点击「确认已修复并复检」。' }}</p>
              </PageAlert>
              <PageAlert v-else-if="selectedNode.management_capabilities?.kernel_driver_supported === false" tone="warning" title="该内核实现尚未注册运行时驱动">
                <p>当前节点声明的内核实现为 <code>{{ selectedNode.kernel_impl }}</code>，ZBoard 不会静默回退至 Zero 内核执行安装、升级或配置下发。</p>
              </PageAlert>
              <PageAlert v-else-if="!selectedNode.control_link_online && effectiveKernelState?.service_status && effectiveKernelState.service_status !== 'active' && effectiveKernelState.status !== 'not_installed'" tone="info" title="内核当前未运行">
                <p>内核停止后无法通过反向控制通道唤醒自身；请通过已验证 SSH 执行修复，或在宿主机运行 <code>sudo zboard-zero-manage start</code> 恢复服务。</p>
              </PageAlert>
              <RemoteReadStatus label="内核状态" :phase="kernelResource.phase.value" :error="kernelResource.error.value" :last-success-at="kernelResource.lastSuccessAt.value" @retry="loadKernel(selectedNodeID)" />
              <RemoteReadStatus label="任务进度" :phase="operationResource.phase.value" :error="operationResource.error.value" :last-success-at="operationResource.lastSuccessAt.value" @retry="startKernelPolling(kernelPollScope.nodeID, kernelPollScope.taskID)" />
              <dl class="node-properties kernel-facts">
                <div><dt>内核实现</dt><dd class="mono">{{ selectedNode.kernel_impl || 'zero' }}</dd></div>
                <div><dt>已安装版本</dt><dd>{{ effectiveKernelState?.installed_version || selectedNode.control_link_version || selectedNode.version || '未检测' }}</dd></div>
                <div v-if="effectiveKernelState?.desired_version && effectiveKernelState.desired_version !== effectiveKernelState.installed_version"><dt>目标版本</dt><dd>{{ effectiveKernelState.desired_version }}</dd></div>
                <div><dt>运行状态</dt><dd :class="{ 'node-exception': effectiveKernelState?.service_status && effectiveKernelState.service_status !== 'active' }">{{ serviceLabel(effectiveKernelState?.service_status) }}</dd></div>
                <div><dt>控制通道</dt><dd :class="{ 'node-exception': effectiveKernelState?.control_status && effectiveKernelState.control_status !== 'healthy' }">{{ controlLabel(effectiveKernelState?.control_status) }}</dd></div>
                <div><dt>维护通道</dt><dd>{{ selectedNode.management_capabilities?.kernel_driver_supported === false ? '未注册运行时驱动' : selectedNode.maintenance_notify_supported ? '反向控制（免 SSH）' : selectedNode.ssh_verified_at ? 'SSH 已验证' : selectedNode.control_link_online ? '反向控制（旧版内核）' : '未就绪' }}</dd></div>
                <div v-if="effectiveKernelState?.phase && effectiveKernelState.phase !== 'idle'"><dt>执行阶段</dt><dd>{{ kernelPhaseLabel(effectiveKernelState.phase) }}</dd></div>
                <div><dt>最后检测</dt><dd><TimeBadge :value="effectiveKernelState?.last_detected_at || selectedNode.control_link_health_updated_at || selectedNode.control_link_connected_at" /></dd></div>
              </dl>
              <OutputBlock v-if="effectiveKernelState?.last_error && effectiveKernelState.status !== 'reconciling'" :value="effectiveKernelState.last_error" label="内核错误" tone="danger" :max-length="1200" />
              <UiTabs :model-value="kernelSource" :items="[{ value: 'online', label: '在线版本' }, { value: 'cached', label: '已校验制品' }, { value: 'offline', label: '本地上传' }]" label="内核来源" @update:model-value="changeKernelSource" />
              <KernelReleaseSourceSettings v-if="kernelSource === 'online'" :open="releaseProxyPanelOpen" @saved="loadLatestRelease(true)" />
              <RemoteReadStatus v-if="kernelSource === 'online'" label="可用版本" :phase="releasesResource.phase.value" :error="releaseError" :last-success-at="releasesResource.lastSuccessAt.value" @retry="loadLatestRelease(true)" />
              <PageAlert v-if="kernelSource === 'online' && releaseError" tone="warning" title="面板拉取发布源受阻，节点尚未改动">
                <p>可在上方配置面板专用 HTTP CONNECT / SOCKS5 发布源代理，或切换至「已校验制品」复用本地缓存，或通过「本地上传」离线升级。</p>
                <template #actions>
                  <UiButton variant="secondary" size="sm" type="button" @click="releaseProxyPanelOpen = true">配置发布源代理</UiButton>
                  <UiButton variant="secondary" size="sm" type="button" @click="changeKernelSource('cached')">选用已校验制品</UiButton>
                </template>
              </PageAlert>
              <NodeKernelUpload v-if="kernelSource === 'offline'" :key="selectedNode.id" :node-id="selectedNode.id" :installed-version="effectiveKernelState?.installed_version" :via-control-link="Boolean(selectedNode.maintenance_notify_supported)" :disabled="Boolean(kernelBusy) || !canMaintainKernel" @busy="offlineUploadBusy" @accepted="offlineUploadAccepted" />
              <div v-else-if="kernelSource === 'cached'" class="kernel-cached-list" data-testid="cached-kernel-artifacts">
                <RemoteReadStatus label="已校验制品" :phase="cachedArtifactsResource.phase.value" :error="cachedArtifactsError" :last-success-at="cachedArtifactsResource.lastSuccessAt.value" @retry="cachedArtifactsResource.load()" />
                <div v-if="compatibleCachedArtifacts.length" class="cached-artifact-items">
                  <article v-for="art in compatibleCachedArtifacts" :key="art.binary_sha256" class="cached-artifact-row">
                    <div>
                      <strong>Zero {{ art.version }}</strong>
                      <span class="muted"> · {{ art.os }}/{{ art.arch }} ({{ art.abi }}) · {{ (art.size / 1048576).toFixed(1) }} MB</span>
                      <div class="mono cached-sha">SHA-256: {{ art.binary_sha256.slice(0, 16) }}…</div>
                    </div>
                    <UiButton size="sm" variant="secondary" type="button" :disabled="Boolean(kernelBusy) || !canMaintainKernel" @click="reconcileWithCachedArtifact(art)">
                      使用此制品安装
                    </UiButton>
                  </article>
                </div>
                <EmptyState
                  v-else-if="!cachedArtifactsLoading"
                  icon="download"
                  title="暂无与当前节点平台匹配的已校验制品"
                  description="在线升级成功后会自动缓存已校验制品供同平台节点复用；发布源不可达时，也可以前往「本地上传」通过离线流程升级。"
                >
                  <template #actions>
                    <UiButton variant="secondary" size="sm" type="button" @click="changeKernelSource('offline')">前往本地上传</UiButton>
                  </template>
                </EmptyState>
              </div>
              <div v-else class="kernel-release-picker">
                <label for="node-kernel-release">安装版本</label>
                <UiSelect id="node-kernel-release" v-model="selectedReleaseVersion" :options="releaseOptions" :disabled="releaseLoading || Boolean(kernelBusy)" />
                <small v-if="selectedRelease && (selectedIsDowngrade || !selectedReleaseCompatible)">
                  <template v-if="selectedIsDowngrade">将降级到所选版本</template>
                  <template v-if="!selectedReleaseCompatible">所选版本不兼容当前服务器</template>
                </small>
                <small v-else-if="!selectedRelease">{{ releaseLoading ? '正在查询可安装版本…' : '没有与当前节点平台兼容的已发布版本。' }}</small>
              </div>
              <div class="kernel-actions">
                <UiButton variant="secondary" size="sm" type="button" :disabled="Boolean(kernelBusy) || !canDetectKernel" @click="detectKernel"><UiIcon name="search" />{{ kernelBusy === 'detect' ? '检测中…' : '检测内核' }}</UiButton>
                <UiButton v-if="kernelSource === 'online'" size="sm" type="button" :disabled="Boolean(kernelBusy) || !canMaintainKernel || releaseLoading || !selectedReleaseVersion || !selectedReleaseCompatible || effectiveKernelState?.status === 'unsupported'" @click="reconcileKernel"><UiIcon name="play" />{{ kernelBusy === 'reconcile' ? kernelPhaseLabel(effectiveKernelState?.phase) : reconcileButtonLabel }}</UiButton>
                <UiButton v-if="effectiveKernelState?.phase === 'outcome_unknown'" variant="secondary" size="sm" type="button" :disabled="Boolean(kernelBusy)" @click="reconcileUnknownMaintenance"><UiIcon name="refresh" />核对维护结果</UiButton>
                <UiButton v-if="effectiveKernelState?.status === 'rollback_failed'" variant="danger" size="sm" type="button" :disabled="Boolean(kernelBusy)" @click="acknowledgeManualRepair"><UiIcon name="check" />确认已修复并复检</UiButton>
                <UiButton v-if="canRollbackKernel" variant="secondary" size="sm" type="button" :disabled="Boolean(kernelBusy)" @click="rollbackKernel"><UiIcon name="refresh" />回滚上一版本</UiButton>
                <UiButton variant="ghost" size="sm" type="button" @click="openBootstrap(selectedNode, false)"><UiIcon name="download" />一键安装命令</UiButton>
                <UiButton as-child variant="ghost" size="sm" v-if="effectiveKernelState?.last_error"><RouterLink :to="adminContextLink('/admin/operation-logs', { source: 'node_kernel', node_id: String(selectedNode.id) })"><UiIcon name="terminal" />查看操作与核对记录</RouterLink></UiButton>
                <small v-if="selectedNode.maintenance_notify_supported">已支持反向维护通道（<code>maintenance.notify.v1</code>），检测、升级、本地上传与回滚均免 SSH。</small>
                <small v-else-if="!selectedNode.ssh_verified_at && selectedNode.control_link_online">当前反向控制在线，但内核暂未声明 <code>maintenance.notify.v1</code>；检测与配置下发免 SSH，升级/回滚需使用一键安装命令重装或验证 SSH。</small>
                <small v-else-if="!selectedNode.ssh_verified_at">可使用「一键安装命令」在 VPS 执行免 SSH 接入，或先验证 SSH 自动安装。</small>
                <small v-else-if="!selectedNode.node_credential_prefix">首次安装会自动生成连接凭证。</small>
              </div>
            </div>
          </UiSection>
          <UiSection title="网络优化 · BBR" variant="outlined">
            <template #meta><StatusBadge :tone="bbrTone">{{ bbrStatusLabel }}</StatusBadge></template>
            <div class="kernel-body">
              <RemoteReadStatus label="BBR 状态" :phase="bbrResource.phase.value" :error="bbrResource.error.value" :last-success-at="bbrResource.lastSuccessAt.value" @retry="loadBBR(selectedNodeID)" />
              <p v-if="bbrState">拥塞控制 <code>{{ bbrState.congestion_control || '未知' }}</code> · 队列 <code>{{ bbrState.default_qdisc || '未知' }}</code></p>
              <p v-else-if="bbrLoading">正在通过已验证 SSH 读取 BBR 状态…</p>
              <p v-else-if="!selectedNode.ssh_verified_at && selectedNode.control_link_online">BBR 属于宿主机内核 sysctl 参数，仅在需要在线修改时才依赖 SSH（不影响 Zero 反向控制通道）。</p>
              <p v-else-if="!selectedNode.ssh_verified_at">完成 SSH 验证后可检测和启用 BBR。</p>
              <p v-else>尚未读取 BBR 状态。</p>
              <div class="kernel-actions">
                <UiButton variant="secondary" size="sm" type="button" :loading="bbrLoading" :disabled="bbrBusy || !selectedNode.ssh_verified_at" @click="loadBBR(selectedNode.id)"><UiIcon name="refresh" />检测 BBR</UiButton>
                <UiButton variant="secondary" size="sm" type="button" :loading="bbrBusy" :disabled="bbrLoading || !selectedNode.ssh_verified_at" @click="applyBBR"><UiIcon name="play" />{{ bbrState?.active && bbrState?.persistent ? '重新应用 BBR' : '启用 BBR' }}</UiButton>
              </div>
            </div>
          </UiSection>
          <details class="node-technical-details">
            <summary>运行环境</summary>
            <dl class="node-properties">
              <div><dt>平台</dt><dd>{{ [effectiveKernelState?.platform_os, effectiveKernelState?.architecture].filter(Boolean).join(' · ') || '-' }}</dd></div>
              <div><dt>运行库</dt><dd>{{ effectiveKernelState?.libc || '-' }}</dd></div>
              <div><dt>Linux 版本</dt><dd>{{ bbrState?.kernel_release || '-' }}</dd></div>
              <div><dt>最新发布</dt><dd>{{ latestPublishedRelease?.tag || '-' }}</dd></div>
              <div><dt>建议操作</dt><dd>{{ kernelActionLabel(effectiveKernelState?.recommended_action) }}</dd></div>
            </dl>
            <p>当前不支持失联后自动停服；恢复连接后才能下发并核验停用操作。</p>
          </details>
          <details class="node-technical-details">
            <summary>手动卸载</summary>
            <p>SSH 不可用时，面板无法卸载远端程序。恢复 SSH 后可下载并执行清理脚本。</p>
            <UiButton variant="secondary" size="sm" type="button" @click="downloadCleanupScript">下载清理脚本</UiButton>
            <dl class="node-properties">
              <div><dt>停止运行</dt><dd><code>sudo sh cleanup-zero-node.sh stop --yes</code></dd></div>
              <div><dt>完全卸载</dt><dd><code>sudo sh cleanup-zero-node.sh uninstall --yes</code></dd></div>
            </dl>
            <p>完全卸载会删除内核、配置和本地事件队列。</p>
          </details>
            <div v-if="kernelOperations.length" class="kernel-history">
              <div v-for="operation in kernelOperations.slice(0, 5)" :key="operation.id">
                <StatusBadge :tone="operationStatusTone(operation.status)" :icon="operation.status === 'succeeded' ? 'check' : operation.status === 'running' ? 'refresh' : operation.status === 'deferred' ? 'clock' : 'alert'">{{ operationStatusLabel(operation.status) }}</StatusBadge>
                <div><strong>{{ operationLabel(operation.operation_type) }} · #{{ operation.id }}</strong><p>{{ operationSummary(operation) }}</p></div>
                <TimeBadge :value="operation.created_at" />
              </div>
            </div>
        </div>

        <NodeProxyPools v-else-if="detailSection === 'pools'" :key="selectedNode.id" :node-id="selectedNode.id" />
        <NodeFlowsPanel v-else-if="detailSection === 'flows'" :key="`flows-${selectedNode.id}`" :node-id="selectedNode.id" @policy-updated="detailResource.load()" />
        <NodeRoutePolicyPanel v-else-if="detailSection === 'policy'" :key="`policy-${selectedNode.id}`" :node-id="selectedNode.id" @saved="detailResource.load()" @open-management="detailSection = 'management'" />
        <NodeManagementConnectionPanel v-else-if="detailSection === 'management'" :key="`mgmt-${selectedNode.id}`" :node-id="selectedNode.id" :telemetry="selectedNode.control_link" @saved="detailResource.load()" />
        <section v-else-if="detailSection === 'protocols'" class="panel node-protocols">
          <header class="panel-header"><div><h2>协议服务</h2></div><div class="node-protocols-header-actions"><span class="count-label">{{ formatNumber(nodeProtocolTotal) }}</span><UiButton as-child variant="secondary" size="sm"><RouterLink :to="adminContextLink('/admin/protocols', { node: String(selectedNode.id), create: '1' })"><UiIcon name="plus" />在此节点创建协议</RouterLink></UiButton></div></header>
          <RemoteReadStatus label="协议服务" :phase="protocolsResource.phase.value" :error="protocolsResource.error.value" :last-success-at="protocolsResource.lastSuccessAt.value" @retry="loadNodeProtocols(selectedNodeID)" />
          <DataTable v-if="nodeEndpoints.length" caption="当前节点协议服务与计费倍率" :row-count="nodeProtocolTotal" :min-width="820">
            <thead>
              <tr>
                <th class="table-primary-column">协议服务</th>
                <th>业务启用 / 交付</th>
                <th data-column-priority="2">对外入口</th>
                <th class="numeric-column">计费倍率</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="endpoint in nodeEndpoints" :key="endpoint.id">
                <td class="table-primary-column">
                  <div class="cell-title"><RouterLink :to="adminContextLink('/admin/protocols', { node: String(selectedNode.id), endpoint: String(endpoint.id) })"><strong>{{ endpoint.name }}</strong></RouterLink><span>{{ endpoint.protocol }} · #{{ endpoint.id }}</span></div>
                </td>
                <td><NodeProtocolState :is-active="endpoint.is_active" :publication="endpoint.publication" :latest-deployment="endpoint.latest_deployment" /></td>
                <td data-column-priority="2"><EndpointAddress :address="endpoint.address" :port="endpoint.public_port || endpoint.port" /></td>
                <td class="numeric-column"><span v-if="endpoint.service_kind === 'entry' || endpoint.parent_protocol_id">{{ (endpoint.multiplier_milli ?? 1000) / 1000 }}</span><ProtocolMultiplierCell v-else :endpoint-id="endpoint.id" :name="endpoint.name" :multiplier-milli="endpoint.multiplier_milli ?? 1000" @saved="endpoint.multiplier_milli = $event.multiplier_milli" /></td>
              </tr>
            </tbody>
          </DataTable>
          <div v-else-if="nodeProtocolsLoading" class="panel-body muted">正在加载协议服务…</div>
          <EmptyState v-else-if="protocolsResource.loaded.value && !protocolsResource.error.value" icon="activity" title="这台 VPS 还没有协议服务" description="可直接为此节点创建第一条协议服务。"><template #actions><UiButton as-child size="sm"><RouterLink :to="adminContextLink('/admin/protocols', { node: String(selectedNode.id), create: '1' })"><UiIcon name="plus" />在此节点创建协议</RouterLink></UiButton></template></EmptyState>
          <TablePager v-if="nodeProtocolTotal" :total="nodeProtocolTotal" :offset="nodeProtocolOffset" :limit="nodeProtocolLimit" :loading="nodeProtocolsLoading" @change="changeNodeProtocolPage" />
        </section>

        <section v-else class="credential-workspace" aria-label="连接凭证">
          <div class="credential-row">
            <div class="credential-identity"><h2>Zero 连接</h2><code v-if="selectedNode.node_credential_prefix">{{ selectedNode.node_credential_prefix }}…</code><span v-else>未生成 · 首次安装时自动创建</span></div>
            <StatusBadge v-if="selectedNode.node_credential_revoked_at" tone="warning">已吊销</StatusBadge>
            <div class="credential-actions"><UiButton variant="secondary" size="sm" type="button" :aria-label="`${selectedNode.node_credential_prefix ? '轮换' : '生成'} Zero 连接凭证`" @click="rotateConnector(selectedNode)">{{ selectedNode.node_credential_prefix ? '轮换' : '生成' }}</UiButton><RowActionMenu v-if="selectedNode.node_credential_prefix && !selectedNode.node_credential_revoked_at" label="Zero 连接凭证更多操作" :trigger-key="`node-connector-${selectedNode.id}`"><UiButton variant="danger" size="sm" type="button" @click="revokeConnector(selectedNode)">吊销凭证</UiButton></RowActionMenu></div>
          </div>
          <div class="credential-row">
            <div class="credential-identity"><h2>流量上报</h2><code v-if="selectedNode.traffic_secret_prefix">{{ selectedNode.traffic_secret_prefix }}…</code><span v-else>未生成</span></div>
            <StatusBadge v-if="selectedNode.traffic_secret_revoked_at" tone="warning">已吊销</StatusBadge>
            <div class="credential-actions"><UiButton variant="secondary" size="sm" type="button" :aria-label="`${selectedNode.traffic_secret_prefix ? '轮换' : '生成'}流量上报凭证`" @click="rotateReport(selectedNode)">{{ selectedNode.traffic_secret_prefix ? '轮换' : '生成' }}</UiButton><RowActionMenu v-if="selectedNode.traffic_secret_prefix && !selectedNode.traffic_secret_revoked_at" label="流量上报凭证更多操作" :trigger-key="`node-report-${selectedNode.id}`"><UiButton variant="danger" size="sm" type="button" @click="revokeReport(selectedNode)">吊销凭证</UiButton></RowActionMenu></div>
          </div>
        </section>
        </template>
      </main>
    </DetailDrawer>

    <ModalDialog :open="createOpen" :dirty="createState.dirty.value" title="添加服务器" description="建立主机资产；可选择在 SSH 验证后执行受控的系统初始化。" :busy="saving" @close="createOpen = false">
      <form id="node-create-form" ref="createFormElement" class="form-grid" novalidate @submit.prevent="create">
        <PageAlert v-if="createErrors.formError.value" class="field-full" tone="danger" title="无法添加服务器">{{ createErrors.formError.value }}</PageAlert>
        <FormField v-slot="{ controlAttrs }" label="主机名称" name="create-node-name" :error="createErrors.fields.name" required><UiInput v-model.trim="createForm.name" v-bind="controlAttrs" placeholder="香港 VPS 01" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="区域" name="create-node-region" :error="createErrors.fields.region"><UiInput v-model.trim="createForm.region" v-bind="controlAttrs" placeholder="Hong Kong" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="默认业务地址" name="create-node-address" hint="可选；新建协议时用作对外地址的初始值。" :error="createErrors.fields.address" full><UiInput v-model.trim="createForm.address" v-bind="controlAttrs" placeholder="edge.example.com" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="备注" full><UiTextarea v-model.trim="createForm.remark" v-bind="controlAttrs" rows="3" placeholder="供应商、机房、用途、到期时间等"></UiTextarea></FormField>
        <details class="field-full"><summary>共享代理池（可选）</summary><ProxyPoolSelection v-model="createForm.proxy_pool_ids" /></details>
        <label class="check-field field-full"><UiCheckbox v-model="createForm.enable_bbr" /><span>节点接入后尝试启用 BBR（可选）</span></label>
        <FormField v-slot="{ controlAttrs }" label="接入方式" name="create-node-install-mode" hint="推荐使用一键安装命令（免 SSH，自动安装并建立反向控制通道）。" full>
          <UiSelect
            v-model="createForm.install_mode"
            v-bind="controlAttrs"
            :options="[
              { label: '生成一键安装命令（推荐 · 免 SSH）', value: 'bootstrap' },
              { label: '通过 SSH 自动连接并安装', value: 'ssh' },
            ]"
          />
        </FormField>
        <details class="field-full" open>
          <summary>Zero 反向控制链路初始化模板</summary>
          <div class="form-grid" style="margin-top:8px">
            <label class="check-field field-full"><UiCheckbox v-model="createForm.announce_health_on_connect" /><span>建连立即主动推送健康帧（<code>announce_health_on_connect: true</code>）</span></label>
            <FormField v-slot="{ controlAttrs }" label="建连超时（ms）" name="create-node-cl-timeout" hint="默认 15000，必须 > 0。">
              <UiInput v-model.number="createForm.connect_timeout_ms" v-bind="controlAttrs" type="number" min="1" max="600000" />
            </FormField>
            <FormField v-slot="{ controlAttrs }" label="自动事件订阅" name="create-node-cl-events">
              <UiSelect
                v-model="createForm.auto_subscribe_mode"
                v-bind="controlAttrs"
                :options="[
                  { label: '按需（暂不开启）', value: 'none' },
                  { label: '订阅全部事件（[]）', value: 'all' },
                  { label: '配置变更与流完成（config.changed, flow.completed）', value: 'default_events' },
                ]"
              />
            </FormField>
          </div>
        </details>
        <p class="field-hint field-full">{{ createForm.install_mode === 'bootstrap' ? '保存后立即生成临时一键安装命令，在 VPS 上执行即可自动安装、注册并上线。' : '保存后验证 SSH 并安装 Zero；BBR 可稍后启用。' }}</p>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton><UiButton form="node-create-form" type="submit" :loading="saving">保存 VPS</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="editOpen" :dirty="editState.dirty.value" title="编辑服务器" :return-focus-selector="`[data-row-action-trigger='node-detail-${editForm.id}']`" initial-focus-selector="#edit-node-name" :busy="saving" @close="editOpen = false">
      <PageAlert v-if="assetDraftConflict" tone="warning" title="资产已在其他会话更新">已保留旧草稿，不能直接覆盖服务器的新内容。<template #actions><UiButton variant="secondary" type="button" @click="reloadAssetEditor">重新加载最新资产</UiButton></template></PageAlert>
      <form id="node-edit-form" ref="editFormElement" class="form-grid" novalidate @submit.prevent="saveNode">
        <PageAlert v-if="editErrors.formError.value" class="field-full" tone="danger" title="无法保存 VPS">{{ editErrors.formError.value }}</PageAlert>
        <FormField v-slot="{ controlAttrs }" label="主机名称" name="edit-node-name" :error="editErrors.fields.name" required><UiInput v-model.trim="editForm.name" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="区域" name="edit-node-region" :error="editErrors.fields.region"><UiInput v-model.trim="editForm.region" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="默认业务地址" name="edit-node-address" hint="用于新建协议时预填，不会自动修改已有协议。" :error="editErrors.fields.address" full><UiInput v-model.trim="editForm.address" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="生命周期" name="edit-node-lifecycle" :error="editErrors.fields.lifecycle_status"><UiSelect v-model="editForm.lifecycle_status" v-bind="controlAttrs" :options="lifecycleOptions" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="承载状态" name="edit-node-enabled" :error="editErrors.fields.is_enabled"><div class="check-field"><UiCheckbox v-model="editForm.is_enabled" v-bind="controlAttrs" :disabled="editForm.lifecycle_status !== 'active'" /><span>允许承载对外服务</span></div></FormField>
        <PageAlert v-if="selectedNode?.is_enabled && selectedNode.lifecycle_status === 'active' && (!editForm.is_enabled || editForm.lifecycle_status !== 'active')" class="field-full" tone="warning" title="保存后将停止对外交付" />
        <FormField v-slot="{ controlAttrs }" label="备注" full><UiTextarea v-model.trim="editForm.remark" v-bind="controlAttrs" rows="3"></UiTextarea></FormField>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton><UiButton form="node-edit-form" type="submit" :loading="saving" :disabled="assetDraftConflict">保存</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="batchKernelOpen" title="批量升级 Zero" description="为所选 VPS 固定一个目标版本，并由 ZBoard 后台任务并发执行；关闭或刷新浏览器不会取消已接受的升级。" :busy="bulkBusy === 'reconcile'" @close="batchKernelOpen = false">
    <div class="form-grid">
      <FormField label="目标版本" full>
        <UiSelect v-model="batchReleaseVersion" :options="batchReleaseOptions" :disabled="releaseLoading || bulkBusy === 'reconcile'" />
      </FormField>
      <PageAlert class="field-full" tone="info" title="后台滚动执行">将对 {{ selectedNodeCount }} 台 VPS 创建一个持久化任务，服务端最多并发处理 4 台。单台失败只回滚该节点，其余节点继续。</PageAlert>
      <label class="check-field field-full"><UiCheckbox v-model="batchAllowDowngrade" /><span>允许将高于目标版本的节点显式降级</span></label>
      <p class="field-hint field-full">未勾选时，高于目标版本的节点会单独失败，不会自动降级。目标版本在任务创建时固定为 {{ batchSelectedRelease?.tag || '尚未选择' }}。</p>
    </div>
    <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="bulkBusy === 'reconcile'" @click="requestClose">取消</UiButton><UiButton type="button" :loading="bulkBusy === 'reconcile'" :disabled="!batchReleaseVersion" @click="submitBatchKernelRollout">创建升级任务</UiButton></template>
  </ModalDialog>

    <ModalDialog :open="sshOpen" :dirty="sshState.dirty.value" title="SSH 与系统权限" :return-focus-selector="`[data-row-action-trigger='node-detail-${sshForm.node_id}']`" :description="pendingBBRNodeID === sshForm.node_id ? '保存后会先验证 SSH 与提权能力并继续 Zero 初始化；BBR 仅作为可选优化独立尝试，失败不会阻塞节点接入。' : '登录凭证和系统提权分开管理；只有安装、systemd 与协议配置等系统操作会提权。'" size="lg" :busy="saving" @close="sshOpen = false">
      <form id="ssh-form" ref="sshFormElement" class="form-grid" novalidate @submit.prevent="saveSSH">
        <p class="field-hint field-full">密码、私钥和提权凭据不会暂存，重新登录后需再次输入。已提交的安装、升级和 BBR 操作请在任务记录中查看结果。</p>
        <PageAlert v-if="sshErrors.formError.value" class="field-full" tone="danger" title="无法保存 SSH 配置">{{ sshErrors.formError.value }}</PageAlert>
        <FormField v-if="sshOpen" v-slot="{ controlAttrs }" label="SSH 跳板" name="node-ssh-jump" :error="sshErrors.fields.ssh_jump_node_id" hint="可选。选择已验证 SSH 的直连节点作为前置，清除选择后恢复直连。" full>
          <NodeLookup v-model="sshForm.ssh_jump_node_id" v-bind="controlAttrs" :ssh-jump-for-node-id="sshForm.node_id" placeholder="直连，或搜索跳板节点" preserve-selection-on-cancel />
        </FormField>
        <FormField v-slot="{ controlAttrs }" label="SSH 主机" name="node-ssh-host" :error="sshErrors.fields.ssh_host" required><UiInput v-model.trim="sshForm.ssh_host" v-bind="controlAttrs" placeholder="192.0.2.10" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="端口" name="node-ssh-port" :error="sshErrors.fields.ssh_port" required><PortInput v-model="sshForm.ssh_port" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="用户" name="node-ssh-user" :error="sshErrors.fields.ssh_user" required><UiInput v-model.trim="sshForm.ssh_user" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="认证方式" name="node-ssh-auth-method" :error="sshErrors.fields.ssh_auth_method"><UiSelect v-model="sshForm.ssh_auth_method" v-bind="controlAttrs" :options="sshAuthOptions" /></FormField>
        <FormField v-if="sshForm.ssh_auth_method === 'password'" v-slot="{ controlAttrs }" name="node-ssh-password" :label="requiresSSHCredential ? 'SSH 密码' : '替换密码（可留空）'" :error="sshErrors.fields.ssh_password" :required="requiresSSHCredential" full><UiInput v-model="sshForm.ssh_password" v-bind="controlAttrs" type="password" autocomplete="new-password" /></FormField>
        <template v-else><FormField v-slot="{ controlAttrs }" name="node-ssh-private-key" :label="requiresSSHCredential ? 'SSH 私钥' : '替换私钥（可留空）'" :error="sshErrors.fields.ssh_private_key" :required="requiresSSHCredential" full><UiTextarea v-model="sshForm.ssh_private_key" v-bind="controlAttrs" rows="8" spellcheck="false" placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"></UiTextarea></FormField><FormField v-slot="{ controlAttrs }" label="私钥口令（可选）" name="node-ssh-passphrase" hint="留空表示保留已保存口令；替换私钥时可同时填写新口令。" :error="sshErrors.fields.ssh_private_key_passphrase" full><UiInput v-model="sshForm.ssh_private_key_passphrase" v-bind="controlAttrs" type="password" autocomplete="new-password" /></FormField><label v-if="sshForm.hasCredential" class="check-field field-full"><UiCheckbox v-model="sshForm.clearPassphrase" /><span>清除已保存的私钥口令</span></label></template>
        <FormField v-slot="{ controlAttrs }" label="系统提权" name="node-ssh-privilege-mode" :error="sshErrors.fields.ssh_privilege_mode"><UiSelect v-model="sshForm.ssh_privilege_mode" v-bind="controlAttrs" :options="sshPrivilegeOptions" /></FormField>
        <FormField v-if="sshForm.ssh_privilege_mode !== 'none'" v-slot="{ controlAttrs }" name="node-ssh-privilege-password" :label="sshForm.hasPrivilegePassword ? '替换提权密码（可留空）' : sshForm.ssh_privilege_mode === 'su' ? 'root 密码' : 'sudo 密码（可选）'" :error="sshErrors.fields.ssh_privilege_password" :required="sshForm.ssh_privilege_mode === 'su' && !sshForm.hasPrivilegePassword"><UiInput v-model="sshForm.ssh_privilege_password" v-bind="controlAttrs" type="password" autocomplete="new-password" /></FormField>
        <label v-if="sshForm.ssh_privilege_mode === 'sudo'" class="check-field field-full"><UiCheckbox v-model="sshForm.passwordlessSudo" /><span>该用户已配置免密 sudo（启用后会清除已保存的提权密码）</span></label>
        <p v-if="sshForm.ssh_privilege_mode === 'su'" class="field-hint field-full">适用于可使用 <code>su root -c</code> 的主机；root 密码独立加密保存，不会写入命令、任务输出或审计日志。</p>
        <p class="field-hint field-full">首次验证会自动固定服务器身份；以后发现主机密钥变化时会停止连接。仅在确认 VPS 已重装或更换后，使用“重新信任主机”。</p>
      </form>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton><UiButton form="ssh-form" type="submit" :loading="saving">{{ pendingBBRNodeID === sshForm.node_id ? '保存并初始化 BBR' : '保存连接配置' }}</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="Boolean(secretModal.value)" :title="secretModal.title" description="完整凭证只显示一次，请立即复制并安全保存。" @close="closeSecretModal">
      <div class="secret-card"><UiTextarea :value="secretModal.value" rows="8" readonly></UiTextarea><UiButton variant="secondary" type="button" @click="copySecret"><UiIcon name="copy" />{{ secretModal.copied ? '已复制' : '复制' }}</UiButton></div>
      <template #footer><UiButton type="button" @click="closeSecretModal">完成</UiButton></template>
    </ModalDialog>

    <NodeRuntimeDiagnosticsModal
      :open="diagnosticsOpen"
      :node-id="(diagnosticsTarget || selectedNode)?.id || 0"
      :node-name="(diagnosticsTarget || selectedNode)?.name"
      :ssh-ready="Boolean((diagnosticsTarget || selectedNode)?.ssh_verified_at)"
      :control-ready="Boolean((diagnosticsTarget || selectedNode)?.connector_online || (diagnosticsTarget || selectedNode)?.control_link_online)"
      @close="closeDiagnostics"
    />
    <NodeRetirementDialog :open="retirementOpen" :node-id="retirementTarget?.id || 0" :node-name="retirementTarget?.name || ''" @close="closeRetirement" @completed="retirementCompleted" />
    <NodeBootstrapModal
      :open="bootstrapOpen"
      :node="bootstrapTarget"
      :releases="zeroReleases"
      :default-enable-bbr="bootstrapDefaultBbr"
      :auto-issue="bootstrapAutoIssue"
      @close="bootstrapOpen = false"
      @online="onBootstrapNodeOnline"
    />
    <SshTerminalDialog :open="terminalOpen" :node="terminalNode" @close="terminalOpen = false" />
  </section>
</template>

<script setup lang="ts">
import SystemLoadPanel from '../components/SystemLoadPanel.vue'
import EntityDetailButton from '../components/EntityDetailButton.vue'
import { compareKernelVersions } from '../utils/kernelVersion'
import { expectedNodeABI, isCachedArtifactCompatible } from '../utils/kernelArtifactCompatibility'
import KernelReleaseSourceSettings from '../components/KernelReleaseSourceSettings.vue'
import NodeKernelUpload from '../components/NodeKernelUpload.vue'
import NodeBootstrapModal from '../components/NodeBootstrapModal.vue'
import NodeRetirementDialog from '../components/NodeRetirementDialog.vue'
import type { AdminTask } from '../api/client'
import NodeLookup from '../components/NodeLookup.vue'
import Tooltip from '../components/ui/Tooltip.vue'
import NodeProxyPools from '../components/NodeProxyPools.vue'
import ProxyPoolSelection from '../components/ProxyPoolSelection.vue'
import TableText from '../components/TableText.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { acknowledgeNodeMaintenanceRepair, createNode, createNodeBatchOperation, fetchCachedKernelArtifacts, fetchNodeCleanupScript, detectNodeKernel, fetchAdminTask, fetchNode, fetchNodeKernel, fetchNodeLoad, fetchNodesPage, fetchProtocolEndpointsPage, fetchZeroReleases, reconcileNodeKernel, reconcileNodeMaintenance, rollbackNodeKernel, resetNodeSSHHostKey, resetNodeTraffic, revokeNodeConnectorCredential, revokeNodeReportCredential, rotateNodeConnectorCredential, rotateNodeReportCredential, testNodeSSH, updateNode, updateNodeSSH, type AdminNodeDetail, type AdminNodeListItem, type CachedKernelArtifact, type NodeKernelOperation, type NodeKernelState, type NodeLoadSnapshot, type ZeroReleaseOption } from '../api/client'
import { enableNodeBBR, fetchNodeSystemActions, type NodeBBRState } from '../api/nodeSystemActions'
import DataWorkbench from '../components/DataWorkbench.vue'
import EndpointAddress from '../components/EndpointAddress.vue'
import DataTable from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DetailDrawer from '../components/DetailDrawer.vue'
import ProtocolMultiplierCell from '../components/ProtocolMultiplierCell.vue'
import NodeRuntimeDiagnosticsModal from '../components/NodeRuntimeDiagnosticsModal.vue'
import NodeConnectionStrip from '../components/NodeConnectionStrip.vue'
import NodeVersionCell from '../components/NodeVersionCell.vue'
import NodeFlowsPanel from '../components/NodeFlowsPanel.vue'
import NodeManagementConnectionPanel from '../components/NodeManagementConnectionPanel.vue'
import NodeRoutePolicyPanel from '../components/NodeRoutePolicyPanel.vue'
import {
  diagnosticReasonLabel,
  evidenceSourceLabel,
  faultSegmentLabel,
  runtimeHealthStatusLabel,
  runtimeHealthStatusTone,
  serviceKindLabel,
  computeEffectiveKernelState,
  controlLinkErrorLabel,
  transportLabel,
} from '../utils/nodeRuntimeHealth'
import { DEFAULT_CONTROL_LINK_TIMEOUT_MS, type ControlLinkSubscription } from '../utils/zeroRoutePolicy'
import OutputBlock from '../components/OutputBlock.vue'
import PageAlert from '../components/PageAlert.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PageHeader from '../components/PageHeader.vue'
import RowActions from '../components/RowActions.vue'
import RowActionMenu from '../components/RowActionMenu.vue'
import PortInput from '../components/PortInput.vue'
import SshTerminalDialog from '../components/SshTerminalDialog.vue'
import SortableHeader from '../components/SortableHeader.vue'
import StatusBadge from '../components/StatusBadge.vue'
import StatusOverviewItem from '../components/StatusOverviewItem.vue'
import NodeCounterObservation from '../components/NodeCounterObservation.vue'
import NodeProtocolState from '../components/NodeProtocolState.vue'
import NodeObservationQueue from '../components/NodeObservationQueue.vue'
import TablePager from '../components/TablePager.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiIcon from '../components/UiIcon.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import UiTabs from '../components/UiTabs.vue'
import UiSection from '../components/UiSection.vue'
import { shouldOpenRowDetail } from '../utils/rowClick'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import RemoteReadStatus from '../components/RemoteReadStatus.vue'
import { useRemoteResource } from '../composables/useRemoteResource'
import { useRemoteTable } from '../composables/useRemoteTable'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { nodeAssetBaseline, nodeAssetRecovery } from '../utils/nodeAssetRecovery'
import { useSelectionScope } from '../composables/useSelectionScope'
import { nextSortDirection, resolveSortDirection, resolveSortField, resolveTableDensity } from '../composables/tableState'
import { confirmAction } from '../utils/feedback'
import { formatBytes, formatNumber, formatUnknownValue } from '../utils/format'
import { normalizeOutput, truncateOutput } from '../utils/output'
import { preserveAdminReturnTo, withAdminReturnTo } from '../utils/navigation'
import { trackAdminTask, updateTrackedTask } from '../utils/taskTracker'
import { collectFieldErrors, isBlank, isIntegerInRange, isOneOf } from '../utils/validation'
import { compactZeroVersion } from '../utils/zeroVersion'

const route = useRoute()
const router = useRouter()
const allowedPageSizes = [25, 50, 100]
const initialLimit = Number(route.query.limit)
const limit = ref(allowedPageSizes.includes(initialLimit) ? initialLimit : 50)
const initialPage = Math.max(1, Number(route.query.page) || 1)
const offset = ref((initialPage - 1) * limit.value)
const filters = reactive({
  q: typeof route.query.q === 'string' ? route.query.q : '',
  kernelVersion: typeof route.query.kernel_version === 'string' ? route.query.kernel_version : '',
  lifecycle: typeof route.query.lifecycle === 'string' ? route.query.lifecycle : '',
  connector: typeof route.query.connector === 'string' ? route.query.connector : '',
})
type NodeSortField = 'id' | 'name' | 'region' | 'last_seen_at'
const nodeSortFields = new Set<NodeSortField>(['id', 'name', 'region', 'last_seen_at'])
const sortField = ref(resolveSortField(route.query.sort, nodeSortFields, 'id'))
const sortDirection = ref<'asc' | 'desc'>(resolveSortDirection(route.query.direction, 'desc'))
const density = ref<'compact' | 'comfortable'>(resolveTableDensity(route.query.density))
const lifecycleOptions = [{ label: '正常', value: 'active' }, { label: '维护', value: 'maintenance' }, { label: '禁用', value: 'retired' }]
const lifecycleFilterOptions = [{ label: '管理中的节点', value: '' }, ...lifecycleOptions, { label: '已删除', value: 'archived' }]
const connectorFilterOptions = [{ label: '全部连接状态', value: '' }, { label: 'Connector 在线', value: 'online' }, { label: 'Connector 离线', value: 'offline' }]
const sshAuthOptions = [{ label: '密码', value: 'password' }, { label: '私钥', value: 'private_key' }]
const sshPrivilegeOptions = [{ label: '直接登录 root', value: 'none' }, { label: 'sudo 提权', value: 'sudo' }, { label: 'su 切换 root', value: 'su' }]
const selectedNodeID = ref(0)
const detailResource = useRemoteResource<AdminNodeDetail | null>({
  initial: () => null, fetch: ({ signal }) => fetchNode(selectedNodeID.value, { signal }),
  errorMessage: '节点详情加载失败。', timeoutMs: 10_000,
})
const { data: selectedNode } = detailResource
const detailLoadingID = computed(() => detailResource.loading.value ? selectedNodeID.value : 0)
const selectedNodeIndex = computed(() => nodes.value.findIndex(item => item.id === selectedNodeID.value))
const selectedNodePositionLabel = computed(() => selectedNodeIndex.value >= 0 ? `${selectedNodeIndex.value + 1} / ${nodes.value.length}` : '')
const pageOnlineCount = computed(() => nodes.value.filter(item => item.connector_online).length)
const pageControlOnlineCount = computed(() => nodes.value.filter(item => item.control_link_online).length)
const pageAttentionCount = computed(() => nodes.value.filter(item => !item.connector_online || !item.control_link_online || item.runtime_health?.status === 'error' || item.runtime_health?.status === 'degraded').length)
const pageTotalTrafficBytes = computed(() => nodes.value.reduce((sum, item) => sum + (item.traffic_usage?.used_bytes || 0), 0))
function onNodeRowClick(node: AdminNodeListItem, event: MouseEvent) {
  if (!shouldOpenRowDetail(event)) return
  void selectNode(node)
}
function stepSelectedNode(delta: number) {
  const next = nodes.value[selectedNodeIndex.value + delta]
  if (next) void selectNode(next, detailSection.value)
}
function openNodeDetail(id: number) {
  if (selectedNodeID.value !== id) { detailResource.reset(); selectedNodeID.value = id }
  if (id) return detailResource.load()
}

const loadResource = useRemoteResource<NodeLoadSnapshot | null>({ initial: () => null,
  fetch: ({ signal }) => fetchNodeLoad(selectedNodeID.value, { signal }), errorMessage: '节点负载读取失败。' })
const { data: nodeLoad, loading: nodeLoadLoading, error: nodeLoadError } = loadResource
const observationQueueOpen = ref(false)
const diagnosticsOpen = ref(false)
const diagnosticsTarget = ref<AdminNodeListItem | null>(null)
function openQuickDiagnostics(node: AdminNodeListItem) {
  diagnosticsTarget.value = node
  diagnosticsOpen.value = true
}
function closeDiagnostics() {
  diagnosticsOpen.value = false
  diagnosticsTarget.value = null
}
function nodeSignalAriaLabel(node: AdminNodeListItem) {
  const conn = node.connector_online ? '在线' : node.connector_last_seen_at ? '离线' : '未连接'
  const link = node.control_link_online ? '反向控制在线' : '反向控制未建立'
  const ssh = node.ssh_verified_at ? 'SSH 已验证' : node.ssh_configured ? 'SSH 待验证' : 'SSH 未配置'
  return `连接${conn}，${link}，${ssh}`
}
const detailSection = ref<'overview' | 'kernel' | 'flows' | 'policy' | 'management' | 'pools' | 'protocols' | 'credentials'>('overview')
const nodeDetailTabs = [
  { value: 'overview', label: '概览' },
  { value: 'kernel', label: '内核' },
  { value: 'flows', label: '连接与设备' },
  { value: 'policy', label: '路由策略' },
  { value: 'management', label: '管理连接' },
  { value: 'pools', label: '代理池' },
  { value: 'protocols', label: '协议' },
  { value: 'credentials', label: '凭证' },
]
const saving = ref(false), testingNode = ref(0)
const bulkBusy = ref<'' | 'detect' | 'reconcile' | 'activate' | 'maintenance' | 'disable'>('')
const message = ref('')
const detailMessage = ref('')
const detailError = ref('')
const createOpen = ref(false), editOpen = ref(false), sshOpen = ref(false)
const bootstrapOpen = ref(false), bootstrapTarget = ref<AdminNodeListItem | null>(null), bootstrapDefaultBbr = ref(false), bootstrapAutoIssue = ref(false)
function openBootstrap(node: AdminNodeListItem | null, autoIssue = false, defaultBbr = false) {
  if (!node) return
  bootstrapTarget.value = node
  bootstrapAutoIssue.value = autoIssue
  bootstrapDefaultBbr.value = defaultBbr
  bootstrapOpen.value = true
  void loadLatestRelease()
}
async function onBootstrapNodeOnline(nodeId: number) {
  await refresh()
  if (selectedNode.value?.id === nodeId) await detailResource.load()
}
const batchKernelOpen = ref(false), batchReleaseVersion = ref(''), batchAllowDowngrade = ref(false)
const terminalOpen = ref(false), terminalNode = ref<any>(null)
const kernelState = ref<NodeKernelState | null>(null), kernelOperations = ref<NodeKernelOperation[]>([])
const bbrBusy = ref(false)
const bbrResource = useRemoteResource<NodeBBRState | null>({ initial: () => null,
  fetch: async ({ signal }) => (await fetchNodeSystemActions(selectedNodeID.value, { signal })).bbr,
  errorMessage: 'BBR 状态读取失败。' })
const { data: bbrState, loading: bbrLoading } = bbrResource
const kernelResource = useRemoteResource<Awaited<ReturnType<typeof fetchNodeKernel>> | null>({ initial: () => null,
  fetch: ({ signal }) => fetchNodeKernel(selectedNodeID.value, { signal }), errorMessage: '内核状态加载失败。', timeoutMs: 10_000 })
watch(selectedNodeID, () => {
  kernelResource.reset(); bbrResource.reset(); loadResource.reset(); protocolsResource.reset(); stopKernelPolling(); kernelBusy.value = ''
}, { flush: 'sync' })
const pendingBBRNodeID = ref(0)
const releasesResource = useRemoteResource<ZeroReleaseOption[]>({ initial: () => [],
  fetch: ({ signal }) => fetchZeroReleases({ signal }), errorMessage: 'Zero 已发布版本查询失败。', timeoutMs: 10_000 })
const { data: zeroReleases, loading: releaseLoading, error: releaseError } = releasesResource
const releaseProxyPanelOpen = ref(false)
const cachedArtifactsResource = useRemoteResource<CachedKernelArtifact[]>({ initial: () => [],
  fetch: ({ signal }) => fetchCachedKernelArtifacts({ signal }), errorMessage: '已校验本地制品列表读取失败。', timeoutMs: 10_000 })
const { data: cachedArtifacts, loading: cachedArtifactsLoading, error: cachedArtifactsError } = cachedArtifactsResource
const compatibleCachedArtifacts = computed(() => {
  return cachedArtifacts.value.filter(art => isCachedArtifactCompatible(
    art,
    effectiveKernelState.value?.architecture,
    effectiveKernelState.value?.libc,
  ))
})
const selectedReleaseVersion = ref('')
const latestPublishedRelease = computed(() => zeroReleases.value[0] || null)
const selectedRelease = computed(() => zeroReleases.value.find(item => item.version === selectedReleaseVersion.value) || null)
const nodeRequiresMusl = computed(() => expectedNodeABI(effectiveKernelState.value?.libc) === 'musl')
const releaseCompatible = (release: ZeroReleaseOption) => nodeRequiresMusl.value ? release.musl_available : release.gnu_available
const selectedReleaseCompatible = computed(() => Boolean(selectedRelease.value && releaseCompatible(selectedRelease.value)))
const releaseOptions = computed(() => zeroReleases.value.map(item => ({
  label: `${item.tag}${item.prerelease ? '（预发布）' : ''}${!releaseCompatible(item) ? '（不兼容）' : ''}`,
  value: item.version,
  disabled: !releaseCompatible(item),
})))
const batchReleaseOptions = computed(() => zeroReleases.value.map(item => ({
  label: `${item.tag}${item.prerelease ? '（预发布）' : ''}${!releaseCompatible(item) ? '（不兼容）' : ''}`,
  value: item.version,
  disabled: !item.gnu_available && !item.musl_available,
})))
const batchSelectedRelease = computed(() => zeroReleases.value.find(item => item.version === batchReleaseVersion.value) || null)
const selectedIsDowngrade = computed(() => Boolean(
  selectedReleaseVersion.value
  && effectiveKernelState.value?.installed_version
  && compareKernelVersions(effectiveKernelState.value.installed_version, selectedReleaseVersion.value) > 0,
))
const bbrTone = computed<'success' | 'warning' | 'neutral'>(() => bbrState.value?.active && bbrState.value?.persistent ? 'success' : bbrState.value?.available ? 'warning' : 'neutral')
const bbrStatusLabel = computed(() => {
  if (bbrLoading.value) return '检测中'
  if (!bbrState.value) return '未检测'
  if (bbrState.value.active && bbrState.value.persistent && bbrState.value.default_qdisc === 'fq') return '已启用'
  if (bbrState.value.active) return '已生效，未完整持久化'
  return bbrState.value.available ? '可启用' : '当前未提供'
})
const kernelSource = ref('online')
const kernelBusy = ref<'' | 'detect' | 'reconcile' | 'upload'>('')
const nodeProtocolLimit = ref(allowedPageSizes.includes(Number(route.query.protocol_limit)) ? Number(route.query.protocol_limit) : 25)
const nodeProtocolOffset = ref((Math.max(1, Number(route.query.protocol_page) || 1) - 1) * nodeProtocolLimit.value)
const protocolsResource = useRemoteTable<any>({ offset: nodeProtocolOffset, limit: nodeProtocolLimit,
  fetchPage: ({ signal }) => fetchProtocolEndpointsPage({ nodeId: selectedNodeID.value, offset: nodeProtocolOffset.value, limit: nodeProtocolLimit.value }, { signal }),
  errorMessage: '节点协议服务加载失败。', onOffsetCorrected: () => syncURL(true),
})
const { items: nodeEndpoints, total: nodeProtocolTotal, loading: nodeProtocolsLoading } = protocolsResource
let kernelPollTimer: number | undefined
let kernelPollScope = { nodeID: 0, taskID: 0 }
const operationResource = useRemoteResource<{ task: AdminTask; result: Awaited<ReturnType<typeof fetchNodeKernel>> } | null>({
  initial: () => null, timeoutMs: 10_000, errorMessage: '任务进度读取失败，可在后台任务中查看。',
  fetch: async ({ signal }) => {
    const { nodeID, taskID } = kernelPollScope
    const [task, result] = await Promise.all([fetchAdminTask(taskID, true, { signal }), fetchNodeKernel(nodeID, { signal })])
    return { task, result }
  },
})
const createForm = reactive({ name: '', region: '', address: '', remark: '', enable_bbr: false, install_mode: 'bootstrap' as 'bootstrap' | 'ssh', proxy_pool_ids: [] as number[], announce_health_on_connect: true, connect_timeout_ms: DEFAULT_CONTROL_LINK_TIMEOUT_MS, auto_subscribe_mode: 'none' as 'none' | 'all' | 'default_events' })
const editForm = reactive({ id: 0, name: '', region: '', address: '', remark: '', lifecycle_status: 'active', is_enabled: true })
const sshForm = reactive({ node_id: 0, ssh_jump_node_id: 0, ssh_host: '', ssh_port: 22, ssh_user: 'root', ssh_auth_method: 'password' as 'password' | 'private_key', original_auth_method: 'password' as 'password' | 'private_key', ssh_password: '', ssh_private_key: '', ssh_private_key_passphrase: '', clearPassphrase: false, hasCredential: false, ssh_privilege_mode: 'none' as 'none' | 'sudo' | 'su', ssh_privilege_password: '', hasPrivilegePassword: false, passwordlessSudo: false })
const requiresSSHCredential = computed(() => !sshForm.hasCredential || sshForm.ssh_auth_method !== sshForm.original_auth_method)
const createFormElement = ref<HTMLElement | null>(null)
const editFormElement = ref<HTMLElement | null>(null)
const sshFormElement = ref<HTMLElement | null>(null)
const createErrors = useFormErrors()
const editErrors = useFormErrors()
const sshErrors = useFormErrors()
const nodeCreateFieldMap: Record<string, string> = { name: 'name', region: 'region', address: 'address' }
const nodeEditFieldMap: Record<string, string> = { name: 'name', region: 'region', address: 'address', lifecycle_status: 'lifecycle_status', is_enabled: 'is_enabled' }
const sshFieldMap: Record<string, string> = {
  ssh_jump_node_id: 'ssh_jump_node_id', ssh_host: 'ssh_host', ssh_port: 'ssh_port', ssh_user: 'ssh_user', ssh_auth_method: 'ssh_auth_method',
  ssh_password: 'ssh_password', ssh_private_key: 'ssh_private_key', ssh_private_key_passphrase: 'ssh_private_key_passphrase',
  ssh_privilege_mode: 'ssh_privilege_mode', ssh_privilege_password: 'ssh_privilege_password',
}
const createState = useDirtyForm(() => createForm)
const editState = useDirtyForm(() => editForm)
const originalAssetBaseline = ref('')
const assetDraftConflict = ref(false)
let assetEditorGeneration = 0
const sshState = useDirtyForm(() => sshForm)
useUnsavedChangesGuard(
  () => (createOpen.value && createState.dirty.value)
    || (editOpen.value && editState.dirty.value)
    || (sshOpen.value && sshState.dirty.value),
  async () => {
    if (createOpen.value && !await createState.confirmDiscard({
      title: '放弃 VPS 登记草稿？',
      message: '离开节点资产后，尚未登记的主机信息将丢失。',
      confirmText: '离开页面',
    })) return false
    if (editOpen.value && !await editState.confirmDiscard({
      title: '放弃 VPS 修改？',
      message: '离开节点资产后，尚未保存的资产修改将丢失。',
      confirmText: '离开页面',
    })) return false
    if (sshOpen.value && !await sshState.confirmDiscard({
      title: '放弃 SSH 配置修改？',
      message: '离开节点资产后，尚未保存的 SSH 连接配置将丢失。',
      confirmText: '离开页面',
    })) return false
    return true
  },
)

for (const [source, field] of [
  [() => createForm.name, 'name'], [() => createForm.region, 'region'], [() => createForm.address, 'address'],
] as Array<[() => unknown, string]>) watch(source, () => createErrors.clear(field))
for (const [source, field] of [
  [() => editForm.name, 'name'], [() => editForm.region, 'region'], [() => editForm.address, 'address'],
  [() => editForm.lifecycle_status, 'lifecycle_status'], [() => editForm.is_enabled, 'is_enabled'],
] as Array<[() => unknown, string]>) watch(source, () => editErrors.clear(field))
for (const [source, field] of [
  [() => sshForm.ssh_jump_node_id, 'ssh_jump_node_id'], [() => sshForm.ssh_host, 'ssh_host'], [() => sshForm.ssh_port, 'ssh_port'], [() => sshForm.ssh_user, 'ssh_user'],
  [() => sshForm.ssh_password, 'ssh_password'], [() => sshForm.ssh_private_key, 'ssh_private_key'],
  [() => sshForm.ssh_private_key_passphrase, 'ssh_private_key_passphrase'],
  [() => sshForm.ssh_privilege_mode, 'ssh_privilege_mode'], [() => sshForm.ssh_privilege_password, 'ssh_privilege_password'],
] as Array<[() => unknown, string]>) watch(source, () => sshErrors.clear(field))
watch(() => sshForm.ssh_auth_method, () => { sshErrors.clear('ssh_auth_method'); sshErrors.clear('ssh_password'); sshErrors.clear('ssh_private_key') })
const secretModal = reactive({ title: '', value: '', copied: false, nodeID: 0 })
const { items: nodes, total, loading, initialLoading, refreshing, error, load: refresh } = useRemoteTable<AdminNodeListItem>({
  offset,
  limit,
  fetchPage: ({ signal }) => fetchNodesPage({
    offset: offset.value,
    limit: limit.value,
    q: filters.q || undefined,
    kernelVersion: filters.kernelVersion || undefined,
    lifecycleStatus: filters.lifecycle === 'retired' ? undefined : filters.lifecycle || undefined,
 enabled: filters.lifecycle === 'retired' ? false : undefined,
    connectorOnline: filters.connector ? filters.connector === 'online' : undefined,
    sort: sortField.value,
    direction: sortDirection.value,
  }, { signal }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '节点加载失败。',
  onOffsetCorrected: () => syncURL(true),
  onPageLoaded: (page) => {
    if (!selectedNode.value) return
    const summary = page.items.find(item => item.id === selectedNode.value?.id)
    if (summary) selectedNode.value = { ...selectedNode.value, ...summary }
  },
})
const {
  selectedIDs: selectedNodeIDs,
  allMatching: selectionAllMatching,
  selectedCount: selectedNodeCount,
  allPageSelected: allPageNodesSelected,
  pageSelectionIndeterminate: pageNodeSelectionIndeterminate,
  canSelectAllMatching,
  isSelected: isNodeSelected,
  toggle: toggleNodeSelection,
  togglePage: toggleCurrentNodePage,
  selectAllMatching,
  clear: clearSelection,
} = useSelectionScope({ items: nodes, total, key: node => node.id })

const effectiveKernelState = computed<NodeKernelState | null>(() => {
  const base = kernelState.value || selectedNode.value?.kernel_state || null
  return computeEffectiveKernelState(selectedNode.value, base)
})
const canDetectKernel = computed(() => Boolean(selectedNode.value?.control_link_online || selectedNode.value?.ssh_verified_at))
const canMaintainKernel = computed(() => Boolean(selectedNode.value?.maintenance_notify_supported || selectedNode.value?.ssh_verified_at))
const canRollbackKernel = computed(() => Boolean(canMaintainKernel.value && (effectiveKernelState.value?.installed_version || kernelOperations.value.some(op => op.status === 'succeeded' && ['install', 'upgrade', 'downgrade', 'repair'].includes(op.operation_type)))))
const kernelTone = computed<'success' | 'warning' | 'danger' | 'neutral'>(() => {
  const status = effectiveKernelState.value?.status || 'unknown'
  if (status === 'healthy') return 'success'
  if (status === 'unknown') return 'neutral'
  if (status === 'not_installed' || status === 'unsupported' || status === 'publishing' || status === 'reconciling') return 'warning'
  return 'danger'
})
const kernelStatusLabel = computed(() => {
  const state = effectiveKernelState.value
  if (state?.status === 'unknown' && state?.phase === 'outcome_unknown') return '维护结果待核对'
  if (state?.status === 'unknown' && (selectedNode.value?.control_link_online || selectedNode.value?.runtime_health)) return '待核对'
  return ({
    unknown: '未检测',
    not_installed: '未安装',
    healthy: '健康',
    degraded: '运行异常',
    failed: '操作失败',
    rollback_failed: '回滚未确认',
    unsupported: '制品不兼容',
    publishing: '配置发布中',
    apply_failed: '配置应用失败',
    reconciling: '配置结果待核对',
  } as Record<string, string>)[state?.status || 'unknown'] || formatUnknownValue('状态', state?.status)
})
const kernelDescription = computed(() => {
  const state = effectiveKernelState.value
  const version = state?.installed_version || selectedNode.value?.control_link_version || selectedNode.value?.version
  if (version) return `Zero ${version} · ${serviceLabel(state?.service_status || (selectedNode.value?.control_link_online ? 'active' : undefined))}`
  if (selectedNode.value?.control_link_online) return 'Zero 反向控制在线 · 运行中'
  return kernelStatusLabel.value
})
const reconcileButtonLabel = computed(() => effectiveKernelState.value?.status === 'unsupported' ? '当前制品不兼容' : effectiveKernelState.value?.status === 'not_installed' ? '自动安装' : effectiveKernelState.value?.recommended_action === 'configure' ? '应用配置' : '应用所选版本')
function lifecycleLabel(value?: string) { return ({ active: '正常', maintenance: '维护', retired: '已禁用', deleting: '删除中', archived: '已删除' } as Record<string, string>)[value || ''] || formatUnknownValue('状态', value) }
function lifecycleTone(node: any): 'success' | 'warning' | 'neutral' { return node.lifecycle_status === 'maintenance' ? 'warning' : node.lifecycle_status === 'retired' ? 'neutral' : node.is_enabled ? 'success' : 'neutral' }
function kernelListLabel(value?: string) { return ({ unknown: '未检测', not_installed: '未安装', healthy: '健康', degraded: '异常', failed: '失败', rollback_failed: '回滚未确认', unsupported: '不兼容', publishing: '发布中', apply_failed: '应用失败', reconciling: '待核对' } as Record<string, string>)[value || 'unknown'] || formatUnknownValue('状态', value) }
function kernelListTone(value?: string): 'success' | 'warning' | 'danger' | 'neutral' { if (value === 'healthy') return 'success'; if (!value || value === 'unknown') return 'neutral'; if (value === 'not_installed' || value === 'unsupported' || value === 'publishing' || value === 'reconciling') return 'warning'; return 'danger' }
function controlLinkSummary(node: AdminNodeDetail) {
  const parts: string[] = ['Zero 已主动建立长连接，日常发布与诊断免 SSH']
  if (node.control_link_health_announced) parts.push('已主动推送健康帧')
  if (node.control_link_version) parts.push(`版本 ${node.control_link_version}`)
  return parts.join(' · ')
}
function formatControlLinkSubscription(sub?: ControlLinkSubscription | null) {
  if (!sub || !sub.enabled) return '未订阅'
  if (!sub.events || sub.events.length === 0) return '全部事件 ([])'
  return sub.events.join(', ')
}
function sshDescription(node: any) { if (!node.ssh_host) return '尚未配置'; const auth = node.ssh_auth_method === 'private_key' ? '私钥' : '密码'; const privilege = ({ none: 'root 登录', sudo: 'sudo 提权', su: 'su 提权' } as Record<string,string>)[node.ssh_privilege_mode || 'none']; const host = node.ssh_host_key_fingerprint ? '主机身份已固定' : '等待首次连接'; return `${auth}认证 · ${privilege} · ${host}${node.ssh_jump_node_id ? ' · 经跳板' : ''}` }
function serviceLabel(value?: string) { return ({ active: '运行中', inactive: '已停止', failed: '启动失败', not_found: '未安装', unknown: '未检测' } as Record<string, string>)[value || 'unknown'] || formatUnknownValue('状态', value) }
function controlLabel(value?: string) { return value === 'healthy' ? '健康' : value === 'unavailable' ? '不可用' : !value || value === 'unknown' ? '未检测' : formatUnknownValue('状态', value) }
function serviceTone(value?: string): 'success' | 'warning' | 'danger' | 'neutral' { return value === 'active' ? 'success' : value === 'inactive' || value === 'not_found' ? 'warning' : value === 'failed' ? 'danger' : 'neutral' }
function controlTone(value?: string): 'success' | 'danger' | 'neutral' { return value === 'healthy' ? 'success' : value === 'unavailable' ? 'danger' : 'neutral' }
function operationStatusLabel(value: string) { return ({ running: '执行中', succeeded: '已完成', failed: '执行失败', unknown: '结果待核对', deferred: '保持现状（待适配）', reconciling: '结果待核对', superseded: '已由后续配置接替' } as Record<string, string>)[value] || formatUnknownValue('状态', value) }
function operationStatusTone(value: string): 'info' | 'success' | 'danger' | 'warning' { return value === 'running' ? 'info' : value === 'succeeded' ? 'success' : value === 'unknown' || value === 'deferred' || value === 'reconciling' || value === 'superseded' ? 'warning' : 'danger' }
function kernelActionLabel(value?: string) { return ({ detect: '先检测', install: '安装', upgrade: '升级', repair: '修复', reconcile: '核对维护结果', configure: '同步配置', reconcile_configuration: '核对配置结果', check_release: '检查新版本', manual_review: '人工确认', none: '无需操作' } as Record<string, string>)[value || 'detect'] || formatUnknownValue('动作', value) }
function operationLabel(value?: string) { return ({ detect: '环境检测', reconcile: '状态对齐', install: '安装', upgrade: '升级', downgrade: '降级', repair: '修复', configure: '配置同步', rollback: '版本回滚', none: '状态确认' } as Record<string, string>)[value || 'reconcile'] || formatUnknownValue('操作', value) }
function operationSummary(operation: NodeKernelOperation) { return truncateOutput(normalizeOutput(operation.result_summary || operation.error || kernelPhaseLabel(operation.phase)), 220) }
async function runBatch(action: 'detect' | 'activate' | 'maintenance' | 'disable') {
  const labels = { detect: '检测节点状态', activate: '恢复启用节点', maintenance: '将节点设为维护', disable: '禁用节点' }
  const count = selectedNodeCount.value
  const accepted = await confirmAction({ title: labels[action], message: `将对 ${count} 个节点创建后台任务。请求被接受后可以离开页面，最终成功、失败和部分失败会持续显示。`, confirmText: action === 'disable' ? '确认禁用' : '创建任务', tone: action === 'disable' ? 'danger' : 'primary' })
  if (!accepted) return
  bulkBusy.value = action; error.value = ''; message.value = ''
  try {
    const task = await createNodeBatchOperation({ action, ...(selectionAllMatching.value ? { all_matching: true, filters: { q: filters.q || undefined, lifecycle_status: filters.lifecycle === 'retired' ? undefined : filters.lifecycle || undefined, enabled: filters.lifecycle === 'retired' ? false : undefined, connector_online: filters.connector ? filters.connector === 'online' : undefined } } : { node_ids: selectedNodeIDs.value }) })
    trackAdminTask(task); clearSelection(); message.value = `后台任务 #${task.id} 已接受；最终结果会显示在任务托盘。`
  } catch (e: any) { error.value = e?.response?.data?.message || '批量节点任务创建失败。' }
  finally { bulkBusy.value = '' }
}
async function openBatchKernelRollout() {
  bulkBusy.value = 'reconcile'; error.value = ''; message.value = ''
  await loadLatestRelease()
  bulkBusy.value = ''
  batchReleaseVersion.value = zeroReleases.value[0]?.version || ''
  batchAllowDowngrade.value = false
  if (!batchReleaseVersion.value) { error.value = '没有可用于批量升级的 Zero 发布版本。'; return }
  batchKernelOpen.value = true
}
async function submitBatchKernelRollout() {
  if (!batchReleaseVersion.value) return
  bulkBusy.value = 'reconcile'; error.value = ''; message.value = ''
  try {
    const task = await createNodeBatchOperation({
      action: 'reconcile',
      version: batchReleaseVersion.value,
      allow_downgrade: batchAllowDowngrade.value,
      ...(selectionAllMatching.value ? { all_matching: true, filters: { q: filters.q || undefined, lifecycle_status: filters.lifecycle === 'retired' ? undefined : filters.lifecycle || undefined, enabled: filters.lifecycle === 'retired' ? false : undefined, connector_online: filters.connector ? filters.connector === 'online' : undefined } } : { node_ids: selectedNodeIDs.value }),
    })
    trackAdminTask(task)
    batchKernelOpen.value = false
    clearSelection()
    message.value = `Zero 批量升级任务 #${task.id} 已接受；目标 ${batchSelectedRelease.value?.tag || batchReleaseVersion.value}，浏览器可安全离开。`
  } catch (e: any) { error.value = e?.response?.data?.message || 'Zero 批量升级任务创建失败。' }
  finally { bulkBusy.value = '' }
}
function kernelPhaseLabel(value?: string) { return ({ queued: '排队中…', detecting: '检测中…', resolving_release: '匹配制品…', preparing_connector_credential: '准备连接凭证…', downloading: '校验制品…', staging: '暂存并切换…', notifying_maintenance: '通知节点维护…', maintenance_accepted: '节点已接收任务…', maintenance_running: '节点执行升级中…', awaiting_verification: '等待新连接健康验收…', outcome_unknown: '结果待核对（沿用原操作号）', verifying: '健康验收中…', waiting_connector_event: '等待 Connector 事件…', waiting_heartbeat: '等待兼容心跳…', completed: '已完成', rolled_back: '已自动回滚', rollback_failed: '回滚未确认（需人工修复）', awaiting_configuration: '配置结果待核对，暂停重复下发', configuration_deferred: '新设置待适配，保持当前配置' } as Record<string, string>)[value || 'queued'] || '处理中…' }

async function loadKernel(nodeID?: number) {
  if (!nodeID || selectedNodeID.value !== nodeID || detailSection.value !== 'kernel') return
  if (await kernelResource.load()) {
    kernelState.value = kernelResource.data.value?.state || null
    kernelOperations.value = kernelResource.data.value?.operations || []
  } else if (['unauthorized', 'forbidden'].includes(kernelResource.errorKind.value)) {
    kernelState.value = null; kernelOperations.value = []
  }
}
async function loadBBR(nodeID?: number) {
  if (!nodeID || selectedNodeID.value !== nodeID || !selectedNode.value?.ssh_verified_at) return
  await bbrResource.load()
}
async function applyBBR() {
  if (!selectedNode.value?.ssh_verified_at) return
  const nodeID = selectedNode.value.id
  const accepted = await confirmAction({
    title: bbrState.value?.active && bbrState.value?.persistent ? '重新应用 BBR？' : '启用 BBR？',
    message: '将通过已验证的 SSH 与系统提权修改 TCP 拥塞控制和默认 qdisc，只维护 zboard 自己的 sysctl 配置；失败时恢复原值。',
    confirmText: bbrState.value?.active && bbrState.value?.persistent ? '重新应用' : '启用 BBR',
    tone: 'primary',
  })
  if (!accepted) return
  bbrBusy.value = true; detailError.value = ''; detailMessage.value = ''
  try {
    const snapshot = await enableNodeBBR(nodeID)
    bbrState.value = snapshot.bbr
    detailMessage.value = 'BBR 已启用并通过运行时与持久化配置复核。'
  } catch (e: any) {
    detailError.value = e?.response?.data?.message || 'BBR 自动化操作失败。'
    await loadBBR(nodeID)
  } finally { bbrBusy.value = false }
}
let releasesRead: Promise<boolean> | undefined
async function loadLatestRelease(force = false) {
  if (zeroReleases.value.length && !force) return
  // The drawer and batch chooser share one version read and await its result.
  releasesRead ||= releasesResource.load().finally(() => { releasesRead = undefined })
  await releasesRead
}
async function loadNodeProtocols(nodeID?: number) {
  if (!nodeID || selectedNodeID.value !== nodeID || detailSection.value !== 'protocols') return
  await protocolsResource.load()
}
async function loadNodeLoad(nodeID?: number) {
  if (!nodeID || selectedNodeID.value !== nodeID || nodeLoadLoading.value) return
  await loadResource.load()
}
function formatLoadRatio(snapshot: NodeLoadSnapshot) { return snapshot.cpu_core_count > 0 ? `${(snapshot.load_average_1 / snapshot.cpu_core_count * 100).toFixed(0)}%` : '—' }
function formatUptime(seconds: number) { const days = Math.floor(seconds / 86400); const hours = Math.floor(seconds % 86400 / 3600); const minutes = Math.floor(seconds % 3600 / 60); return days ? `${days} 天 ${hours} 小时` : hours ? `${hours} 小时 ${minutes} 分钟` : `${minutes} 分钟` }
async function detectKernel() { if (!selectedNode.value) return; kernelBusy.value = 'detect'; detailError.value = ''; detailMessage.value = ''; try { const result = await detectNodeKernel(selectedNode.value.id); kernelState.value = result.state; detailMessage.value = 'Zero 内核检测完成，页面显示的是服务器真实状态。'; await loadKernel(selectedNode.value.id) } catch (e: any) { detailError.value = e?.response?.data?.message || 'Zero 内核检测失败。'; await loadKernel(selectedNode.value.id) } finally { kernelBusy.value = '' } }
function stopKernelPolling() {
  if (kernelPollTimer !== undefined) { window.clearInterval(kernelPollTimer); kernelPollTimer = undefined }
  operationResource.reset()
}
function startKernelPolling(nodeID: number, taskID: number) {
  stopKernelPolling()
  kernelPollScope = { nodeID, taskID }
  kernelPollTimer = window.setInterval(async () => {
    if (operationResource.loading.value || document.hidden || !operationResource.canAutoRefresh.value) return
    if (!await operationResource.load()) return
    const snapshot = operationResource.data.value
    if (!snapshot || selectedNodeID.value !== nodeID) return
    const { task, result } = snapshot
    updateTrackedTask(task)
    kernelState.value = result.state
    kernelOperations.value = result.operations || []
    if (task.status >= 2) {
      stopKernelPolling(); kernelBusy.value = ''
      if (task.status === 2) detailMessage.value = `Zero 后台任务 #${taskID} 已完成并通过节点验收。`
      else detailError.value = task.errors || `Zero 后台任务 #${taskID} 执行失败，请查看任务详情。`
      void refresh()
    }
  }, 1500)
}
function changeKernelSource(value: string) {
  if (kernelBusy.value) return
  kernelSource.value = value
  if (value === 'online') void loadLatestRelease()
  if (value === 'cached') void cachedArtifactsResource.load()
}
async function reconcileWithCachedArtifact(art: CachedKernelArtifact) {
  if (!selectedNode.value || kernelBusy.value) return
  const nodeID = selectedNode.value.id
  const installed = effectiveKernelState.value?.installed_version || ''
  const downgrade = Boolean(installed && compareKernelVersions(installed, art.version) > 0)
  const accepted = await confirmAction({
    title: downgrade ? '确认使用已校验制品降级' : '使用已校验本地制品安装',
    message: `将直接分发面板本地已校验的 Zero ${art.version}（${art.os}/${art.arch} · SHA-256 ${art.binary_sha256.slice(0, 12)}…），无需再次访问外网发布源；安装前复核摘要，失败自动回滚。`,
    confirmText: downgrade ? '确认降级' : '立即安装',
    tone: downgrade ? 'danger' : 'primary',
  })
  if (!accepted) return
  kernelBusy.value = 'reconcile'; detailError.value = ''; detailMessage.value = ''
  try {
    const task = await reconcileNodeKernel(nodeID, {
      version: art.version,
      allow_downgrade: downgrade,
      cached_artifact_sha256: art.binary_sha256,
    })
    trackAdminTask(task)
    detailMessage.value = `已选用本地已校验制品 Zero ${art.version}，后台任务 #${task.id} 已接受。`
    startKernelPolling(nodeID, task.id)
  } catch (e: any) {
    kernelBusy.value = ''
    detailError.value = e?.response?.data?.message || '提交已校验制品安装任务失败。'
  }
}
function offlineUploadBusy(value: boolean) {
  if (value) kernelBusy.value = 'upload'
  else if (kernelBusy.value === 'upload') kernelBusy.value = ''
}
function offlineUploadAccepted(task: AdminTask, nodeId: number, target: string) {
  trackAdminTask(task)
  if (selectedNode.value?.id !== nodeId) return
  kernelBusy.value = 'reconcile'
  detailError.value = ''
  detailMessage.value = `本地内核 ${target} 已上传，安装任务 #${task.id} 已接受。`
  startKernelPolling(nodeId, task.id)
}
async function rollbackKernel() {
  if (!selectedNode.value) return
  const nodeID = selectedNode.value.id
  const viaControl = Boolean(selectedNode.value.maintenance_notify_supported)
  const accepted = await confirmAction({
    title: '回滚 Zero 内核到上一版本',
    message: viaControl
      ? '将通过反向控制通道（免 SSH）通知节点恢复上一次安装/升级前的 Zero 二进制与配置，并重新验收健康状态。'
      : '将通过已验证的 SSH 恢复上一次安装/升级前的 Zero 二进制与配置，并重启服务。',
    confirmText: '确认回滚',
    tone: 'danger',
  })
  if (!accepted) return
  kernelBusy.value = 'reconcile'; detailError.value = ''; detailMessage.value = ''
  try {
    const task = await rollbackNodeKernel(nodeID)
    trackAdminTask(task)
    detailMessage.value = `内核回滚任务 #${task.id} 已提交，正在等待节点恢复并重新验收。`
    startKernelPolling(nodeID, task.id)
  } catch (e: any) {
    kernelBusy.value = ''
    detailError.value = e?.response?.data?.message || 'Zero 内核回滚任务提交失败。'
  }
}
async function reconcileUnknownMaintenance() {
  if (!selectedNode.value || kernelBusy.value) return
  const nodeID = selectedNode.value.id
  kernelBusy.value = 'detect'; detailError.value = ''; detailMessage.value = ''
  try {
    const res = await reconcileNodeMaintenance(nodeID, { renotify: false })
    detailMessage.value = res.message || `已使用原操作号 #${res.operation_id || '-'} 完成一次状态核对（当前结果：${res.outcome || 'unknown'}）。`
    await loadKernel(nodeID)
  } catch (e: any) {
    detailError.value = e?.response?.data?.message || '核对维护结果失败。'
  } finally {
    kernelBusy.value = ''
  }
}
async function acknowledgeManualRepair() {
  if (!selectedNode.value || kernelBusy.value) return
  const nodeID = selectedNode.value.id
  const accepted = await confirmAction({
    title: '确认已人工修复并重新校验',
    message: '请确认已在宿主机完成修复并运行 sudo zboard-zero-manage repair-confirm（或 rollback）。面板将核验 Zero 实时健康状态并确认本机已解除 rollback_failed 锁定，仅两项均通过后才会恢复正常维护。',
    confirmText: '校验并解除锁定',
    tone: 'danger',
  })
  if (!accepted) return
  kernelBusy.value = 'detect'; detailError.value = ''; detailMessage.value = ''
  try {
    const res = await acknowledgeNodeMaintenanceRepair(nodeID)
    detailMessage.value = `已验证 Zero ${res.verified_version} 恢复健康，rollback_failed 锁定已解除。`
    await loadKernel(nodeID)
    await detailResource.load()
  } catch (e: any) {
    detailError.value = e?.response?.data?.message || '尚未验证节点恢复健康，未解除锁定。'
  } finally {
    kernelBusy.value = ''
  }
}
async function reconcileKernel() {
  if (!selectedNode.value || !selectedRelease.value) return
  const nodeID = selectedNode.value.id
  const target = selectedRelease.value.tag
  const downgrade = selectedIsDowngrade.value
  const credentialMessage = selectedNode.value.node_credential_prefix
    ? `将复用现有 Zero 连接凭证 ${selectedNode.value.node_credential_prefix}…，自动化不会轮换。`
    : '当前尚无 Zero 连接凭证；本次任务会在 Zero 启动前自动生成并激活，若安装或验收失败会自动回滚该凭证。'
  const accepted = await confirmAction({
    title: downgrade ? '确认降级 Zero 内核' : '对齐 Zero 内核',
    message: `将把这台 VPS 的 Zero ${downgrade ? '显式降级' : '对齐'}到 ${target} 及当前启用协议配置。${credentialMessage} 提交后由 ZBoard 后台执行，关闭或刷新浏览器不会取消任务；单机验收失败仍自动回滚。`,
    confirmText: downgrade ? '确认降级' : '创建后台任务',
    tone: downgrade ? 'danger' : 'primary',
  })
  if (!accepted) return
  kernelBusy.value = 'reconcile'; detailError.value = ''; detailMessage.value = ''
  try {
    const task = await reconcileNodeKernel(nodeID, { version: selectedRelease.value.version, allow_downgrade: downgrade })
    trackAdminTask(task)
    detailMessage.value = `Zero 后台任务 #${task.id} 已接受，目标 ${target}；可以安全离开或刷新页面。`
    startKernelPolling(nodeID, task.id)
  } catch (e: any) {
    kernelBusy.value = ''
    detailError.value = e?.response?.data?.message || 'Zero 后台任务创建失败。'
    await loadKernel(nodeID)
  }
}
function adminContextLink(path: string, query: Record<string, string>) { return withAdminReturnTo(path, route.fullPath, query) }

async function syncURL(replace = false) {
  const page = Math.floor(offset.value / limit.value) + 1
  const location = { query: {
    ...(retirementOpen.value && retirementTarget.value ? { deletion: String(retirementTarget.value.id) } : {}),
    ...preserveAdminReturnTo(route.query.return_to),
    ...(filters.q ? { q: filters.q } : {}),
    ...(filters.kernelVersion ? { kernel_version: filters.kernelVersion } : {}),
    ...(filters.lifecycle ? { lifecycle: filters.lifecycle } : {}),
    ...(filters.connector ? { connector: filters.connector } : {}),
    ...(sortField.value !== 'id' ? { sort: sortField.value } : {}),
    ...(sortField.value !== 'id' || sortDirection.value !== 'desc' ? { direction: sortDirection.value } : {}),
    ...(density.value !== 'compact' ? { density: density.value } : {}),
    ...(page > 1 ? { page: String(page) } : {}),
    ...(limit.value !== 50 ? { limit: String(limit.value) } : {}),
    ...(selectedNode.value && detailSection.value === 'protocols' && nodeProtocolOffset.value > 0 ? { protocol_page: String(Math.floor(nodeProtocolOffset.value / nodeProtocolLimit.value) + 1) } : {}),
    ...(selectedNode.value && detailSection.value === 'protocols' && nodeProtocolLimit.value !== 25 ? { protocol_limit: String(nodeProtocolLimit.value) } : {}),
    ...(selectedNodeID.value ? { node: String(selectedNodeID.value), tab: detailSection.value } : {}),
  } }
  await (replace ? router.replace(location) : router.push(location))
}
async function applyFilters() { clearSelection(); offset.value = 0; await syncURL(); await refresh() }
async function filterByKernelVersion(version: string) { filters.kernelVersion = version; await applyFilters() }
async function resetFilters() { Object.assign(filters, { q: '', kernelVersion: '', lifecycle: '', connector: '' }); await applyFilters() }
async function changePage(value: { offset: number; limit: number }) { offset.value = value.offset; limit.value = value.limit; await syncURL(); await refresh() }
async function setSort(field: string) { const next = resolveSortField(field, nodeSortFields, 'id'); sortDirection.value = nextSortDirection(sortField.value, next, sortDirection.value, next === 'name' || next === 'region' ? 'asc' : 'desc'); sortField.value = next; offset.value = 0; clearSelection(); await syncURL(); await refresh() }
async function setDensity(value: 'compact' | 'comfortable') { density.value = value; await syncURL(true) }
async function selectNode(node: AdminNodeListItem, section: typeof detailSection.value = 'overview') {
  diagnosticsOpen.value = false
  detailError.value = ''; detailMessage.value = ''
  nodeProtocolOffset.value = 0; nodeProtocolLimit.value = 25; detailSection.value = section
  void openNodeDetail(node.id)
  await syncURL()
}
async function closeDetail() { diagnosticsOpen.value = false; selectedNodeID.value = 0; detailResource.reset(); detailError.value = ''; detailMessage.value = ''; nodeProtocolOffset.value = 0; bbrState.value = null; await syncURL() }

async function downloadCleanupScript() {
 try {
  const content=await fetchNodeCleanupScript()
  const url=URL.createObjectURL(new Blob([content],{type:'text/plain'}))
  const link=document.createElement('a');link.href=url;link.download='cleanup-zero-node.sh';link.click()
  setTimeout(()=>URL.revokeObjectURL(url),1000)
 } catch(cause:any) { detailError.value=cause?.response?.data?.message||'清理脚本下载失败。' }
}
const retirementOpen = ref(false), retirementTarget = ref<{ id: number; name: string } | null>(null)
async function removeNode(node: Pick<AdminNodeListItem, 'id' | 'name'>) { retirementTarget.value = node; retirementOpen.value = true; await syncURL(true) }
async function closeRetirement() { retirementOpen.value = false; await syncURL(true) }
watch(() => route.query.deletion ?? route.query.retirement, value => {
  const id = Number(value)
  if (Number.isSafeInteger(id) && id > 0) { if (retirementTarget.value?.id !== id) retirementTarget.value = { id, name: `#${id}` }; retirementOpen.value = true }
  else retirementOpen.value = false
}, { immediate: true })
async function retirementCompleted() {
  if (selectedNode.value?.id === retirementTarget.value?.id) await closeDetail()
  message.value = '节点已删除，供应商资源及远端清理结果可在删除任务中查看。'
  await refresh()
}
async function changeNodeProtocolPage(value: { offset: number; limit: number }) { nodeProtocolOffset.value = value.offset; nodeProtocolLimit.value = value.limit; await syncURL() }
function openCreate() { assetEditorGeneration++; pendingBBRNodeID.value = 0; Object.assign(createForm, { name: '', region: '', address: '', remark: '', enable_bbr: false, install_mode: 'bootstrap' as const, proxy_pool_ids: [] as number[], announce_health_on_connect: true, connect_timeout_ms: DEFAULT_CONTROL_LINK_TIMEOUT_MS, auto_subscribe_mode: 'none' as const }); createErrors.clear(); createState.markClean(); createOpen.value = true }
async function create() {
  createForm.name = createForm.name.trim()
  const timeoutMS = Number(createForm.connect_timeout_ms)
  const valid = await createErrors.applyValidation(collectFieldErrors({
    name: isBlank(createForm.name) && '请输入主机名称。',
    connect_timeout_ms: (!Number.isInteger(timeoutMS) || timeoutMS <= 0) && '建连超时必须为大于 0 的整数毫秒。',
  }), createFormElement, '请更正标记字段后再添加服务器。')
  if (!valid) return
  saving.value = true
  try {
    const wantsBBR = createForm.enable_bbr
    const installMode = createForm.install_mode
    const controlLinkInit: Record<string, unknown> = {
      connect_timeout_ms: timeoutMS,
      announce_health_on_connect: Boolean(createForm.announce_health_on_connect),
    }
    if (createForm.auto_subscribe_mode === 'all') {
      controlLinkInit.auto_subscribe_events = []
    } else if (createForm.auto_subscribe_mode === 'default_events') {
      controlLinkInit.auto_subscribe_events = ['config.changed', 'flow.completed']
    }
    const node = await createNode({
      name: createForm.name,
      region: createForm.region,
      address: createForm.address,
      remark: createForm.remark,
      config: JSON.stringify({ control_link: controlLinkInit }),
      ...(createForm.proxy_pool_ids.length ? { proxy_pool_ids: createForm.proxy_pool_ids } : {}),
    })
    Object.assign(createForm, { name: '', region: '', address: '', remark: '', enable_bbr: false, install_mode: 'bootstrap' as const, proxy_pool_ids: [] as number[], announce_health_on_connect: true, connect_timeout_ms: DEFAULT_CONTROL_LINK_TIMEOUT_MS, auto_subscribe_mode: 'none' as const })
    createOpen.value = false; offset.value = 0; await refresh(); await openNodeDetail(node.id); await syncURL(true)
    if (installMode === 'bootstrap') {
      message.value = 'VPS 已登记；已为您生成临时一键安装命令，在 VPS 终端执行即可自动安装并上线。'
      openBootstrap(selectedNode.value, true, wantsBBR)
    } else {
      pendingBBRNodeID.value = wantsBBR ? node.id : 0
      message.value = wantsBBR
        ? 'VPS 已登记；请完成 SSH 配置。验证通过后将继续 Zero 初始化，并尝试启用 BBR。'
        : 'VPS 已登记；请完成 SSH 配置。验证通过后将继续 Zero 初始化。'
      openSSH(selectedNode.value)
    }
  } catch (e: any) { await createErrors.applyApiError(e, '节点登记失败，请检查表单内容。', createFormElement, nodeCreateFieldMap) } finally { saving.value = false }
}
const openingEditID = ref(0)
const openingTerminalID = ref(0)
async function openEditFromList(node: AdminNodeListItem) {
  if (openingEditID.value) return
  openingEditID.value = node.id
  error.value = ''
  try {
    const detail = await fetchNode(node.id)
    openEdit(detail)
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '无法加载服务器信息，请重试。'
  } finally {
    openingEditID.value = 0
  }
}
async function openTerminalFromList(node: AdminNodeListItem) {
  if (openingTerminalID.value) return
  openingTerminalID.value = node.id
  error.value = ''
  try {
    const detail = await fetchNode(node.id)
    if (!detail.ssh_host || !detail.ssh_user) {
      openSSH(detail)
      return
    }
    openTerminal(detail)
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '无法加载 SSH 连接配置，请重试。'
  } finally {
    openingTerminalID.value = 0
  }
}
function openEdit(node: any) { assetEditorGeneration++; originalAssetBaseline.value = nodeAssetBaseline(node); assetDraftConflict.value = false; Object.assign(editForm, { id: node.id, name: node.name, region: node.region || '', address: node.address || '', remark: node.remark || '', lifecycle_status: node.lifecycle_status || 'active', is_enabled: Boolean(node.is_enabled) }); editErrors.clear(); editState.markClean(); editOpen.value = true }
async function saveNode() {
  if (assetDraftConflict.value) { editErrors.formError.value = '资产已在其他会话更新，请重新加载后再编辑。'; return }
  editForm.name = editForm.name.trim()
  const valid = await editErrors.applyValidation(collectFieldErrors({
    name: isBlank(editForm.name) && '请输入主机名称。',
    lifecycle_status: !isOneOf(editForm.lifecycle_status, ['active', 'maintenance', 'retired'] as const) && '请选择有效的生命周期。',
  }), editFormElement, '请更正标记字段后再保存 VPS。')
  if (!valid) return
  saving.value = true
  try { await updateNode(editForm.id, { name: editForm.name, region: editForm.region, address: editForm.address, remark: editForm.remark, lifecycle_status: editForm.lifecycle_status, is_enabled: editForm.lifecycle_status === 'active' && editForm.is_enabled }); editOpen.value = false; message.value = '节点资产已更新。'; await refresh() } catch (e: any) { await editErrors.applyApiError(e, '节点更新失败，请检查表单内容。', editFormElement, nodeEditFieldMap) } finally { saving.value = false }
}
async function reloadAssetEditor() {
  const id = editForm.id
  if (!id || saving.value) return
  const baseline = originalAssetBaseline.value
  try {
    const fresh = await fetchNode(id)
    if (editOpen.value && editForm.id === id && originalAssetBaseline.value === baseline) openEdit(fresh)
  } catch (cause: any) { editErrors.formError.value = cause?.response?.data?.message || '无法加载最新资产，请稍后重试。' }
}
const assetDraftRecovery = useReauthenticationDraft({
  scope: 'admin.nodes.asset', permission: 'admin', ready: () => !saving.value,
  read: () => editOpen.value ? { entityID: editForm.id, baseline: originalAssetBaseline.value, fields: editForm }
    : createOpen.value ? { entityID: 0, baseline: '', fields: { name: createForm.name, region: createForm.region, address: createForm.address, remark: createForm.remark, lifecycle_status: 'active', is_enabled: true } } : null,
  sanitize: nodeAssetRecovery,
  async restore(draft, context) {
    if (createOpen.value || editOpen.value || sshOpen.value) return false
    const generation = assetEditorGeneration
    const fresh = draft.entityID ? await fetchNode(draft.entityID) : undefined
    if (!context.isCurrent() || generation !== assetEditorGeneration || createOpen.value || editOpen.value || sshOpen.value || (draft.entityID > 0 && fresh?.id !== draft.entityID)) return false
    if (draft.entityID) {
      Object.assign(editForm, { id: draft.entityID }, draft.fields)
      originalAssetBaseline.value = draft.baseline
      assetDraftConflict.value = nodeAssetBaseline(fresh) !== draft.baseline
      editErrors.clear()
      if (assetDraftConflict.value) editErrors.formError.value = '服务器资产已变化。已保留旧草稿，不能直接覆盖最新内容。'
      editOpen.value = true
    } else {
      Object.assign(createForm, { name: draft.fields.name, region: draft.fields.region, address: draft.fields.address, remark: draft.fields.remark, enable_bbr: false })
      createErrors.clear(); createOpen.value = true
    }
    // Recovery neither submits nor restarts any pending system action.
  },
})
function openSSH(node: any) { assetEditorGeneration++; const privilegeMode = node.ssh_privilege_mode || 'none'; const authMethod = node.ssh_auth_method || 'password'; Object.assign(sshForm, { node_id: node.id, ssh_jump_node_id: node.ssh_jump_node_id || 0, ssh_host: node.ssh_host || '', ssh_port: node.ssh_port || 22, ssh_user: node.ssh_user || 'root', ssh_auth_method: authMethod, original_auth_method: authMethod, ssh_password: '', ssh_private_key: '', ssh_private_key_passphrase: '', clearPassphrase: false, hasCredential: Boolean(node.ssh_configured), ssh_privilege_mode: privilegeMode, ssh_privilege_password: '', hasPrivilegePassword: Boolean(node.ssh_privilege_password_configured), passwordlessSudo: privilegeMode === 'sudo' && !node.ssh_privilege_password_configured }); sshErrors.clear(); sshState.markClean(); sshOpen.value = true }
function openTerminal(node: any) { terminalNode.value = node; terminalOpen.value = true }
async function runOptionalBBRInitialization(nodeID: number) {
  bbrBusy.value = true
  try {
    const snapshot = await enableNodeBBR(nodeID)
    if (selectedNode.value?.id === nodeID) {
      bbrState.value = snapshot.bbr
      detailMessage.value = 'BBR 已启用并完成状态复核；Zero 初始化不受影响。'
    }
  } catch (e: any) {
    const warning = e?.response?.data?.message || 'BBR 初始化失败，可稍后重试。'
    if (selectedNode.value?.id === nodeID) detailError.value = `BBR 未完成：${warning} Zero 初始化不受影响。`
  } finally { bbrBusy.value = false }
}
async function runNodeOnboardingAfterSSHSave(nodeID: number) {
  testingNode.value = nodeID
  detailError.value = ''
  detailMessage.value = ''
  try {
    const result = await testNodeSSH(nodeID)
    message.value = `SSH 验证成功（${result.latency_ms || 0}ms），正在准备 Zero 初始化…`
    await refresh()
    if (selectedNode.value?.id === nodeID) await detailResource.load()
  } catch (e: any) {
    detailError.value = e?.response?.data?.message || 'SSH 配置已保存，但验证失败；修正 SSH 后再继续 Zero 初始化。'
    message.value = 'VPS 已登记，但 SSH 尚未验证，Zero 初始化未开始。'
    return
  } finally { testingNode.value = 0 }

  const enableBBRAfterBootstrap = pendingBBRNodeID.value === nodeID
  pendingBBRNodeID.value = 0
  if (selectedNode.value?.id === nodeID) {
    detailSection.value = 'kernel'
    await syncURL(true)
    await Promise.all([loadKernel(nodeID), loadLatestRelease()])
  }
  message.value = enableBBRAfterBootstrap
    ? 'SSH 已验证；请继续安装 Zero。首次安装会自动生成并激活连接凭证，无需提前创建；BBR 将独立尝试启用。'
    : 'SSH 已验证；请继续安装 Zero 完成节点接入。首次安装会自动生成并激活连接凭证，无需提前创建。'
  if (enableBBRAfterBootstrap) void runOptionalBBRInitialization(nodeID)
}
async function saveSSH() {
  sshForm.ssh_host = sshForm.ssh_host.trim()
  sshForm.ssh_user = sshForm.ssh_user.trim()
  const missingCredential = requiresSSHCredential.value && (sshForm.ssh_auth_method === 'password' ? sshForm.ssh_password === '' : isBlank(sshForm.ssh_private_key))
  const valid = await sshErrors.applyValidation(collectFieldErrors({
    ssh_host: isBlank(sshForm.ssh_host) && '请输入 SSH 主机。',
    ssh_port: !isIntegerInRange(sshForm.ssh_port, 1, 65535) && '端口必须为 1–65535 之间的整数。',
    ssh_user: isBlank(sshForm.ssh_user) && '请输入 SSH 用户。',
    ssh_auth_method: !isOneOf(sshForm.ssh_auth_method, ['password', 'private_key'] as const) && '请选择密码或私钥认证。',
    ssh_password: missingCredential && sshForm.ssh_auth_method === 'password' && (sshForm.hasCredential ? '切换认证方式时必须提供新的登录密码。' : '请输入 SSH 登录密码。'),
    ssh_private_key: missingCredential && sshForm.ssh_auth_method === 'private_key' && (sshForm.hasCredential ? '切换认证方式时必须提供新的 SSH 私钥。' : '请输入 SSH 私钥。'),
    ssh_privilege_mode: !isOneOf(sshForm.ssh_privilege_mode, ['none', 'sudo', 'su'] as const) && '请选择有效的系统提权方式。',
    ssh_privilege_password: sshForm.ssh_privilege_mode === 'su' && !sshForm.hasPrivilegePassword && sshForm.ssh_privilege_password === '' && '使用 su 提权时必须提供 root 密码。',
  }), sshFormElement, '请更正标记字段后再保存 SSH 配置。')
  if (!valid) return
  saving.value = true
  try {
    const payload: Parameters<typeof updateNodeSSH>[1] = { ssh_jump_node_id: sshForm.ssh_jump_node_id, ssh_host: sshForm.ssh_host, ssh_port: sshForm.ssh_port, ssh_user: sshForm.ssh_user, ssh_auth_method: sshForm.ssh_auth_method, ssh_privilege_mode: sshForm.ssh_privilege_mode }
    if (sshForm.ssh_auth_method === 'password' && sshForm.ssh_password) payload.ssh_password = sshForm.ssh_password
    if (sshForm.ssh_auth_method === 'private_key' && sshForm.ssh_private_key) payload.ssh_private_key = sshForm.ssh_private_key
    if (sshForm.ssh_auth_method === 'private_key' && (sshForm.ssh_private_key_passphrase || sshForm.clearPassphrase)) payload.ssh_private_key_passphrase = sshForm.clearPassphrase ? '' : sshForm.ssh_private_key_passphrase
    if (sshForm.ssh_privilege_mode === 'none' || (sshForm.ssh_privilege_mode === 'sudo' && sshForm.passwordlessSudo)) payload.ssh_privilege_password = ''
    else if (sshForm.ssh_privilege_password) payload.ssh_privilege_password = sshForm.ssh_privilege_password
    const nodeID = sshForm.node_id
    await updateNodeSSH(nodeID, payload)
    sshOpen.value = false
    await refresh()
    await runNodeOnboardingAfterSSHSave(nodeID)
  } catch (e: any) { await sshErrors.applyApiError(e, 'SSH 配置保存失败，请检查表单内容。', sshFormElement, sshFieldMap) } finally { saving.value = false }
}
async function testSSH(id: number) { testingNode.value = id; detailError.value = ''; detailMessage.value = ''; try { const result = await testNodeSSH(id); detailMessage.value = `SSH 验证成功，耗时 ${result.latency_ms || 0}ms；主机身份已自动校验。`; await refresh(); if (selectedNode.value?.id === id) await detailResource.load(); if (detailSection.value === 'kernel') await loadBBR(id) } catch (e: any) { detailError.value = e?.response?.data?.message || 'SSH 验证失败。' } finally { testingNode.value = 0 } }
async function resetSSHHostKey(node: any) { if (!await confirmAction({ title: '重新信任主机', message: '仅当 VPS 已重装或主机密钥已确认更换时继续。重置后，下一次 SSH 连接会自动登记新的主机身份。', confirmText: '清除旧身份', tone: 'danger' })) return; detailError.value = ''; detailMessage.value = ''; try { await resetNodeSSHHostKey(node.id); detailMessage.value = '已清除旧主机身份；下一次 SSH 连接将自动重新登记。'; bbrState.value = null; await refresh() } catch (e: any) { detailError.value = e?.response?.data?.message || '重新信任主机失败。' } }
const resettingTraffic = ref(false)
async function resetTraffic(node: AdminNodeDetail) {
  if (resettingTraffic.value) return
  resettingTraffic.value = true
  try {
    if (!await confirmAction({ title: '重置节点流量', message: `「${node.name}」将以最近一次采样为起点重新累计。`, confirmText: '确认重置', tone: 'primary' })) return
    detailError.value = ''
    detailMessage.value = ''
    const usage = await resetNodeTraffic(node.id)
    if (selectedNode.value?.id === node.id) detailMessage.value = '节点流量已重置。'
    await refreshSelectedNode(node.id, { traffic_usage: usage })
  } catch (e: any) {
    if (selectedNode.value?.id === node.id) detailError.value = e?.response?.data?.message || '重置节点流量失败。'
  } finally {
    resettingTraffic.value = false
  }
}
async function refreshSelectedNode(nodeID: number, patch: Partial<AdminNodeDetail>) {
  if (selectedNode.value?.id === nodeID) selectedNode.value = { ...selectedNode.value, ...patch }
  await refresh()
  if (selectedNode.value?.id !== nodeID) return
  try { await detailResource.load() } catch { /* Keep the successful response patch if detail refresh is temporarily unavailable. */ }
}
async function closeSecretModal() {
  const nodeID = secretModal.nodeID
  Object.assign(secretModal, { title: '', value: '', copied: false, nodeID: 0 })
  if (!nodeID || selectedNode.value?.id !== nodeID) return
  try { await detailResource.load() } catch { /* The successful response patch already keeps the drawer accurate. */ }
}
async function rotateConnector(node: any) { if (node.node_credential_prefix && !await confirmAction({ title: '轮换 Zero 凭证', message: '轮换后旧 Zero 连接凭证会立即失效，节点需要应用新配置。', confirmText: '确认轮换', tone: 'danger' })) return; detailError.value = ''; try { const result = await rotateNodeConnectorCredential(node.id); const config = JSON.stringify({ push: { url: window.location.origin, node_id: result.node_id, api_key: result.api_key, heartbeat_interval_seconds: 30, pull_commands: true, command_poll_interval_seconds: 10 } }, null, 2); Object.assign(secretModal, { title: 'Zero 主动连接配置', value: config, copied: false, nodeID: node.id }); await refreshSelectedNode(node.id, { node_credential_prefix: result.api_key_prefix, node_credential_revoked_at: undefined }) } catch (e: any) { detailError.value = e?.response?.data?.message || 'Zero 连接凭证操作失败。' } }
async function revokeConnector(node: any) { if (!await confirmAction({ title: '吊销 Zero 凭证', message: '吊销后节点将无法继续向面板发送心跳或领取命令。', confirmText: '确认吊销', tone: 'danger' })) return; detailError.value = ''; detailMessage.value = ''; try { await revokeNodeConnectorCredential(node.id); detailMessage.value = 'Zero 连接凭证已吊销。'; await refreshSelectedNode(node.id, { node_credential_revoked_at: new Date().toISOString(), connector_online: false }) } catch (e: any) { detailError.value = e?.response?.data?.message || '吊销失败。' } }
async function rotateReport(node: any) { if (node.traffic_secret_prefix && !await confirmAction({ title: '轮换流量凭证', message: '轮换后旧流量上报凭证会立即失效。', confirmText: '确认轮换', tone: 'danger' })) return; detailError.value = ''; try { const result = await rotateNodeReportCredential(node.id); Object.assign(secretModal, { title: '流量上报凭证', value: result.secret, copied: false, nodeID: node.id }); await refreshSelectedNode(node.id, { traffic_secret_prefix: result.secret_prefix, traffic_secret_revoked_at: undefined }) } catch (e: any) { detailError.value = e?.response?.data?.message || '流量上报凭证操作失败。' } }
async function revokeReport(node: any) { if (!await confirmAction({ title: '吊销流量凭证', message: '吊销后节点将无法继续提交可信流量记录。', confirmText: '确认吊销', tone: 'danger' })) return; detailError.value = ''; detailMessage.value = ''; try { await revokeNodeReportCredential(node.id); detailMessage.value = '流量上报凭证已吊销。'; await refreshSelectedNode(node.id, { traffic_secret_revoked_at: new Date().toISOString() }) } catch (e: any) { detailError.value = e?.response?.data?.message || '吊销失败。' } }
async function copySecret() { try { await navigator.clipboard.writeText(secretModal.value); secretModal.copied = true } catch { secretModal.copied = false } }

watch([() => selectedNode.value?.id, detailSection, nodeProtocolOffset, nodeProtocolLimit], ([id, section], [previousID]) => {
  if (id !== previousID) {
    diagnosticsOpen.value = false
    kernelState.value = selectedNode.value?.kernel_state || null
    kernelOperations.value = []
    bbrState.value = null
    nodeEndpoints.value = []
    nodeLoad.value = null
    nodeLoadError.value = ''
    nodeProtocolTotal.value = 0
  }
  if (id && section === 'kernel') { void loadKernel(id); if (kernelSource.value === 'online') void loadLatestRelease(); void loadBBR(id) } else { kernelResource.invalidate(); bbrResource.invalidate() }
  if (section === 'protocols') void loadNodeProtocols(id); else protocolsResource.invalidate()
}, { immediate: true })
watch(detailSection, (section) => { if (selectedNode.value && String(route.query.tab || 'overview') !== section) void syncURL() })
watch([zeroReleases, () => kernelState.value?.libc], () => {
  if (!selectedRelease.value || !releaseCompatible(selectedRelease.value)) {
    selectedReleaseVersion.value = zeroReleases.value.find(releaseCompatible)?.version || ''
  }
})
watch(() => route.fullPath, async () => {
  const nextLimit = Number(route.query.limit)
  const resolvedLimit = allowedPageSizes.includes(nextLimit) ? nextLimit : 50
  const resolvedOffset = (Math.max(1, Number(route.query.page) || 1) - 1) * resolvedLimit
  const nextFilters = {
    q: typeof route.query.q === 'string' ? route.query.q : '',
    kernelVersion: typeof route.query.kernel_version === 'string' ? route.query.kernel_version : '',
    lifecycle: typeof route.query.lifecycle === 'string' ? route.query.lifecycle : '',
    connector: typeof route.query.connector === 'string' ? route.query.connector : '',
  }
  const nextSortField = resolveSortField(route.query.sort, nodeSortFields, 'id')
  const nextSortDirection = resolveSortDirection(route.query.direction, 'desc')
  const nextDensity = resolveTableDensity(route.query.density)
  const filterChanged = nextFilters.q !== filters.q || nextFilters.kernelVersion !== filters.kernelVersion || nextFilters.lifecycle !== filters.lifecycle || nextFilters.connector !== filters.connector
  const sortChanged = nextSortField !== sortField.value || nextSortDirection !== sortDirection.value
  const listChanged = resolvedLimit !== limit.value || resolvedOffset !== offset.value || filterChanged || sortChanged
  density.value = nextDensity
  if (listChanged) { if (filterChanged || sortChanged) clearSelection(); limit.value = resolvedLimit; offset.value = resolvedOffset; sortField.value = nextSortField; sortDirection.value = nextSortDirection; Object.assign(filters, nextFilters); void refresh() }
  const nextProtocolLimitValue = Number(route.query.protocol_limit)
  const nextProtocolLimit = allowedPageSizes.includes(nextProtocolLimitValue) ? nextProtocolLimitValue : 25
  const nextProtocolOffset = (Math.max(1, Number(route.query.protocol_page) || 1) - 1) * nextProtocolLimit
  if (nextProtocolLimit !== nodeProtocolLimit.value || nextProtocolOffset !== nodeProtocolOffset.value) { nodeProtocolLimit.value = nextProtocolLimit; nodeProtocolOffset.value = nextProtocolOffset }
  restoreNodeDetail()
})
function restoreNodeDetail() {
  const tab = typeof route.query.tab === 'string' ? route.query.tab : 'overview'
  detailSection.value = ['overview', 'kernel', 'flows', 'policy', 'pools', 'protocols', 'credentials'].includes(tab) ? tab as typeof detailSection.value : 'overview'
  const nodeID = Math.max(0, Number(route.query.node) || 0)
  if (selectedNodeID.value !== nodeID) void openNodeDetail(nodeID)
}
onMounted(() => { void refresh(); restoreNodeDetail() })

onBeforeUnmount(stopKernelPolling)
</script>

<style scoped>
:deep(.workbench-table) { table-layout: auto; }
:deep(.workbench-table th:nth-child(2)), :deep(.workbench-table td:nth-child(2)) { width: 22%; min-width: 200px; }
:deep(.workbench-table th:nth-child(3)), :deep(.workbench-table td:nth-child(3)) { width: 9%; min-width: 78px; white-space: nowrap; }
:deep(.workbench-table th:nth-child(4)), :deep(.workbench-table td:nth-child(4)) { width: 18%; min-width: 196px; white-space: nowrap; }
:deep(.workbench-table th:nth-child(5)), :deep(.workbench-table td:nth-child(5)) { width: 18%; min-width: 170px; }
:deep(.workbench-table th:nth-child(6)), :deep(.workbench-table td:nth-child(6)) { width: 8%; min-width: 74px; }
:deep(.workbench-table th:nth-child(7)), :deep(.workbench-table td:nth-child(7)) { width: 10%; min-width: 96px; }
:deep(.workbench-table th:nth-child(8)), :deep(.workbench-table td:nth-child(8)) { width: 9%; min-width: 88px; white-space: nowrap; }
:deep(.workbench-table tbody tr.clickable-row) { cursor: pointer; }
:deep(.workbench-table tbody tr.selected) { background: var(--surface-selected); }
.nodes-header-summary { font-variant-numeric: tabular-nums; }
.numeric-column { text-align: right; font-variant-numeric: tabular-nums; }
.node-name-line { display: inline-flex; align-items: center; gap: 6px; flex-wrap: wrap; min-width: 0; }
.node-signal-strip { display: inline-flex; align-items: center; gap: 6px; }
.node-signal-icon {
  display: inline-flex; align-items: center; justify-content: center;
  width: 26px; height: 26px; border-radius: 7px; font-size: 13px;
  border: 1px solid transparent; transition: background-color 140ms ease, border-color 140ms ease, opacity 140ms ease;
}
.node-signal-icon.is-success {
  color: var(--success);
  background: color-mix(in srgb, var(--success) 12%, transparent);
  border-color: color-mix(in srgb, var(--success) 24%, transparent);
}
.node-signal-icon.is-warning {
  color: var(--warning);
  background: color-mix(in srgb, var(--warning) 13%, transparent);
  border-color: color-mix(in srgb, var(--warning) 28%, transparent);
}
.node-signal-icon.is-muted {
  color: var(--muted);
  background: transparent;
  border-color: var(--border);
  opacity: 0.42;
}
.node-kernel-dot {
  display: inline-flex; align-items: center; justify-content: center;
  width: 18px; height: 18px; border-radius: 50%; font-size: 11px; flex: 0 0 auto;
}
.node-kernel-dot.is-warning { color: var(--warning); background: color-mix(in srgb, var(--warning) 14%, transparent); }
.node-kernel-dot.is-danger { color: var(--danger); background: color-mix(in srgb, var(--danger) 14%, transparent); }
.node-kernel-dot.is-neutral { color: var(--muted); background: color-mix(in srgb, var(--muted) 12%, transparent); }
.kernel-list-cell { display: flex; align-items: center; gap: 6px; min-width: 0; }
.kernel-list-version { display: inline-block; max-width: 78px; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; color: var(--muted); font-size: 12px; }
.node-detail { min-width: 0; grid-template-columns: minmax(0, 1fr); gap: 16px; container-type: inline-size; }
.node-detail-toolbar,.node-summary-main,.node-actions,.credential-actions { display: flex; align-items: center; gap: 8px; min-width: 0; }
.node-detail-toolbar { justify-content: space-between; flex-wrap: wrap; gap: 10px; }
.node-summary-main { flex-wrap: wrap; gap: 10px; }
.node-remark { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.node-actions { flex: none; flex-wrap: wrap; gap: 6px; }
.node-overview-stack { display: grid; gap: 14px; min-width: 0; }
.node-overview-kpis {
  display: grid;
  grid-template-columns: repeat(4, minmax(0, 1fr));
  border: 1px dashed var(--line-dashed);
  border-radius: var(--radius-card);
  background: var(--card);
  overflow: hidden;
}
.node-kpi-item {
  min-width: 0;
  display: grid;
  align-content: start;
  gap: 5px;
  padding: 13px 14px;
}
.node-kpi-item + .node-kpi-item { border-left: 1px dashed var(--line-subtle); }
.node-kpi-head { display: flex; align-items: center; justify-content: space-between; gap: 6px; min-height: 30px; }
.node-kpi-label { color: var(--muted-foreground); font-size: 12px; font-weight: 500; }
.node-kpi-value {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  min-width: 0;
  overflow: hidden;
  color: var(--foreground);
  font-size: 15px;
  font-weight: 600;
  line-height: 1.3;
  font-variant-numeric: tabular-nums;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.node-kpi-dot { width: 7px; height: 7px; border-radius: 50%; flex: none; background: var(--subtle); }
.node-kpi-dot.is-online { background: var(--success-bright); }
.node-kpi-dot.is-warn { background: var(--warning-bright); }
.node-kpi-sub { color: var(--muted-foreground); font-size: 12px; line-height: 1.4; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.node-overview-card {
  display: grid;
  gap: 12px;
  padding: 14px 16px;
  border: 1px dashed var(--line-dashed);
  border-radius: var(--radius-card);
  background: var(--card);
  min-width: 0;
}
.node-overview-card-header {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  justify-content: space-between;
  gap: 8px 12px;
}
.node-overview-card-header strong { font-size: 13px; font-weight: 600; color: var(--foreground); }
.node-overview-card-title { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 0; }
.node-overview-card-meta { color: var(--muted-foreground); font-size: 12px; }
.node-overview-note { margin: 0; color: var(--text-secondary); font-size: 12px; line-height: 1.5; }
.node-channel-list { display: grid; margin: 0; }
.node-channel-row {
  display: grid;
  grid-template-columns: 76px minmax(0, 1fr);
  align-items: center;
  gap: 12px;
  padding: 9px 0;
}
.node-channel-row + .node-channel-row { border-top: 1px dashed var(--line-subtle); }
.node-channel-row dt { color: var(--muted-foreground); font-size: 12px; }
.node-channel-row dd { margin: 0; display: flex; flex-wrap: wrap; align-items: center; gap: 8px; min-width: 0; }
.node-channel-meta { color: var(--text-secondary); font-size: 12px; overflow-wrap: anywhere; }
.node-overview-extra { padding-top: 8px; border-top: 1px dashed var(--line-subtle); }
.node-maintenance { display: grid; gap: 20px; min-width: 0; }
.kernel-body { display: grid; gap: 16px; min-width: 0; }
.node-properties { display: grid; grid-template-columns: repeat(2, minmax(0,1fr)); gap: 16px 24px; margin: 0; }
.node-properties > div { display: grid; align-content: start; gap: 5px; min-width: 0; }
.node-properties dt { color: var(--muted); font-size: 12px; }
.node-properties .node-exception { color: var(--warning); }
.node-properties dd { margin: 0; font-size: 13px; overflow-wrap: anywhere; }
.kernel-release-picker { display: grid; grid-template-columns: minmax(80px,120px) minmax(0,1fr); align-items: center; gap: 8px 12px; }
.kernel-release-picker label { font-size: 13px; font-weight: 500; }
.kernel-release-picker small { grid-column: 2; color: var(--muted); font-size: 12px; }
.kernel-actions { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.kernel-actions small,.kernel-body > p { margin: 0; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.node-technical-details { font-size: 13px; min-width: 0; }
.node-technical-details summary { cursor: pointer; color: var(--muted); }
.node-technical-details .node-properties { margin-top: 16px; }
.node-technical-details p { margin: 12px 0; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.kernel-history { display: grid; }
.kernel-history > div { display: grid; grid-template-columns: auto minmax(0,1fr) auto; align-items: start; gap: 10px; padding: 12px 0; }
.kernel-history > div + div { border-top: 1px dashed var(--line-subtle); }
.kernel-history strong { font-size: 13px; font-weight: 500; }
.kernel-history p { margin: 4px 0 0; color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.credential-workspace { display: grid; gap: 0; padding: 0 16px; border: 1px dashed var(--line-dashed); border-radius: var(--radius-card); background: var(--card); }
.credential-row { display: flex; align-items: center; flex-wrap: wrap; gap: 12px; padding: 14px 0; min-width: 0; }
.credential-row + .credential-row { border-top: 1px dashed var(--line-subtle); }
.credential-identity { display: grid; gap: 5px; flex: 1 1 160px; min-width: 0; }
.credential-identity h2 { margin: 0; font-size: 14px; font-weight: 500; }
.credential-identity code,.credential-identity > span { color: var(--muted); font-size: 12px; overflow-wrap: anywhere; }
.node-runtime-route-list { display: grid; margin: 0; padding: 0; list-style: none; }
.node-runtime-route-item { display: grid; gap: 5px; padding: 9px 0; }
.node-runtime-route-item + .node-runtime-route-item { border-top: 1px dashed var(--line-subtle); }
.node-runtime-route-head { display: flex; align-items: center; justify-content: space-between; gap: 10px; font-size: 12px; }
.node-runtime-route-main { display: flex; flex-wrap: wrap; align-items: baseline; gap: 4px 8px; min-width: 0; }
.node-runtime-route-head strong { color: var(--foreground); font-size: 13px; font-weight: 500; }
.node-runtime-route-detail { display: flex; flex-wrap: wrap; gap: 4px 14px; font-size: 12px; color: var(--text-secondary); }
.node-overview-status-strip { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 0 16px; padding-block: 6px; }
.node-overview-status-strip > :deep(.status-overview-item + .status-overview-item) { padding-left: 16px; border-left: 1px dashed var(--line-subtle); }
.node-load-summary { display: grid; gap: 12px; }
.node-load-grid { display: grid; grid-template-columns: repeat(2,minmax(0,1fr)); gap: 12px 16px; padding-top: 4px; border-top: 1px dashed var(--line-subtle); }
.node-load-grid > div { display: grid; gap: 4px; min-width: 0; }
.node-load-grid span,.node-load-grid small { color: var(--muted); font-size: 12px; }
.node-load-grid strong { font-size: 13px; font-weight: 600; font-variant-numeric: tabular-nums; overflow-wrap: anywhere; }
.node-protocols { overflow: hidden; }
.node-protocols-header-actions { display: flex; align-items: center; gap: 10px; }
.node-next-step { grid-column: 1 / -1; }
.node-protocols :deep(.data-table-shell) { border: 0; border-radius: 0; }
.node-protocols :deep(.ui-number-field) { min-width: 110px; max-width: 160px; }
.count-label { color: var(--muted); font-size: 12px; }
.secret-card { display: grid; gap: 14px; }
.kernel-cached-list, .cached-artifact-items { display: grid; gap: 10px; }
.cached-artifact-row { display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px; padding: 10px 12px; border: 1px dashed var(--line-dashed); border-radius: 8px; background: var(--card); font-size: 13px; }
.cached-sha { font-size: 12px; color: var(--muted); margin-top: 2px; }
@container (max-width: 560px) {
  .node-overview-kpis { grid-template-columns: repeat(2, minmax(0, 1fr)); }
  .node-kpi-item:nth-child(3) { border-left: 0; border-top: 1px dashed var(--line-subtle); }
  .node-kpi-item:nth-child(4) { border-top: 1px dashed var(--line-subtle); }
  .node-overview-status-strip { grid-template-columns: 1fr; }
  .node-overview-status-strip > :deep(.status-overview-item + .status-overview-item) { padding-left: 4px; border-left: 0; border-top: 1px dashed var(--line-subtle); }
}
@container (max-width: 480px) {
  .node-load-grid,.node-technical-details .node-properties { grid-template-columns: 1fr; }
  .node-channel-row { grid-template-columns: 1fr; gap: 4px; }
  .kernel-release-picker { grid-template-columns: 1fr; }
  .kernel-release-picker small { grid-column: 1; }
  .kernel-history > div { grid-template-columns: auto minmax(0,1fr); }
  .kernel-history > div > :last-child { grid-column: 2; }
  .node-load-summary > header { align-items: flex-start; flex-wrap: wrap; }
  .credential-workspace { padding-inline: 16px; }
}
</style>
