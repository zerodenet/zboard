<template>
  <section class="standard-page protocols-page">
    <PageHeader title="节点协议">
      <template #actions>
        <PageRefreshButton label="刷新协议服务" :loading="loading" @click="refresh()" />
        <UiButton variant="ghost" type="button" data-testid="protocol-delivery-order" :aria-pressed="orderingOpen" @click="orderingOpen ? closeOrdering() : openOrdering()"><UiIcon name="sort" />{{ orderingOpen ? '退出排序' : '调整展示顺序' }}</UiButton>
        <UiButton type="button" data-testid="protocol-create" @click="openCreate()"><UiIcon name="plus" />创建协议服务</UiButton>
      </template>
    </PageHeader>
    <NodeSetupGuide />

    <section v-if="orderingOpen" class="protocol-order-toolbar" aria-label="订阅展示顺序">
      <div><strong>直接拖动下方整行排序</strong><span>全部协议服务统一排序；已切换到完整列表视图。按住任意行拖动，或聚焦行后按上下方向键。保存后无需发布节点。</span></div>
      <div class="protocol-order-toolbar-actions"><UiButton variant="ghost" size="sm" type="button" :disabled="orderingLoading" @click="orderingDialogOpen = true">查看完整顺序</UiButton><UiButton variant="secondary" size="sm" type="button" :disabled="orderingSaving" @click="closeOrdering">取消</UiButton><UiButton size="sm" type="button" :loading="orderingSaving" :disabled="orderingLoading || !orderingDirty" @click="saveOrdering">保存展示顺序</UiButton></div>
      <PageAlert v-if="orderingError" tone="danger" title="无法更新订阅展示顺序">{{ orderingError }}<template #actions><UiButton variant="secondary" size="sm" type="button" :disabled="orderingSaving" @click="reloadOrdering">重新加载完整顺序</UiButton></template></PageAlert>
    </section>
    <ModalDialog :open="orderingDialogOpen" :dirty="orderingDirty" title="订阅展示顺序" description="全部协议服务统一排序，不受当前分页、筛选或节点分组视图影响。" size="lg" :busy="orderingSaving" return-focus-selector="[data-testid='protocol-delivery-order']" @close="orderingDialogOpen = false">
      <section class="protocol-order-editor" aria-label="订阅展示顺序编辑器">
        <PageAlert tone="info" title="完整交付范围">当前共 {{ orderingItems.length }} 个协议服务，可自由排列。用户只会看到其已授权且可用的服务。</PageAlert>
        <div v-if="orderingLoading" class="protocol-order-loading">正在加载完整服务列表…</div>
        <ol v-else class="protocol-order-list">
          <li v-for="(item, index) in orderingItems" :key="item.key" class="protocol-order-item">
            <span class="protocol-order-position" aria-hidden="true">{{ index + 1 }}</span>
            <div class="protocol-order-content"><strong>{{ item.name }}</strong><span>{{ item.service_kind === 'forward' ? '端口转发' : '协议监听' }} #{{ item.id }} · {{ protocolLabel(item.protocol) }} · {{ item.node_id ? `节点 #${item.node_id}` : '外部转发' }}</span></div>
            <StatusBadge :tone="item.is_active ? 'success' : 'neutral'">{{ item.is_active ? '已启用' : '已停用' }}</StatusBadge>
            <div class="protocol-order-actions"><UiButton variant="ghost" size="sm" type="button" :disabled="index === 0 || orderingSaving" :aria-label="`上移 ${item.name}`" @click="moveOrderingItem(index, -1)"><UiIcon name="arrow-up" /></UiButton><UiButton variant="ghost" size="sm" type="button" :disabled="index === orderingItems.length - 1 || orderingSaving" :aria-label="`下移 ${item.name}`" @click="moveOrderingItem(index, 1)"><UiIcon name="arrow-down" /></UiButton></div>
          </li>
        </ol>
      </section>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="orderingSaving" @click="requestClose">返回列表</UiButton><UiButton type="button" :loading="orderingSaving" :disabled="orderingLoading || !orderingDirty" @click="saveOrdering">保存展示顺序</UiButton></template>
    </ModalDialog>
    <div class="protocol-listener-content">
    <PageAlert v-if="protocolDraftRecovery.message.value" tone="info" title="登录后草稿恢复">{{ protocolDraftRecovery.message.value }}</PageAlert>
    <PageAlert v-if="protocolRecoveryConflict" tone="warning" title="草稿需要人工核对">协议服务或节点组版本已变化，普通字段草稿仍保留；不能直接覆盖服务器的新内容。请另存后重新打开编辑器。</PageAlert>
    <TransientFeedback :success="message" :error="error" success-title="协议操作已完成" error-title="协议操作失败" />
    <PageAlert v-if="deferredMessage" tone="warning" title="新设置暂未生效">{{ deferredMessage }}<template #actions><UiButton variant="ghost" size="sm" @click="deferredMessage = ''">知道了</UiButton></template></PageAlert>
    <PageAlert v-if="mieruUnavailableReason" tone="warning" title="Mieru 暂不可用">
      {{ mieruUnavailableReason }} 已有 Mieru 记录会保留供查看和停用，但不会进入新订阅或节点发布。
    </PageAlert>
    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing" :density="density" show-density @update:density="setDensity">
      <template #filters>
        <WorkbenchFilterBar v-if="!orderingOpen" :active="Boolean(filters.q || filters.protocol || filters.active || filters.node || filters.group || filters.deployment || serviceKind !== 'all')" @clear="resetFilters">
          <WorkbenchFilterInput v-model="filters.q" label="搜索" placeholder="服务名称或对外地址" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="filters.protocol" label="协议类型" :options="protocolFilterOptions" @apply="applyFilters" />
          <WorkbenchFilterLookup v-model="filters.node" kind="node" label="服务器" placeholder="搜索服务器" @apply="applyFilters" />
          <WorkbenchFilterLookup v-model="filters.group" kind="group" label="节点组" placeholder="搜索节点组" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="filters.active" label="服务状态" :options="activeFilterOptions" @apply="applyFilters" />
          <WorkbenchFilterSelect v-model="filters.deployment" label="配置发布" :options="deploymentFilterOptions" @apply="applyFilters" />
        </WorkbenchFilterBar>
      </template>
      <template #actions><UiButton v-if="!orderingOpen" :variant="groupedByNode ? 'secondary' : 'ghost'" size="sm" type="button" @click="setGroupedView(!groupedByNode)"><UiIcon name="nodes" />{{ groupedByNode ? '节点分组' : '按节点分组' }}</UiButton><UiButton as-child variant="ghost" size="sm" v-if="!orderingOpen"><RouterLink :to="adminContextLink('/admin/runtime-jobs', { queue: 'node_publish' })">查看发布任务</RouterLink></UiButton></template>
      <template #selection>
        <div v-if="!orderingOpen && (selectedEndpointIDs.length || selectionAllMatching)" class="bulk-action-bar">
          <div><strong>已选择 {{ selectedEndpointCount }} 个协议服务</strong><span v-if="selectionAllMatching">范围：当前全部筛选结果</span><span v-else>范围：已勾选行</span><UiButton v-if="canSelectAllMatching" variant="ghost" size="sm" type="button" @click="selectAllMatching">选择全部 {{ total }} 条筛选结果</UiButton></div>
          <div><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'deploy'" @click="runProtocolBatch('deploy')"><UiIcon name="play" />批量发布</UiButton><UiButton variant="secondary" size="sm" type="button" :loading="bulkBusy === 'enable'" @click="runProtocolBatch('enable')"><UiIcon name="check" />批量启用</UiButton><UiButton variant="danger" size="sm" type="button" :loading="bulkBusy === 'disable'" @click="runProtocolBatch('disable')">批量停用</UiButton><UiButton variant="ghost" size="sm" type="button" @click="clearSelection">清除</UiButton></div>
        </div>
      </template>
      <TableSkeleton v-if="(initialLoading || loading) && !endpoints.length" label="正在加载协议服务" :columns="8" />
      <DataTable v-else-if="endpoints.length" caption="协议服务列表；可按服务、节点、协议和倍率排序，数量直接显示数字，时间保留精确时间提示" :row-count="total" :density="density" :min-width="1180" selectable table-class="protocol-table" @visible-column-count="visibleProtocolColumnCount = $event">
          <colgroup><col v-for="(column, index) in protocolColumns" :key="index" :data-column-priority="column.priority" :style="column.width ? { width: `${column.width}px` } : undefined" /></colgroup>
          <thead><tr>
            <th class="selection-column"><span v-if="orderingOpen">顺序</span><UiCheckbox v-else :model-value="allPageEndpointsSelected" :indeterminate="pageEndpointSelectionIndeterminate" :disabled="selectionAllMatching" aria-label="选择当前页全部协议服务" @update:model-value="toggleCurrentEndpointPage" /></th>
            <SortableHeader field="name" label="服务" :sort-field="effectiveSortField" :direction="effectiveSortDirection" pinned="start" @sort="setSort" />
            <SortableHeader field="node_id" label="部署方式 / 服务器" :sort-field="effectiveSortField" :direction="effectiveSortDirection" @sort="setSort" />
            <th>地址 / 内部端口</th><th>启用</th><th>用户 / 连接 / 流量</th><th data-column-priority="3">节点组</th>
            <SortableHeader field="multiplier" label="倍率" :sort-field="effectiveSortField" :direction="effectiveSortDirection" numeric :priority="3" @sort="setSort" />
            <th data-column-priority="3">最近使用</th><th class="table-action-column"><span class="sr-only">操作</span></th>
          </tr></thead>
          <tbody>
            <template v-for="(endpoint, index) in displayedEndpoints" :key="`${endpoint.service_kind || 'listener'}-${endpoint.id}`">
            <tr v-if="groupedByNode && isFirstNodeGroup(index)" class="protocol-group-row"><td :colspan="visibleProtocolColumnCount"><div class="protocol-group-content"><UiIcon name="nodes" /><strong v-overflow-title="endpoint.node_name || `VPS #${endpoint.node_id}`">{{ endpoint.node_name || `VPS #${endpoint.node_id}` }}</strong><span>节点 #{{ endpoint.node_id }}</span></div></td></tr>
            <tr :data-order-key="orderingOpen ? endpointOrderKey(endpoint) : undefined" :draggable="orderingOpen && !orderingLoading && !orderingSaving" :tabindex="orderingOpen ? 0 : undefined" :aria-label="orderingOpen ? `拖动整行排序 ${endpoint.name}，或按上下方向键` : undefined" :class="{ 'batch-selected': !orderingOpen && isEndpointSelected(endpointOrderKey(endpoint)), 'protocol-order-row': orderingOpen, 'protocol-order-drop-target': orderingDropKey === endpointOrderKey(endpoint) }" @dragstart="orderingOpen && startOrderingDrag($event, endpoint)" @dragend="stopOrderingDrag" @dragover="orderingOpen && allowOrderingDrop($event, endpoint)" @dragleave="orderingDropKey === endpointOrderKey(endpoint) && (orderingDropKey = '')" @drop="orderingOpen && dropOrderingOn($event, endpoint)" @keydown="handleOrderingRowKeydown($event, endpoint)">
              <td class="selection-column"><span v-if="orderingOpen" class="protocol-order-row-number">{{ orderingPosition(endpoint) }}</span><UiCheckbox v-else :model-value="isEndpointSelected(endpointOrderKey(endpoint))" :disabled="selectionAllMatching" :aria-label="`选择协议服务 ${endpoint.name}`" @update:model-value="toggleEndpointSelection(endpointOrderKey(endpoint), $event)" /></td>
              <td class="table-primary-column"><div class="cell-title"><EntityDetailButton :title="endpoint.name" :data-protocol-detail-trigger="endpoint.id" @click="openDetail(endpoint)">{{ endpoint.name }}</EntityDetailButton><span>{{ protocolLabel(endpoint.protocol) }} · #{{ endpoint.id }}<template v-if="endpoint.service_kind === 'forward'"> → {{ endpoint.forward?.endpoint_name || `#${endpoint.parent_protocol_id}` }}</template></span></div></td>
              <td class="protocol-node-column"><div class="cell-title"><RouterLink :to="adminContextLink('/admin/nodes', { node: String(endpoint.node_id) })">{{ endpoint.node_name || `VPS #${endpoint.node_id}` }}</RouterLink><span>{{ endpoint.service_kind === 'forward' ? (endpoint.forward?.deployment_mode === 'external' ? '外部入口' : '跳板转发') : '直接承载' }} · {{ endpoint.node_online ? '在线' : endpoint.node_last_seen_at ? '离线' : '未连接' }}</span></div></td>
              <td><div class="cell-title"><EndpointAddress :address="endpoint.address" :port="endpoint.public_port || endpoint.port" /><span>{{ endpoint.forward?.deployment_mode === 'external' ? '外部入口' : `内部端口 ${endpoint.port}` }}</span></div></td>
              <td><div class="protocol-status-control"><UiSwitch :model-value="endpoint.is_active" :disabled="isTogglePending(endpoint) || (!endpoint.forward && !endpoint.is_active && !endpoint.kernel_supported)" :title="!endpoint.forward && !endpoint.is_active && !endpoint.kernel_supported ? endpoint.kernel_unsupported_reason : undefined" :aria-label="`${endpoint.is_active ? '停用' : '启用'}协议服务 ${endpoint.name}`" @update:model-value="value => toggleEndpoint(endpoint, value)" /><div class="cell-title"><span v-if="isTogglePending(endpoint)" role="status">{{ toggleBusyKeys.has(`${endpoint.service_kind || 'listener'}:${endpoint.id}`) ? '正在提交' : isTogglePending(endpoint) ? '任务处理中' : '' }}</span><small v-if="endpoint.publication?.status === 'connections_pending'">配置已应用；旧连接撤权待核验</small><RouterLink v-else-if="!endpoint.forward && endpoint.latest_deployment?.status === 'failed' && endpoint.latest_deployment?.has_error" class="protocol-inline-error" :to="adminContextLink('/admin/operation-logs', { source: 'protocol_publish', protocol_endpoint_id: String(endpoint.id) })">发布失败 · 查看日志</RouterLink></div></div></td>
              <td>
                <div class="protocol-load" :title="endpoint.forward ? (endpoint.forward.tunnel_observed ? '隧道独立观测流量（入站口字节），订阅计费仍由落地协议规则控制' : '父协议汇总，包含所有共享入口') : undefined">
                  <strong><span><UiIcon name="users" />{{ formatNumber(endpoint.usage?.active_users) }}</span><span><UiIcon name="link" />{{ formatNumber(endpoint.usage?.active_flows) }}</span></strong>
                  <template v-if="endpoint.forward && endpoint.forward.deployment_mode !== 'external' && endpoint.forward.tunnel_observed">
                    <span class="protocol-load-traffic">隧道今日 {{ formatCompactBytes(endpoint.forward.tunnel_bytes_today) }}</span>
                    <span class="protocol-load-traffic">隧道累计 {{ formatCompactBytes(endpoint.forward.tunnel_bytes_total) }}</span>
                  </template>
                  <span v-else-if="endpoint.usage?.traffic_projection_pending" class="protocol-load-traffic">统计更新中</span>
                  <template v-else>
                    <span class="protocol-load-traffic">今日 {{ formatCompactBytes(endpoint.usage?.used_bytes_today) }}</span>
                    <span class="protocol-load-traffic">{{ endpoint.forward ? '落地累计' : '累计' }} {{ formatCompactBytes(endpoint.usage?.used_bytes_total) }}</span>
                  </template>
                </div>
              </td>
              <td data-column-priority="3"><TableText :value="endpoint.forward ? endpoint.forward.node_group_names?.join('、') || '未分配' : endpoint.node_group_memberships?.map(group=>group.name).join('、') || '未分配'" /></td>
              <td class="numeric-column" data-column-priority="3"><span v-if="endpoint.service_kind === 'forward'" class="protocol-multiplier-readonly">{{ formatMultiplierNumber(endpoint.multiplier_milli) }}</span><ProtocolMultiplierCell v-else :endpoint-id="endpoint.id" :multiplier-milli="endpoint.multiplier_milli" :name="endpoint.name" :disabled="orderingOpen" @saved="savedProtocolMultiplier" /></td>
              <td data-column-priority="3"><TimeBadge :value="endpoint.usage?.last_used_at" /></td>
              <td class="table-action-column"><RowActions v-if="endpoint.forward" :label="`${endpoint.name} 的操作`" :trigger-key="`protocol-${endpoint.id}`"><UiButton variant="ghost" size="sm" type="button" :data-protocol-detail-trigger="endpoint.id" :aria-label="`查看协议服务 ${endpoint.name}`" @click="openDetail(endpoint)"><UiIcon name="search" />查看</UiButton><UiButton size="sm" variant="ghost" type="button" :aria-label="`编辑协议服务 ${endpoint.name}`" @click="openEdit(endpoint)"><UiIcon name="edit" />编辑</UiButton><UiButton size="sm" variant="danger" type="button" @click="removeEndpoint(endpoint)"><UiIcon name="trash" />删除</UiButton></RowActions><RowActions v-else :label="`${endpoint.name} 的操作`" :trigger-key="`protocol-${endpoint.id}`"><UiButton variant="ghost" size="sm" type="button" :data-protocol-detail-trigger="endpoint.id" :loading="detailLoadingID === endpoint.id" :aria-label="`查看协议服务 ${endpoint.name}`" @click="openDetail(endpoint)"><UiIcon name="search" />查看</UiButton><UiButton variant="ghost" size="sm" type="button" :aria-label="`编辑协议服务 ${endpoint.name}`" @click="openEdit(endpoint)"><UiIcon name="edit" />编辑</UiButton><UiButton variant="ghost" size="sm" type="button" :aria-label="`为 ${endpoint.name} 添加转发入口`" @click="openAddRelay(endpoint)"><UiIcon name="plus" />添加转发</UiButton><UiButton variant="ghost" size="sm" type="button" :disabled="!endpoint.kernel_supported" :title="endpoint.kernel_unsupported_reason" :aria-label="`复制协议服务 ${endpoint.name}`" @click="openCopy(endpoint)"><UiIcon name="copy" />复制</UiButton><UiButton as-child variant="ghost" size="sm" v-if="endpoint.latest_deployment?.has_error"><RouterLink :aria-label="`查看协议服务 ${endpoint.name} 的失败日志`" :to="adminContextLink('/admin/operation-logs', { source: 'protocol_publish', protocol_endpoint_id: String(endpoint.id) })"><UiIcon name="terminal" />日志</RouterLink></UiButton><UiButton variant="secondary" size="sm" type="button" :disabled="!endpoint.kernel_supported" :title="endpoint.kernel_unsupported_reason" :loading="deployingID === endpoint.id" :aria-label="`发布协议服务 ${endpoint.name}`" @click="deploy(endpoint)"><UiIcon name="play" />发布</UiButton><UiButton variant="ghost" size="sm" type="button" :disabled="endpoint.usage?.traffic_projection_pending" :title="endpoint.usage?.traffic_projection_pending ? '流量统计正在更新' : undefined" @click="openUsageReset(endpoint, true)"><UiIcon name="refresh" />重置流量</UiButton><UiButton variant="danger" size="sm" type="button" @click="removeEndpoint(endpoint)"><UiIcon name="trash" />删除</UiButton></RowActions></td>
            </tr>
            </template>
          </tbody>
      </DataTable>
      <EmptyState v-else-if="!initialLoading && !loading" icon="activity" :title="filters.q || filters.protocol || filters.active || filters.node || filters.group || filters.deployment || serviceKind !== 'all' ? '没有匹配服务' : '还没有协议服务'" :description="filters.q || filters.protocol || filters.active || filters.node || filters.group || filters.deployment || serviceKind !== 'all' ? '调整或清除筛选条件后重试。' : '选择一台 VPS，填写连接参数后即可创建。'"><template #actions><UiButton v-if="!filters.q && !filters.protocol && !filters.active && !filters.node && !filters.group && !filters.deployment && serviceKind === 'all'" type="button" @click="openCreate()"><UiIcon name="plus" />创建协议服务</UiButton></template></EmptyState>
      <template #footer><TablePager variant="stripe" :total="total" :offset="offset" :limit="limit" :loading="loading" @change="changePage" /></template>
    </DataWorkbench>

    <details class="protocol-guidance">
      <summary><UiIcon name="info" />Mieru / Hysteria2 / AnyTLS 用户凭证规则<UiIcon name="chevron" /></summary>
      <p>尚无有效订阅凭证时，服务配置可正常保存和发布，暂不启动监听；订阅开通后自动生成用户凭证并发布，最后一个有效凭证失效后停止监听。</p>
    </details>

    <DetailDrawer :open="Boolean(selectedEndpointDetail)" :title="selectedEndpointDetail?.name || '协议服务详情'" :description="selectedEndpointSummary ? `${selectedEndpointSummary.node_name || `VPS #${selectedEndpointSummary.node_id}`} · ${selectedEndpointSummary.address}:${selectedEndpointSummary.public_port || selectedEndpointSummary.port}` : ''" :return-focus-selector="selectedEndpointDetail ? `[data-row-action-trigger='protocol-${selectedEndpointDetail.id}']` : ''" @close="closeDetail">
      <main v-if="selectedEndpointDetail" class="stack protocol-detail">
        <PageAlert v-if="!selectedEndpointDetail.forward && !selectedEndpointDetail.kernel_supported" tone="warning" title="当前内核无法使用此协议">
          {{ selectedEndpointDetail.kernel_unsupported_reason }} 该记录仅保留供查看；如仍处于启用状态，请编辑并将其停用。
        </PageAlert>
        <section class="detail-status-strip" aria-label="协议服务状态">
          <StatusBadge :tone="selectedEndpointDetail.is_active ? 'success' : 'neutral'" :icon="selectedEndpointDetail.is_active ? 'check' : 'minus'">{{ selectedEndpointDetail.is_active ? '已启用' : '已停用' }}</StatusBadge>
          <StatusBadge tone="info" icon="activity">{{ selectedEndpointDetail.forward ? `端口转发 · ${protocolLabel(selectedEndpointDetail.protocol)}` : protocolLabel(selectedEndpointDetail.protocol) }}</StatusBadge>
          <StatusBadge v-if="selectedEndpointDetail.forward" tone="neutral">{{ selectedEndpointDetail.forward.deployment_mode === 'external' ? '外部转发' : 'Zero 转发' }}</StatusBadge>
        </section>
        <div v-if="selectedEndpointSummary" class="protocol-mobile-detail-actions" aria-label="协议服务操作">
          <UiButton variant="secondary" size="sm" type="button" @click="editSelectedEndpoint"><UiIcon name="edit" />编辑服务</UiButton>
          <template v-if="!selectedEndpointDetail.forward">
            <UiButton variant="secondary" size="sm" type="button" @click="addRelayForSelectedEndpoint"><UiIcon name="plus" />添加转发入口</UiButton>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!selectedEndpointDetail.kernel_supported" :title="selectedEndpointDetail.kernel_unsupported_reason" @click="copySelectedEndpoint"><UiIcon name="copy" />复制配置</UiButton>
            <UiButton as-child variant="ghost" size="sm" v-if="selectedEndpointSummary.latest_deployment?.has_error"><RouterLink :to="adminContextLink('/admin/operation-logs', { source: 'protocol_publish', protocol_endpoint_id: String(selectedEndpointSummary.id) })"><UiIcon name="terminal" />发布记录</RouterLink></UiButton>
            <UiButton variant="secondary" size="sm" type="button" :disabled="!selectedEndpointDetail.kernel_supported" :title="selectedEndpointDetail.kernel_unsupported_reason" :loading="deployingID === selectedEndpointSummary.id" @click="deploy(selectedEndpointSummary)"><UiIcon name="play" />发布配置</UiButton>
          </template>
          <UiButton v-else variant="danger" size="sm" type="button" @click="removeEndpoint(selectedEndpointSummary)"><UiIcon name="trash" />删除服务</UiButton>
        </div>
        <section v-if="selectedEndpointDetail.forward" class="panel detail-facts">
          <div><span>承载方式</span><strong>{{ selectedEndpointDetail.forward.deployment_mode === 'external' ? '外部转发（仅登记入口）' : (selectedEndpointSummary?.node_name || `VPS #${selectedEndpointDetail.node_id}`) }}</strong></div>
          <div><span>目标落地服务</span><strong>{{ selectedEndpointDetail.forward.endpoint_name || `协议 #${selectedEndpointDetail.parent_protocol_id}` }}</strong></div>
          <div><span>对外入口</span><strong class="mono">{{ selectedEndpointDetail.address }}:{{ selectedEndpointDetail.public_port || selectedEndpointDetail.port }}</strong></div>
          <div><span>监听端口</span><strong>{{ selectedEndpointDetail.forward.deployment_mode === 'external' ? '外部维护' : `${selectedEndpointDetail.forward.listen_address || '0.0.0.0'}:${formatNumber(selectedEndpointDetail.port)}` }}</strong></div>
          <div><span>传输方式</span><strong>{{ selectedEndpointDetail.forward.network === 'tcp' ? '仅 TCP' : 'TCP 与 UDP' }}</strong></div>
          <div><span>转发出口</span><strong>{{ selectedEndpointDetail.forward.deployment_mode === 'external' ? '外部维护' : selectedEndpointDetail.forward.proxy_pool_id ? `共享代理池 #${selectedEndpointDetail.forward.proxy_pool_id}` : selectedEndpointDetail.forward.has_path ? '独立代理路径' : '直连落地' }}</strong></div>
          <div><span>计费倍率</span><strong>{{ formatMultiplierNumber(selectedEndpointDetail.multiplier_milli) }}×（跟随落地服务）</strong></div>
          <div><span>关联节点组</span><strong>{{ selectedEndpointDetail.forward.node_group_names?.join('、') || '未分配' }}</strong></div>
          <div><span>今日流量</span><strong>{{ selectedEndpointDetail.forward.tunnel_observed ? formatBytes(selectedEndpointDetail.forward.tunnel_bytes_today) : formatBytes(selectedEndpointDetail.usage?.used_bytes_today) }}</strong></div>
          <div><span>累计流量</span><strong>{{ selectedEndpointDetail.forward.tunnel_observed ? formatBytes(selectedEndpointDetail.forward.tunnel_bytes_total) : formatBytes(selectedEndpointDetail.usage?.used_bytes_total) }}</strong></div>
        </section>
        <section v-else class="panel detail-facts">
          <div><span>承载节点</span><RouterLink :to="adminContextLink('/admin/nodes', { node: String(selectedEndpointDetail.node_id) })">{{ selectedEndpointSummary?.node_name || `VPS #${selectedEndpointDetail.node_id}` }}</RouterLink></div>
          <div><span>对外入口</span><strong class="mono">{{ selectedEndpointDetail.address }}:{{ selectedEndpointDetail.public_port || selectedEndpointDetail.port }}</strong></div>
          <div><span>监听端口</span><strong>{{ formatNumber(selectedEndpointDetail.port) }}</strong></div>
          <div><span>流量出口</span><strong>{{ selectedEndpointDetail.egress_protocol ? protocolLabel(selectedEndpointDetail.egress_protocol) : 'Direct' }}</strong></div>
          <div><span>计费倍率</span><strong>{{ formatMultiplierNumber(selectedEndpointDetail.multiplier_milli) }}×</strong></div>
          <div><span>活跃用户</span><strong>{{ formatNumber(selectedEndpointDetail.usage?.active_users) }}</strong></div>
          <div><span>活跃连接</span><strong>{{ formatNumber(selectedEndpointDetail.usage?.active_flows) }}</strong></div>
          <div><span>活跃凭证</span><strong>{{ formatNumber(selectedEndpointDetail.usage?.active_credentials) }}</strong></div>
          <div><span>今日流量</span><strong>{{ selectedEndpointDetail.usage?.traffic_projection_pending ? '统计更新中' : formatBytes(selectedEndpointDetail.usage?.used_bytes_today) }}</strong></div>
          <div><span>累计流量</span><strong>{{ selectedEndpointDetail.usage?.traffic_projection_pending ? '统计更新中' : formatBytes(selectedEndpointDetail.usage?.used_bytes_total) }}</strong></div>
          <div><span>统计起点</span><TimeBadge :value="selectedEndpointDetail.usage?.reset_at" /></div>
          <div><span>最近使用</span><TimeBadge :value="selectedEndpointDetail.usage?.last_used_at" /></div>
          <div><span>最后更新</span><TimeBadge :value="selectedEndpointDetail.updated_at" /></div>
        </section>
        <section v-if="!selectedEndpointDetail.forward" class="panel deployment-history">
          <header class="panel-header"><div><h2>流量统计周期</h2><p>{{ selectedEndpointDetail.usage?.traffic_projection_pending ? '流量统计正在更新，已结算流量不受影响；更新完成后可重置统计。' : '重置只重新计算累计流量。' }}</p></div><UiButton variant="secondary" size="sm" type="button" :disabled="selectedEndpointDetail.usage?.traffic_projection_pending" @click="openUsageReset(selectedEndpointDetail)">重置统计</UiButton></header>
          <PageAlert v-if="usageResetsError" tone="danger" title="统计周期加载失败">{{ usageResetsError }}</PageAlert>
          <DataTable v-if="usageResets.length" caption="协议服务流量统计周期" :row-count="usageResets.length" :min-width="580">
            <thead><tr><th>重置时间</th><th>上期用量</th><th>原因</th></tr></thead>
            <tbody><tr v-for="item in usageResets" :key="item.id"><td><TimeBadge :value="item.reset_at" /></td><td>{{ formatBytes(item.period_used_bytes) }}</td><td>{{ item.reason }}</td></tr></tbody>
          </DataTable>
          <p v-else-if="!usageResetsLoading && !usageResetsError" class="text-muted">暂无重置记录。</p>
        </section>
        <section v-if="!selectedEndpointDetail.forward" class="panel deployment-history">
          <header class="panel-header"><div><h2>发布任务记录</h2><p>仅供排查发布任务；记录可能被清理，不代表协议当前状态。</p></div><UiButton as-child variant="ghost" size="sm"><RouterLink :to="adminContextLink('/admin/runtime-jobs', { queue: 'node_publish' })">查看任务队列</RouterLink></UiButton></header>
          <PageAlert v-if="deploymentError" tone="danger" title="发布历史加载失败">{{ deploymentError }}</PageAlert>
          <DataTable v-if="deployments.length" caption="协议服务发布历史" :row-count="deploymentTotal" :min-width="760">
            <thead>
              <tr>
                <th class="table-primary-column">发布</th>
                <th>状态</th>
                <th>输出摘要</th>
                <th data-column-priority="2">开始时间</th>
                <th data-column-priority="2">完成时间</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="item in deployments" :key="item.id">
                <td class="table-primary-column">
                  <div class="cell-title"><strong>#{{ item.id }}</strong><span>修订 {{ formatNumber(item.config_revision) }}</span></div>
                </td>
                <td><StatusBadge :tone="deploymentTone(item.status)" :icon="deploymentIcon(item.status)">{{ deploymentLabel(item.status) }}</StatusBadge></td>
                <td><p v-if="deploymentSummary(item)" class="deployment-output">{{ deploymentSummary(item) }}</p><span v-else>—</span></td>
                <td data-column-priority="2"><TimeBadge :value="item.started_at || item.created_at" /></td>
                <td data-column-priority="2"><TimeBadge :value="item.finished_at" /></td>
              </tr>
            </tbody>
          </DataTable>
          <EmptyState v-else-if="!deploymentLoading && !deploymentError" icon="activity" title="当前没有保留的发布记录" description="历史记录可能已清理；请以服务启用状态和实际负载判断协议，并在任务队列查看待处理发布。" />
          <TablePager :total="deploymentTotal" :offset="deploymentOffset" :limit="deploymentLimit" :loading="deploymentLoading" @change="changeDeploymentPage" />
        </section>
      </main>
    </DetailDrawer>

    <ModalDialog :open="Boolean(usageResetTarget)" title="重置协议流量" :description="usageResetTarget ? `「${usageResetTarget.name}」的累计流量将从零开始统计。` : ''" :busy="usageResetSaving" :return-focus-selector="usageResetTarget?.returnFocusSelector" initial-focus-selector="#usage-reset-reason" @close="usageResetTarget = null">
      <div class="stack">
        <FormField v-slot="{ controlAttrs }" label="重置原因" name="usage-reset-reason" required><UiInput v-model.trim="usageResetReason" v-bind="controlAttrs" maxlength="255" placeholder="例如更换服务器" /></FormField>
        <PageAlert v-if="usageResetError" tone="danger" title="无法重置统计">{{ usageResetError }}</PageAlert>
      </div>
      <template #footer="{ requestClose }"><UiButton variant="secondary" type="button" :disabled="usageResetSaving" @click="requestClose">取消</UiButton><UiButton type="button" :disabled="!usageResetReason.trim()" :loading="usageResetSaving" @click="saveUsageReset">确认重置</UiButton></template>
    </ModalDialog>

    <ModalDialog :open="editorOpen" :dirty="editorState.dirty.value" :title="form.id ? '编辑协议服务' : copySourceID ? '复制协议配置' : '创建协议服务'" :description="isForwardForm ? '配置中转入口与转发路径，自动继承落地服务认证与计费。' : '配置服务协议、承载 VPS 与对外入口，保存后自动发布到节点。'" presentation="sheet" size="lg" :busy="saving" :return-focus-selector="!form.id && !copySourceID ? '[data-testid=protocol-create]' : undefined" @close="closeEditor">
      <form id="protocol-form" ref="protocolFormElement" class="protocol-editor" novalidate @submit.prevent="save">
        <UiStepNav :steps="wizardSteps" :current="editorStep" :max-step="form.id ? 3 : editorStep" label="协议服务配置步骤" @select="goToStep" />
        <PageAlert v-if="editorErrors.formError.value || editorError" tone="danger" :title="editorErrors.formError.value || editorError" />
        <PageAlert v-if="!isForwardForm && !selectedProtocolCapability.supported" tone="warning" title="当前内核不支持所选协议">
          {{ selectedProtocolCapability.reason }}<template v-if="form.id"> 此历史记录只能在关闭“启用服务”后保存，以便从节点配置中移除。</template>
        </PageAlert>

        <section v-if="editorStep === 1" class="wizard-panel">
          <section class="protocol-form-section" aria-labelledby="protocol-service-heading">
            <header class="protocol-section-head">
              <h3 id="protocol-service-heading">服务信息</h3>
              <p>{{ isForwardForm ? '设置中转线路名称与承载跳板 VPS。' : '定义服务名称、协议类型与承载 VPS。' }}</p>
            </header>
            <div class="form-grid">
              <FormField v-slot="{ controlAttrs }" label="服务名称" name="protocol-name" :error="editorErrors.fields.name" required :full="isForwardForm">
                <UiInput v-model.trim="form.name" v-bind="controlAttrs" :placeholder="isForwardForm ? '例如广港专线 01' : '例如香港 VLESS 01'" />
              </FormField>
              <template v-if="!isForwardForm">
                <FormField v-slot="{ controlAttrs }" label="协议类型" name="protocol-type" :hint="form.id ? '创建新服务可使用其他协议。' : ''" :error="editorErrors.fields.protocol" required>
                  <UiSelect v-model="form.protocol" v-bind="controlAttrs" :options="protocolOptions" :disabled="Boolean(form.id)" @change="handleProtocolChange" />
                </FormField>
                <FormField v-slot="{ controlAttrs }" label="承载 VPS" name="protocol-node" :hint="form.id ? '协议配置可切换承载 VPS。' : ''" :error="editorErrors.fields.node_id" required full>
                  <NodeLookup v-model="form.node_id" v-bind="controlAttrs" @select="handleNodeSelect" />
                </FormField>
                <PageAlert v-if="selectedNode?.is_enabled === false" class="field-full" tone="warning" title="所选 VPS 已停用" />
              </template>
              <template v-else>
                <FormField v-slot="{ controlAttrs }" label="托管跳板转发" name="protocol-managed-relay" :hint="form.deployment_mode === 'managed' ? '由 Zero 在下方选定的跳板 VPS 自动监听并转发至落地服务。' : '仅登记外部入口地址与端口，不在 VPS 下发 Zero 监听配置。'" full>
                  <UiSwitch :model-value="form.deployment_mode === 'managed'" v-bind="controlAttrs" @update:model-value="form.deployment_mode = $event ? 'managed' : 'external'" />
                </FormField>
                <FormField v-if="form.deployment_mode === 'managed'" v-slot="{ controlAttrs }" label="跳板 VPS" name="protocol-node" :error="editorErrors.fields.node_id" required full>
                  <NodeLookup v-model="form.node_id" v-bind="controlAttrs" @select="handleNodeSelect" />
                </FormField>
                <PageAlert v-if="form.deployment_mode === 'managed' && selectedNode?.is_enabled === false" class="field-full" tone="warning" title="所选跳板 VPS 已停用" />
              </template>
              <div v-if="!copySourceID && (!form.id || isForwardForm)" class="protocol-form-secondary field-full">
                <FormField v-slot="{ controlAttrs }" label="关联落地服务（可选）" name="protocol-parent-endpoint" :hint="isForwardForm ? '将继承所选服务的协议、认证与计费倍率。' : '留空即在本节点独立运行协议；选择已有服务即为其创建转发入口。'" :error="forwardLandingError || editorErrors.fields.endpoint_id || editorErrors.fields.parent_protocol_id" full>
                  <UiSelect v-model="form.parent_protocol_id" v-bind="controlAttrs" :options="parentServiceSelectOptions" :disabled="forwardLandingLoading || Boolean(form.id)" />
                </FormField>
              </div>
            </div>
          </section>
          <section class="protocol-form-section" aria-labelledby="protocol-public-heading">
            <header class="protocol-section-head">
              <h3 id="protocol-public-heading">对外入口</h3>
              <p>下发到用户订阅的客户端连接地址与端口。</p>
            </header>
            <div class="form-grid">
              <FormField v-slot="{ controlAttrs }" label="对外地址" name="protocol-address" :error="editorErrors.fields.address" required>
                <div class="input-with-action">
                  <UiInput v-model.trim="form.address" v-bind="controlAttrs" autocapitalize="off" spellcheck="false" placeholder="客户端使用的域名或公网 IP" />
                  <UiButton v-if="(!isForwardForm || form.deployment_mode === 'managed') && selectedNode?.address && form.address !== selectedNode.address" variant="secondary" type="button" @click="useNodeAddress">使用节点地址</UiButton>
                </div>
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="客户端连接端口" name="protocol-public-port" :error="editorErrors.fields.public_port" required>
                <PortInput v-model="form.public_port" v-bind="controlAttrs" />
              </FormField>
            </div>
          </section>
          <section v-if="!isForwardForm || form.deployment_mode === 'managed'" class="protocol-form-section" aria-labelledby="protocol-listen-heading">
            <header class="protocol-section-head">
              <h3 id="protocol-listen-heading">VPS 监听</h3>
              <p>Zero 内核在承载 VPS 本机绑定的监听地址与端口。</p>
            </header>
            <div class="form-grid">
              <FormField v-slot="{ controlAttrs }" label="监听地址" name="protocol-listen-address" :hint="form.listen_address === '::' ? '使用 IPv6 通配地址；是否同时接收 IPv4 取决于 VPS 系统设置。' : ''" :error="editorErrors.fields.listen_address" required>
                <UiInput v-model.trim="form.listen_address" v-bind="controlAttrs" autocapitalize="off" spellcheck="false" placeholder="::" />
              </FormField>
              <FormField v-slot="{ controlAttrs }" label="服务监听端口" name="protocol-port" :error="editorErrors.fields.port" required>
                <PortInput v-model="form.port" v-bind="controlAttrs" />
              </FormField>
            </div>
          </section>
        </section>

        <section v-else-if="editorStep === 2" class="wizard-panel">
          <div v-if="isForwardForm" class="form-grid">
            <FormField v-slot="{ controlAttrs }" label="传输协议" name="protocol-forward-network" :error="editorErrors.fields.network">
              <UiSelect v-model="form.forward_network" v-bind="controlAttrs" :options="[{ label: 'TCP 与 UDP', value: 'tcp_udp' }, { label: '仅 TCP', value: 'tcp' }]" />
            </FormField>
            <template v-if="form.deployment_mode === 'managed'">
              <FormField v-slot="{ controlAttrs }" label="转发出口路径" name="protocol-forward-path">
                <UiSelect v-model="form.forward_path_mode" v-bind="controlAttrs" :options="forwardPathOptions" />
              </FormField>
              <ProxyPoolSelectorField
                v-if="form.forward_path_mode === 'pool'"
                class="field-full"
                v-model:pool-id="form.egress_proxy_pool_id"
                v-model:selector="form.egress_pool_selector"
                :require-udp="form.forward_network !== 'tcp'"
                :error="editorErrors.fields.proxy_pool_id || editorErrors.fields.egress_proxy_pool_id"
                :selector-error="editorErrors.fields.proxy_pool_selector || editorErrors.fields.egress_pool_selector"
                id-prefix="protocol-forward-egress"
              />
            </template>
            <p v-else class="protocol-form-note field-full">外部转发仅在面板登记入口地址并生成订阅，不在节点上生成 Zero 监听配置。</p>
          </div>
          <div v-else class="form-grid">
            <template v-if="!usesManagedCredentials && form.protocol !== 'mieru'">
              <FormField v-slot="{ controlAttrs }" label="连接密码" name="protocol-password" :error="editorErrors.fields['structured.password']" full required><div class="input-with-action"><UiInput v-model="structured.password" v-bind="controlAttrs" type="password" autocomplete="new-password" /><UiButton variant="secondary" type="button" @click="structured.password = randomSecret()">重新生成</UiButton></div></FormField>
            </template>
            <p v-else class="protocol-form-note field-full">用户凭证由订阅自动生成。</p>
            <FormField v-if="form.protocol === 'vmess'" v-slot="{ controlAttrs }" label="VMess 加密方式"><UiSelect v-model="structured.cipher" v-bind="controlAttrs" :options="vmessCipherOptions" /></FormField>
            <FormField v-if="form.protocol === 'shadowsocks'" v-slot="{ controlAttrs }" label="Shadowsocks 加密方式"><UiSelect v-model="structured.cipher" v-bind="controlAttrs" :options="shadowsocksCipherOptions" /></FormField>
            <FormField v-if="form.protocol === 'vless'" v-slot="{ controlAttrs }" label="传输安全"><UiSelect v-model="structured.security" v-bind="controlAttrs" :options="securityOptions" /></FormField>
            <FormField v-if="supportsSelectableTransport" v-slot="{ controlAttrs }" label="传输方式" :hint="form.protocol === 'vless' && structured.security === 'reality' ? 'Reality 仅支持原始 TCP。' : 'TCP 不添加额外封装；附加传输方式会同步写入服务端及订阅客户端。'"><UiSelect v-model="structured.transport" v-bind="controlAttrs" :options="effectiveTransportOptions" /></FormField>
            <FormField v-if="supportsSelectableTransport && ['ws', 'h2', 'http_upgrade', 'split_http'].includes(structured.transport)" v-slot="{ controlAttrs }" label="传输路径" name="protocol-transport-path" :error="editorErrors.fields['structured.transport_path']" required><UiInput v-model.trim="structured.transport_path" v-bind="controlAttrs" placeholder="/proxy" /></FormField>
            <FormField v-if="supportsSelectableTransport && ['h2', 'http_upgrade', 'split_http'].includes(structured.transport)" v-slot="{ controlAttrs }" label="传输 Host（可选）" name="protocol-transport-host" hint="留空表示不强制匹配 Host。"><UiInput v-model.trim="structured.transport_host" v-bind="controlAttrs" placeholder="cdn.example.com" /></FormField>
            <FormField v-if="form.protocol === 'vless' && structured.transport === 'split_http'" v-slot="{ controlAttrs }" label="XHTTP 模式"><UiSelect v-model="structured.split_http_mode" v-bind="controlAttrs" :options="[{ label: 'auto（自动）', value: 'auto' }, { label: 'packet-up', value: 'packet-up' }, { label: 'stream-up', value: 'stream-up' }, { label: 'stream-one', value: 'stream-one' }]" /></FormField>
            <FormField v-if="supportsSelectableTransport && structured.transport === 'grpc'" v-slot="{ controlAttrs }" label="gRPC Service Name" name="protocol-grpc-service-name" :error="editorErrors.fields['structured.grpc_service_name']" required><UiInput v-model.trim="structured.grpc_service_name" v-bind="controlAttrs" placeholder="zboard" /></FormField>
            <template v-if="form.protocol === 'tuic'">
              <FormField v-slot="{ controlAttrs }" label="拥塞控制"><UiSelect v-model="structured.congestion_control" v-bind="controlAttrs" :options="[{ label: 'BBR（推荐）', value: 'bbr' }, { label: 'Cubic', value: 'cubic' }, { label: 'NewReno', value: 'new_reno' }]" /></FormField>
              <FormField v-slot="{ controlAttrs }" label="UDP 中继模式"><UiSelect v-model="structured.udp_relay_mode" v-bind="controlAttrs" :options="[{ label: 'native（原生）', value: 'native' }, { label: 'quic', value: 'quic' }]" /></FormField>
              <FormField v-slot="{ controlAttrs }" label="ALPN" hint="多个 ALPN 用逗号分隔，默认 h3。"><UiInput v-model.trim="structured.alpn" v-bind="controlAttrs" placeholder="h3" /></FormField>
              <FormField label="0-RTT 握手"><div class="check-field"><UiCheckbox v-model="structured.zero_rtt_handshake" /><span>启用 Zero-RTT 握手</span></div></FormField>
            </template>
            <template v-if="form.protocol === 'vless' && structured.security === 'reality'">
              <div class="field-full"><UiButton variant="secondary" type="button" :loading="realityKeyBusy" @click="regenerateRealityKeys">重新生成密钥</UiButton></div>
              <FormField v-slot="{ controlAttrs }" label="一键场景模板" hint="模板填入预设 SNI、客户端指纹及新密钥；域名是否适合当前 VPS，可用下方在线探测确认。" full><div class="input-with-action"><UiSelect v-model="realityPreset" v-bind="controlAttrs" :options="realityPresetOptions" /><UiButton variant="secondary" type="button" :loading="realityTemplateBusy" @click="applyRealityTemplate">应用模板</UiButton></div></FormField>
              <FormField v-slot="{ controlAttrs }" label="伪装域名（SNI）" name="protocol-reality-server-name" :error="editorErrors.fields['structured.reality_server_name']" required><div class="input-with-action"><UiInput v-model.trim="structured.reality_server_name" v-bind="controlAttrs" placeholder="输入域名或从 VPS 探测选择" /><UiButton variant="secondary" :disabled="!form.node_id" @click="realityProbeOpen = !realityProbeOpen">探测伪装域名</UiButton></div></FormField>
              <RealityDomainProbe v-if="realityProbeOpen" class="field-full" :node-id="form.node_id" :node-name="selectedNode?.name" @select="structured.reality_server_name = $event" @close="realityProbeOpen = false" />
              <FormField v-slot="{ controlAttrs }" label="Short ID" name="protocol-reality-short-id" hint="2–16 位偶数长度十六进制字符串。" :error="editorErrors.fields['structured.reality_short_id']" required><UiInput v-model.trim="structured.reality_short_id" v-bind="controlAttrs" class="mono" /></FormField>
              <FormField v-slot="{ controlAttrs }" label="客户端指纹"><UiSelect v-model="structured.reality_fingerprint" v-bind="controlAttrs" :options="realityFingerprintOptions" /></FormField>
              <FormField v-slot="{ controlAttrs }" label="Reality 公钥" full><UiInput v-model.trim="structured.reality_public_key" v-bind="controlAttrs" class="mono" readonly /></FormField>
              <FormField v-slot="{ controlAttrs }" label="Reality 私钥" full><UiInput v-model.trim="structured.reality_private_key" v-bind="controlAttrs" class="mono" type="password" readonly /></FormField>
            </template>
            <template v-if="usesTLS">
              <AnytlsWizardHelper
                v-if="form.protocol === 'anytls'"
                class="field-full"
                :address="form.address"
                :public-port="form.public_port"
                :managed-certificate-id="form.managed_certificate_id"
                :managed-certificates="managedCertificates"
                :cert-path="structured.cert_path"
                :key-path="structured.key_path"
                :server-name="structured.server_name"
                :padding-scheme-text="structured.anytls_padding_scheme"
                :idle-check-interval-secs="structured.anytls_idle_check_interval_secs"
                :idle-timeout-secs="structured.anytls_idle_timeout_secs"
                :min-idle-session="structured.anytls_min_idle_session"
                @apply="applyAnytlsRecommendation"
              />
              <FormField v-slot="{ controlAttrs }" label="TLS 证书来源" name="protocol-managed-certificate" :error="editorErrors.fields.managed_certificate_id" hint="选择本节点已签发证书；续期后会自动重新发布完整节点配置。" full><UiSelect v-model="form.managed_certificate_id" v-bind="controlAttrs" :options="managedCertificateOptions" /></FormField>
              <FormField v-if="!form.managed_certificate_id" v-slot="{ controlAttrs }" label="证书文件路径" name="protocol-cert-path" :error="editorErrors.fields['structured.cert_path']" :required="requiresTLSFiles"><UiInput v-model.trim="structured.cert_path" v-bind="controlAttrs" placeholder="/etc/zero/tls/cert.pem" /></FormField>
              <FormField v-if="!form.managed_certificate_id" v-slot="{ controlAttrs }" label="私钥文件路径" name="protocol-key-path" :error="editorErrors.fields['structured.key_path']" :required="requiresTLSFiles"><UiInput v-model.trim="structured.key_path" v-bind="controlAttrs" placeholder="/etc/zero/tls/key.pem" /></FormField>
              <FormField v-if="form.protocol !== 'hysteria2'" v-slot="{ controlAttrs }" :label="form.protocol === 'trojan' ? 'TLS 域名（SNI）' : form.protocol === 'anytls' ? '证书域名（SNI）' : '证书域名'" name="protocol-server-name" :error="editorErrors.fields['structured.server_name']" hint="通常与对外地址一致；使用 IP 连接时请填写证书对应域名。" full><UiInput v-model.trim="structured.server_name" v-bind="controlAttrs" :placeholder="form.address || 'edge.example.com'" /></FormField>
              <p v-if="managedCertificateOptions.length <= 1" class="protocol-form-note field-full">本节点暂无可选证书。可在 <RouterLink to="/admin/certificates">免费证书</RouterLink> 页面申请。</p>
              <details v-if="form.protocol === 'anytls'" class="field-full protocol-mtls-panel" :open="hasAnytlsAdvancedConfig || hasAnytlsAdvancedError" data-testid="anytls-advanced-panel">
                <summary>AnyTLS 高级参数（可选，留空沿用内核默认）</summary>
                <div class="form-grid" style="margin-top:10px">
                  <FormField
                    v-slot="{ controlAttrs }"
                    label="服务端填充方案（padding_scheme）"
                    name="protocol-anytls-padding-scheme"
                    :error="editorErrors.fields['structured.anytls_padding_scheme']"
                    hint="作用端：服务端（仅下发至节点，绝不写入用户订阅）。每行一条 key=value 规则，必须包含 stop=<N>；留空沿用内核默认。"
                    full
                  >
                    <UiTextarea
                      v-model="structured.anytls_padding_scheme"
                      v-bind="controlAttrs"
                      rows="4"
                      spellcheck="false"
                      placeholder="stop=8&#10;0=30-30&#10;1=100-400"
                    />
                  </FormField>
                  <FormField
                    v-slot="{ controlAttrs }"
                    label="空闲会话检查间隔（秒）"
                    name="protocol-anytls-idle-check-interval"
                    :error="editorErrors.fields['structured.anytls_idle_check_interval_secs']"
                    hint="作用端：客户端 · 单位：秒（1–31536000）。留空沿用内核默认（30 秒）；按客户端格式能力导出至 Zero / Clash / sing-box。"
                  >
                    <UiInput v-model.trim="structured.anytls_idle_check_interval_secs" v-bind="controlAttrs" type="number" min="1" placeholder="30（默认）" />
                  </FormField>
                  <FormField
                    v-slot="{ controlAttrs }"
                    label="空闲会话超时（秒）"
                    name="protocol-anytls-idle-timeout"
                    :error="editorErrors.fields['structured.anytls_idle_timeout_secs']"
                    hint="作用端：客户端 · 单位：秒（1–31536000）。留空沿用内核默认（30 秒）；按客户端格式能力导出至 Zero / Clash / sing-box。"
                  >
                    <UiInput v-model.trim="structured.anytls_idle_timeout_secs" v-bind="controlAttrs" type="number" min="1" placeholder="30（默认）" />
                  </FormField>
                  <FormField
                    v-slot="{ controlAttrs }"
                    label="最少空闲会话数（个）"
                    name="protocol-anytls-min-idle-session"
                    :error="editorErrors.fields['structured.anytls_min_idle_session']"
                    hint="作用端：客户端 · 单位：个（0–4096）。留空沿用内核默认（0）；按客户端格式能力导出至 Zero / Clash / sing-box。"
                    full
                  >
                    <UiInput v-model.trim="structured.anytls_min_idle_session" v-bind="controlAttrs" type="number" min="0" max="4096" placeholder="0（默认）" />
                  </FormField>
                </div>
              </details>
              <details class="field-full protocol-mtls-panel" :open="hasMtlsConfig || Boolean(editorErrors.fields['structured.mtls'])">
                <summary>零信任入站 mTLS 与 CRL 吊销列表（可选）</summary>
                <div class="form-grid" style="margin-top:10px">
                  <PageAlert v-if="editorErrors.fields['structured.mtls']" class="field-full" tone="danger" :title="editorErrors.fields['structured.mtls']" />
                  <FormField label="强制客户端证书（require_client_cert）" full>
                    <div class="check-field"><UiCheckbox v-model="structured.tls_require_client_cert" /><span>要求客户端在 TLS 握手时提供受信任的客户端证书</span></div>
                  </FormField>
                  <FormField v-slot="{ controlAttrs }" label="客户端 CA 证书路径（client_ca_paths）" name="protocol-tls-client-ca-paths" hint="每行或逗号分隔一个 PEM CA 路径；启用 mTLS / CRL / SPIFFE 白名单时必填。" full>
                    <UiTextarea v-model="structured.tls_client_ca_paths" v-bind="controlAttrs" rows="2" spellcheck="false" placeholder="/etc/zerodenet/tls/client-ca.pem" />
                  </FormField>
                  <FormField v-slot="{ controlAttrs }" label="证书吊销列表路径（client_crl_paths）" name="protocol-tls-client-crl-paths" hint="PEM X.509 CRL 路径；命中吊销列表的客户端证书在握手阶段立即拒绝。" full>
                    <UiTextarea v-model="structured.tls_client_crl_paths" v-bind="controlAttrs" rows="2" spellcheck="false" placeholder="/etc/zerodenet/tls/revoked.crl.pem" />
                  </FormField>
                  <FormField v-slot="{ controlAttrs }" label="允许的 SPIFFE Trust Domains" name="protocol-tls-spiffe-domains" hint="如 prod.internal（不含 spiffe:// 前缀），多个用逗号或换行分隔。">
                    <UiTextarea v-model="structured.tls_allowed_spiffe_trust_domains" v-bind="controlAttrs" rows="2" spellcheck="false" placeholder="prod.internal" />
                  </FormField>
                  <FormField v-slot="{ controlAttrs }" label="允许的客户端 SAN（allowed_client_sans）" name="protocol-tls-client-sans" hint="DNS、IP、Email 或 SPIFFE URI，多个用逗号或换行分隔。">
                    <UiTextarea v-model="structured.tls_allowed_client_sans" v-bind="controlAttrs" rows="2" spellcheck="false" placeholder="spiffe://prod.internal/ns/payments/sa/gateway" />
                  </FormField>
                  <FormField v-slot="{ controlAttrs }" label="CA / CRL 热重载周期（秒）" name="protocol-tls-reload-interval" hint="大于 0 时定期从磁盘热重载 CA 与 CRL，文件损坏时 fail-closed 保留旧验证器。">
                    <UiInput v-model.trim="structured.tls_reload_interval_secs" v-bind="controlAttrs" type="number" min="0" placeholder="0（不启用周期重载）" />
                  </FormField>
                </div>
              </details>
            </template>
            <FormField v-slot="{ controlAttrs }" label="入站首包嗅探（Sniff）" name="protocol-sniff" hint="开启后识别 HTTP/TLS/QUIC 域名用于路由分流；关闭时不写入配置字段，兼容旧版 Zero 内核。">
              <UiSwitch v-model="structured.sniff" v-bind="controlAttrs" />
            </FormField>
            <FormField v-if="structured.sniff" label="嗅探覆盖目标"><div class="check-field"><UiCheckbox v-model="structured.sniff_override_destination" /><span>用嗅探到的域名覆盖连接目标地址</span></div></FormField>
            <section class="protocol-form-section endpoint-egress field-full" aria-labelledby="protocol-egress-heading">
              <h3 id="protocol-egress-heading">流量出口</h3>
              <FormField v-slot="{ controlAttrs }" label="自定义出口" name="protocol-egress-enabled" :hint="egress.enabled ? '' : '默认由 VPS 直连目标。'">
                <UiSwitch v-model="egress.enabled" v-bind="controlAttrs" />
              </FormField>
              <PageAlert v-if="editorErrors.fields.egress_config" tone="danger" :title="editorErrors.fields.egress_config" />
              <div v-if="egress.enabled" class="endpoint-egress-body">
                <UiTabs v-model="egress.mode" :items="[{ value: 'manual', label: '独立单出口' }, { value: 'pool', label: '共享代理池' }, { value: 'import', label: '解析分享链接' }]" label="出口配置方式" />
                <ProxyPoolSelectorField
                  v-if="egress.mode === 'pool'"
                  v-model:pool-id="form.egress_proxy_pool_id"
                  v-model:selector="form.egress_pool_selector"
                  :error="editorErrors.fields.egress_proxy_pool_id"
                  :selector-error="editorErrors.fields.egress_pool_selector"
                  id-prefix="protocol-egress"
                />
                <template v-else-if="egress.mode === 'import'">
                  <PageAlert v-if="egressImportError" tone="danger" title="无法解析出口">{{ egressImportError }}</PageAlert>
                  <FormField v-slot="{ controlAttrs }" label="分享链接或 Zero 出口 JSON" name="protocol-egress-import" hint="支持 SOCKS5、HTTP、SS、VLESS、VMess、Trojan、Hysteria2、AnyTLS、TUIC 分享链接，也可粘贴单个 Zero protocol/outbound JSON。" full>
                    <UiTextarea v-model="egress.import_text" v-bind="controlAttrs" rows="5" spellcheck="false" placeholder="socks5://user:pass@proxy.example:1080" />
                  </FormField>
                  <div class="endpoint-egress-actions"><UiButton type="button" variant="secondary" :loading="egressParsing" :disabled="!egress.import_text.trim()" @click="parseEgressImport">解析并载入</UiButton></div>
                </template>
                <div v-else class="form-grid">
                  <FormField v-slot="{ controlAttrs }" label="出口协议" required><UiSelect v-model="egress.protocol" v-bind="controlAttrs" :options="egressProtocolOptions" /></FormField>
                  <template v-if="egress.protocol === 'direct'">
                    <FormField v-slot="{ controlAttrs }" label="出站地址族" hint="仅 IPv4 / IPv6 是硬约束，失败时不会回退到另一地址族。"><UiSelect v-model="egress.address_family" v-bind="controlAttrs" :options="[{ label: '自动（auto）', value: 'auto' }, { label: '仅 IPv4', value: 'only_ipv4' }, { label: '仅 IPv6', value: 'only_ipv6' }]" /></FormField>
                    <FormField v-slot="{ controlAttrs }" label="出口网卡（可选）" hint="填写当前 VPS 的实际网卡名称；留空由系统选择。"><UiInput v-model.trim="egress.interface" v-bind="controlAttrs" placeholder="例如 eth0" /></FormField>
                    <FormField v-slot="{ controlAttrs }" label="源 IP（可选）" hint="必须属于当前 VPS；指定网卡时还必须属于该网卡。"><UiInput v-model.trim="egress.source_ip" v-bind="controlAttrs" placeholder="本机 IPv4 或 IPv6 地址" /></FormField>
                  </template>
                  <FormField v-if="egress.protocol !== 'direct'" v-slot="{ controlAttrs }" label="出口服务器" name="protocol-egress-server" :error="editorErrors.fields['egress.server']" required><UiInput v-model.trim="egress.server" v-bind="controlAttrs" placeholder="proxy.example.com" /></FormField>
                  <FormField v-if="egress.protocol !== 'direct'" v-slot="{ controlAttrs }" label="出口端口" name="protocol-egress-port" :error="editorErrors.fields['egress.port']" required><PortInput v-model="egress.port" v-bind="controlAttrs" /></FormField>
                  <FormField v-if="['socks5', 'http', 'mieru'].includes(egress.protocol)" v-slot="{ controlAttrs }" label="用户名（可选）"><UiInput v-model.trim="egress.username" v-bind="controlAttrs" autocomplete="off" /></FormField>
                  <FormField v-if="['vless', 'vmess', 'tuic'].includes(egress.protocol)" v-slot="{ controlAttrs }" label="用户 ID (UUID)" name="protocol-egress-id" :error="editorErrors.fields['egress.id']" required><UiInput v-model.trim="egress.id" v-bind="controlAttrs" class="mono" /></FormField>
                  <FormField v-if="['shadowsocks', 'trojan', 'hysteria2', 'anytls', 'tuic', 'mieru'].includes(egress.protocol) || ['socks5', 'http'].includes(egress.protocol)" v-slot="{ controlAttrs }" :label="['socks5', 'http'].includes(egress.protocol) ? '密码（可选）' : '密码'" name="protocol-egress-password" :error="editorErrors.fields['egress.password']" :required="!['socks5', 'http'].includes(egress.protocol)"><UiInput v-model="egress.password" v-bind="controlAttrs" type="password" autocomplete="new-password" /></FormField>
                  <FormField v-if="egress.protocol === 'shadowsocks'" v-slot="{ controlAttrs }" label="加密方式" required><UiSelect v-model="egress.cipher" v-bind="controlAttrs" :options="shadowsocksCipherOptions" /></FormField>
                  <FormField v-if="egress.protocol === 'vmess'" v-slot="{ controlAttrs }" label="VMess 加密方式"><UiSelect v-model="egress.cipher" v-bind="controlAttrs" :options="vmessCipherOptions" /></FormField>
                  <FormField v-if="egress.protocol === 'tuic'" v-slot="{ controlAttrs }" label="拥塞控制"><UiSelect v-model="egress.congestion_control" v-bind="controlAttrs" :options="[{ label: 'BBR', value: 'bbr' }, { label: 'Cubic', value: 'cubic' }, { label: 'NewReno', value: 'new_reno' }]" /></FormField>
                  <FormField v-if="['vless', 'vmess', 'trojan', 'hysteria2', 'anytls', 'tuic', 'http'].includes(egress.protocol)" v-slot="{ controlAttrs }" :label="egress.protocol === 'http' ? 'HTTPS 域名（留空为明文 HTTP）' : 'TLS / Reality 域名（可选）'"><UiInput v-model.trim="egress.server_name" v-bind="controlAttrs" :placeholder="egress.protocol === 'http' ? '留空表示不启用 TLS' : egress.server" /></FormField>
                  <FormField v-if="['vless', 'vmess', 'trojan', 'hysteria2', 'anytls', 'tuic', 'http'].includes(egress.protocol)" label="证书校验"><div class="check-field"><UiCheckbox v-model="egress.insecure" /><span>允许不安全证书</span></div></FormField>
                  <PageAlert v-if="Object.keys(egress.base || {}).some(key => !['type', 'server', 'port', 'username', 'password', 'cipher', 'id', 'server_name', 'sni', 'insecure', 'dial'].includes(key))" tone="info" title="已保留导入扩展参数">TLS、Reality、WebSocket、gRPC 等扩展字段会原样保留；上方修改只覆盖对应基础字段。</PageAlert>
                </div>
              </div>
            </section>
          </div>
        </section>

        <section v-else class="wizard-panel">
          <dl class="protocol-review">
            <template v-if="isForwardForm">
              <div><dt>中转线路</dt><dd>{{ form.name }}</dd></div>
              <div><dt>继承落地协议</dt><dd>{{ forwardLandingOptions.find(opt => opt.value === form.parent_protocol_id)?.label || `协议 #${form.parent_protocol_id || '未选择'}` }}</dd></div>
              <div><dt>中转承载</dt><dd>{{ form.deployment_mode === 'external' ? '外部转发（仅登记入口）' : `Zero 跳板转发 · ${selectedNode?.name || '未选择'}` }}</dd></div>
              <div><dt>对外入口</dt><dd class="mono">{{ publicAddressPreview }}:{{ form.public_port }}</dd></div>
              <div v-if="form.deployment_mode === 'managed'"><dt>跳板监听</dt><dd class="mono">{{ listenAddressPreview }}:{{ form.port }}</dd></div>
              <div><dt>转发出口</dt><dd>{{ form.deployment_mode === 'external' ? '外部维护' : form.forward_path_mode === 'pool' ? `共享代理池 #${form.egress_proxy_pool_id || '未选择'}` : form.forward_path_mode === 'keep' ? '保留现有代理路径' : '直连落地' }}</dd></div>
            </template>
            <template v-else>
              <div><dt>服务</dt><dd>{{ form.name }} · {{ protocolLabel(form.protocol) }}</dd></div>
              <div><dt>承载 VPS</dt><dd>{{ selectedNode?.name || '未选择' }}</dd></div>
              <div><dt>对外入口</dt><dd class="mono">{{ publicAddressPreview }}:{{ form.public_port }}</dd></div>
              <div><dt>VPS 监听</dt><dd class="mono">{{ listenAddressPreview }}:{{ form.port }}</dd></div>
              <div>
                <dt>流量出口</dt>
                <dd>{{ egress.enabled ? (egress.mode === 'pool' ? `共享代理池 #${form.egress_proxy_pool_id || '未选择'}` : protocolLabel(egress.protocol)) : 'Direct' }}<span v-if="egress.enabled && egress.mode !== 'pool' && egress.protocol !== 'direct' && egress.server"> · {{ formatHost(egress.server) }}:{{ egress.port }}</span></dd>
              </div>
              <div><dt>流量倍率</dt><dd>{{ formatMultiplier(form.multiplier_milli) }}</dd></div>
            </template>
          </dl>
          <AnytlsPredeploySummary
            v-if="!isForwardForm && form.protocol === 'anytls'"
            :address="form.address"
            :public-port="form.public_port"
            :managed-certificate-id="form.managed_certificate_id"
            :managed-certificates="managedCertificates"
            :cert-path="structured.cert_path"
            :key-path="structured.key_path"
            :server-name="structured.server_name"
            :is-new="!form.id"
            :is-active="Boolean(form.is_active)"
            :active-credentials="Number(form.active_credentials) || 0"
            :node-group-count="form.node_group_memberships.length"
            :padding-scheme-text="structured.anytls_padding_scheme"
            :idle-check-interval-secs="structured.anytls_idle_check_interval_secs"
            :idle-timeout-secs="structured.anytls_idle_timeout_secs"
            :min-idle-session="structured.anytls_min_idle_session"
          />
          <section class="protocol-form-section" aria-labelledby="protocol-delivery-heading">
            <h3 id="protocol-delivery-heading">启用与交付</h3>
            <PageAlert v-if="membershipRevisionConflict" tone="warning" title="节点组关联已在其他会话更新">
              请重新加载关联，再确认需要关联的节点组。
              <template #actions><UiButton variant="secondary" size="sm" type="button" :loading="membershipReloading" @click="reloadNodeGroupMemberships"><UiIcon name="refresh" />重新加载关联</UiButton></template>
            </PageAlert>
            <FormField v-slot="{ controlAttrs }" label="业务启用" name="protocol-active" :error="editorErrors.fields.is_active"><UiCheckbox v-model="form.is_active" v-bind="controlAttrs" /></FormField>
            <FormField label="关联节点组" name="protocol-node-groups" :hint="copySourceID ? '复制的服务需要重新选择节点组。' : ''" :error="editorErrors.fields.node_group_membership_changes" full>
              <NodeGroupMembershipEditor v-model="form.node_group_memberships" :can-add="Boolean(form.is_active)" />
            </FormField>
          </section>
          <details v-if="!isForwardForm" class="advanced-settings" :open="hasConfigError">
            <summary>高级设置</summary>
            <div class="advanced-body">
              <PageAlert v-if="editorErrors.fields.parent_protocol_id" tone="danger" :title="editorErrors.fields.parent_protocol_id" />
              <PageAlert v-if="editorErrors.fields.sort_order" tone="danger" :title="editorErrors.fields.sort_order" />
              <div class="form-grid">
                <FormField v-slot="{ controlAttrs }" label="流量倍率" name="protocol-multiplier" :error="editorErrors.fields.multiplier_milli"><MultiplierInput v-model="form.multiplier_milli" v-bind="controlAttrs" /></FormField>
              </div>
              <div class="config-grid">
                <FormField v-slot="{ controlAttrs }" label="服务端配置 JSON" name="protocol-server-config" :error="editorErrors.fields.config" required><UiTextarea v-model="form.config" v-bind="controlAttrs" rows="10" spellcheck="false"></UiTextarea></FormField>
                <FormField v-if="egress.enabled && egress.mode !== 'pool'" v-slot="{ controlAttrs }" label="出口配置 JSON" name="protocol-egress-config" :error="editorErrors.fields.egress_config"><UiTextarea v-model="form.egress_config" v-bind="controlAttrs" rows="10" spellcheck="false" @change="readEgressConfig"></UiTextarea></FormField>
                <FormField v-slot="{ controlAttrs }" label="客户端配置 JSON" name="protocol-client-config" :error="editorErrors.fields.client_config" required><UiTextarea v-model="form.client_config" v-bind="controlAttrs" rows="10" spellcheck="false"></UiTextarea></FormField>
                <FormField v-slot="{ controlAttrs }" label="可选配置 JSON" name="protocol-optional-config" :error="editorErrors.fields.optional_config"><UiTextarea v-model="form.optional_config" v-bind="controlAttrs" rows="5" spellcheck="false"></UiTextarea></FormField>
                <FormField v-slot="{ controlAttrs }" label="标签 JSON 数组" name="protocol-tags" :error="editorErrors.fields.tags"><UiTextarea v-model="form.tags" v-bind="controlAttrs" rows="5" spellcheck="false"></UiTextarea></FormField>
              </div>
            </div>
          </details>
        </section>
      </form>
      <template #footer="{ requestClose }">
        <UiButton variant="secondary" type="button" :disabled="saving" @click="editorStep === 1 ? requestClose() : editorStep--">{{ editorStep === 1 ? '取消' : '上一步' }}</UiButton>
        <UiButton v-if="form.id && editorStep < 3" form="protocol-form" variant="secondary" type="submit" :disabled="protocolRecoveryConflict || !canSaveSelectedProtocol || membershipRevisionConflict" :loading="saving">保存更改</UiButton>
        <UiButton v-if="editorStep < 3" type="button" @click="nextStep">下一步</UiButton>
        <UiButton v-else form="protocol-form" type="submit" :disabled="protocolRecoveryConflict || !canSaveSelectedProtocol || membershipRevisionConflict" :title="!canSaveSelectedProtocol ? selectedProtocolCapability.reason : ''" :loading="saving">{{ copySourceID ? '保存为新服务' : '保存协议服务' }}</UiButton>
      </template>
    </ModalDialog>
    </div>
    <ResourceDeletionDialog :target="deletionTarget" :kind="deletionTarget?.service_kind === 'forward' ? 'entry' : 'protocol'" @close="deletionTarget = null" @deleted="endpointDeleted" />
  </section>
</template>

<script setup lang="ts">
import { vOverflowTitle } from '../directives/overflowTitle'
import ProtocolMultiplierCell from '../components/ProtocolMultiplierCell.vue'
import EntityDetailButton from '../components/EntityDetailButton.vue'
import ResourceDeletionDialog from '../components/ResourceDeletionDialog.vue'
import ProxyPoolSelectorField from '../components/ProxyPoolSelectorField.vue'
import NodeSetupGuide from '../components/NodeSetupGuide.vue'
import TableText from '../components/TableText.vue'
import UiTabs from '../components/UiTabs.vue'
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { createProtocolBatchDeployment, createProtocolEndpoint, deployProtocolEndpoint, fetchManagedCertificatesPage, fetchNodesPage, fetchProtocolDeployments, fetchProtocolEndpoint, fetchProtocolEndpointUsageResets, fetchSubscriptionDeliveryOrder, fetchProtocolEndpointsPage, generateRealityKeyPair, generateRealityTemplate, getVersion, parseProtocolEndpointEgress, resetProtocolEndpointUsage, saveNetworkEntry, updateProtocolEndpoint, updateSubscriptionDeliveryOrder, updateProtocolEndpointsBatch, type AdminNodeListItem, type ManagedCertificate, type ProtocolEndpointListItem, type ProtocolEndpointNodeGroupMembership, type ProtocolEndpointUsageReset, type SubscriptionDeliveryOrderItem, type ProtocolKernelCapability } from '../api/client'
import DataWorkbench from '../components/DataWorkbench.vue'
import DataTable from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DetailDrawer from '../components/DetailDrawer.vue'
import EmptyState from '../components/EmptyState.vue'
import ModalDialog from '../components/ModalDialog.vue'
import MultiplierInput from '../components/MultiplierInput.vue'
import NodeGroupLookup from '../components/NodeGroupLookup.vue'
import NodeLookup from '../components/NodeLookup.vue'
import NodeGroupMembershipEditor from '../components/NodeGroupMembershipEditor.vue'
import PageAlert from '../components/PageAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import PortInput from '../components/PortInput.vue'
import RowActions from '../components/RowActions.vue'
import StatusBadge from '../components/StatusBadge.vue'
import SortableHeader from '../components/SortableHeader.vue'
import TablePager from '../components/TablePager.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiIcon from '../components/UiIcon.vue'
import RealityDomainProbe from '../components/RealityDomainProbe.vue'
import AnytlsWizardHelper from '../components/AnytlsWizardHelper.vue'
import AnytlsPredeploySummary from '../components/AnytlsPredeploySummary.vue'
import UiStepNav from '../components/UiStepNav.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import WorkbenchFilterLookup from '../components/WorkbenchFilterLookup.vue'
import UiSwitch from '../components/UiSwitch.vue'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { useAppStore } from '../stores/app'
import { protocolAssetBaseline, protocolAssetRecovery, sameRecoveryBaseline } from '../utils/adminAssetRecovery'
import { useRemoteTable } from '../composables/useRemoteTable'
import { useSelectionScope } from '../composables/useSelectionScope'
import { nextSortDirection, resolveSortDirection, resolveSortField, resolveTableDensity } from '../composables/tableState'
import { confirmAction, notify } from '../utils/feedback'
import EndpointAddress from '../components/EndpointAddress.vue'
import { formatCompactBytes, formatBytes, formatNumber, formatUnknownValue } from '../utils/format'
import { preserveAdminReturnTo, withAdminReturnTo } from '../utils/navigation'
import { normalizeOutput, truncateOutput } from '../utils/output'
import { trackAdminTask, trackedTaskSummaries } from '../utils/taskTracker'
import { protocolEndpointMutationMessage } from '../utils/protocolEndpointEffects'
import { formatProtocolSaveTiming, summarizeProtocolSaveTiming } from '../utils/protocolSaveTiming'
import { buildProtocolNodeGroupMembershipChanges } from '../utils/protocolNodeGroupMembership'
import { moveProtocolEndpointOrder, moveProtocolEndpointOrderTo } from '../utils/protocolEndpointOrdering'
import { isIntegerInRange } from '../utils/validation'
import { splitListInput, validateServerTlsMtlsOptions } from '../utils/zeroRoutePolicy'
import { evaluateAnytlsPrecheck, formatPaddingSchemeLines, parseOptionalNonNegativeInt, parsePaddingSchemeLines, validateAnytlsAdvancedFields } from '../utils/anytlsWizard'

// The service column takes remaining space; selection stays exactly 42px for sticky alignment.
const protocolColumns: { width?: number; priority?: number }[] = [
 {width:42}, {}, {width:180}, {width:220}, {width:100}, {width:192},
 {width:140,priority:3},{width:70,priority:3},{width:128,priority:3},{width:52},
]
const visibleProtocolColumnCount = ref(10)
const protocols = ['vmess', 'vless', 'trojan', 'shadowsocks', 'hysteria2', 'anytls', 'tuic', 'mieru']
const defaultMieruUnavailableReason = '面板暂时无法确认 Mieru 协议能力，请刷新后重试。'
const protocolCapabilities = reactive<Record<string, ProtocolKernelCapability>>({
  vmess: { supported: true },
  vless: { supported: true },
  trojan: { supported: true },
  shadowsocks: { supported: true },
  hysteria2: { supported: true },
  anytls: { supported: true },
  tuic: { supported: true },
  mieru: { supported: false, reason: defaultMieruUnavailableReason },
})
const protocolOptions = computed(() => protocols.map(value => ({
  label: value === 'mieru' && !protocolCapabilities.mieru?.supported ? 'Mieru（当前内核不支持）' : protocolLabel(value),
  value,
  disabled: !protocolCapabilities[value]?.supported,
})))
const protocolFilterOptions = [{ label: '全部协议', value: '' }, ...protocols.map(value => ({ label: protocolLabel(value), value }))]
const deploymentFilterOptions = [{ label: '全部发布状态', value: '' }, { label: '发布失败', value: 'failed' }, { label: '发布中', value: 'running' }, { label: '等待发布', value: 'queued' }, { label: '发布成功', value: 'succeeded' }, { label: '尚未发布', value: 'never' }]
function deploymentFilter(value: unknown) { return deploymentFilterOptions.some(option => option.value === value) ? String(value) : '' }
const activeFilterOptions = [{ label: '全部服务状态', value: '' }, { label: '已启用', value: 'active' }, { label: '已停用', value: 'inactive' }]
const vmessCipherOptions = [{ label: 'AES-128-GCM（推荐）', value: 'aes-128-gcm' }, { label: 'ChaCha20-Poly1305', value: 'chacha20-poly1305' }, { label: '不额外加密', value: 'none' }]
const shadowsocksCipherOptions = [{ label: 'AES-128-GCM', value: 'aes-128-gcm' }, { label: 'AES-256-GCM', value: 'aes-256-gcm' }, { label: 'ChaCha20-Poly1305（推荐）', value: 'chacha20-ietf-poly1305' }]
const egressProtocolOptions = [
  { label: 'Direct（直接出站）', value: 'direct' },
  { label: 'SOCKS5', value: 'socks5' },
  { label: 'HTTP / HTTPS', value: 'http' },
  { label: 'Shadowsocks', value: 'shadowsocks' },
  { label: 'VLESS', value: 'vless' },
  { label: 'VMess', value: 'vmess' },
  { label: 'Trojan', value: 'trojan' },
  { label: 'Hysteria2', value: 'hysteria2' },
  { label: 'AnyTLS', value: 'anytls' },
  { label: 'TUIC v5', value: 'tuic' },
  { label: 'Mieru', value: 'mieru' },
]
const securityOptions = [{ label: '无 TLS（直接连接）', value: 'none' }, { label: 'TLS 证书', value: 'tls' }, { label: 'Reality', value: 'reality' }]
const transportOptions = [
  { label: 'TCP（原始传输）', value: 'tcp' },
  { label: 'WebSocket', value: 'ws' },
  { label: 'gRPC', value: 'grpc' },
]
const vlessTransportOptions = [
  ...transportOptions,
  { label: 'HTTP/2 (h2)', value: 'h2' },
  { label: 'HTTPUpgrade', value: 'http_upgrade' },
  { label: 'XHTTP (SplitHTTP)', value: 'split_http' },
]
const realityFingerprintOptions = [{ label: 'Chrome', value: 'chrome' }, { label: 'Firefox', value: 'firefox' }, { label: 'Safari', value: 'safari' }, { label: 'Edge', value: 'edge' }]
const realityPresetOptions = [{ label: '通用兼容（推荐）', value: 'compatible' }, { label: '全球 CDN', value: 'cdn' }, { label: 'Apple 生态', value: 'apple' }]
const wizardSteps = [{ id: 1, title: '节点与入口' }, { id: 2, title: '服务参数' }, { id: 3, title: '确认保存' }]
const route = useRoute()
const serviceKind = ref(route.query.kind === 'forward' ? 'forward' : route.query.kind === 'listener' ? 'listener' : 'all')
const router = useRouter()
const allowedPageSizes = [25, 50, 100]
const initialLimit = Number(route.query.limit)
const limit = ref(allowedPageSizes.includes(initialLimit) ? initialLimit : 50)
const offset = ref((Math.max(1, Number(route.query.page) || 1) - 1) * limit.value)
const filters = reactive({
 node: Number(route.query.node) || 0, group: Number(route.query.group) || 0,
  q: typeof route.query.q === 'string' ? route.query.q : '',
  protocol: typeof route.query.protocol === 'string' ? route.query.protocol : '',
  active: typeof route.query.active === 'string' ? route.query.active : '',
  deployment: deploymentFilter(route.query.deployment),
})
type ProtocolSortField = 'sort_order' | 'id' | 'name' | 'node_id' | 'protocol' | 'multiplier' | 'updated_at'
const protocolSortFields = new Set<ProtocolSortField>(['sort_order', 'id', 'name', 'node_id', 'protocol', 'multiplier', 'updated_at'])
const sortField = ref(resolveSortField(route.query.sort, protocolSortFields, 'sort_order'))
const sortDirection = ref<'asc' | 'desc'>(resolveSortDirection(route.query.direction, 'asc'))
const density = ref<'compact' | 'comfortable'>(resolveTableDensity(route.query.density))
const groupedByNode = ref(route.query.view === 'nodes')
const selectedNode = ref<AdminNodeListItem | null>(null)
const managedCertificates = ref<ManagedCertificate[]>([])
const selectedEndpointDetail = ref<any | null>(null)
const selectedEndpointSummary = ref<ProtocolEndpointListItem | null>(null)
const usageResets = ref<ProtocolEndpointUsageReset[]>([])
const usageResetsLoading = ref(false), usageResetsError = ref('')
const usageResetTarget = ref<{ id: number; name: string; returnFocusSelector?: string } | null>(null)
const usageResetSaving = ref(false), usageResetReason = ref(''), usageResetError = ref('')
const deploymentOffset = ref((Math.max(1, Number(route.query.deployment_page) || 1) - 1) * 25)
const deploymentLimit = ref(allowedPageSizes.includes(Number(route.query.deployment_limit)) ? Number(route.query.deployment_limit) : 25)
const realityProbeOpen = ref(false)
const saving = ref(false), realityKeyBusy = ref(false), realityTemplateBusy = ref(false), realityPreset = ref('compatible'), egressParsing = ref(false), egressImportError = ref(''), deployingID = ref(0), detailLoadingID = ref(0), editorOpen = ref(false), editorStep = ref(1)
watch(editorOpen, () => { realityProbeOpen.value = false })
const orderingOpen = ref(false), orderingLoading = ref(false), orderingSaving = ref(false), orderingError = ref(''), orderingVersion = ref('')
const orderingDialogOpen = ref(false), orderingDragKey = ref(''), orderingDropKey = ref('')
let orderingReturnPath = ''
const orderingItems = ref<SubscriptionDeliveryOrderItem[]>([]), orderingOriginalIDs = ref<string[]>([])
const orderingDirty = computed(() => orderingItems.value.length !== orderingOriginalIDs.value.length || orderingItems.value.some((item, index) => item.key !== orderingOriginalIDs.value[index]))
const copySourceID = ref(0)
const originalNodeID = ref(0)
const originalPort = ref(0), originalPublicPort = ref(0)
const originalNodeGroupMemberships = ref<ProtocolEndpointNodeGroupMembership[]>([])
const membershipRevisionConflict = ref(false)
const membershipReloading = ref(false)
const bulkBusy = ref<'' | 'deploy' | 'enable' | 'disable'>('')
const toggleBusyKeys = reactive(new Set<string>())
const toggleTaskIDs = reactive<Record<number, number>>({})
const message = ref(''), editorError = ref(''), deferredMessage = ref('')
const protocolUsageRefreshIntervalMS = 15_000
let protocolUsageRefreshTimer: number | undefined
const emptyForm = () => ({ id: 0, node_id: 0, name: '', protocol: 'vless', address: '', listen_address: '::', port: 443, public_port: 443, multiplier_milli: 1000, sort_order: 0, parent_protocol_id: 0, deployment_mode: 'managed' as 'managed' | 'external', forward_network: 'tcp_udp' as 'tcp_udp' | 'tcp', forward_path_mode: 'direct' as 'direct' | 'pool' | 'keep', forward_has_path: false, revision: 0, managed_certificate_id: 0, managed_principal_ready: false, active_credentials: 0, is_active: true, config: '{}', egress_config: '', egress_proxy_pool_id: 0, egress_pool_selector: '', client_config: '{}', optional_config: '{}', tags: '[]', node_group_memberships: [] as ProtocolEndpointNodeGroupMembership[] })
const emptyStructured = () => ({ credential: randomUUID(), username: 'subscriber', password: randomSecret(), cipher: 'aes-128-gcm', security: 'none', transport: 'tcp', transport_path: '/', transport_host: '', split_http_mode: 'auto', grpc_service_name: 'zboard', cert_path: '', key_path: '', server_name: '', tls_require_client_cert: false, tls_client_ca_paths: '', tls_client_crl_paths: '', tls_allowed_spiffe_trust_domains: '', tls_allowed_client_sans: '', tls_reload_interval_secs: '', anytls_padding_scheme: '', anytls_idle_check_interval_secs: '', anytls_idle_timeout_secs: '', anytls_min_idle_session: '', congestion_control: 'bbr', udp_relay_mode: 'native', zero_rtt_handshake: false, alpn: 'h3', sniff: false, sniff_override_destination: true, reality_private_key: '', reality_public_key: '', reality_short_id: '', reality_server_name: '', reality_fingerprint: 'chrome' })
const emptyEgress = () => ({ enabled: false, mode: 'manual', import_text: '', protocol: 'direct', address_family: 'auto', interface: '', source_ip: '', server: '', port: 1080, username: '', password: '', cipher: 'chacha20-ietf-poly1305', id: '', congestion_control: 'bbr', server_name: '', insecure: false, base: {} as Record<string, any> })
const form = reactive<any>(emptyForm())
const isForwardForm = computed(() => Number(form.parent_protocol_id) > 0)
const forwardLandingOptions = ref<{ label: string; value: number }[]>([])
const forwardLandingLoading = ref(false)
const forwardLandingError = ref('')
let forwardLandingSequence = 0
const parentServiceSelectOptions = computed(() => [
  { label: '无（独立协议服务）', value: 0 },
  ...forwardLandingOptions.value,
])
const forwardPathOptions = computed(() => [
  ...(form.forward_has_path ? [{ label: '保留现有代理路径', value: 'keep' }] : []),
  { label: '直连落地', value: 'direct' },
  { label: '共享代理池', value: 'pool' },
])
async function loadParentServiceOptions(preserveID = 0, fallbackLabel = '') {
  const sequence = ++forwardLandingSequence
  forwardLandingError.value = ''
  forwardLandingLoading.value = true
  try {
    const page = await fetchProtocolEndpointsPage({ offset: 0, limit: 200, active: true, serviceKind: 'listener' })
    if (sequence !== forwardLandingSequence) return
    const opts = (page.items || [])
      .filter(item => item.service_kind !== 'forward')
      .map(item => ({
        label: `${item.name} · ${protocolLabel(item.protocol)}${item.node_name ? `（${item.node_name}）` : ''}`,
        value: item.id,
      }))
    if (preserveID && !opts.some(opt => opt.value === preserveID)) {
      opts.unshift({ label: fallbackLabel || `协议 #${preserveID}`, value: preserveID })
    }
    forwardLandingOptions.value = opts
  } catch (cause: any) {
    if (sequence === forwardLandingSequence) {
      forwardLandingError.value = cause?.response?.data?.message || '落地服务列表加载失败。'
      if (preserveID) forwardLandingOptions.value = [{ label: fallbackLabel || `协议 #${preserveID}`, value: preserveID }]
    }
  } finally {
    if (sequence === forwardLandingSequence) forwardLandingLoading.value = false
  }
}
watch(() => Number(form.parent_protocol_id), (parentID, prevID) => {
  if (form.id) return
  editorErrors.clear()
  const isRelay = parentID > 0
  const wasRelay = Number(prevID) > 0
  if (isRelay) {
    if (!wasRelay) {
      if (!form.port || form.port === 443) form.port = 10000
      if (!form.public_port || form.public_port === 443) form.public_port = 10000
      if (form.listen_address === '::') form.listen_address = '0.0.0.0'
    }
    const target = forwardLandingOptions.value.find(opt => opt.value === parentID)
    if (target && (!form.name.trim() || (selectedNode.value && form.name === `${selectedNode.value.name} ${protocolLabel(form.protocol)}`))) {
      const baseName = target.label.split(' · ')[0] || target.label
      form.name = `${baseName} 中转`
    }
  } else if (wasRelay) {
    if (form.port === 10000) form.port = 443
    if (form.public_port === 10000) form.public_port = 443
    if (form.listen_address === '0.0.0.0') form.listen_address = '::'
    suggestName()
  }
})
function formatHost(host: string) {
  const address = host.replace(/^\[(.*)\]$/, '$1')
  return address.includes(':') ? `[${address}]` : address
}
const listenAddressPreview = computed(() => formatHost(form.listen_address))
const publicAddressPreview = computed(() => formatHost(form.address))
const structured = reactive<any>(emptyStructured())
const egress = reactive<any>(emptyEgress())
const protocolFormElement = ref<HTMLElement | null>(null)
const editorErrors = useFormErrors()
const protocolFieldMap: Record<string, string> = {
  node_id: 'node_id', name: 'name', protocol: 'protocol', address: 'address', listen_address: 'listen_address', port: 'port', public_port: 'public_port',
  multiplier_milli: 'multiplier_milli', sort_order: 'sort_order', parent_protocol_id: 'parent_protocol_id', endpoint_id: 'endpoint_id', network: 'network',
  managed_certificate_id: 'managed_certificate_id', proxy_pool_id: 'proxy_pool_id', proxy_pool_selector: 'proxy_pool_selector',
  config: 'config', egress_config: 'egress_config', egress_proxy_pool_id: 'egress_proxy_pool_id', egress_pool_selector: 'egress_pool_selector', client_config: 'client_config', optional_config: 'optional_config', tags: 'tags', is_active: 'is_active',
  node_group_membership_changes: 'node_group_membership_changes',
}
const editorState = useDirtyForm(() => ({ form, structured, egress }))
const protocolRecoveryApp = useAppStore()
let protocolEditorGeneration = 0
const protocolRecoveryConflict = ref(false), protocolRecovered = ref(false)
let protocolRestoringDraft = false
const protocolOriginal = ref<ReturnType<typeof protocolAssetBaseline>>()
// Memory only: raw configuration, credentials and import text never leave this
// page. Any change outside the explicit asset whitelist rejects whole capture.
const protocolProtectedBaseline = ref('')
function protocolProtectedState() {
  return JSON.stringify({ protocol: form.protocol, parent_protocol_id: form.parent_protocol_id, managed_certificate_id: form.managed_certificate_id, multiplier_milli: form.multiplier_milli, sort_order: form.sort_order, is_active: form.is_active, config: form.config, client_config: form.client_config, egress_config: form.egress_config, optional_config: form.optional_config, tags: form.tags, structured, egress })
}
const protocolSensitiveChanged = computed(() => editorOpen.value && protocolProtectedBaseline.value !== protocolProtectedState())
function recordProtocolRecoveryBase(detail?: any) {
  protocolOriginal.value = detail ? protocolAssetBaseline(detail) : undefined
  protocolProtectedBaseline.value = protocolProtectedState()
}
const protocolDraftRecovery = useReauthenticationDraft({
  scope: 'admin.protocols.asset', permission: 'admin', ready: () => !saving.value,
  read: () => {
    if (!editorOpen.value) return null
    if (copySourceID.value || protocolSensitiveChanged.value) throw new Error('无法安全暂存连接配置，请留在原页完成认证。')
    return { id: form.id, baseline: form.id ? protocolOriginal.value : null, fields: form }
  },
  sanitize: protocolAssetRecovery,
  restore: async (draft, { isCurrent }) => {
    const generation = protocolEditorGeneration
    const [detail, nodes, certificates] = await Promise.all([
      draft.id ? fetchProtocolEndpoint(draft.id) : Promise.resolve(null),
      draft.fields.node_id ? fetchNodesPage({ nodeId: draft.fields.node_id, limit: 1 }) : Promise.resolve({ items: [] }),
      draft.fields.node_id ? fetchManagedCertificatesPage({ nodeId: draft.fields.node_id, limit: 200 }) : Promise.resolve({ items: [] }),
    ])
    if (!isCurrent()) return false
    if (generation !== protocolEditorGeneration || editorOpen.value || orderingOpen.value) throw new Error('已有新的本地编辑，原草稿保留待恢复。')
    protocolRecoveryConflict.value = Boolean(detail && !sameRecoveryBaseline(draft.baseline, protocolAssetBaseline(detail)))
    protocolRecovered.value = Boolean(detail)
    copySourceID.value = 0
    selectedNode.value = nodes.items[0] || null
    managedCertificates.value = certificates.items
    originalNodeID.value = detail?.node_id || 0
    originalPort.value = detail?.port || 0; originalPublicPort.value = detail?.public_port || 0
    originalNodeGroupMemberships.value = (draft.baseline?.node_group_memberships || []).map(item => ({ ...item }))
    membershipRevisionConflict.value = false
    Object.assign(form, emptyForm(), detail || {}, {
      parent_protocol_id: detail?.parent_protocol_id || 0, managed_certificate_id: detail?.managed_certificate_id || 0,
      active_credentials: detail?.usage?.active_credentials || 0,
      listen_address: detail ? detail.listen_address || '0.0.0.0' : '::',
      config: detail?.config || '{}', client_config: detail?.client_config || '{}', egress_config: detail?.egress_config || '', optional_config: detail?.optional_config || '{}', tags: detail?.tags || '[]',
      node_group_memberships: (detail?.node_group_memberships || []).map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item })),
    })
    protocolRestoringDraft = true
    Object.assign(structured, emptyStructured()); Object.assign(egress, emptyEgress())
    if (detail) { readStructuredConfig(); readEgressConfig() }
    editorState.markClean()
    Object.assign(form, draft.fields, {
      node_group_memberships: draft.fields.node_group_memberships.map(item => ({ ...item })),
    })
    recordProtocolRecoveryBase(); protocolOriginal.value = draft.baseline || undefined
    editorErrors.clear(); editorError.value = ''; editorStep.value = 1; editorOpen.value = true
    try { await nextTick() } finally { protocolRestoringDraft = false }
  },
})
useUnsavedChangesGuard(
  () => (editorOpen.value && editorState.dirty.value) || (orderingOpen.value && orderingDirty.value),
  () => orderingOpen.value && orderingDirty.value
    ? confirmAction({
        title: '放弃未保存的交付顺序？',
        message: '离开协议管理后，当前顺序调整将丢失。',
        confirmText: '离开页面',
        tone: 'danger',
      })
    : editorState.confirmDiscard({
        title: '放弃协议配置草稿？',
        message: '离开协议管理后，向导中尚未保存的服务参数将丢失。',
        confirmText: '离开页面',
      }),
)
const { items: endpoints, total, loading, initialLoading, refreshing, error, load: loadEndpoints } = useRemoteTable<ProtocolEndpointListItem>({
  offset,
  limit,
  fetchPage: ({ signal }) => fetchProtocolEndpointsPage({
    offset: offset.value,
    limit: limit.value,
    q: filters.q || undefined,
    protocol: filters.protocol || undefined,
    active: filters.active ? filters.active === 'active' : undefined,
    ...(filters.deployment ? { deploymentStatus: filters.deployment } : {}),
    serviceKind: serviceKind.value,
    nodeId: filters.node || undefined, groupId: filters.group || undefined,
    sort: groupedByNode.value ? 'node_id' : sortField.value,
    direction: groupedByNode.value ? 'asc' : sortDirection.value,
  }, { signal }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '协议服务加载失败。',
  onOffsetCorrected: () => syncURL(true),
  onPageLoaded: (page) => {
    if (!selectedEndpointDetail.value) return
    const summary = page.items.find(item => item.service_kind !== 'forward' && item.id === selectedEndpointDetail.value?.id)
    if (summary && summary.service_kind !== 'forward') selectedEndpointSummary.value = summary
  },
})
function endpointOrderKey(endpoint: ProtocolEndpointListItem) { return `${endpoint.service_kind === 'forward' ? 'entry' : 'protocol'}:${endpoint.id}` }
function orderingPosition(endpoint: ProtocolEndpointListItem) { return orderingItems.value.findIndex(item => item.key === endpointOrderKey(endpoint)) + 1 }
const displayedEndpoints = computed(() => {
  if (!orderingOpen.value || !orderingItems.value.length) return endpoints.value
  const positions = new Map(orderingItems.value.map((item, index) => [item.key, index]))
  return endpoints.value.slice().sort((left, right) => (positions.get(endpointOrderKey(left)) ?? Infinity) - (positions.get(endpointOrderKey(right)) ?? Infinity))
})
const {
  selectedIDs: selectedEndpointIDs,
  allMatching: selectionAllMatching,
  selectedCount: selectedEndpointCount,
  allPageSelected: allPageEndpointsSelected,
  pageSelectionIndeterminate: pageEndpointSelectionIndeterminate,
  canSelectAllMatching,
  isSelected: isEndpointSelected,
  toggle: toggleEndpointSelection,
  togglePage: toggleCurrentEndpointPage,
  selectAllMatching,
  clear: clearSelection,
} = useSelectionScope({ items: endpoints, total: computed(() => serviceKind.value === 'listener' && !filters.node && !filters.group && !filters.deployment ? total.value : endpoints.value.length), key: endpointOrderKey })
const { items: deployments, total: deploymentTotal, loading: deploymentLoading, error: deploymentError, load: loadDeployments } = useRemoteTable<any>({
  offset: deploymentOffset,
  limit: deploymentLimit,
  fetchPage: ({ signal }) => selectedEndpointDetail.value
    ? fetchProtocolDeployments({ protocolEndpointId: selectedEndpointDetail.value.id, offset: deploymentOffset.value, limit: deploymentLimit.value }, { signal })
    : Promise.resolve({ items: [], total: 0 }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '发布历史加载失败。',
  onOffsetCorrected: () => syncURL(true),
})
const usesManagedCredentials = computed(() => ['vless', 'vmess', 'shadowsocks', 'trojan', 'hysteria2', 'anytls', 'tuic'].includes(form.protocol))
const supportsSelectableTransport = computed(() => ['vless', 'vmess'].includes(form.protocol))
const effectiveTransportOptions = computed(() => {
  const options = form.protocol === 'vless' ? vlessTransportOptions : transportOptions
  return form.protocol === 'vless' && structured.security === 'reality'
    ? options.map(option => ({ ...option, disabled: option.value !== 'tcp' }))
    : options
})
const usesTLS = computed(() => ['vmess', 'trojan', 'hysteria2', 'anytls', 'tuic'].includes(form.protocol) || (form.protocol === 'vless' && structured.security === 'tls'))
const hasMtlsConfig = computed(() => Boolean(
  structured.tls_require_client_cert
  || String(structured.tls_client_ca_paths || '').trim()
  || String(structured.tls_client_crl_paths || '').trim()
  || String(structured.tls_allowed_spiffe_trust_domains || '').trim()
  || String(structured.tls_allowed_client_sans || '').trim()
  || Number(structured.tls_reload_interval_secs || 0) > 0,
))
const hasAnytlsAdvancedConfig = computed(() => Boolean(
  String(structured.anytls_padding_scheme || '').trim()
  || String(structured.anytls_idle_check_interval_secs || '').trim()
  || String(structured.anytls_idle_timeout_secs || '').trim()
  || String(structured.anytls_min_idle_session || '').trim(),
))
const hasAnytlsAdvancedError = computed(() => Boolean(
  editorErrors.fields['structured.anytls_padding_scheme']
  || editorErrors.fields['structured.anytls_idle_check_interval_secs']
  || editorErrors.fields['structured.anytls_idle_timeout_secs']
  || editorErrors.fields['structured.anytls_min_idle_session'],
))
const requiresTLSFiles = computed(() => ['vmess', 'trojan', 'anytls'].includes(form.protocol) || (form.protocol === 'vless' && structured.security === 'tls'))
const managedCertificateOptions = computed(() => [
  { label: '手动维护节点文件路径', value: 0 },
  ...managedCertificates.value
    .filter(item => item.not_after && new Date(item.not_after).getTime() > Date.now() && (item.status === 'active' || item.status === 'failed'))
    .map(item => ({ label: `${item.name} · ${item.domains.join('、')}`, value: item.id })),
])
const hasConfigError = computed(() => ['config', 'egress_config', 'client_config', 'optional_config', 'tags', 'parent_protocol_id', 'multiplier_milli', 'sort_order', 'node_group_membership_changes'].some(field => Boolean(editorErrors.fields[field])))
const selectedProtocolCapability = computed<ProtocolKernelCapability>(() =>
  protocolCapabilities[form.protocol] || { supported: false, reason: '无法确认当前内核是否支持该协议。' })
const canSaveSelectedProtocol = computed(() => isForwardForm.value || selectedProtocolCapability.value.supported || (Boolean(form.id) && !form.is_active))
const mieruUnavailableReason = computed(() => protocolCapabilities.mieru?.supported ? '' : protocolCapabilities.mieru?.reason || defaultMieruUnavailableReason)

for (const field of Object.keys(protocolFieldMap)) {
  watch(() => form[field], () => editorErrors.clear(field))
}
watch(() => form.node_group_memberships.map((item: ProtocolEndpointNodeGroupMembership) => `${item.node_group_id}:${item.revision}`).join(','), () => {
  editorErrors.clear('node_group_membership_changes')
})
for (const [source, field] of [
  [() => egress.server, 'egress.server'], [() => egress.port, 'egress.port'],
  [() => egress.password, 'egress.password'], [() => egress.id, 'egress.id'],
] as Array<[() => unknown, string]>) watch(source, () => editorErrors.clear(field))
for (const [source, field] of [
  [() => structured.username, 'structured.username'], [() => structured.password, 'structured.password'],
  [() => structured.cert_path, 'structured.cert_path'], [() => structured.key_path, 'structured.key_path'],
  [() => structured.server_name, 'structured.server_name'],
  [() => structured.anytls_padding_scheme, 'structured.anytls_padding_scheme'],
  [() => structured.anytls_idle_check_interval_secs, 'structured.anytls_idle_check_interval_secs'],
  [() => structured.anytls_idle_timeout_secs, 'structured.anytls_idle_timeout_secs'],
  [() => structured.anytls_min_idle_session, 'structured.anytls_min_idle_session'],
  [() => structured.transport_path, 'structured.transport_path'], [() => structured.grpc_service_name, 'structured.grpc_service_name'],
  [() => structured.reality_server_name, 'structured.reality_server_name'], [() => structured.reality_short_id, 'structured.reality_short_id'],
] as Array<[() => unknown, string]>) watch(source, () => editorErrors.clear(field))
watch(() => structured.security, value => {
  if (!protocolRestoringDraft && form.protocol === 'vless' && value === 'reality') {
    structured.transport = 'tcp'
    if (!structured.reality_private_key) void regenerateRealityKeys()
  }
})
const effectiveSortField = computed(() => groupedByNode.value ? 'node_id' : sortField.value)
const effectiveSortDirection = computed<'asc' | 'desc'>(() => groupedByNode.value ? 'asc' : sortDirection.value)
function protocolLabel(protocol: string) { return ({ forward: '端口转发', proxy_pool: '共享代理池', socks5: 'SOCKS5', http: 'HTTP', vmess: 'VMess', vless: 'VLESS', trojan: 'Trojan', shadowsocks: 'Shadowsocks', hysteria2: 'Hysteria 2', anytls: 'AnyTLS', tuic: 'TUIC v5', mieru: 'Mieru' } as Record<string, string>)[protocol] || protocol }
function formatMultiplier(value: number) { return `${Number(value || 1000) / 1000}×` }
function formatMultiplierNumber(value: number) { return new Intl.NumberFormat('zh-CN', { maximumFractionDigits: 3 }).format(Number(value || 1000) / 1000) }
function multiplierEndpointID(endpoint: ProtocolEndpointListItem) {
  return endpoint.service_kind === 'forward' ? Number(endpoint.parent_protocol_id || endpoint.forward?.endpoint_id) || 0 : endpoint.id
}
function savedProtocolMultiplier(value: { id: number; multiplier_milli: number }) {
  endpoints.value = endpoints.value.map(endpoint => multiplierEndpointID(endpoint) === value.id ? { ...endpoint, multiplier_milli: value.multiplier_milli } : endpoint)
  if (selectedEndpointDetail.value?.id === value.id) selectedEndpointDetail.value.multiplier_milli = value.multiplier_milli
  if (selectedEndpointSummary.value?.id === value.id) selectedEndpointSummary.value = { ...selectedEndpointSummary.value, multiplier_milli: value.multiplier_milli }
  notify('倍率已保存', '', 'success')
  void loadEndpoints()
}
function deploymentLabel(status?: string) { return status === 'succeeded' ? '成功' : status === 'failed' ? '失败' : status === 'reconciling' ? '结果待核对' : status === 'suspended' ? '已暂停自动重试' : status === 'superseded' ? '已被后续配置接替' : status === 'deferred' ? '保持现状（待适配）' : status === 'running' ? '执行中' : status === 'queued' ? '等待执行' : formatUnknownValue('任务状态', status) }
function deploymentTone(status?: string): 'success' | 'warning' | 'danger' | 'neutral' { return status === 'succeeded' ? 'success' : status === 'failed' ? 'danger' : status === 'running' || status === 'queued' || status === 'deferred' || status === 'reconciling' || status === 'suspended' ? 'warning' : 'neutral' }
function deploymentIcon(status?: string) { return status === 'succeeded' ? 'check' : status === 'failed' ? 'alert' : status === 'running' ? 'refresh' : status === 'queued' || status === 'deferred' || status === 'reconciling' || status === 'suspended' ? 'clock' : 'minus' }
function deploymentSummary(item: any) { return truncateOutput(normalizeOutput(item.error || item.output), 360) }
function isFirstNodeGroup(index: number) { return index === 0 || endpoints.value[index - 1]?.node_id !== endpoints.value[index]?.node_id }
function selectedListenerIDs() {
  return selectedEndpointIDs.value
    .filter(key => key.startsWith('protocol:'))
    .map(key => Number(key.slice('protocol:'.length)))
    .filter(id => id > 0)
}
function selectedForwardItems() {
  const keys = new Set(selectedEndpointIDs.value)
  return endpoints.value.filter(item => item.service_kind === 'forward' && item.forward && keys.has(endpointOrderKey(item)))
}
function protocolBatchScope() { return selectionAllMatching.value ? { all_matching: true, filters: { q: filters.q || undefined, protocol: filters.protocol || undefined, active: filters.active ? filters.active === 'active' : undefined } } : { protocol_endpoint_ids: selectedListenerIDs() } }

async function runProtocolBatch(action: 'deploy' | 'enable' | 'disable') {
  const label = action === 'deploy' ? '发布协议配置' : action === 'enable' ? '启用协议服务' : '停用协议服务'
  const listenerIDs = selectedListenerIDs()
  const forwards = selectionAllMatching.value ? [] : selectedForwardItems()
  if (action === 'deploy' && !selectionAllMatching.value && !listenerIDs.length) {
    error.value = '所选转发入口保存时自动触发发布，无需单独执行批量发布。'
    return
  }
  const accepted = await confirmAction({ title: `批量${label}`, message: `将对 ${selectedEndpointCount.value} 个协议服务执行${label}。系统会按受影响节点去重，同一节点只发布一次完整配置并保留回滚；部分失败不会掩盖其他节点结果。`, confirmText: '确认执行', tone: action === 'disable' ? 'danger' : 'primary' })
  if (!accepted) return
  bulkBusy.value = action; error.value = ''; message.value = ''
  try {
    const messages: string[] = []
    if (selectionAllMatching.value || listenerIDs.length) {
      const scope = protocolBatchScope()
      const task = action === 'deploy' ? await createProtocolBatchDeployment(scope) : await updateProtocolEndpointsBatch({ ...scope, is_active: action === 'enable' })
      trackAdminTask(task)
      messages.push(`后台任务 #${task.id} 已接受`)
    }
    if (action !== 'deploy' && forwards.length) {
      const enabled = action === 'enable'
      for (const item of forwards) {
        const entry = item.forward!
        await saveNetworkEntry(entry.id, {
          deployment_mode: entry.deployment_mode || 'managed', network: entry.network, name: entry.name,
          node_id: entry.node_id, parent_protocol_id: entry.endpoint_id, endpoint_id: entry.endpoint_id,
          address: entry.address, listen_address: entry.listen_address, port: entry.port, public_port: entry.public_port,
          enabled, revision: entry.revision, node_group_membership_changes: [],
        })
      }
      messages.push(`已更新 ${forwards.length} 条转发入口`)
    }
    clearSelection()
    await refresh()
    message.value = `${messages.join('，')}；最终结果会显示在列表与任务托盘。`
  } catch (e: any) { error.value = e?.response?.data?.message || '批量协议任务创建失败。' }
  finally { bulkBusy.value = '' }
}
function isTogglePending(endpoint: ProtocolEndpointListItem) {
  const key = `${endpoint.service_kind || 'listener'}:${endpoint.id}`
  const taskID = endpoint.forward ? 0 : toggleTaskIDs[endpoint.id]
  return toggleBusyKeys.has(key) || Boolean(taskID && (trackedTaskSummaries[taskID]?.status ?? 0) < 2)
}
watch(() => Object.entries(toggleTaskIDs).map(([id, taskID]) => `${id}:${trackedTaskSummaries[taskID]?.status ?? 0}`).join(','), () => {
  let changed = false
  for (const [id, taskID] of Object.entries(toggleTaskIDs)) {
    if ((trackedTaskSummaries[taskID]?.status ?? 0) < 2) continue
    delete toggleTaskIDs[Number(id)]
    changed = true
  }
  if (changed) void refresh()
})
async function toggleEndpoint(endpoint: ProtocolEndpointListItem, enabled: boolean) {
  if (isTogglePending(endpoint) || endpoint.is_active === enabled) return
  if (enabled && !endpoint.forward && !endpoint.kernel_supported) { error.value = endpoint.kernel_unsupported_reason || '当前内核不支持启用此协议。'; return }
  if (!enabled && !await confirmAction({ title: '停用协议服务？', message: `「${endpoint.name}」停用后会停止向用户交付这条线路。`, confirmText: '停用', tone: 'danger' })) return
  const key = `${endpoint.service_kind || 'listener'}:${endpoint.id}`
  toggleBusyKeys.add(key)
  error.value = ''; message.value = ''
  try {
    if (endpoint.forward) {
      const entry = endpoint.forward
      await saveNetworkEntry(entry.id, {
        deployment_mode: entry.deployment_mode || 'managed', network: entry.network, name: entry.name,
        node_id: entry.node_id, parent_protocol_id: entry.endpoint_id, endpoint_id: entry.endpoint_id,
        address: entry.address, listen_address: entry.listen_address, port: entry.port, public_port: entry.public_port,
        enabled, revision: entry.revision, node_group_membership_changes: [],
      })
      message.value = `${entry.name} 已${enabled ? '启用' : '停用'}；节点发布状态请以列表结果为准。`
      await refresh()
    } else {
      const task = await updateProtocolEndpointsBatch({ protocol_endpoint_ids: [endpoint.id], is_active: enabled })
      trackAdminTask(task)
      toggleTaskIDs[endpoint.id] = task.id
      message.value = `后台任务 #${task.id} 已接受；状态将在任务完成后更新。`
    }
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || `${endpoint.name} 状态更新失败，请刷新后重试。`
    if (cause?.response?.status === 409) await refresh()
  } finally { toggleBusyKeys.delete(key) }
}
function randomUUID() { if (globalThis.crypto?.randomUUID) return globalThis.crypto.randomUUID(); return 'xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx'.replace(/[xy]/g, char => { const value = Math.random() * 16 | 0; return (char === 'x' ? value : (value & 0x3) | 0x8).toString(16) }) }
function randomSecret(length = 24) { const chars = 'ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789'; const values = new Uint8Array(length); if (globalThis.crypto?.getRandomValues) globalThis.crypto.getRandomValues(values); else for (let index = 0; index < length; index++) values[index] = Math.floor(Math.random() * 256); return Array.from(values, value => chars[value % chars.length]).join('') }
function parseObject(value: string) { try { const parsed = JSON.parse(value || '{}'); return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {} } catch { return {} } }
function readEgressConfig() {
  if (Number(form.egress_proxy_pool_id) > 0) {
    Object.assign(egress, emptyEgress(), { enabled: true, mode: 'pool' })
    return
  }
  const config: any = parseObject(form.egress_config)
  const protocol = String(config.type || '').toLowerCase()
  if (!protocol) {
    Object.assign(egress, emptyEgress())
    return
  }
  const tls = config.tls || {}
  const reality = config.reality || {}
  Object.assign(egress, emptyEgress(), {
    enabled: true,
    protocol,
    address_family: config.dial?.address_family || 'auto',
    interface: config.dial?.interface || '',
    source_ip: config.dial?.source_ip || '',
    server: config.server || '',
    port: Number(config.port || (protocol === 'socks5' ? 1080 : protocol === 'http' ? 8080 : 443)),
    username: config.username || '',
    password: config.password || '',
    cipher: config.cipher || (protocol === 'vmess' ? 'aes-128-gcm' : 'chacha20-ietf-poly1305'),
    id: config.id || config.uuid || '',
    congestion_control: config.congestion_control || 'bbr',
    server_name: tls.server_name || reality.server_name || config.server_name || config.sni || '',
    insecure: Boolean(tls.insecure ?? config.insecure),
    base: JSON.parse(JSON.stringify(config)),
  })
}
function buildEgressConfig() {
  if (!egress.enabled) {
    form.egress_config = ''
    form.egress_proxy_pool_id = 0
    form.egress_pool_selector = ''
    return
  }
  if (egress.mode === 'pool') {
    form.egress_config = ''
    return
  }
  form.egress_proxy_pool_id = 0
  form.egress_pool_selector = ''
  if (egress.protocol === 'direct') {
    const dial: Record<string, string> = { address_family: egress.address_family || 'auto' }
    if (String(egress.interface || '').trim()) dial.interface = String(egress.interface).trim()
    if (String(egress.source_ip || '').trim()) dial.source_ip = String(egress.source_ip).trim()
    form.egress_config = JSON.stringify({ type: 'direct', dial }, null, 2)
    return
  }
  const base = String(egress.base?.type || '').toLowerCase() === egress.protocol ? JSON.parse(JSON.stringify(egress.base)) : {}
  const config: any = { ...base, type: egress.protocol, server: String(egress.server || '').trim(), port: Number(egress.port) }
  if (egress.protocol === 'socks5') {
    if (egress.username) config.username = egress.username; else delete config.username
    if (egress.password) config.password = egress.password; else delete config.password
  } else if (egress.protocol === 'http') {
    if (egress.username) config.username = egress.username; else delete config.username
    if (egress.password) config.password = egress.password; else delete config.password
    if (egress.server_name || config.tls) {
      config.tls = { ...(config.tls || {}), ...(egress.server_name ? { server_name: egress.server_name } : {}), insecure: Boolean(egress.insecure) }
    }
  } else if (egress.protocol === 'shadowsocks') {
    config.password = egress.password
    config.cipher = egress.cipher
  } else if (egress.protocol === 'vless' || egress.protocol === 'vmess') {
    config.id = egress.id
    if (egress.protocol === 'vmess') config.cipher = egress.cipher || 'aes-128-gcm'
    if (config.reality && egress.server_name) config.reality = { ...config.reality, server_name: egress.server_name }
    else if (egress.server_name || config.tls) config.tls = { ...(config.tls || {}), server_name: egress.server_name || config.server, insecure: Boolean(egress.insecure) }
  } else if (egress.protocol === 'anytls') {
    config.password = egress.password
    config.tls = { ...(config.tls || {}), server_name: egress.server_name || config.server, insecure: Boolean(egress.insecure) }
  } else if (egress.protocol === 'tuic') {
    config.uuid = egress.id
    config.password = egress.password
    config.congestion_control = egress.congestion_control || 'bbr'
    config.server_name = egress.server_name || config.server
    config.insecure = Boolean(egress.insecure)
  } else {
    config.password = egress.password
    if (egress.protocol === 'mieru') {
      if (egress.username) config.username = egress.username; else delete config.username
    }
    if (egress.protocol === 'trojan') {
      config.sni = egress.server_name || config.server
      config.insecure = Boolean(egress.insecure)
    }
    if (egress.protocol === 'hysteria2') {
      config.server_name = egress.server_name || config.server
      config.insecure = Boolean(egress.insecure)
    }
  }
  form.egress_config = JSON.stringify(config, null, 2)
}
async function parseEgressImport() {
  egressImportError.value = ''
  egressParsing.value = true
  try {
    const result = await parseProtocolEndpointEgress(egress.import_text)
    form.egress_config = JSON.stringify(result.config, null, 2)
    readEgressConfig()
    egress.import_text = ''
    egress.mode = 'manual'
  } catch (cause: any) {
    egressImportError.value = cause?.response?.data?.error?.fields?.egress_import || cause?.response?.data?.data?.fields?.egress_import || cause?.response?.data?.fields?.egress_import || cause?.response?.data?.message || '无法解析出口配置。'
  } finally {
    egressParsing.value = false
  }
}
function adminContextLink(path: string, query: Record<string, string>) { return withAdminReturnTo(path, route.fullPath, query) }

async function loadProtocolCapabilities() {
  try {
    const version = await getVersion()
    for (const protocol of protocols) {
      const capability = version.protocol_capabilities?.[protocol]
      if (capability) protocolCapabilities[protocol] = capability
    }
  } catch {
    // Fail closed for Mieru. Other protocols retain their established panel
    // defaults so a transient version request does not disable the page.
  }
}
async function refresh() {
  await loadEndpoints()
}
async function syncURL(replace = false) {
  const page = Math.floor(offset.value / limit.value) + 1
  const location = { query: {
    ...preserveAdminReturnTo(route.query.return_to),
    ...(serviceKind.value !== 'all' ? {kind:serviceKind.value} : {}),
    ...(filters.q ? { q: filters.q } : {}),
    ...(filters.node ? {node:String(filters.node)} : {}), ...(filters.group ? {group:String(filters.group)} : {}),
    ...(filters.protocol ? { protocol: filters.protocol } : {}),
    ...(filters.active ? { active: filters.active } : {}),
    ...(filters.deployment ? { deployment: filters.deployment } : {}),
    ...(groupedByNode.value ? { view: 'nodes' } : {}),
    ...(sortField.value !== 'sort_order' ? { sort: sortField.value } : {}),
    ...(sortField.value !== 'sort_order' || sortDirection.value !== 'asc' ? { direction: sortDirection.value } : {}),
    ...(density.value !== 'compact' ? { density: density.value } : {}),
    ...(page > 1 ? { page: String(page) } : {}),
    ...(limit.value !== 50 ? { limit: String(limit.value) } : {}),
    ...(selectedEndpointDetail.value ? { endpoint: String(selectedEndpointDetail.value.id) } : {}),
    ...(selectedEndpointDetail.value && deploymentOffset.value > 0 ? { deployment_page: String(Math.floor(deploymentOffset.value / deploymentLimit.value) + 1) } : {}),
    ...(selectedEndpointDetail.value && deploymentLimit.value !== 25 ? { deployment_limit: String(deploymentLimit.value) } : {}),
  } }
  await (replace ? router.replace(location) : router.push(location))
}
async function applyFilters() { clearSelection(); offset.value = 0; await syncURL(); await refresh() }
async function resetFilters() { serviceKind.value = 'all'; Object.assign(filters, { q: '', protocol: '', active: '', node:0,group:0, deployment:'' }); await applyFilters() }
async function changePage(value: { offset: number; limit: number }) { offset.value = value.offset; limit.value = value.limit; await syncURL(); await refresh() }
async function setGroupedView(grouped: boolean) { groupedByNode.value = grouped; offset.value = 0; clearSelection(); await syncURL(); await refresh() }
async function setSort(field: string) { const next = resolveSortField(field, protocolSortFields, 'sort_order'); const currentField = groupedByNode.value ? 'node_id' : sortField.value; const currentDirection = groupedByNode.value ? 'asc' : sortDirection.value; sortDirection.value = nextSortDirection(currentField, next, currentDirection, next === 'name' || next === 'protocol' || next === 'node_id' ? 'asc' : 'desc'); sortField.value = next; groupedByNode.value = false; offset.value = 0; clearSelection(); await syncURL(); await refresh() }
async function setDensity(value: 'compact' | 'comfortable') { density.value = value; await syncURL(true) }
async function loadDetail(endpointID: number, summary?: ProtocolEndpointListItem | null, updateURL = false) {
  const requestID = endpointID
  detailLoadingID.value = requestID
  error.value = ''
  try {
    const detail = await fetchProtocolEndpoint(endpointID)
    if (detailLoadingID.value !== requestID) return
    selectedEndpointDetail.value = detail
    selectedEndpointSummary.value = summary || endpoints.value.find(item => item.id === endpointID) || null
    if (updateURL) await syncURL()
    await Promise.all([loadDeployments(), loadUsageResets(endpointID)])
  } catch (cause: any) {
    if (detailLoadingID.value === requestID) error.value = cause?.response?.data?.message || '协议服务详情加载失败。'
  } finally {
    if (detailLoadingID.value === requestID) detailLoadingID.value = 0
  }
}
async function loadUsageResets(endpointID: number) {
  usageResetsLoading.value = true
  usageResetsError.value = ''
  usageResets.value = []
  try {
    const rows = await fetchProtocolEndpointUsageResets(endpointID)
    if (selectedEndpointDetail.value?.id === endpointID) usageResets.value = rows
  } catch (cause: any) {
    if (selectedEndpointDetail.value?.id === endpointID) usageResetsError.value = cause?.response?.data?.message || '统计周期加载失败。'
  } finally {
    usageResetsLoading.value = false
  }
}
function openUsageReset(endpoint: Pick<ProtocolEndpointListItem, 'id' | 'name' | 'usage'>, fromRow = false) {
  if (endpoint.usage?.traffic_projection_pending) return
  usageResetReason.value = ''
  usageResetError.value = ''
  usageResetTarget.value = {
    id: endpoint.id,
    name: endpoint.name,
    returnFocusSelector: fromRow ? `[data-row-action-trigger='protocol-${endpoint.id}']` : undefined,
  }
}
async function saveUsageReset() {
  const endpointID = usageResetTarget.value?.id
  if (!endpointID || usageResetSaving.value || !usageResetReason.value.trim()) return
  usageResetSaving.value = true
  usageResetError.value = ''
  try {
    await resetProtocolEndpointUsage(endpointID, usageResetReason.value)
    usageResetTarget.value = null
    message.value = '流量已重置。'
    await Promise.all([
      refresh(),
      selectedEndpointDetail.value?.id === endpointID ? loadDetail(endpointID) : Promise.resolve(),
    ])
  } catch (cause: any) {
    usageResetError.value = cause?.response?.data?.message || '重置统计失败，请稍后重试。'
  } finally {
    usageResetSaving.value = false
  }
}
async function openDetail(endpoint: ProtocolEndpointListItem) {
  if (endpoint.forward) {
    selectedEndpointSummary.value = endpoint
    selectedEndpointDetail.value = { ...endpoint, forward: endpoint.forward }
    usageResets.value = []
    return
  }
  deploymentOffset.value = 0; deploymentLimit.value = 25; await loadDetail(endpoint.id, endpoint, true)
}
async function closeDetail() { selectedEndpointDetail.value = null; selectedEndpointSummary.value = null; usageResets.value = []; deploymentOffset.value = 0; await syncURL() }
async function editSelectedEndpoint() { const endpoint = selectedEndpointSummary.value; if (!endpoint) return; await closeDetail(); openEdit(endpoint) }
async function addRelayForSelectedEndpoint() { const endpoint = selectedEndpointSummary.value; if (!endpoint || endpoint.forward) return; await closeDetail(); await openAddRelay(endpoint) }
async function copySelectedEndpoint() { const endpoint = selectedEndpointSummary.value; if (!endpoint) return; await closeDetail(); await openCopy(endpoint) }
async function changeDeploymentPage(value: { offset: number; limit: number }) { deploymentOffset.value = value.offset; deploymentLimit.value = value.limit; await syncURL(); await loadDeployments() }
function handleNodeSelect(node: AdminNodeListItem | null) {
  const previousNodeID = selectedNode.value?.id || 0
  selectedNode.value = node
  if (previousNodeID && node?.id !== previousNodeID) { form.parent_protocol_id = 0; form.managed_certificate_id = 0 }
  void loadManagedCertificates(node?.id || 0)
  if (!form.id && !copySourceID.value && node?.address) form.address = node.address
  if (!form.id && !copySourceID.value) suggestName()
}
function useNodeAddress() { if (selectedNode.value?.address) form.address = selectedNode.value.address }
function suggestName() { if (!selectedNode.value) return; form.name = `${selectedNode.value.name} ${protocolLabel(form.protocol)}` }
function handleProtocolChange() {
  if (!form.id) suggestName()
  structured.cipher = form.protocol === 'shadowsocks' ? 'chacha20-ietf-poly1305' : 'aes-128-gcm'
  structured.security = form.protocol === 'vless' ? 'none' : 'tls'
  structured.transport = supportsSelectableTransport.value ? 'tcp' : ''
  if (!['vless', 'vmess', 'trojan', 'hysteria2', 'anytls', 'tuic'].includes(form.protocol)) form.managed_certificate_id = 0
}
async function regenerateRealityKeys() {
  if (realityKeyBusy.value) return
  realityKeyBusy.value = true
  editorError.value = ''
  try {
    const pair = await generateRealityKeyPair()
    structured.reality_private_key = pair.private_key
    structured.reality_public_key = pair.public_key
    structured.reality_short_id = pair.short_id
  } catch (cause: any) {
    editorError.value = cause?.response?.data?.message || 'Reality 密钥生成失败。'
  } finally {
    realityKeyBusy.value = false
  }
}

async function applyRealityTemplate() {
  if (realityTemplateBusy.value) return
  realityTemplateBusy.value = true
  editorError.value = ''
  try {
    const template = await generateRealityTemplate(realityPreset.value)
    structured.security = 'reality'
    structured.reality_private_key = template.private_key
    structured.reality_public_key = template.public_key
    structured.reality_short_id = template.short_id
    structured.reality_server_name = template.server_name
    structured.reality_fingerprint = template.client_fingerprint
  } catch (cause: any) {
    editorError.value = cause?.response?.data?.message || 'Reality 场景模板应用失败。'
  } finally {
    realityTemplateBusy.value = false
  }
}
function applyAnytlsRecommendation(payload: { managedCertificateId: number; serverName: string; updateServerName: boolean }) {
  form.managed_certificate_id = payload.managedCertificateId
  if (payload.updateServerName) structured.server_name = payload.serverName
  editorErrors.clear('managed_certificate_id')
  editorErrors.clear('structured.cert_path')
  editorErrors.clear('structured.key_path')
  editorErrors.clear('structured.server_name')
}
async function loadManagedCertificates(nodeID: number) {
  if (!nodeID) { managedCertificates.value = []; return }
  try { managedCertificates.value = (await fetchManagedCertificatesPage({ nodeId: nodeID, limit: 200 })).items }
  catch { managedCertificates.value = [] }
}
async function openOrdering() {
  orderingReturnPath = route.fullPath
  orderingOpen.value = true
  error.value = ''
  message.value = ''
  orderingLoading.value = true
  orderingError.value = ''
  orderingItems.value = []
  orderingOriginalIDs.value = []
  orderingVersion.value = ''
  try {
    const snapshot = await fetchSubscriptionDeliveryOrder()
    orderingItems.value = snapshot.items.slice()
    orderingOriginalIDs.value = snapshot.items.map(item => item.key)
    orderingVersion.value = snapshot.version
    clearSelection()
    Object.assign(filters, { q: '', protocol: '', active: '', node: 0, group: 0 })
    serviceKind.value = 'all'
    groupedByNode.value = false
    sortField.value = 'sort_order'
    sortDirection.value = 'asc'
    offset.value = 0
    await syncURL(true)
    await refresh()
  } catch (cause: any) {
    orderingError.value = cause?.response?.data?.message || '完整订阅展示顺序加载失败。'
  } finally {
    orderingLoading.value = false
  }
}
async function reloadOrdering() {
  if (orderingDirty.value && !await confirmAction({ title: '重新加载展示顺序？', message: '当前未保存的顺序调整将丢失。', confirmText: '重新加载', tone: 'danger' })) return
  await openOrdering()
}
async function closeOrdering() {
  if (orderingSaving.value) return
  if (orderingDirty.value && !await confirmAction({ title: '放弃未保存的展示顺序？', message: '当前调整尚未保存，收起后会丢失。', confirmText: '放弃调整', tone: 'danger' })) return
  await finishOrdering()
}
async function finishOrdering() {
  orderingDialogOpen.value = false
  orderingOpen.value = false
  orderingDragKey.value = ''
  orderingDropKey.value = ''
  orderingError.value = ''
  if (orderingReturnPath && orderingReturnPath !== route.fullPath) await router.replace(orderingReturnPath)
  else await refresh()
  orderingReturnPath = ''
}
function moveOrderingItem(index: number, delta: -1 | 1) {
  orderingItems.value = moveProtocolEndpointOrder(orderingItems.value, index, delta)
}
function moveOrderingByKey(endpoint: ProtocolEndpointListItem, delta: -1 | 1) {
  if (orderingLoading.value || orderingSaving.value) return
  const index = orderingItems.value.findIndex(item => item.key === endpointOrderKey(endpoint))
  if (index >= 0) moveOrderingItem(index, delta)
}
function handleOrderingRowKeydown(event: KeyboardEvent, endpoint: ProtocolEndpointListItem) {
  if (!orderingOpen.value || event.target !== event.currentTarget || (event.key !== 'ArrowUp' && event.key !== 'ArrowDown')) return
  event.preventDefault()
  moveOrderingByKey(endpoint, event.key === 'ArrowUp' ? -1 : 1)
}
function startOrderingDrag(event: DragEvent, endpoint: ProtocolEndpointListItem) {
  if (orderingLoading.value || orderingSaving.value) { event.preventDefault(); return }
  orderingDragKey.value = endpointOrderKey(endpoint)
  if (event.dataTransfer) {
    event.dataTransfer.effectAllowed = 'move'
    event.dataTransfer.setData('text/plain', orderingDragKey.value)
    if (event.currentTarget instanceof HTMLElement) event.dataTransfer.setDragImage(event.currentTarget, 18, 18)
  }
}
function allowOrderingDrop(event: DragEvent, endpoint: ProtocolEndpointListItem) {
  if (!orderingDragKey.value || orderingDragKey.value === endpointOrderKey(endpoint)) return
  event.preventDefault()
  if (event.dataTransfer) event.dataTransfer.dropEffect = 'move'
  orderingDropKey.value = endpointOrderKey(endpoint)
}
function stopOrderingDrag() { orderingDragKey.value = ''; orderingDropKey.value = '' }
function dropOrderingOn(event: DragEvent, endpoint: ProtocolEndpointListItem) {
  event.preventDefault()
  const from = orderingItems.value.findIndex(item => item.key === orderingDragKey.value)
  const to = orderingItems.value.findIndex(item => item.key === endpointOrderKey(endpoint))
  if (from >= 0 && to >= 0) orderingItems.value = moveProtocolEndpointOrderTo(orderingItems.value, from, to)
  stopOrderingDrag()
}
async function saveOrdering() {
  if (!orderingDirty.value || orderingSaving.value) return
  orderingSaving.value = true
  orderingError.value = ''
  try {
    const result = await updateSubscriptionDeliveryOrder({
      ordered_keys: orderingItems.value.map(item => item.key),
      expected_version: orderingVersion.value,
    })
    orderingItems.value = result.items.slice()
    orderingOriginalIDs.value = result.items.map(item => item.key)
    orderingVersion.value = result.version
    message.value = '订阅展示顺序已保存；后续客户端订阅将按新顺序渲染，无需发布节点。'
    await finishOrdering()
  } catch (cause: any) {
    orderingError.value = cause?.response?.data?.message || '订阅展示顺序保存失败，请重新加载完整列表后重试。'
  } finally {
    orderingSaving.value = false
  }
}

function closeEditor() { if (!saving.value) { protocolEditorGeneration++; editorOpen.value = false } }
async function openCreate(preselectNodeID = 0) {
  protocolEditorGeneration++; protocolRecoveryConflict.value = false; protocolRecovered.value = false
  copySourceID.value = 0
  originalNodeID.value = 0
  originalPort.value = 0
  originalPublicPort.value = 0
  originalNodeGroupMemberships.value = []
  membershipRevisionConflict.value = false
  selectedNode.value = null
  Object.assign(form, emptyForm())
  Object.assign(structured, emptyStructured())
  Object.assign(egress, emptyEgress())
  egressImportError.value = ''
  editorStep.value = 1
  editorError.value = ''
  editorErrors.clear()
  try {
    const [nodePage] = await Promise.all([
      preselectNodeID
        ? fetchNodesPage({ nodeId: preselectNodeID, limit: 1 })
        : fetchNodesPage({ enabled: true, limit: 1, sort: 'name', direction: 'asc' }),
      loadParentServiceOptions(),
    ])
    const node = nodePage.items[0] || null
    selectedNode.value = node
    Object.assign(form, { node_id: node?.id || preselectNodeID || 0, address: node?.address || '' })
    await loadManagedCertificates(node?.id || preselectNodeID || 0)
    suggestName()
  } catch {
    editorError.value = '节点列表暂时无法加载；恢复连接后可在上方搜索并选择承载节点。'
  }
  editorState.markClean()
  recordProtocolRecoveryBase()
  editorOpen.value = true
}
async function openAddRelay(endpoint: ProtocolEndpointListItem) {
  protocolEditorGeneration++; protocolRecoveryConflict.value = false; protocolRecovered.value = false
  copySourceID.value = 0
  originalNodeID.value = 0
  originalPort.value = 0
  originalPublicPort.value = 0
  originalNodeGroupMemberships.value = []
  membershipRevisionConflict.value = false
  selectedNode.value = null
  Object.assign(form, emptyForm(), {
    deployment_mode: 'managed',
    parent_protocol_id: endpoint.id,
    name: `${endpoint.name} 中转`,
    listen_address: '0.0.0.0',
    port: 10000,
    public_port: 10000,
  })
  Object.assign(structured, emptyStructured())
  Object.assign(egress, emptyEgress())
  egressImportError.value = ''
  editorStep.value = 1
  editorError.value = ''
  editorErrors.clear()
  await loadParentServiceOptions(endpoint.id, `${endpoint.name} · ${protocolLabel(endpoint.protocol)}`)
  editorState.markClean()
  recordProtocolRecoveryBase()
  editorOpen.value = true
}
async function openEdit(endpoint: any) {
  protocolEditorGeneration++; protocolRecoveryConflict.value = false; protocolRecovered.value = false
  copySourceID.value = 0
  membershipRevisionConflict.value = false
  error.value = ''
  if (endpoint.forward) {
    const entry = endpoint.forward
    try {
      const nodePage = entry.deployment_mode !== 'external' && entry.node_id
        ? await fetchNodesPage({ nodeId: entry.node_id, limit: 1 })
        : { items: [] }
      selectedNode.value = nodePage.items[0] || null
      originalNodeID.value = entry.node_id || 0
      originalPort.value = entry.port || 0
      originalPublicPort.value = entry.public_port || 0
      const memberships = (entry.node_group_memberships || []).map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
      originalNodeGroupMemberships.value = memberships.map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
      const parentID = entry.endpoint_id || endpoint.parent_protocol_id || 0
      Object.assign(form, emptyForm(), {
        id: entry.id,
        node_id: entry.node_id || 0,
        name: entry.name || endpoint.name,
        protocol: endpoint.protocol || 'vless',
        deployment_mode: entry.deployment_mode || 'managed',
        forward_network: entry.network || 'tcp_udp',
        parent_protocol_id: parentID,
        address: entry.address || endpoint.address || '',
        listen_address: entry.listen_address || '0.0.0.0',
        port: entry.port || 10000,
        public_port: entry.public_port || 10000,
        is_active: Boolean(entry.enabled ?? endpoint.is_active),
        forward_has_path: Boolean(entry.has_path),
        forward_path_mode: entry.proxy_pool_id ? 'pool' : entry.has_path ? 'keep' : 'direct',
        egress_proxy_pool_id: entry.proxy_pool_id || 0,
        egress_pool_selector: entry.proxy_pool_selector || '',
        revision: entry.revision || 0,
        node_group_memberships: memberships,
      })
      await loadParentServiceOptions(parentID, entry.endpoint_name ? `${entry.endpoint_name} · ${protocolLabel(endpoint.protocol)}` : '')
      editorState.markClean()
      recordProtocolRecoveryBase()
      editorStep.value = 1
      editorError.value = ''
      editorErrors.clear()
      editorOpen.value = true
    } catch (e: any) {
      error.value = e?.response?.data?.message || '转发服务详情加载失败。'
    }
    return
  }
  try {
    const [detail, nodePage] = await Promise.all([
      fetchProtocolEndpoint(endpoint.id),
      fetchNodesPage({ nodeId: endpoint.node_id, limit: 1 }),
    ])
    selectedNode.value = nodePage.items[0] || null
    originalNodeID.value = detail.node_id
    originalPort.value = detail.port
    originalPublicPort.value = detail.public_port
    const memberships = (detail.node_group_memberships || []).map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
    originalNodeGroupMemberships.value = memberships.map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
    Object.assign(form, emptyForm(), detail, {
      parent_protocol_id: detail.parent_protocol_id || 0,
      managed_certificate_id: detail.managed_certificate_id || 0,
      active_credentials: detail.usage?.active_credentials || 0,
      listen_address: detail.listen_address || '0.0.0.0',
      config: detail.config || '{}',
      egress_config: detail.egress_config || '',
      egress_proxy_pool_id: detail.egress_proxy_pool_id || 0,
      egress_pool_selector: detail.egress_pool_selector || '',
      client_config: detail.client_config || '{}',
      optional_config: detail.optional_config || '{}',
      tags: detail.tags || '[]',
      node_group_memberships: memberships,
    })
    await loadManagedCertificates(detail.node_id)
    readStructuredConfig()
    readEgressConfig()
    editorState.markClean()
    recordProtocolRecoveryBase(detail)
    editorStep.value = 1
    editorError.value = ''
    editorErrors.clear()
    editorOpen.value = true
  } catch (e: any) {
    error.value = e?.response?.data?.message || '协议详情加载失败。'
  }
}

async function openCopy(endpoint: ProtocolEndpointListItem) {
  protocolEditorGeneration++; protocolRecoveryConflict.value = false; protocolRecovered.value = false
  if (!endpoint.kernel_supported) {
    error.value = endpoint.kernel_unsupported_reason || '当前内核不支持复制此协议。'
    return
  }
  copySourceID.value = endpoint.id
  originalNodeID.value = 0
  originalPort.value = 0
  originalPublicPort.value = 0
  originalNodeGroupMemberships.value = []
  membershipRevisionConflict.value = false
  error.value = ''
  try {
    const [detail, nodePage] = await Promise.all([
      fetchProtocolEndpoint(endpoint.id),
      fetchNodesPage({ nodeId: endpoint.node_id, limit: 1 }),
    ])
    selectedNode.value = nodePage.items[0] || null
    await loadManagedCertificates(detail.node_id)
    Object.assign(form, emptyForm(), detail, {
      id: 0,
      name: `${detail.name} 副本`,
      is_active: true,
      active_credentials: 0,
      parent_protocol_id: detail.parent_protocol_id || 0,
      listen_address: detail.listen_address || '0.0.0.0',
      config: detail.config || '{}',
      egress_config: detail.egress_config || '',
      egress_proxy_pool_id: detail.egress_proxy_pool_id || 0,
      egress_pool_selector: detail.egress_pool_selector || '',
      client_config: detail.client_config || '{}',
      optional_config: detail.optional_config || '{}',
      tags: detail.tags || '[]',
      node_group_memberships: [],
    })
    readStructuredConfig()
    readEgressConfig()
    editorStep.value = 1
    editorError.value = ''
    editorErrors.clear()
    editorState.markClean()
    recordProtocolRecoveryBase()
    editorOpen.value = true
  } catch (e: any) {
    copySourceID.value = 0
    error.value = e?.response?.data?.message || '协议配置复制失败。'
  }
}
async function reloadNodeGroupMemberships() {
  if (!form.id || membershipReloading.value) return
  membershipReloading.value = true
  try {
    const detail = await fetchProtocolEndpoint(form.id)
    const memberships = (detail.node_group_memberships || []).map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
    form.node_group_memberships = memberships
    originalNodeGroupMemberships.value = memberships.map((item: ProtocolEndpointNodeGroupMembership) => ({ ...item }))
    membershipRevisionConflict.value = false
    editorErrors.clear('node_group_membership_changes')
  } catch (cause: any) {
    editorErrors.formError.value = cause?.response?.data?.message || '节点组关联加载失败，请稍后重试。'
  } finally {
    membershipReloading.value = false
  }
}

function readStructuredConfig() {
  const server: any = parseObject(form.config), client: any = parseObject(form.client_config)
  structured.credential = server.users?.[0]?.id || client.id || randomUUID()
  structured.username = server.users?.[0]?.username || client.username || 'subscriber'
  structured.password = server.password || server.users?.[0]?.password || client.password || randomSecret()
  structured.cipher = server.cipher || server.users?.[0]?.cipher || client.cipher || (form.protocol === 'shadowsocks' ? 'chacha20-ietf-poly1305' : 'aes-128-gcm')
  structured.security = server.reality ? 'reality' : server.tls ? 'tls' : 'none'
  structured.transport = server.ws || client.ws ? 'ws' : server.grpc || client.grpc ? 'grpc' : server.h2 || client.h2 ? 'h2' : server.http_upgrade || client.http_upgrade ? 'http_upgrade' : server.split_http || client.split_http ? 'split_http' : 'tcp'
  structured.transport_path = server.ws?.path || client.ws?.path || server.h2?.path || client.h2?.path || server.http_upgrade?.path || client.http_upgrade?.path || server.split_http?.path || client.split_http?.path || '/'
  structured.transport_host = server.h2?.host || client.h2?.host || server.http_upgrade?.host || client.http_upgrade?.host || server.split_http?.host || client.split_http?.host || ''
  structured.split_http_mode = server.split_http?.mode || client.split_http?.mode || 'auto'
  const grpcNames = server.grpc?.service_names || client.grpc?.service_names || client.grpc?.service_name
  structured.grpc_service_name = (Array.isArray(grpcNames) ? grpcNames[0] : grpcNames) || 'zboard'
  structured.cert_path = server.tls?.cert_path || server.cert_path || ''
  structured.key_path = server.tls?.key_path || server.key_path || ''
  const mtlsSource = (server.tls && typeof server.tls === 'object') ? server.tls : server
  structured.tls_require_client_cert = Boolean(mtlsSource.require_client_cert)
  structured.tls_client_ca_paths = Array.isArray(mtlsSource.client_ca_paths) ? mtlsSource.client_ca_paths.join('\n') : ''
  structured.tls_client_crl_paths = Array.isArray(mtlsSource.client_crl_paths) ? mtlsSource.client_crl_paths.join('\n') : ''
  structured.tls_allowed_spiffe_trust_domains = Array.isArray(mtlsSource.allowed_spiffe_trust_domains) ? mtlsSource.allowed_spiffe_trust_domains.join('\n') : ''
  structured.tls_allowed_client_sans = Array.isArray(mtlsSource.allowed_client_sans) ? mtlsSource.allowed_client_sans.join('\n') : ''
  structured.tls_reload_interval_secs = mtlsSource.reload_interval_secs ? String(mtlsSource.reload_interval_secs) : ''
  const configuredServerName = form.protocol === 'anytls'
    ? [client.tls?.server_name, client.sni, client.server_name, server.sni].find(value => typeof value === 'string' && value.trim()) || ''
    : client.tls?.server_name || client.server_name || client.sni || server.sni || ''
  structured.server_name = form.protocol === 'anytls' ? configuredServerName : (configuredServerName || form.address || '')
  structured.anytls_padding_scheme = formatPaddingSchemeLines(server.padding_scheme)
  structured.anytls_idle_check_interval_secs = client.idle_session_check_interval_secs !== undefined && client.idle_session_check_interval_secs !== null ? String(client.idle_session_check_interval_secs) : ''
  structured.anytls_idle_timeout_secs = client.idle_session_timeout_secs !== undefined && client.idle_session_timeout_secs !== null ? String(client.idle_session_timeout_secs) : ''
  structured.anytls_min_idle_session = client.min_idle_session !== undefined && client.min_idle_session !== null ? String(client.min_idle_session) : ''
  structured.congestion_control = server.congestion_control || client.congestion_control || 'bbr'
  structured.udp_relay_mode = client.udp_relay_mode || 'native'
  structured.zero_rtt_handshake = Boolean(client.zero_rtt_handshake)
  const rawAlpn = client.alpn || server.alpn
  structured.alpn = Array.isArray(rawAlpn) ? rawAlpn.join(', ') : (typeof rawAlpn === 'string' && rawAlpn ? rawAlpn : 'h3')
  structured.sniff = Boolean(server.sniff)
  structured.sniff_override_destination = server.sniff_override_destination !== false
  structured.reality_private_key = server.reality?.private_key || ''
  structured.reality_public_key = client.reality?.public_key || ''
  structured.reality_short_id = client.reality?.short_id || server.reality?.short_ids?.[0] || ''
  structured.reality_server_name = client.reality?.server_name || server.reality?.server_name || ''
  structured.reality_fingerprint = client.reality?.client_fingerprint || 'chrome'
}
function buildGeneratedConfigs() {
  const existingServer: any = parseObject(form.config), existingClient: any = parseObject(form.client_config)
  const server: any = String(existingServer.type || '').toLowerCase() === form.protocol ? { ...existingServer, type: form.protocol } : { type: form.protocol }
  const client: any = String(existingClient.type || '').toLowerCase() === form.protocol ? { ...existingClient, type: form.protocol } : { type: form.protocol }
  client.server = form.address; client.port = Number(form.public_port)
  if (structured.sniff) {
    server.sniff = true
    if (!structured.sniff_override_destination) server.sniff_override_destination = false
    else delete server.sniff_override_destination
  } else {
    delete server.sniff
    delete server.sniff_override_destination
  }
  if (supportsSelectableTransport.value) {
    for (const key of ['ws', 'grpc', 'h2', 'http_upgrade', 'split_http']) { delete server[key]; delete client[key] }
    if (structured.transport === 'ws') {
      const ws = { path: structured.transport_path || '/' }
      server.ws = ws; client.ws = ws
    } else if (structured.transport === 'grpc') {
      const grpc = { service_names: [structured.grpc_service_name] }
      server.grpc = grpc; client.grpc = grpc
    } else if (form.protocol === 'vless' && (structured.transport === 'h2' || structured.transport === 'http_upgrade')) {
      const transport: Record<string, string> = { path: structured.transport_path || '/' }
      if (structured.transport_host.trim()) transport.host = structured.transport_host.trim()
      server[structured.transport] = { ...transport }; client[structured.transport] = { ...transport }
    } else if (form.protocol === 'vless' && structured.transport === 'split_http') {
      const transport: Record<string, string> = { path: structured.transport_path || '/', mode: structured.split_http_mode || 'auto' }
      if (structured.transport_host.trim()) transport.host = structured.transport_host.trim()
      server.split_http = { ...transport }; client.split_http = { ...transport }
    }
  }
  if (form.protocol === 'vless') {
    const flow = String(server.users?.[0]?.flow || '').trim()
    server.users = flow ? [{ flow }] : []
    delete client.id
    if (structured.security === 'tls') {
      server.tls = { ...(server.tls || {}), cert_path: structured.cert_path, key_path: structured.key_path }
      client.tls = { ...(client.tls || {}), server_name: structured.server_name || form.address }
      delete server.reality; delete client.reality
    } else if (structured.security === 'reality') {
      server.reality = { ...(server.reality || {}), private_key: structured.reality_private_key, short_ids: [structured.reality_short_id], server_name: structured.reality_server_name }
      client.reality = { ...(client.reality || {}), public_key: structured.reality_public_key, short_id: structured.reality_short_id, server_name: structured.reality_server_name, client_fingerprint: structured.reality_fingerprint }
      delete server.tls; delete client.tls
    } else {
      delete server.tls; delete client.tls; delete server.reality; delete client.reality
    }
  }
  else if (form.protocol === 'vmess') { server.users = [{ ...(server.users?.[0] || {}), id: structured.credential, cipher: structured.cipher }]; server.tls = { ...(server.tls || {}), cert_path: structured.cert_path, key_path: structured.key_path }; Object.assign(client, { id: structured.credential, cipher: structured.cipher, tls: { ...(client.tls || {}), server_name: structured.server_name || form.address } }) }
  else if (form.protocol === 'trojan') { delete server.password; server.users = []; Object.assign(server, { sni: structured.server_name || form.address, tls: { ...(server.tls || {}), cert_path: structured.cert_path, key_path: structured.key_path } }); delete client.password; Object.assign(client, { sni: structured.server_name || form.address }) }
  else if (form.protocol === 'shadowsocks') { Object.assign(server, { password: structured.password, cipher: structured.cipher }); Object.assign(client, { password: structured.password, cipher: structured.cipher }) }
  else if (form.protocol === 'hysteria2') { delete server.password; server.users = []; if (structured.cert_path) server.cert_path = structured.cert_path; else delete server.cert_path; if (structured.key_path) server.key_path = structured.key_path; else delete server.key_path; delete client.password; Object.assign(client, { insecure: false }) }
  else if (form.protocol === 'anytls') {
    delete server.password; server.users = []
    const certPath = String(structured.cert_path || '').trim()
    const keyPath = String(structured.key_path || '').trim()
    if (form.managed_certificate_id) {
      if (server.tls && typeof server.tls === 'object') {
        const nextTls = { ...server.tls }
        if (certPath) nextTls.cert_path = certPath; else delete nextTls.cert_path
        if (keyPath) nextTls.key_path = keyPath; else delete nextTls.key_path
        if (Object.keys(nextTls).length > 0) server.tls = nextTls; else delete server.tls
      }
    } else {
      server.tls = { ...(server.tls || {}), cert_path: certPath, key_path: keyPath }
    }
    const paddingLines = parsePaddingSchemeLines(structured.anytls_padding_scheme)
    if (paddingLines.length) server.padding_scheme = paddingLines; else delete server.padding_scheme
    delete client.password
    delete client.padding_scheme
    const effectiveSni = String(structured.server_name || '').trim() || String(form.address || '').trim()
    client.tls = { ...(client.tls || {}), server_name: effectiveSni, insecure: false }
    if (!client.tls.client_fingerprint && client.client_fingerprint) client.tls.client_fingerprint = client.client_fingerprint
    for (const key of ['sni', 'server_name', 'insecure', 'client_fingerprint']) delete client[key]
    const checkInterval = parseOptionalNonNegativeInt(structured.anytls_idle_check_interval_secs)
    if (checkInterval.present && checkInterval.valid && checkInterval.value > 0) client.idle_session_check_interval_secs = checkInterval.value
    else delete client.idle_session_check_interval_secs
    const idleTimeout = parseOptionalNonNegativeInt(structured.anytls_idle_timeout_secs)
    if (idleTimeout.present && idleTimeout.valid && idleTimeout.value > 0) client.idle_session_timeout_secs = idleTimeout.value
    else delete client.idle_session_timeout_secs
    const minIdle = parseOptionalNonNegativeInt(structured.anytls_min_idle_session)
    if (minIdle.present && minIdle.valid) client.min_idle_session = minIdle.value
    else delete client.min_idle_session
  }
  else if (form.protocol === 'tuic') {
    delete server.uuid; delete server.password; server.users = []
    if (structured.cert_path) server.cert_path = structured.cert_path; else delete server.cert_path
    if (structured.key_path) server.key_path = structured.key_path; else delete server.key_path
    server.congestion_control = structured.congestion_control || 'bbr'
    const alpn = String(structured.alpn || 'h3').split(',').map(item => item.trim()).filter(Boolean)
    if (alpn.length) server.alpn = alpn; else delete server.alpn
    delete client.uuid; delete client.password
    Object.assign(client, {
      congestion_control: structured.congestion_control || 'bbr',
      udp_relay_mode: structured.udp_relay_mode || 'native',
      zero_rtt_handshake: Boolean(structured.zero_rtt_handshake),
      server_name: structured.server_name || form.address,
      alpn: alpn.length ? alpn : ['h3'],
      insecure: false,
    })
  }
  else if (form.protocol === 'mieru') { server.users = []; delete client.username; delete client.password }
  const applyMtlsFields = (target: Record<string, any>) => {
    const caPaths = splitListInput(structured.tls_client_ca_paths)
    const crlPaths = splitListInput(structured.tls_client_crl_paths)
    const spiffeDomains = splitListInput(structured.tls_allowed_spiffe_trust_domains)
    const clientSans = splitListInput(structured.tls_allowed_client_sans)
    const reloadSecs = structured.tls_reload_interval_secs !== '' && structured.tls_reload_interval_secs !== null && structured.tls_reload_interval_secs !== undefined
      ? Number(structured.tls_reload_interval_secs)
      : 0
    if (caPaths.length) target.client_ca_paths = caPaths; else delete target.client_ca_paths
    if (crlPaths.length) target.client_crl_paths = crlPaths; else delete target.client_crl_paths
    if (structured.tls_require_client_cert) target.require_client_cert = true; else delete target.require_client_cert
    if (spiffeDomains.length) target.allowed_spiffe_trust_domains = spiffeDomains; else delete target.allowed_spiffe_trust_domains
    if (clientSans.length) target.allowed_client_sans = clientSans; else delete target.allowed_client_sans
    if (Number.isInteger(reloadSecs) && reloadSecs > 0) target.reload_interval_secs = reloadSecs; else delete target.reload_interval_secs
  }
  if (usesTLS.value) {
    if (['vless', 'vmess', 'trojan', 'anytls'].includes(form.protocol)) {
      if (server.tls || hasMtlsConfig.value) {
        server.tls = { ...(server.tls || {}) }
        applyMtlsFields(server.tls)
      }
    } else if (['hysteria2', 'tuic'].includes(form.protocol)) {
      applyMtlsFields(server)
    }
  }
  form.config = JSON.stringify(server, null, 2); form.client_config = JSON.stringify(client, null, 2)
}
async function validateStep(step: number) {
  editorError.value = ''
  editorErrors.clear()
  const fields: Record<string, string> = {}
  if (isForwardForm.value) {
    if (step === 1) {
      if (form.deployment_mode === 'managed' && !form.node_id) fields.node_id = '请选择入口承载 VPS。'
      if (!form.name.trim()) fields.name = '请输入服务名称。'
      if (!Number(form.parent_protocol_id)) fields.parent_protocol_id = '请选择目标落地协议。'
      if (!form.address.trim()) fields.address = '请输入客户端可访问的对外地址。'
      if (!isIntegerInRange(form.public_port, 1, 65535)) fields.public_port = '客户端连接端口必须为 1–65535 之间的整数。'
      if (form.deployment_mode === 'managed') {
        if (!form.listen_address.trim()) fields.listen_address = '请输入 VPS 本地监听地址。'
        if (!isIntegerInRange(form.port, 1, 65535)) fields.port = '监听端口必须为 1–65535 之间的整数。'
      }
    }
    if (step === 2) {
      if (form.deployment_mode === 'managed' && form.forward_path_mode === 'pool' && !Number(form.egress_proxy_pool_id)) {
        fields.proxy_pool_id = '请选择共享代理池。'
      }
    }
    if (Object.keys(fields).length) editorStep.value = step
    return editorErrors.applyValidation(fields, protocolFormElement, '请修正标出的字段后继续。')
  }
  if (step === 1) {
    if (!form.node_id) fields.node_id = '请选择承载 VPS。'
    if (!form.name.trim()) fields.name = '请输入服务名称。'
    if (!form.address.trim()) fields.address = '请输入客户端可访问的对外地址。'
    if (!form.listen_address.trim()) fields.listen_address = '请输入 VPS 本地监听地址。'
    if (!isIntegerInRange(form.port, 1, 65535)) fields.port = '监听端口必须为 1–65535 之间的整数。'
    if (!isIntegerInRange(form.public_port, 1, 65535)) fields.public_port = '客户端连接端口必须为 1–65535 之间的整数。'
  }
  if (step === 2) {
    if (!usesManagedCredentials.value && form.protocol !== 'mieru' && !structured.password) fields['structured.password'] = '请输入连接密码。'
    if (!form.managed_certificate_id && requiresTLSFiles.value && !structured.cert_path.trim()) fields['structured.cert_path'] = '请选择托管证书或输入证书文件路径。'
    if (!form.managed_certificate_id && requiresTLSFiles.value && !structured.key_path.trim()) fields['structured.key_path'] = '请选择托管证书或输入私钥文件路径。'
    if (!form.managed_certificate_id && ['hysteria2', 'tuic'].includes(form.protocol) && Boolean(structured.cert_path.trim()) !== Boolean(structured.key_path.trim())) {
      fields['structured.cert_path'] = '证书和私钥路径需要同时填写，或同时留空。'
      fields['structured.key_path'] = '证书和私钥路径需要同时填写，或同时留空。'
    }
    if (form.protocol === 'anytls') {
      Object.assign(fields, validateAnytlsAdvancedFields({
        paddingSchemeText: structured.anytls_padding_scheme,
        idleCheckIntervalSecs: structured.anytls_idle_check_interval_secs,
        idleTimeoutSecs: structured.anytls_idle_timeout_secs,
        minIdleSession: structured.anytls_min_idle_session,
      }))
      const precheck = evaluateAnytlsPrecheck({
        address: form.address,
        publicPort: form.public_port,
        managedCertificateId: form.managed_certificate_id,
        managedCertificates: managedCertificates.value,
        certPath: structured.cert_path,
        keyPath: structured.key_path,
        serverName: structured.server_name,
        paddingSchemeText: structured.anytls_padding_scheme,
        idleCheckIntervalSecs: structured.anytls_idle_check_interval_secs,
        idleTimeoutSecs: structured.anytls_idle_timeout_secs,
        minIdleSession: structured.anytls_min_idle_session,
      })
      for (const item of precheck.items) {
        if (item.status !== 'error') continue
        if (item.id === 'certificate' && form.managed_certificate_id) fields.managed_certificate_id = item.detail
        if (item.id === 'sni') fields['structured.server_name'] = item.detail
      }
    }
    if (usesTLS.value && hasMtlsConfig.value) {
      const reloadRaw = String(structured.tls_reload_interval_secs ?? '').trim()
      const reloadVal = reloadRaw === '' ? undefined : Number(reloadRaw)
      const mtlsErr = validateServerTlsMtlsOptions({
        require_client_cert: Boolean(structured.tls_require_client_cert),
        client_ca_paths: splitListInput(structured.tls_client_ca_paths),
        client_crl_paths: splitListInput(structured.tls_client_crl_paths),
        allowed_spiffe_trust_domains: splitListInput(structured.tls_allowed_spiffe_trust_domains),
        allowed_client_sans: splitListInput(structured.tls_allowed_client_sans),
        reload_interval_secs: reloadVal,
      })
      if (mtlsErr) fields['structured.mtls'] = mtlsErr
    }
    if (supportsSelectableTransport.value && ['ws', 'h2', 'http_upgrade', 'split_http'].includes(structured.transport) && !String(structured.transport_path || '').trim().startsWith('/')) fields['structured.transport_path'] = '传输路径必须以 / 开头。'
    if (supportsSelectableTransport.value && structured.transport === 'grpc' && !String(structured.grpc_service_name || '').trim()) fields['structured.grpc_service_name'] = '请输入 gRPC Service Name。'
    if (form.protocol === 'vless' && structured.security === 'reality') {
      if (!structured.reality_private_key || !structured.reality_public_key) fields['structured.reality_short_id'] = '请生成 Reality 密钥。'
      if (!/^[0-9a-fA-F]{2,16}$/.test(structured.reality_short_id) || structured.reality_short_id.length % 2 !== 0) fields['structured.reality_short_id'] = 'Short ID 必须是 2–16 位偶数长度十六进制字符串。'
      if (!structured.reality_server_name.trim()) fields['structured.reality_server_name'] = '请输入 Reality 伪装域名。'
    }
    if (egress.enabled && egress.mode === 'pool') {
      if (!Number(form.egress_proxy_pool_id)) fields.egress_proxy_pool_id = '请选择共享代理池。'
    } else if (egress.enabled && egress.protocol !== 'direct') {
      if (!String(egress.server || '').trim()) fields['egress.server'] = '请输入出口服务器地址。'
      if (!isIntegerInRange(egress.port, 1, 65535)) fields['egress.port'] = '出口端口必须为 1–65535 之间的整数。'
      if (['shadowsocks', 'trojan', 'hysteria2', 'anytls', 'tuic', 'mieru'].includes(egress.protocol) && !String(egress.password || '')) fields['egress.password'] = '请输入出口密码。'
      if (['vless', 'vmess', 'tuic'].includes(egress.protocol) && !String(egress.id || '').trim()) fields['egress.id'] = '请输入出口用户 ID。'
      if (egress.protocol === 'shadowsocks' && !String(egress.cipher || '').trim()) fields['egress.password'] = '请选择 Shadowsocks 加密方式。'
    }
  }
  if (Object.keys(fields).length) editorStep.value = step
  return editorErrors.applyValidation(fields, protocolFormElement, '请修正标出的字段后继续。')
}
async function nextStep() { if (!await validateStep(editorStep.value)) return; if (editorStep.value === 2 && !isForwardForm.value) { buildGeneratedConfigs(); buildEgressConfig() } editorStep.value++ }
function goToStep(step: number) { if (step === editorStep.value) return; if (!form.id && step > editorStep.value) return; if (step === 3 && !isForwardForm.value) { buildGeneratedConfigs(); buildEgressConfig() } editorError.value = ''; editorStep.value = step }
function validateJSONFields() {
  const fields: Record<string, string> = {}
  try { const server = JSON.parse(form.config); if (!server || Array.isArray(server) || typeof server !== 'object') fields.config = '服务端配置必须是 JSON 对象。'; else if (String(server.type || '').toLowerCase() !== form.protocol) fields.config = '服务端配置的 type 必须与协议一致。' } catch { fields.config = '服务端配置必须是有效 JSON 对象。' }
  if (egress.enabled && egress.mode !== 'pool') {
    try { const outbound = JSON.parse(form.egress_config); if (!outbound || Array.isArray(outbound) || typeof outbound !== 'object') fields.egress_config = '出口配置必须是 JSON 对象。'; else if (String(outbound.type || '').toLowerCase() !== egress.protocol) fields.egress_config = '出口配置的 type 必须与所选出口协议一致。' } catch { fields.egress_config = '出口配置必须是有效 JSON 对象。' }
  }
  for (const [field, label, value, array] of [['client_config', '客户端配置', form.client_config, false], ['optional_config', '可选配置', form.optional_config || '{}', false], ['tags', '标签', form.tags || '[]', true]] as const) {
    try { const parsed = JSON.parse(value); if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed) !== array) fields[field] = `${label} JSON 格式不正确。` } catch { fields[field] = `${label}必须是有效 JSON。` }
  }
  return fields
}
async function save() {
  if (protocolRecoveryConflict.value) return
  if (protocolRecovered.value) {
    const generation = protocolEditorGeneration, actor = protocolRecoveryApp.user.id, token = protocolRecoveryApp.token
    try {
      const fresh = await fetchProtocolEndpoint(form.id)
      if (generation !== protocolEditorGeneration || actor !== protocolRecoveryApp.user.id || token !== protocolRecoveryApp.token || protocolRecoveryApp.reauthRequired) return
      if (!sameRecoveryBaseline(protocolOriginal.value, protocolAssetBaseline(fresh))) { protocolRecoveryConflict.value = true; return }
    } catch { editorError.value = '无法核对原协议服务，保留草稿且未保存。'; return }
  }
  if (isForwardForm.value) {
    if (!await validateStep(1) || !await validateStep(2)) return
    const membershipChanges = buildProtocolNodeGroupMembershipChanges(originalNodeGroupMemberships.value, form.node_group_memberships)
    if (!form.is_active && membershipChanges.some(item => item.member)) {
      editorStep.value = 3
      await editorErrors.applyValidation({
        node_group_membership_changes: '加入节点组前请先启用协议服务。',
      }, protocolFormElement, '节点组关联无法保存。')
      return
    }
    saving.value = true; editorError.value = ''; editorErrors.clear(); error.value = ''; message.value = ''
    try {
      const payload: Record<string, unknown> = {
        deployment_mode: form.deployment_mode,
        network: form.forward_network || 'tcp_udp',
        name: form.name,
        endpoint_id: Number(form.parent_protocol_id),
        parent_protocol_id: Number(form.parent_protocol_id),
        address: form.address,
        public_port: Number(form.public_port),
        enabled: Boolean(form.is_active),
        revision: Number(form.revision) || 0,
        node_group_membership_changes: membershipChanges,
      }
      if (form.deployment_mode === 'external') {
        Object.assign(payload, { node_id: 0, port: Number(form.public_port), listen_address: '0.0.0.0', proxy_pool_id: 0, proxy_pool_selector: '', path_config: {} })
      } else {
        Object.assign(payload, { node_id: Number(form.node_id), port: Number(form.port), listen_address: form.listen_address || '0.0.0.0' })
        if (form.forward_path_mode === 'direct') Object.assign(payload, { path_config: {}, proxy_pool_id: 0, proxy_pool_selector: '' })
        if (form.forward_path_mode === 'pool') Object.assign(payload, { path_config: {}, proxy_pool_id: Number(form.egress_proxy_pool_id), proxy_pool_selector: form.egress_pool_selector || '' })
      }
      await saveNetworkEntry(form.id || 0, payload)
      editorOpen.value = false
      await refresh()
      message.value = '已保存协议转发服务与节点组关联。'
    } catch (e: any) {
      if (e?.response?.data) {
        const normalized = await editorErrors.applyApiError(e, e?.response?.data?.message || '协议转发服务未能保存，请稍后重试。', null, protocolFieldMap)
        const fields = Object.keys(normalized.fields)
        if (fields.some(field => ['node_id', 'name', 'endpoint_id', 'parent_protocol_id', 'address', 'listen_address', 'port', 'public_port'].includes(field))) editorStep.value = 1
        else if (fields.some(field => ['network', 'proxy_pool_id', 'proxy_pool_selector'].includes(field))) editorStep.value = 2
        else editorStep.value = 3
        await editorErrors.focusFirst(protocolFormElement)
      } else editorError.value = e?.message || '协议转发服务保存失败。'
    } finally {
      saving.value = false
    }
    return
  }
  if (!canSaveSelectedProtocol.value) {
    editorError.value = selectedProtocolCapability.value.reason || '当前内核不支持所选协议。'
    return
  }
  if (!await validateStep(1) || !await validateStep(2)) return
  buildGeneratedConfigs()
  buildEgressConfig()
  const jsonFields = validateJSONFields()
  if (Object.keys(jsonFields).length) { editorStep.value = 3; await editorErrors.applyValidation(jsonFields, protocolFormElement, '高级配置格式不正确。'); return }
  const membershipChanges = buildProtocolNodeGroupMembershipChanges(originalNodeGroupMemberships.value, form.node_group_memberships)
  if (!form.is_active && membershipChanges.some(item => item.member)) {
    editorStep.value = 3
    await editorErrors.applyValidation({
      node_group_membership_changes: '加入节点组前请先启用协议服务。',
    }, protocolFormElement, '节点组关联无法保存。')
    return
  }
  const removedMembershipCount = membershipChanges.filter(item => !item.member).length
  if (removedMembershipCount > 0 && !await confirmAction({
    title: `从 ${removedMembershipCount} 个节点组移除此服务？`,
    message: '保存后，引用这些节点组的套餐和活跃订阅将停止交付该服务；系统会在同一事务中创建凭证协调任务，并仅在凭证集合实际变化时发布节点。',
    confirmText: '确认移除并保存',
    tone: 'danger',
  })) return
  if (form.id && originalNodeID.value && form.node_id !== originalNodeID.value) {
    const accepted = await confirmAction({
      title: '切换协议服务的承载节点？',
      message: '现有订阅凭证会随服务迁移；系统将重新分配目标节点上的专用端口，并分别发布原节点和目标节点的完整配置。',
      confirmText: '确认切换并保存',
      tone: 'danger',
    })
    if (!accepted) return
  }
  if (form.id && (Number(form.port) !== originalPort.value || Number(form.public_port) !== originalPublicPort.value)) {
    const accepted = await confirmAction({
      title: '修改协议服务端口？',
      message: '保存后会同步现有凭证与节点配置。监听端口变更需要节点发布成功；客户端连接端口变更后用户需要更新订阅配置。若存在独立端口的历史凭证，服务端会拒绝覆盖。',
      confirmText: '确认修改并保存',
      tone: 'primary',
    })
    if (!accepted) return
  }
  saving.value = true; editorError.value = ''; editorErrors.clear(); error.value = ''; message.value = ''
  const saveStartedAt = performance.now()
  try {
    const creatingCopy = Boolean(copySourceID.value)
    const payload = { node_id: form.node_id, name: form.name, protocol: form.protocol, address: form.address, listen_address: form.listen_address, port: form.port, public_port: form.public_port, multiplier_milli: form.multiplier_milli, sort_order: form.sort_order, parent_protocol_id: form.parent_protocol_id || null, managed_certificate_id: form.managed_certificate_id || null, is_active: Boolean(form.is_active), config: form.config, egress_config: form.egress_config || '', egress_proxy_pool_id: egress.enabled && egress.mode === 'pool' ? (Number(form.egress_proxy_pool_id) || null) : null, egress_pool_selector: egress.enabled && egress.mode === 'pool' ? (form.egress_pool_selector || '') : '', client_config: form.client_config, optional_config: form.optional_config || '{}', tags: form.tags || '[]', node_group_membership_changes: membershipChanges }
    const requestStartedAt = performance.now()
    const result = form.id ? await updateProtocolEndpoint(form.id, payload) : await createProtocolEndpoint(payload)
    const requestMS = performance.now() - requestStartedAt
    for (const task of result.node_group_membership?.reconcile_tasks || []) trackAdminTask(task)
    editorOpen.value = false
    copySourceID.value = 0
    const refreshStartedAt = performance.now()
    await refresh()
    const refreshMS = performance.now() - refreshStartedAt
    const timing = summarizeProtocolSaveTiming(result.timing, requestMS, refreshMS, performance.now() - saveStartedAt)
    message.value = `${protocolEndpointMutationMessage(result, creatingCopy)} ${formatProtocolSaveTiming(timing)}`
    console.info('protocol endpoint save timing', { endpoint_id: result.protocol_endpoint?.id, effect: result.effect, publish_status: result.publish_status, ...timing })
  }
  catch (e: any) {
    if (e?.response?.status === 409 && Array.isArray(e?.response?.data?.data?.conflicts || e?.response?.data?.conflicts)) {
      membershipRevisionConflict.value = true
      editorStep.value = 3
      editorErrors.formError.value = e?.response?.data?.message || '节点组关联版本已过期，请重新加载关联。'
      return
    }
    if (e?.response?.data) {
      const normalized = await editorErrors.applyApiError(e, '协议服务未能保存，请稍后重试；如持续失败，请检查服务端日志。', null, protocolFieldMap)
      const fields = Object.keys(normalized.fields)
      if (fields.some(field => ['node_id', 'protocol', 'name', 'address', 'listen_address', 'port', 'public_port'].includes(field))) editorStep.value = 1
      else if (fields.includes('managed_certificate_id') || fields.includes('egress_config') || fields.includes('egress_proxy_pool_id') || fields.includes('egress_pool_selector')) editorStep.value = 2
      else editorStep.value = 3
      await editorErrors.focusFirst(protocolFormElement)
    } else editorError.value = e?.message || '协议服务保存失败。'
  }
  finally { saving.value = false }
}
async function deploy(endpoint: ProtocolEndpointListItem) {
  if (!endpoint.kernel_supported) {
    error.value = endpoint.kernel_unsupported_reason || '当前内核不支持发布此协议。'
    return
  }
  deployingID.value = endpoint.id; error.value = ''; message.value = ''; deferredMessage.value = ''
  try {
    const result = await deployProtocolEndpoint(endpoint.id)
    if (result.deployment?.status === 'deferred') {
      deferredMessage.value = `${endpoint.name} 的新设置暂未生效，节点保持当前配置。${result.deployment.error || '等待内核能力适配。'}`
    } else {
      message.value = `${endpoint.name} 的完整配置已在 ${endpoint.node_name || `VPS #${endpoint.node_id}`} 生效，耗时 ${result.latency_ms || 0}ms，并已通过 Zero 状态与心跳检查。`
    }
    await refresh()
  }
  catch (e: any) { error.value = e?.response?.data?.message || '配置发布失败，节点已尝试回滚；请检查发布记录与 Zero 控制通道状态。'; await refresh() }
  finally { deployingID.value = 0 }
}
const deletionTarget = ref<ProtocolEndpointListItem | null>(null)
function removeEndpoint(endpoint: ProtocolEndpointListItem) { deletionTarget.value = endpoint }
async function endpointDeleted() {
  const target = deletionTarget.value
  deletionTarget.value = null
  if (selectedEndpointDetail.value?.id === target?.id) await closeDetail()
  message.value = `协议服务“${target?.name || ''}”已删除，历史账本保留；运行配置撤除结果请查看发布任务。`
  await refresh()
}

watch(() => route.fullPath, async () => {
  const nextLimit = Number(route.query.limit)
  const resolvedLimit = allowedPageSizes.includes(nextLimit) ? nextLimit : 50
  const resolvedOffset = (Math.max(1, Number(route.query.page) || 1) - 1) * resolvedLimit
  const nextFilters = {
    q: typeof route.query.q === 'string' ? route.query.q : '',
    node: Number(route.query.node) || 0,
    group: Number(route.query.group) || 0,
    protocol: typeof route.query.protocol === 'string' ? route.query.protocol : '',
    active: typeof route.query.active === 'string' ? route.query.active : '',
    deployment: deploymentFilter(route.query.deployment),
  }
  const nextServiceKind = route.query.kind === 'forward' ? 'forward' : route.query.kind === 'listener' ? 'listener' : 'all'
  const nextGroupedByNode = route.query.view === 'nodes'
  const nextSortField = resolveSortField(route.query.sort, protocolSortFields, 'sort_order')
  const nextSortDirection = resolveSortDirection(route.query.direction, 'asc')
  const nextDensity = resolveTableDensity(route.query.density)
  const filterChanged = nextServiceKind !== serviceKind.value || Object.keys(nextFilters).some(key => nextFilters[key as keyof typeof nextFilters] !== filters[key as keyof typeof filters])
  const sortChanged = nextSortField !== sortField.value || nextSortDirection !== sortDirection.value
  density.value = nextDensity
  if (resolvedLimit !== limit.value || resolvedOffset !== offset.value || nextGroupedByNode !== groupedByNode.value || filterChanged || sortChanged) {
    if (filterChanged || sortChanged || nextGroupedByNode !== groupedByNode.value) clearSelection()
    serviceKind.value = nextServiceKind
    limit.value = resolvedLimit; offset.value = resolvedOffset; groupedByNode.value = nextGroupedByNode; sortField.value = nextSortField; sortDirection.value = nextSortDirection; Object.assign(filters, nextFilters); await refresh()
  }
  const nextDeploymentLimitValue = Number(route.query.deployment_limit)
  const nextDeploymentLimit = allowedPageSizes.includes(nextDeploymentLimitValue) ? nextDeploymentLimitValue : 25
  const nextDeploymentOffset = (Math.max(1, Number(route.query.deployment_page) || 1) - 1) * nextDeploymentLimit
  const deploymentPageChanged = nextDeploymentLimit !== deploymentLimit.value || nextDeploymentOffset !== deploymentOffset.value
  deploymentLimit.value = nextDeploymentLimit
  deploymentOffset.value = nextDeploymentOffset
  const endpointID = Number(route.query.endpoint) || 0
  if (!endpointID) { selectedEndpointDetail.value = null; selectedEndpointSummary.value = null }
  else if (selectedEndpointDetail.value?.id !== endpointID) await loadDetail(endpointID)
  else if (deploymentPageChanged) await loadDeployments()
})
onMounted(async () => {
  await Promise.all([refresh(), loadProtocolCapabilities()])
  const endpointID = Number(route.query.endpoint) || 0
  if (endpointID) await loadDetail(endpointID)
  if (route.query.create === '1') {
    const preselectNodeID = Number(route.query.node) || 0
    const nextQuery = { ...route.query }
    delete nextQuery.create
    void router.replace({ query: nextQuery })
    await openCreate(preselectNodeID)
  }
  protocolUsageRefreshTimer = window.setInterval(() => {
    if (!loading.value && !saving.value && !orderingOpen.value) void loadEndpoints()
  }, protocolUsageRefreshIntervalMS)
})
onBeforeUnmount(() => {
  if (protocolUsageRefreshTimer !== undefined) window.clearInterval(protocolUsageRefreshTimer)
})
</script>

<style scoped>
.protocol-listener-content { width: 100%; min-width: 0; }
:deep(.protocol-table){table-layout:fixed}:deep(.protocol-table .cell-title){min-width:0;overflow-wrap:anywhere}:deep(.protocol-table .protocol-node-column a){display:block;overflow:hidden;white-space:nowrap;text-overflow:ellipsis}:deep(.protocol-table .table-action-column){min-width:0}:deep(.protocol-table .mono){font-size:11px}:deep(.protocol-table a){color:var(--foreground);font-weight:500;text-decoration:none}:deep(.protocol-table a:hover){text-decoration:underline}.numeric-column{text-align:right!important;font-variant-numeric:tabular-nums}:deep(.protocol-table .time-badge){margin-left:auto}
.protocol-group-row td{height:34px!important;padding:7px 12px!important;color:var(--text);background:var(--surface-soft)!important}.protocol-group-content{display:flex;align-items:center;gap:7px;min-width:0}.protocol-group-row .ui-icon{flex:0 0 auto;color:var(--primary)}.protocol-group-row strong{min-width:0;overflow:hidden;font-size:11px;text-overflow:ellipsis;white-space:nowrap}.protocol-group-row span{flex:0 0 auto;color:var(--muted);font-size:12px}
.protocol-metrics{margin-bottom:16px}.protocol-grid{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));gap:16px}.protocol-card{display:grid;overflow:hidden}.protocol-header{display:flex;align-items:flex-start;justify-content:space-between;gap:14px;padding:18px}.protocol-title{display:flex;gap:12px;min-width:0}.protocol-icon{width:40px;height:40px;display:grid;place-items:center;flex:0 0 auto;border-radius:10px;color:var(--primary);background:var(--primary-soft);font-size:19px}.title-line{display:flex;align-items:center;flex-wrap:wrap;gap:8px}.title-line h2{margin:0;font-size:16px}.protocol-title p{margin:5px 0 0;color:var(--muted);font-family:var(--font-mono);font-size:11px;overflow-wrap:anywhere}.multiplier{color:var(--primary);font-size:18px}.protocol-meta{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));margin:0;padding:14px 18px;border-block:1px solid var(--line);background:var(--surface-soft)}.protocol-meta div{display:grid;gap:4px}.protocol-meta dt{color:var(--muted);font-size:12px}.protocol-meta dd{margin:0;font-size:11px;font-weight:600}.usage-summary{display:flex;flex-wrap:wrap;gap:14px;padding:10px 18px;color:var(--muted);border-bottom:1px solid var(--line);font-size:12px}.deployment-error{margin:12px 18px 0;padding:9px;border-radius:8px;color:var(--danger);background:var(--danger-soft);font-size:11px;overflow-wrap:anywhere}.protocol-actions{display:flex;justify-content:flex-end;gap:8px;padding:14px 18px}
.protocol-order-editor{display:grid;gap:14px}.protocol-order-loading{padding:32px;text-align:center;color:var(--muted);font-size:11px}.protocol-order-list{display:grid;gap:8px;max-height:55vh;margin:0;padding:0;overflow:auto;list-style:none}.protocol-order-item{display:grid;grid-template-columns:34px minmax(0,1fr) auto auto;align-items:center;gap:10px;padding:10px 12px;border:1px solid var(--line);border-radius:10px;background:var(--surface)}.protocol-order-position{width:28px;height:28px;display:grid;place-items:center;border-radius:6px;color:var(--foreground);background:var(--muted-surface);font-size:11px;font-weight:600;font-variant-numeric:tabular-nums}.protocol-order-content{display:grid;gap:3px;min-width:0}.protocol-order-content strong{font-size:12px;white-space:normal;overflow-wrap:anywhere}.protocol-order-content span{color:var(--muted);font-size:12px}.protocol-order-actions{display:flex;gap:3px}
.protocol-editor, .wizard-panel { display: grid; gap: 16px; min-width: 0; }
.protocol-form-section {
  display: grid; gap: 14px; min-width: 0;
  padding: 16px 18px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-subtle);
}
.protocol-section-head { display: grid; gap: 3px; }
.protocol-section-head p { margin: 0; color: var(--muted-foreground); font-size: 12px; line-height: 1.45; }
.protocol-form-section h3 { margin: 0; color: var(--text-strong); font-size: 14px; font-weight: 600; letter-spacing: -.01em; }
.protocol-form-secondary {
  padding-top: 12px;
  border-top: 1px dashed var(--border);
}
.protocol-form-note { margin: 0; color: var(--muted-foreground); font-size: 12px; }
.input-with-action { display: flex; align-items: center; flex-wrap: wrap; gap: 8px; }
.input-with-action > :first-child { flex: 1 1 12rem; min-width: 0; }
.endpoint-egress-body, .advanced-body { display: grid; gap: 16px; min-width: 0; }
.endpoint-egress-actions { display: flex; justify-content: flex-end; }
.protocol-review {
  display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 12px 20px; margin: 0;
  padding: 16px 18px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-subtle);
}
.protocol-review > div { display: grid; gap: 3px; min-width: 0; }
.protocol-review dt { color: var(--muted-foreground); font-size: 12px; }
.protocol-review dd { margin: 0; min-width: 0; color: var(--text-strong); font-size: 13px; font-weight: 500; overflow-wrap: anywhere; }
.advanced-settings {
  padding: 14px 18px;
  border: 1px solid var(--border);
  border-radius: 10px;
  background: var(--surface-subtle);
}
.advanced-settings summary { width: fit-content; cursor: pointer; color: var(--text-strong); font-size: 13px; font-weight: 500; }
.advanced-settings summary:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; border-radius: 4px; }
.advanced-body { padding-top: 14px; }
.config-grid { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 14px; }
@media(min-width:721px) and (max-width:1100px){
  :deep(.protocol-table[data-show-secondary='false']){min-width:850px!important}
  :deep(.protocol-table[data-show-secondary='false'] col:nth-child(2)){width:180px!important}
  :deep(.protocol-table[data-show-secondary='false'] col:nth-child(3)){width:140px!important}
  :deep(.protocol-table[data-show-secondary='false'] col:nth-child(4)){width:220px!important}
  :deep(.protocol-table[data-show-secondary='false'] col:nth-child(5)){width:100px!important}
  :deep(.protocol-table[data-show-secondary='false'] col:nth-child(6)){width:192px!important}
}
@media(max-width:720px){:deep(.protocol-table[data-show-secondary='false']){min-width:520px!important}}
@media(max-width:900px){.protocol-grid{grid-template-columns:1fr}.protocol-meta{grid-template-columns:repeat(2,minmax(0,1fr));row-gap:12px}}
@media(max-width:680px){.protocol-grid{gap:8px}.protocol-card{border-inline:0;border-radius:0;box-shadow:none}.protocol-meta{background:transparent}.config-grid{grid-template-columns:1fr}}
.protocol-mobile-detail-actions{display:none}@media(max-width:560px){.protocol-order-item{grid-template-columns:30px minmax(0,1fr) auto}.protocol-order-actions{grid-column:3;grid-row:1/3}:deep(.page-actions .ui-button:last-child){flex:1}.protocol-mobile-detail-actions{display:flex;flex-wrap:wrap;gap:7px}}

.protocol-grid{grid-template-columns:1fr;gap:0;border-block:1px solid var(--line)}.protocol-card{border:0;border-radius:0}.protocol-card+.protocol-card{border-top:1px solid var(--line)}
.protocol-detail{min-width:0}.detail-status-strip{display:flex;flex-wrap:wrap;gap:8px}.detail-facts{display:grid;grid-template-columns:repeat(2,minmax(0,1fr));overflow:hidden}.detail-facts>div{display:grid;gap:5px;padding:14px 16px;border-bottom:1px solid var(--line)}.detail-facts>div:nth-child(odd){border-right:1px solid var(--line)}.detail-facts span{color:var(--muted);font-size:12px}.detail-facts strong,.detail-facts a{font-size:12px;overflow-wrap:anywhere}.detail-facts a{color:var(--foreground);font-weight:500;text-decoration:none}.numeric-summary{color:var(--foreground);font-size:14px;font-weight:600;font-variant-numeric:tabular-nums}.deployment-history{overflow:hidden}.deployment-history>.page-alert{margin:12px}.deployment-history :deep(.data-table-shell){border:0;border-radius:0}.deployment-output{max-width:360px;margin:0;color:var(--muted);font-family:var(--font-mono);font-size:12px;line-height:1.5;white-space:pre-wrap;overflow-wrap:anywhere}@media(max-width:560px){.detail-facts{grid-template-columns:1fr}.detail-facts>div:nth-child(odd){border-right:0}}
.protocol-guidance { margin: 10px 0 8px; color: var(--muted-foreground); font-size: 12px; }
.protocol-guidance summary { width: fit-content; display: inline-flex; align-items: center; gap: 6px; padding: 4px 0; cursor: pointer; list-style: none; }
.protocol-guidance summary::-webkit-details-marker { display: none; }
.protocol-guidance summary .ui-icon:last-child { width: 12px; transform: rotate(90deg); }
.protocol-guidance[open] summary .ui-icon:last-child { transform: rotate(-90deg); }
.protocol-guidance summary:hover { color: var(--foreground); }
.protocol-guidance summary:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
.protocol-guidance p { max-width: 900px; margin: 5px 0 9px; line-height: 1.55; }


.protocol-status-control{display:flex;align-items:center;gap:9px}.protocol-status-control .cell-title{min-width:0}.protocol-inline-error{color:var(--danger)!important;font-size:11px;font-weight:500}.protocol-load{display:grid;gap:4px;min-width:0;font-variant-numeric:tabular-nums}.protocol-load strong,.protocol-load strong span,.protocol-load-traffic{display:flex;align-items:center;gap:5px;white-space:nowrap}.protocol-load strong{gap:14px;font-size:12px}.protocol-load .ui-icon{width:12px;height:12px;color:var(--muted)}.protocol-load-traffic{color:var(--muted);font-size:11px}.protocol-order-toolbar{display:flex;align-items:center;justify-content:space-between;flex-wrap:wrap;gap:12px;margin:12px 0;padding:12px 14px;border:1px solid var(--primary-border);border-radius:10px;background:var(--primary-soft)}.protocol-order-toolbar>div:first-child{display:grid;gap:3px}.protocol-order-toolbar strong{font-size:12px}.protocol-order-toolbar span{color:var(--muted);font-size:12px}.protocol-order-toolbar-actions{display:flex;align-items:center;flex-wrap:wrap;gap:6px}.protocol-order-toolbar :deep(.page-alert){flex-basis:100%}.protocol-order-row{cursor:grab}.protocol-order-row:active{cursor:grabbing}.protocol-order-row:focus-visible{outline:2px solid var(--primary);outline-offset:-2px}.protocol-order-row-number{display:inline-grid;min-width:24px;height:24px;place-items:center;border-radius:6px;color:var(--primary);background:var(--primary-soft);font-size:12px;font-weight:600;font-variant-numeric:tabular-nums}.protocol-order-drop-target>td{background:var(--primary-soft)!important}.protocol-order-drop-target>td:first-child{box-shadow:inset 3px 0 var(--primary)}
</style>
