<template>
  <section class="standard-page">
    <PageHeader
      title="套餐管理"
    >
      <template #actions>
        <PageRefreshButton label="刷新套餐管理" :loading="loading" @click="refreshAll" />
        <UiButton v-if="app.isAdmin" type="button" @click="openCreate">
          <UiIcon name="plus" />创建套餐
        </UiButton>
      </template>
    </PageHeader>
    <PageAlert v-if="createDraftRecovery.message.value || planDraftRecovery.message.value || skuDraftRecovery.message.value" tone="info" title="重新认证后的草稿">
      {{ createDraftRecovery.message.value || planDraftRecovery.message.value || skuDraftRecovery.message.value }}
      <UiButton variant="ghost" size="sm" type="button" @click="createDraftRecovery.restore(); planDraftRecovery.restore(); skuDraftRecovery.restore()">重新检查草稿恢复</UiButton>
    </PageAlert>

    <TransientFeedback
      :success="message"
      :error="error"
      success-title="套餐配置已更新"
      error-title="套餐操作失败"
    />

    <DataWorkbench :total="total" :loading="loading" :refreshing="refreshing">
      <template #filters>
        <WorkbenchFilterBar :active="Boolean(search || activeFilter)" @clear="clearFilters">
          <WorkbenchFilterInput
            v-model="search"
            label="搜索"
            placeholder="名称、Slug 或摘要"
            @apply="applyFilters"
          />
          <WorkbenchFilterSelect v-model="activeFilter" label="发布状态" :options="activeOptions" @apply="applyFilters" />
        </WorkbenchFilterBar>
      </template>

      <TableSkeleton v-if="loading && !plans.length" label="正在加载套餐" :columns="7" />
      <DataTable
        v-else-if="plans.length"
        caption="套餐列表"
        :row-count="total"
        :min-width="820"
        table-class="plan-table"
      >
        <thead>
          <tr>
            <th class="table-primary-column">套餐</th>
            <th>状态</th>
            <th class="numeric-column">流量配额</th>
            <th data-column-priority="2">节点组</th>
            <th>新购价</th>
            <th data-column-priority="2">更新时间</th>
            <th class="table-action-column"><span class="sr-only">操作</span></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="plan in plans" :key="plan.id">
            <td class="table-primary-column">
              <div class="cell-title">
                <EntityDetailButton :data-plan-detail-trigger="plan.id" @click="openDetails(plan.id)">{{ plan.name }}</EntityDetailButton>
                <TableText :value="plan.summary ? `${plan.slug} · ${plan.summary}` : plan.slug" />
              </div>
            </td>
            <td>
              <StatusBadge :tone="plan.is_active ? 'success' : 'neutral'">
                {{ plan.is_active ? '已发布' : '草稿' }}
              </StatusBadge>
            </td>
            <td class="numeric-column">{{ formatBytes(plan.traffic_bytes) }}</td>
            <td data-column-priority="2"><TableText :value="planGroups(plan).map(group => group.name).join('、') || '未分配权限组'" /></td>
            <td><TableText :value="planPurchasePrices(plan)" /></td>
            <td data-column-priority="2"><TimeBadge :value="plan.updated_at" /></td>
            <td class="table-action-column">
              <UiButton
                variant="secondary"
                size="sm"
                type="button"
                :data-plan-detail-trigger="plan.id"
                @click="openDetails(plan.id)"
              >
                查看
              </UiButton>
            </td>
          </tr>
        </tbody>
      </DataTable>

      <EmptyState
        v-else-if="!error"
        icon="plans"
        title="没有匹配的套餐"
        description="调整筛选条件，或创建第一个套餐。"
      >
        <template v-if="app.isAdmin" #actions>
          <UiButton type="button" @click="openCreate"><UiIcon name="plus" />创建套餐</UiButton>
        </template>
      </EmptyState>

      <template #footer>
        <TablePager
          :total="total"
          :offset="offset"
          :limit="limit"
          :loading="loading"
          @change="changePage"
        />
      </template>
    </DataWorkbench>

    <DetailDrawer
      :open="Boolean(expandedPlanID)"
      :title="detailPlan?.name || '套餐详情'"
      :description="detailPlan?.summary || '套餐策略和销售规格按需加载'"
      :return-focus-selector="detailReturnFocusSelector"
      @close="closeDetails"
    >
      <div v-if="detailLoading" class="detail-loading" role="status" aria-live="polite">
        <StatusBadge tone="info" icon="refresh">正在加载套餐详情</StatusBadge>
      </div>
      <PageAlert v-else-if="detailError" tone="danger" title="套餐详情加载失败">
        {{ detailError }}
        <template #actions>
          <UiButton variant="secondary" size="sm" type="button" @click="retryDetail">重试</UiButton>
        </template>
      </PageAlert>
      <template v-else-if="detailPlan">
        <div class="detail-toolbar">
          <UiButton
            v-if="app.isAdmin"
            variant="secondary"
            size="sm"
            type="button"
            :data-plan-editor-trigger="detailPlan.id"
            @click="openPlanEditor"
          >
            <UiIcon name="edit" />编辑套餐
          </UiButton>
          <UiButton
            v-if="app.isAdmin"
            variant="secondary"
            size="sm"
            type="button"
            :data-plan-sku-create-trigger="detailPlan.id"
            @click="openCreateSKU"
          >
            <UiIcon name="plus" />新增 SKU
          </UiButton>
          <UiButton
            v-if="app.isAdmin"
            :variant="detailPlan.is_active ? 'danger' : 'primary'"
            size="sm"
            type="button"
            :loading="statusUpdating"
            @click="toggleActive(detailPlan)"
          >
            {{ detailPlan.is_active ? '转为草稿' : '发布套餐' }}
          </UiButton>
          <UiButton v-if="app.isAdmin" variant="danger" size="sm" type="button" :loading="deleting" @click="removePlan(detailPlan)">删除套餐</UiButton>
        </div>

        <dl class="detail-kv">
          <div><dt>套餐状态</dt><dd><StatusBadge :tone="detailPlan.is_active ? 'success' : 'neutral'">{{ detailPlan.is_active ? '已发布' : '草稿' }}</StatusBadge></dd></div>
          <div><dt>套餐 Slug</dt><dd class="mono">{{ detailPlan.slug }}</dd></div>
          <div><dt>权限组</dt><dd><template v-if="planGroups(detailPlan).length"><template v-for="(group, index) in planGroups(detailPlan)" :key="group.id"><span v-if="index">、</span><RouterLink v-if="app.isAdmin" :to="withAdminReturnTo('/admin/node-groups', route.fullPath, { group: String(group.id) })">{{ group.name }}</RouterLink><span v-else>{{ group.name }}</span></template></template><span v-else>未分配权限组</span></dd></div>
          <div><dt>SKU 总数 / 可售</dt><dd>{{ detailPlan.sku_count }} / {{ detailPlan.active_sku_count }}</dd></div>
          <div><dt>流量配额</dt><dd>{{ formatBytes(detailPlan.traffic_bytes) }}</dd></div>
          <div><dt>速率限制</dt><dd>{{ detailPlan.speed_limit_mbps }} Mbps{{ detailPlan.speed_limit_mbps === 0 ? '（不限速）' : '' }}</dd></div>
          <div><dt>设备数</dt><dd>{{ detailPlan.device_limit }}</dd></div>
          <div><dt>最大有效订阅</dt><dd>{{ detailPlan.max_active_subscriptions }}</dd></div>
          <div><dt>续费</dt><dd>{{ detailPlan.is_renewable ? '支持' : '不支持' }}</dd></div>
          <div><dt>家庭共享人数</dt><dd>{{ detailPlan.family_limit }}</dd></div>
          <div><dt>流量重置</dt><dd>{{ resetPolicyLabel(detailPlan.reset_policy) }}</dd></div>
          <div><dt>消耗计算</dt><dd>{{ trafficModeLabel(detailPlan.traffic_calc_mode) }}</dd></div>
          <div><dt>排序</dt><dd>{{ detailPlan.sort_order }}</dd></div>
          <div><dt>更新时间</dt><dd><TimeBadge :value="detailPlan.updated_at" /></dd></div>
        </dl>

        <p v-if="detailPlan.description" class="plan-description">{{ detailPlan.description }}</p>

        <div class="detail-section-heading">
          <div>
            <h3>销售规格</h3>
            <p>套餐统一定义流量、限速和设备数；SKU 只定义价格、周期和可用场景。</p>
          </div>
          <span>{{ detailPlan.sku_count }} 个</span>
        </div>
        <DataWorkbench :total="skuTotal" :loading="skuListLoading" :refreshing="skuRefreshing">
          <template #filters>
            <WorkbenchFilterBar :active="Boolean(skuSearch || skuActiveFilter)" @clear="clearSKUFilters">
              <WorkbenchFilterInput
                v-model="skuSearch"
                label="搜索"
                placeholder="SKU 名称、编码或币种"
                @apply="applySKUFilters"
              />
              <WorkbenchFilterSelect v-model="skuActiveFilter" label="销售规格状态" :options="skuActiveOptions" @apply="applySKUFilters" />
            </WorkbenchFilterBar>
          </template>

          <PageAlert v-if="skuListError" tone="danger" title="销售规格加载失败">{{ skuListError }}</PageAlert>
          <TableSkeleton v-else-if="skuListLoading && !planSKUs.length" label="正在加载销售规格" :columns="7" />
          <DataTable
            v-else-if="planSKUs.length"
            caption="套餐销售规格列表"
            :row-count="skuTotal"
            :min-width="720"
            table-class="sku-table"
          >
            <thead>
              <tr>
                <th class="table-primary-column">SKU</th>
                <th>状态</th>
                <th>价格</th>
                <th data-column-priority="2">周期</th>
                <th data-column-priority="2">可用场景</th>
                <th data-column-priority="3">权益来源</th>
                <th class="table-action-column"><span class="sr-only">操作</span></th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="sku in planSKUs" :key="sku.id">
                <td class="table-primary-column">
                  <div class="cell-title">
                    <strong>{{ sku.name }}</strong>
                    <TableText :value="sku.code" />
                  </div>
                </td>
                <td><StatusBadge :tone="sku.is_active ? 'success' : 'neutral'">{{ sku.is_active ? '可售' : '停用' }}</StatusBadge></td>
                <td class="value-cell">{{ formatCurrency(sku.price_cents, sku.currency) }}</td>
                <td data-column-priority="2"><TableText :value="billingLabel(sku)" /></td>
                <td data-column-priority="2"><span class="sku-operation-summary">{{ operationSummary(sku.allowed_operations) }}</span></td>
                <td class="value-cell" data-column-priority="3">
                  <div class="cell-title cell-related">
                    <TableText :value="sku.entitlement_mode === 'traffic_reset' ? '恢复本周期套餐额度' : sku.entitlement_mode === 'traffic_addon' ? `流量加购 · ${formatBytes(sku.grant_traffic_bytes)}` : '继承套餐权益'" />
                    <span v-if="skuOperationsFor(sku).includes('renew')">再次购买：{{ renewalEffectLabel(sku) }}</span>
                  </div>
                </td>
                <td class="table-action-column">
                  <RowActions v-if="app.isAdmin" :label="`${sku.name}的操作`" :trigger-key="`sku-${sku.id}`">
                    <UiButton variant="secondary" size="sm" type="button" :data-plan-sku-trigger="sku.id" @click="openSKU(sku)">编辑</UiButton>
                    <UiButton variant="danger" size="sm" type="button" :disabled="deleting" @click="removeSKU(sku)">删除</UiButton>
                  </RowActions>
                </td>
              </tr>
            </tbody>
          </DataTable>
          <EmptyState
            v-else
            icon="plans"
            title="没有匹配销售规格"
            description="调整筛选条件，或为套餐新增 SKU。"
          >
            <template v-if="app.isAdmin" #actions>
              <UiButton type="button" @click="openCreateSKU"><UiIcon name="plus" />新增 SKU</UiButton>
            </template>
          </EmptyState>

          <template #footer>
            <TablePager
              :total="skuTotal"
              :offset="skuOffset"
              :limit="skuLimit"
              :loading="skuListLoading"
              @change="changeSKUPage"
            />
          </template>
        </DataWorkbench>
      </template>
    </DetailDrawer>

    <ModalDialog
      :open="createOpen"
      :dirty="createState.dirty.value"
      title="创建套餐与首个 SKU"
      description="先建立套餐边界和一个可售规格，后续 SKU 独立维护。"
      size="xl"
      :busy="saving"
      @close="createOpen = false"
    >
      <form id="create-plan-form" ref="createFormElement" class="stack" novalidate @submit.prevent="create">
        <PageAlert v-if="createErrors.formError.value" tone="danger" title="无法创建套餐">{{ createErrors.formError.value }}</PageAlert>
        <section class="form-section">
          <div class="form-section-title"><span>1</span><div><h3>套餐信息</h3><p>用于目录展示和内部识别。</p></div></div>
          <div class="form-grid form-grid-3">
            <FormField v-slot="{ controlAttrs }" label="套餐名称" name="create-plan-name" :error="createErrors.fields.name" required>
              <UiInput v-model.trim="form.name" v-bind="controlAttrs" placeholder="基础套餐" />
            </FormField>
            <FormField v-slot="{ controlAttrs }" label="Slug" name="create-plan-slug" :error="createErrors.fields.slug" required>
              <UiInput v-model.trim="form.slug" v-bind="controlAttrs" placeholder="starter" />
            </FormField>
            <FormField v-slot="{ controlAttrs }" label="摘要" name="create-plan-summary" :error="createErrors.fields.summary">
              <UiInput v-model.trim="form.summary" v-bind="controlAttrs" maxlength="255" placeholder="适合个人日常使用" />
            </FormField>
            <FormField v-slot="{ controlAttrs }" label="详细说明" name="create-plan-description" :error="createErrors.fields.description" full>
              <UiTextarea v-model="form.description" v-bind="controlAttrs" rows="3" />
            </FormField>
          </div>
        </section>
        <section class="form-section">
          <div class="form-section-title"><span>2</span><div><h3>首个销售规格</h3><p>定义价格和计费周期；套餐权益在下一步统一配置。</p></div></div>
          <div class="form-grid form-grid-3">
            <FormField v-slot="{ controlAttrs }" label="销售用途" name="create-plan-entitlement-mode" full :error="createErrors.fields['sku.entitlement_mode']"><UiSelect v-model="form.sku.entitlement_mode" v-bind="controlAttrs" :options="entitlementModeOptions" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="SKU 名称" name="create-plan-sku-name" :error="createErrors.fields['sku.name']" required><UiInput v-model.trim="form.sku.name" v-bind="controlAttrs" placeholder="月付" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="SKU 编码" name="create-plan-sku-code" :error="createErrors.fields['sku.code']" required><UiInput v-model.trim="form.sku.code" v-bind="controlAttrs" placeholder="starter-monthly" /></FormField>
            <FormField v-if="form.sku.entitlement_mode === 'plan'" v-slot="{ controlAttrs }" label="计费方式" name="create-plan-billing-mode" :error="createErrors.fields['sku.billing_mode']"><UiSelect v-model="form.sku.billing_mode" v-bind="controlAttrs" :options="billingModeOptions" /></FormField>
            <p v-if="form.sku.entitlement_mode !== 'plan'" class="field-hint field-full">{{ form.sku.entitlement_mode === 'traffic_reset' ? '一次付费重置当前周期流量，到期时间和自动重置日期保持不变。' : '一次付费为现有订阅增加当前周期流量。' }}</p>
            <FormField v-if="form.sku.entitlement_mode === 'plan'" label="可用场景" name="create-plan-operations" :error="createErrors.fields['sku.allowed_operations']" full>
              <div class="sku-operation-grid">
                <label v-for="option in planOperationOptions" :key="option.value" class="sku-operation-option">
                  <UiCheckbox :model-value="skuOperationsFor(form.sku).includes(option.value)" @update:model-value="toggleSKUOperation(form.sku, option.value, $event)" />
                  <span><strong>{{ option.label }}</strong><small>{{ option.description }}</small></span>
                </label>
              </div>
            </FormField>
            <SKUCycleFields v-if="form.sku.entitlement_mode === 'plan'" id-prefix="create-plan" v-model:billing-unit="form.sku.billing_unit" v-model:billing-value="form.sku.billing_value" :hint="billingUnitHint(form.sku)" :unit-error="createErrors.fields['sku.billing_unit']" :value-error="createErrors.fields['sku.billing_value']" />
            <FormField v-if="skuOperationsFor(form.sku).includes('renew')" v-slot="{ controlAttrs }" label="再次购买效果" name="create-plan-renewal-effect" :hint="renewalEffectHint(form.sku)" :error="createErrors.fields['sku.renewal_effect']" required><UiSelect v-model="form.sku.renewal_effect" v-bind="controlAttrs" :options="renewalEffectOptions(form.sku)" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="价格" name="create-plan-price" hint="按所选币种输入金额。" :error="createErrors.fields['sku.price_cents']" required><MoneyInput v-model="form.sku.price_cents" v-bind="controlAttrs" :currency="form.sku.currency || platformDefaultCurrency(app.publicConfigs)" :min-cents="0" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="币种" name="create-plan-currency" :error="createErrors.fields['sku.currency']" required><UiInput v-model.trim="form.sku.currency" v-bind="controlAttrs" maxlength="8" /></FormField>
            <FormField v-if="form.sku.entitlement_mode === 'traffic_addon'" v-slot="{ controlAttrs }" label="附加流量" name="create-plan-grant-traffic" hint="增加目标订阅当前周期的可用流量；定期重置时不会重复发放。" :error="createErrors.fields['sku.grant_traffic_bytes']"><ByteSizeInput v-model="form.sku.grant_traffic_bytes" v-bind="controlAttrs" :min-bytes="1" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="最大有效订阅" name="create-plan-max-subscriptions" :error="createErrors.fields.max_active_subscriptions"><UiNumberInput v-model="form.max_active_subscriptions" v-bind="controlAttrs" :min="0" inputmode="numeric" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="家庭共享人数" name="create-plan-family-limit" :error="createErrors.fields.family_limit"><UiNumberInput v-model="form.family_limit" v-bind="controlAttrs" :min="0" inputmode="numeric" /></FormField>
          </div>
        </section>
        <section class="form-section">
          <div class="form-section-title"><span>3</span><div><h3>套餐权益与交付边界</h3><p>这些权益由套餐统一定义，所有“套餐权益”SKU 共享。</p></div></div>
          <div class="form-grid form-grid-3">
            <FormField v-slot="{ controlAttrs }" label="流量配额" name="create-plan-traffic" hint="统一以 GiB 输入并换算为字节保存。" :error="createErrors.fields.traffic_bytes" required><ByteSizeInput v-model="form.traffic_bytes" v-bind="controlAttrs" :min-bytes="1024 ** 3" /></FormField>
  <FormField v-slot="{ controlAttrs }" label="设备数" name="create-plan-device-limit" :error="createErrors.fields.device_limit" required><UiNumberInput v-model="form.device_limit" v-bind="controlAttrs" :min="1" inputmode="numeric" /></FormField>
  <FormField v-slot="{ controlAttrs }" label="速率限制" name="create-plan-speed-limit" hint="0 表示不限速。" :error="createErrors.fields.speed_limit_mbps"><UiNumberInput v-model="form.speed_limit_mbps" v-bind="controlAttrs" :min="0" suffix=" Mbps" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="节点组" name="create-plan-node-group" hint="订阅可使用所选组的线路。" :error="createErrors.fields.node_group_ids" required><PlanNodeGroupsLookup v-model="form.node_group_ids" v-bind="controlAttrs" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="流量重置" name="create-plan-reset-policy" hint="永久套餐交付时始终不重置；此策略用于其他定期 SKU。" :error="createErrors.fields.reset_policy"><UiSelect v-model.number="form.reset_policy" v-bind="controlAttrs" :options="resetPolicyOptions" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="消耗计算" name="create-plan-traffic-mode" :error="createErrors.fields.traffic_calc_mode"><UiSelect v-model.number="form.traffic_calc_mode" v-bind="controlAttrs" :options="trafficCalcOptions" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="发布状态" name="create-plan-is_active"><label class="check-field"><UiCheckbox v-model="form.is_active" v-bind="controlAttrs" /><span>创建后立即发布套餐</span></label></FormField>
            <FormField v-slot="{ controlAttrs }" label="续费" name="create-plan-is_renewable"><label class="check-field"><UiCheckbox v-model="form.is_renewable" v-bind="controlAttrs" /><span>允许用户续费</span></label></FormField>
          </div>
        </section>
      </form>
      <template #footer="{ requestClose }">
        <UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton>
        <UiButton form="create-plan-form" type="submit" :loading="saving">创建套餐与 SKU</UiButton>
      </template>
    </ModalDialog>

    <ModalDialog
      :open="planEditorOpen"
      :dirty="planEditorState.dirty.value"
      title="编辑套餐"
      description="套餐展示、交付边界和套餐策略独立于 SKU 价格维护。"
      size="xl"
      :busy="saving"
      :return-focus-selector="planEditorReturnFocusSelector"
      @close="closePlanEditor"
    >
      <form id="edit-plan-form" ref="planFormElement" class="stack" novalidate @submit.prevent="savePlan">
        <PageAlert v-if="planErrors.formError.value" tone="danger" title="无法保存套餐">{{ planErrors.formError.value }}</PageAlert>
        <div class="editor-version-meta"><StatusBadge tone="neutral" icon="history">版本 {{ planDraft.revision }}</StatusBadge><TimeBadge :value="planDraft.updated_at" /></div>
        <PageAlert v-if="planRevisionConflict" tone="warning" title="套餐已在其他会话更新">
          当前草稿基于旧版本。请重新加载最新套餐信息后再继续，避免覆盖其他会话的修改。
          <template #actions><UiButton variant="secondary" size="sm" type="button" :loading="detailLoading" @click="reloadPlanEditor"><UiIcon name="refresh" />重新加载最新版本</UiButton></template>
        </PageAlert>
        <section class="form-section">
          <div class="form-section-title"><span>1</span><div><h3>套餐信息</h3><p>调整目录展示和内部排序。</p></div></div>
          <div class="form-grid form-grid-3">
            <FormField v-slot="{ controlAttrs }" label="套餐名称" name="edit-plan-name" :error="planErrors.fields.name" required><UiInput v-model.trim="planDraft.name" v-bind="controlAttrs" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="Slug" name="edit-plan-slug" :error="planErrors.fields.slug" required><UiInput v-model.trim="planDraft.slug" v-bind="controlAttrs" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="排序" name="edit-plan-sort-order" :error="planErrors.fields.sort_order"><UiNumberInput v-model="planDraft.sort_order" v-bind="controlAttrs" inputmode="numeric" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="摘要" name="edit-plan-summary" :error="planErrors.fields.summary" full><UiInput v-model.trim="planDraft.summary" v-bind="controlAttrs" maxlength="255" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="详细说明" name="edit-plan-description" :error="planErrors.fields.description" full><UiTextarea v-model="planDraft.description" v-bind="controlAttrs" rows="4" /></FormField>
          </div>
        </section>
        <section class="form-section">
          <div class="form-section-title"><span>2</span><div><h3>套餐策略</h3><p>定义所有 SKU 共享的权限上限和流量口径。</p></div></div>
          <PageAlert title="更换节点组会同步现有订阅">
            保存节点组变更后，本套餐所有未结束订阅的接入范围自动同步，无需勾选流量配额同步。两组共有且已确认交付的接入点继续保留；新增接入点需等待配置交付核验后才能使用，移出范围的接入点将撤权。
          </PageAlert>
          <div class="form-grid form-grid-3">
            <FormField v-slot="{ controlAttrs }" label="节点组" name="edit-plan-node-group" hint="订阅可使用所选组的线路。" :error="planErrors.fields.node_group_ids" required><PlanNodeGroupsLookup v-model="planDraft.node_group_ids" :groups="detailPlan ? planGroups(detailPlan) : undefined" v-bind="controlAttrs" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="流量配额" name="edit-plan-traffic" :error="planErrors.fields.traffic_bytes" required><ByteSizeInput v-model="planDraft.traffic_bytes" v-bind="controlAttrs" :min-bytes="1" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="历史订阅额度" name="edit-plan-sync-traffic-quota" hint="此选项只控制流量配额，不影响更换节点组时的接入范围同步。同步仍有效的订阅，保留已用流量、有效期、原重置日期和续费锁价。永久额度仅调整原基础批次，已购加购额度保持；无法核对的历史会整笔拒绝。普通单周期额度下调至已用量以下时剩余为零。" :error="planErrors.fields.sync_traffic_quota" full><label class="check-field"><UiCheckbox v-model="planDraft.sync_traffic_quota" v-bind="controlAttrs" /><span>将本次流量配额同步到现有订阅</span></label></FormField>
            <FormField v-slot="{ controlAttrs }" label="速率限制" name="edit-plan-speed" hint="0 表示不限速。" :error="planErrors.fields.speed_limit_mbps"><UiNumberInput v-model="planDraft.speed_limit_mbps" v-bind="controlAttrs" :min="0" suffix=" Mbps" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="设备数" name="edit-plan-device-limit" :error="planErrors.fields.device_limit" required><UiNumberInput v-model="planDraft.device_limit" v-bind="controlAttrs" :min="1" inputmode="numeric" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="最大有效订阅" name="edit-plan-max-subscriptions" :error="planErrors.fields.max_active_subscriptions"><UiNumberInput v-model="planDraft.max_active_subscriptions" v-bind="controlAttrs" :min="0" inputmode="numeric" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="家庭共享人数" name="edit-plan-family-limit" :error="planErrors.fields.family_limit"><UiNumberInput v-model="planDraft.family_limit" v-bind="controlAttrs" :min="0" inputmode="numeric" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="流量重置" name="edit-plan-reset-policy" :error="planErrors.fields.reset_policy"><UiSelect v-model.number="planDraft.reset_policy" v-bind="controlAttrs" :options="resetPolicyOptions" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="现有订阅重置" name="edit-plan-sync-reset-policy" :error="planErrors.fields.sync_reset_policy" hint="仅调整后续重置，不清零当前用量。永久和固定流量订阅不参与。"><label class="check-field"><UiCheckbox v-model="planDraft.sync_reset_policy" v-bind="controlAttrs" /><span>同步重置策略</span></label></FormField>
            <FormField v-slot="{ controlAttrs }" label="消耗计算" name="edit-plan-traffic-mode" :error="planErrors.fields.traffic_calc_mode"><UiSelect v-model.number="planDraft.traffic_calc_mode" v-bind="controlAttrs" :options="trafficCalcOptions" /></FormField>
            <FormField v-slot="{ controlAttrs }" label="续费" name="edit-plan-is_renewable"><label class="check-field"><UiCheckbox v-model="planDraft.is_renewable" v-bind="controlAttrs" /><span>允许用户续费</span></label></FormField>
            <FormField v-slot="{ controlAttrs }" label="发布状态" name="edit-plan-is_active"><label class="check-field"><UiCheckbox v-model="planDraft.is_active" v-bind="controlAttrs" /><span>套餐已发布</span></label></FormField>
          </div>
        </section>
      </form>
      <template #footer="{ requestClose }">
        <UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton>
        <UiButton form="edit-plan-form" type="submit" :loading="saving" :disabled="planRevisionConflict">保存套餐</UiButton>
      </template>
    </ModalDialog>

    <ModalDialog
      :open="skuOpen"
      :dirty="skuState.dirty.value"
      :title="skuDraft.id ? '编辑销售规格' : '新增销售规格'"
      description="修改只影响后续新订单；历史订单继续使用商业快照。"
      size="lg"
      :busy="saving"
      :return-focus-selector="skuReturnFocusSelector"
      @close="closeSKU"
    >
      <form id="sku-form" ref="skuFormElement" class="form-grid form-grid-3" novalidate @submit.prevent="saveSKU">
        <PageAlert v-if="skuRecoveryConflict" tone="warning" title="销售规格已在其他会话更新">当前草稿仍可查看，但不能直接覆盖服务器的新内容。
          <template #actions><UiButton type="button" variant="secondary" @click="reloadRecoveredSKU">重新加载最新规格</UiButton></template>
        </PageAlert>
        <PageAlert v-if="skuErrors.formError.value" class="field-full" tone="danger" title="无法保存规格">{{ skuErrors.formError.value }}</PageAlert>
        <FormField v-slot="{ controlAttrs }" label="销售用途" name="edit-sku-entitlement-mode" full :error="skuErrors.fields.entitlement_mode"><UiSelect v-model="skuDraft.entitlement_mode" v-bind="controlAttrs" :options="entitlementModeOptions" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="规格名称" name="edit-sku-name" :error="skuErrors.fields.name" required><UiInput v-model.trim="skuDraft.name" v-bind="controlAttrs" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="SKU 编码" name="edit-sku-code" :error="skuErrors.fields.code" required><UiInput v-model.trim="skuDraft.code" v-bind="controlAttrs" /></FormField>
        <FormField v-if="skuDraft.entitlement_mode === 'plan'" v-slot="{ controlAttrs }" label="计费方式" name="edit-sku-billing-mode" :error="skuErrors.fields.billing_mode"><UiSelect v-model="skuDraft.billing_mode" v-bind="controlAttrs" :options="billingModeOptions" /></FormField>
        <p v-if="skuDraft.entitlement_mode !== 'plan'" class="field-hint field-full">{{ skuDraft.entitlement_mode === 'traffic_reset' ? '一次付费重置当前周期流量，到期时间和自动重置日期保持不变。' : '一次付费为现有订阅增加当前周期流量。' }}</p>
        <FormField v-if="skuDraft.entitlement_mode === 'plan'" label="可用场景" name="edit-sku-operations" :error="skuErrors.fields.allowed_operations" full>
          <div class="sku-operation-grid">
            <label v-for="option in planOperationOptions" :key="option.value" class="sku-operation-option">
              <UiCheckbox :model-value="skuOperationsFor(skuDraft).includes(option.value)" @update:model-value="toggleSKUOperation(skuDraft, option.value, $event)" />
              <span><strong>{{ option.label }}</strong><small>{{ option.description }}</small></span>
            </label>
          </div>
        </FormField>
        <SKUCycleFields v-if="skuDraft.entitlement_mode === 'plan'" id-prefix="edit-sku" v-model:billing-unit="skuDraft.billing_unit" v-model:billing-value="skuDraft.billing_value" :hint="billingUnitHint(skuDraft)" :unit-error="skuErrors.fields.billing_unit" :value-error="skuErrors.fields.billing_value" />
        <FormField v-if="skuOperationsFor(skuDraft).includes('renew')" v-slot="{ controlAttrs }" label="再次购买效果" name="edit-sku-renewal-effect" :hint="renewalEffectHint(skuDraft)" :error="skuErrors.fields.renewal_effect" required><UiSelect v-model="skuDraft.renewal_effect" v-bind="controlAttrs" :options="renewalEffectOptions(skuDraft)" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="币种" name="edit-sku-currency" :error="skuErrors.fields.currency" required><UiInput v-model.trim="skuDraft.currency" v-bind="controlAttrs" maxlength="8" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="价格" name="edit-sku-price" hint="按所选币种输入金额。" :error="skuErrors.fields.price_cents"><MoneyInput v-model="skuDraft.price_cents" v-bind="controlAttrs" :currency="skuDraft.currency || platformDefaultCurrency(app.publicConfigs)" :min-cents="0" /></FormField>
        <FormField v-if="skuDraft.entitlement_mode === 'traffic_addon'" v-slot="{ controlAttrs }" label="附加流量" name="edit-sku-grant-traffic" hint="只增加目标订阅当前周期的可用流量；定期重置时失效。" :error="skuErrors.fields.grant_traffic_bytes"><ByteSizeInput v-model="skuDraft.grant_traffic_bytes" v-bind="controlAttrs" :min-bytes="1" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="排序" name="edit-sku-sort-order" :error="skuErrors.fields.sort_order"><UiNumberInput v-model="skuDraft.sort_order" v-bind="controlAttrs" inputmode="numeric" /></FormField>
        <FormField v-slot="{ controlAttrs }" label="销售状态" name="edit-sku-active" :error="skuErrors.fields.is_active" full>
          <div class="check-field"><UiCheckbox v-model="skuDraft.is_active" v-bind="controlAttrs" /><span>该 SKU 可用于创建新订单</span></div>
        </FormField>
      </form>
      <template #footer="{ requestClose }">
        <UiButton variant="secondary" type="button" :disabled="saving" @click="requestClose">取消</UiButton>
        <UiButton form="sku-form" type="submit" :disabled="skuRecoveryConflict" :loading="saving">{{ skuDraft.id ? '保存规格' : '创建规格' }}</UiButton>
      </template>
    </ModalDialog>
    <ResourceDeletionDialog :target="deletingResource" :kind="deletingKind" @close="deletingResource = null" @deleted="onCatalogDeleted" />
  </section>
</template>

<script setup lang="ts">
import EntityDetailButton from '../components/EntityDetailButton.vue'
import TableText from '../components/TableText.vue'
import SKUCycleFields from '../components/SKUCycleFields.vue'
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { onBeforeRouteUpdate, useRoute, useRouter } from 'vue-router'
import { withAdminReturnTo } from '../utils/navigation'
import {
  createPlan,
  createPlanSKU,
  fetchPlanDetail,
  fetchPlanSKU,
  fetchPlanSKUs,
  fetchPlansPage,
  updatePlan,
  updatePlanSKU,
  type PlanDetail,
  type PlanNodeGroupSummary,
  type PlanSKU,
  type PlanSummary,
} from '../api/client'
import ByteSizeInput from '../components/ByteSizeInput.vue'
import ResourceDeletionDialog from '../components/ResourceDeletionDialog.vue'
import RowActions from '../components/RowActions.vue'
import DataTable from '../components/DataTable.vue'
import TableSkeleton from '../components/TableSkeleton.vue'
import DataWorkbench from '../components/DataWorkbench.vue'
import DetailDrawer from '../components/DetailDrawer.vue'
import EmptyState from '../components/EmptyState.vue'
import FormField from '../components/FormField.vue'
import MoneyInput from '../components/MoneyInput.vue'
import ModalDialog from '../components/ModalDialog.vue'
import PlanNodeGroupsLookup from '../components/PlanNodeGroupsLookup.vue'
import PageAlert from '../components/PageAlert.vue'
import PageHeader from '../components/PageHeader.vue'
import StatusBadge from '../components/StatusBadge.vue'
import TablePager from '../components/TablePager.vue'
import TimeBadge from '../components/TimeBadge.vue'
import TransientFeedback from '../components/TransientFeedback.vue'
import UiIcon from '../components/UiIcon.vue'
import WorkbenchFilterBar from '../components/WorkbenchFilterBar.vue'
import WorkbenchFilterInput from '../components/WorkbenchFilterInput.vue'
import WorkbenchFilterSelect from '../components/WorkbenchFilterSelect.vue'
import UiNumberInput from '../components/UiNumberInput.vue'
import { useDirtyForm, useFormErrors, useUnsavedChangesGuard } from '../composables/useFormState'
import { useRemoteTable } from '../composables/useRemoteTable'
import { useReauthenticationDraft } from '../composables/useReauthenticationDraft'
import { createPlanRecoveryDraft, pickPlanDraft, pickSKUDraft, planRecoveryDraft, skuRecoveryDraft } from '../utils/reauthenticationDraftSchemas'
import { resetPolicyOptions } from '../utils/resetPolicy'
import { useAppStore } from '../stores/app'
import { platformDefaultCurrency } from '../utils/platformCurrency'
import { confirmAction, notify } from '../utils/feedback'
import { formatBytes, formatCurrency, formatUnknownValue } from '../utils/format'
import {
  collectFieldErrors,
  isBlank,
  isIntegerInRange,
  isOneOf,
  isSlug,
  isUtf8LengthInRange,
} from '../utils/validation'

const app = useAppStore()
const route = useRoute()
const router = useRouter()
const allowedPageSizes = [25, 50, 100]
const search = ref(String(route.query.q || ''))
const activeFilter = ref(String(route.query.active || ''))
const initialLimit = Number(route.query.limit)
const limit = ref(allowedPageSizes.includes(initialLimit) ? initialLimit : 50)
const offset = ref((Math.max(1, Number(route.query.page) || 1) - 1) * limit.value)
const expandedPlanID = ref(parsePositiveID(route.query.plan))
const skuSearch = ref(String(route.query.sku_q || ''))
const skuActiveFilter = ref(String(route.query.sku_active || ''))
const initialSKULimit = Number(route.query.sku_limit)
const skuLimit = ref(allowedPageSizes.includes(initialSKULimit) ? initialSKULimit : 25)
const skuOffset = ref((Math.max(1, Number(route.query.sku_page) || 1) - 1) * skuLimit.value)
const message = ref('')
const saving = ref(false)
const statusUpdating = ref(false)
const deleting = ref(false)
const createOpen = ref(false)
const planEditorOpen = ref(false)
const planRevisionConflict = ref(false)
const skuOpen = ref(false)
const detailPlan = ref<PlanDetail | null>(null)
const detailLoading = ref(false)
const detailError = ref('')
const createFormElement = ref<HTMLElement | null>(null)
const planFormElement = ref<HTMLElement | null>(null)
const skuFormElement = ref<HTMLElement | null>(null)
const createErrors = useFormErrors()
const planErrors = useFormErrors()
const skuErrors = useFormErrors()

const emptySKU = (planID = 0) => ({
  id: 0,
  plan_id: planID,
  code: '',
  name: '',
  sku_type: 'new',
  billing_mode: 'periodic' as 'periodic' | 'one_time',
  entitlement_mode: 'plan' as 'plan' | 'traffic_addon' | 'traffic_reset',
  renewal_effect: 'extend_only' as 'none' | 'extend_only' | 'extend_and_add_quota' | 'add_quota_only',
  allowed_operations: ['purchase', 'renew'] as Array<'purchase' | 'renew' | 'change' | 'addon' | 'reset'>,
  billing_unit: 'month',
  billing_value: 1,
  price_cents: 0,
  currency: platformDefaultCurrency(app.publicConfigs),
  grant_traffic_bytes: 0,
  is_active: true,
  sort_order: 0,
  created_at: '',
  updated_at: '',
})
const emptyPlanForm = () => ({
  name: '',
  slug: '',
  summary: '',
  description: '',
  is_active: false,
  traffic_bytes: 100 * 1024 ** 3,
  speed_limit_mbps: 0,
  device_limit: 3,
  node_group_ids: [] as number[],
  max_active_subscriptions: 0,
  is_renewable: true,
  family_limit: 0,
  reset_policy: 0,
  traffic_calc_mode: 0,
  sku: emptySKU(),
})
const emptyPlanDraft = () => ({
  sync_traffic_quota: false,
  sync_reset_policy: false,
  id: 0,
  name: '',
  slug: '',
  summary: '',
  description: '',
  node_group_ids: [] as number[],
  traffic_bytes: 0,
  speed_limit_mbps: 0,
  max_active_subscriptions: 0,
  is_renewable: true,
  device_limit: 1,
  family_limit: 0,
  reset_policy: 0,
  traffic_calc_mode: 0,
  is_active: false,
  sort_order: 0,
  revision: 0,
  updated_at: '',
})
const form = reactive(emptyPlanForm())
const planDraft = reactive(emptyPlanDraft())
const skuDraft = reactive<PlanSKU>(emptySKU())
const createState = useDirtyForm(() => form)
const planEditorState = useDirtyForm(() => planDraft)
const skuState = useDirtyForm(() => skuDraft)
const recoveryReady = ref(false)
const planDraftBaseline = ref('')
const createDraftRecovery = useReauthenticationDraft({
  scope: 'admin.plans.create', permission: 'admin', ready: () => recoveryReady.value,
  read: () => createOpen.value ? { entityID: 0, revision: 0, baseline: '', fields: { ...form, sort_order: 0 }, sku: form.sku } : null,
  sanitize: createPlanRecoveryDraft,
  restore: value => {
    if (value.entityID !== 0) return false
    Object.assign(form, value.fields)
    Object.assign(form.sku, value.sku)
    createOpen.value = true
  },
})
const planDraftRecovery = useReauthenticationDraft({
  scope: 'admin.plans.edit', permission: 'admin',
  ready: () => recoveryReady.value && planEditorOpen.value && detailPlan.value?.id === planDraft.id,
  read: () => planEditorOpen.value && !createOpen.value && !skuOpen.value ? { entityID: planDraft.id, revision: Number.isSafeInteger(planDraft.revision) ? planDraft.revision : 0, baseline: planDraftBaseline.value, syncTraffic: planDraft.sync_traffic_quota, syncReset: planDraft.sync_reset_policy, fields: planDraft } : null,
  sanitize: planRecoveryDraft,
  restore: value => {
    if (value.entityID !== planDraft.id || !detailPlan.value) return false
    const changed = value.revision > 0 ? detailPlan.value.revision !== value.revision : value.baseline !== planDraftBaseline.value
    Object.assign(planDraft, value.fields)
    // Recovery restores the original concurrency boundary, never authorizes an
    // old draft against the freshly fetched server revision.
    planDraft.revision = value.revision
    planDraftBaseline.value = value.baseline
    planDraft.sync_traffic_quota = value.syncTraffic
    planDraft.sync_reset_policy = value.syncReset
    planRevisionConflict.value = changed || !value.baseline
  },
})

const skuDraftBaseline = ref('')
const skuRecoveryConflict = ref(false)
const skuDraftRecovery = useReauthenticationDraft({
  scope: 'admin.plans.sku', permission: 'admin', ready: () => recoveryReady.value && skuOpen.value,
  read: () => skuOpen.value && !createOpen.value ? { entityID: skuDraft.id, planID: skuDraft.plan_id, baseline: skuDraftBaseline.value, fields: skuDraft } : null,
  sanitize: skuRecoveryDraft,
  restore: value => {
    if (value.entityID !== skuDraft.id || value.planID !== skuDraft.plan_id) return false
    skuRecoveryConflict.value = value.entityID !== 0 && (!value.baseline || value.baseline !== skuDraftBaseline.value)
    Object.assign(skuDraft, value.fields)
    skuDraftBaseline.value = value.baseline
  },
})
async function reloadRecoveredSKU() {
  if (!skuDraft.id) return
  try {
    const fresh = await fetchPlanSKU(skuDraft.id)
    if (fresh.id !== skuDraft.id || fresh.plan_id !== skuDraft.plan_id) return
    Object.assign(skuDraft, fresh)
    skuDraft.allowed_operations = skuOperationsFor(skuDraft)
    skuDraft.billing_mode = skuDraft.billing_mode || (skuDraft.billing_unit === 'once' ? 'one_time' : 'periodic')
    skuDraft.entitlement_mode = skuDraft.entitlement_mode || (skuDraft.sku_type === 'traffic_reset' ? 'traffic_reset' : skuDraft.sku_type === 'traffic_pack' ? 'traffic_addon' : 'plan')
    syncSKUCommerceFields(skuDraft)
    skuDraftBaseline.value = JSON.stringify({ fields: pickSKUDraft(skuDraft), updatedAt: fresh.updated_at || '' })
    skuRecoveryConflict.value = false
    skuState.markClean()
  } catch { skuErrors.set({}, '暂时无法重新加载规格，已保留当前草稿。请检查网络后重试。') }
}
useUnsavedChangesGuard(
  () => (createOpen.value && createState.dirty.value)
    || (planEditorOpen.value && planEditorState.dirty.value)
    || (skuOpen.value && skuState.dirty.value),
  async () => {
    if (createOpen.value && !await createState.confirmDiscard({
      title: '放弃套餐草稿？',
      message: '离开套餐管理后，尚未创建的套餐和首个 SKU 信息将丢失。',
      confirmText: '离开页面',
    })) return false
    if (planEditorOpen.value && !await planEditorState.confirmDiscard({
      title: '放弃套餐修改？',
      message: '离开套餐管理后，尚未保存的套餐交付规则将丢失。',
      confirmText: '离开页面',
    })) return false
    if (skuOpen.value && !await skuState.confirmDiscard({
      title: '放弃 SKU 修改？',
      message: '离开套餐管理后，尚未保存的价格、周期和可用场景修改将丢失。',
      confirmText: '离开页面',
    })) return false
    return true
  },
)

const createPlanFieldMap: Record<string, string> = {
  name: 'name',
  slug: 'slug',
  summary: 'summary',
  description: 'description',
  node_group_ids: 'node_group_ids',
  node_group_id: 'node_group_ids',
  traffic_bytes: 'traffic_bytes',
  device_limit: 'device_limit',
  max_active_subscriptions: 'max_active_subscriptions',
  speed_limit_mbps: 'speed_limit_mbps',
  family_limit: 'family_limit',
  reset_policy: 'reset_policy',
  traffic_calc_mode: 'traffic_calc_mode',
  'skus.0.name': 'sku.name',
  'skus.0.code': 'sku.code',
  'skus.0.currency': 'sku.currency',
  'skus.0.billing_mode': 'sku.billing_mode',
  'skus.0.entitlement_mode': 'sku.entitlement_mode',
  'skus.0.renewal_effect': 'sku.renewal_effect',
  'skus.0.allowed_operations': 'sku.allowed_operations',
  'skus.0.billing_unit': 'sku.billing_unit',
  'skus.0.billing_value': 'sku.billing_value',
  'skus.0.price_cents': 'sku.price_cents',
  'skus.0.grant_traffic_bytes': 'sku.grant_traffic_bytes',
}
const planFieldMap: Record<string, string> = {
  sync_traffic_quota: 'sync_traffic_quota',
  sync_reset_policy: 'sync_reset_policy',
  name: 'name',
  slug: 'slug',
  summary: 'summary',
  description: 'description',
  node_group_ids: 'node_group_ids',
  node_group_id: 'node_group_ids',
  traffic_bytes: 'traffic_bytes',
  speed_limit_mbps: 'speed_limit_mbps',
  max_active_subscriptions: 'max_active_subscriptions',
  device_limit: 'device_limit',
  family_limit: 'family_limit',
  reset_policy: 'reset_policy',
  traffic_calc_mode: 'traffic_calc_mode',
  sort_order: 'sort_order',
  is_active: 'is_active',
}
const skuFieldMap: Record<string, string> = {
  name: 'name',
  code: 'code',
  currency: 'currency',
  billing_mode: 'billing_mode',
  entitlement_mode: 'entitlement_mode',
  renewal_effect: 'renewal_effect',
  allowed_operations: 'allowed_operations',
  billing_unit: 'billing_unit',
  billing_value: 'billing_value',
  price_cents: 'price_cents',
  grant_traffic_bytes: 'grant_traffic_bytes',
  sort_order: 'sort_order',
  is_active: 'is_active',
}

const activeOptions = [
  { label: '全部状态', value: '' },
  { label: '已发布', value: 'true' },
  { label: '草稿', value: 'false' },
]
const skuActiveOptions = [
  { label: '全部 SKU', value: '' },
  { label: '可售', value: 'true' },
  { label: '停用', value: 'false' },
]
const billingModeOptions = [
  { label: '按周期付费', value: 'periodic' },
  { label: '一次性付费', value: 'one_time' },
]
const entitlementModeOptions = [
  { label: '套餐订阅', value: 'plan' },
  { label: '流量包', value: 'traffic_addon' },
  { label: '重置流量', value: 'traffic_reset' },
]
const planOperationOptions = [
  { label: '新购', value: 'purchase' as const, description: '允许用户创建新的独立订阅。' },
  { label: '续费', value: 'renew' as const, description: '允许延长有效期，或为永久套餐补充套餐流量。' },
  { label: '套餐切换', value: 'change' as const, description: '允许其他套餐的订阅切换到当前套餐。' },
]
const timedRenewalEffectOptions = [
  { label: '只延长有效期', value: 'extend_only' },
  { label: '延长有效期并增加套餐流量', value: 'extend_and_add_quota' },
]
const permanentRenewalEffectOptions = [
  { label: '只补充套餐流量', value: 'add_quota_only' },
]
const trafficCalcOptions = [
  { label: '上行 + 下行', value: 0 },
  { label: '仅上行', value: 1 },
  { label: '仅下行', value: 2 },
]
const billingModes = ['periodic', 'one_time'] as const
const entitlementModes = ['plan', 'traffic_addon', 'traffic_reset'] as const
const renewalEffects = ['none', 'extend_only', 'extend_and_add_quota', 'add_quota_only'] as const
const skuOperations = ['purchase', 'renew', 'change', 'addon', 'reset'] as const
const billingUnits = ['day', 'month', 'year', 'once'] as const
const resetPolicies = [0, 1, 2, 3, 4, 5] as const
const trafficCalcModes = [0, 1, 2] as const
const managedQueryKeys = new Set(['q', 'active', 'page', 'limit', 'plan', 'editor', 'sku', 'sku_q', 'sku_active', 'sku_page', 'sku_limit'])

for (const [source, field] of [
  [() => form.name, 'name'],
  [() => form.slug, 'slug'],
  [() => form.summary, 'summary'],
  [() => form.description, 'description'],
  [() => form.node_group_ids, 'node_group_ids'],
  [() => form.traffic_bytes, 'traffic_bytes'],
  [() => form.sku.name, 'sku.name'],
  [() => form.sku.code, 'sku.code'],
  [() => form.sku.currency, 'sku.currency'],
  [() => form.sku.billing_mode, 'sku.billing_mode'],
  [() => form.sku.entitlement_mode, 'sku.entitlement_mode'],
  [() => form.sku.renewal_effect, 'sku.renewal_effect'],
  [() => form.sku.allowed_operations, 'sku.allowed_operations'],
  [() => form.sku.billing_unit, 'sku.billing_unit'],
  [() => form.sku.billing_value, 'sku.billing_value'],
  [() => form.sku.price_cents, 'sku.price_cents'],
  [() => form.sku.grant_traffic_bytes, 'sku.grant_traffic_bytes'],
  [() => form.device_limit, 'device_limit'],
  [() => form.speed_limit_mbps, 'speed_limit_mbps'],
  [() => form.max_active_subscriptions, 'max_active_subscriptions'],
  [() => form.family_limit, 'family_limit'],
  [() => form.reset_policy, 'reset_policy'],
  [() => form.traffic_calc_mode, 'traffic_calc_mode'],
] as Array<[() => unknown, string]>) {
  watch(source, () => createErrors.clear(field))
}
for (const field of Object.keys(planFieldMap)) {
  watch(() => planDraft[field as keyof typeof planDraft], () => planErrors.clear(planFieldMap[field]))
}
for (const field of Object.keys(skuFieldMap)) {
  watch(() => skuDraft[field as keyof PlanSKU], () => skuErrors.clear(field))
}
watch(() => form.sku.billing_mode, () => {
  syncSKUCommerceFields(form.sku)
  createErrors.clear('sku.billing_mode')
  createErrors.clear('sku.allowed_operations')
})
watch(() => form.sku.billing_unit, (billingUnit) => {
  if (billingUnit === 'once') {
    form.sku.billing_mode = 'one_time'
    form.sku.billing_value = 1
  }
  syncSKUCommerceFields(form.sku)
  createErrors.clear('sku.billing_unit')
  createErrors.clear('sku.billing_value')
})
watch(() => form.sku.entitlement_mode, () => {
  syncSKUCommerceFields(form.sku)
  createErrors.clear('sku.entitlement_mode')
  createErrors.clear('sku.allowed_operations')
  createErrors.clear('sku.grant_traffic_bytes')
})
watch(() => form.sku.renewal_effect, () => createErrors.clear('sku.renewal_effect'))
watch(() => skuDraft.billing_mode, () => {
  syncSKUCommerceFields(skuDraft)
  skuErrors.clear('billing_mode')
  skuErrors.clear('allowed_operations')
})
watch(() => skuDraft.billing_unit, (billingUnit) => {
  if (billingUnit === 'once') {
    skuDraft.billing_mode = 'one_time'
    skuDraft.billing_value = 1
  }
  syncSKUCommerceFields(skuDraft)
  skuErrors.clear('billing_unit')
  skuErrors.clear('billing_value')
})
watch(() => skuDraft.entitlement_mode, () => {
  syncSKUCommerceFields(skuDraft)
  skuErrors.clear('entitlement_mode')
  skuErrors.clear('allowed_operations')
  skuErrors.clear('grant_traffic_bytes')
})
watch(() => skuDraft.renewal_effect, () => skuErrors.clear('renewal_effect'))

const {
  items: plans,
  total,
  loading,
  refreshing,
  error,
  load: refresh,
} = useRemoteTable<PlanSummary>({
  offset,
  limit,
  fetchPage: ({ signal }) => fetchPlansPage({
    includeInactive: app.isAdmin,
    q: search.value || undefined,
    active: activeFilter.value === '' ? undefined : activeFilter.value === 'true',
    offset: offset.value,
    limit: limit.value,
  }, { signal }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '套餐数据加载失败。',
  onOffsetCorrected: () => syncListURL(true),
})

const {
  items: planSKUs,
  total: skuTotal,
  loading: skuListLoading,
  refreshing: skuRefreshing,
  hasLoaded: skuHasLoaded,
  error: skuListError,
  load: loadSKUs,
  invalidate: invalidateSKUs,
} = useRemoteTable<PlanSKU>({
  offset: skuOffset,
  limit: skuLimit,
  fetchPage: ({ signal }) => expandedPlanID.value
    ? fetchPlanSKUs(expandedPlanID.value, {
        q: skuSearch.value || undefined,
        active: skuActiveFilter.value === '' ? undefined : skuActiveFilter.value === 'true',
        offset: skuOffset.value,
        limit: skuLimit.value,
      }, { signal })
    : Promise.resolve({ items: [], total: 0 }),
  errorMessage: (cause: any) => cause?.response?.data?.message || '销售规格加载失败。',
  onOffsetCorrected: () => setRoute({}, true),
})

const detailReturnFocusSelector = computed(() => expandedPlanID.value ? `[data-plan-detail-trigger="${expandedPlanID.value}"]` : '')
const planEditorReturnFocusSelector = computed(() => planDraft.id ? `[data-plan-editor-trigger="${planDraft.id}"]` : '')
const skuReturnFocusSelector = computed(() => {
  if (skuDraft.id) return `[data-row-action-trigger="sku-${skuDraft.id}"]`
  return expandedPlanID.value ? `[data-plan-sku-create-trigger="${expandedPlanID.value}"]` : ''
})

let detailRequestSequence = 0
let detailController: AbortController | null = null
let skuDetailController: AbortController | null = null

function parsePositiveID(value: unknown) {
  const id = Number(Array.isArray(value) ? value[0] : value)
  return Number.isInteger(id) && id > 0 ? id : null
}

function ownedQuery(overrides: { plan?: number | null; editor?: string | null; sku?: string | null } = {}) {
  const query: Record<string, string | string[]> = {}
  for (const [key, value] of Object.entries(route.query)) {
    if (!managedQueryKeys.has(key) && value !== undefined && value !== null) {
      query[key] = value as string | string[]
    }
  }
  const page = Math.floor(offset.value / limit.value) + 1
  if (search.value) query.q = search.value
  if (activeFilter.value) query.active = activeFilter.value
  if (page > 1) query.page = String(page)
  if (limit.value !== 50) query.limit = String(limit.value)
  const plan = Object.prototype.hasOwnProperty.call(overrides, 'plan') ? overrides.plan : expandedPlanID.value
  const editor = Object.prototype.hasOwnProperty.call(overrides, 'editor') ? overrides.editor : String(route.query.editor || '')
  const sku = Object.prototype.hasOwnProperty.call(overrides, 'sku') ? overrides.sku : String(route.query.sku || '')
  if (plan) query.plan = String(plan)
  if (editor) query.editor = editor
  if (sku) query.sku = sku
  if (plan) {
    const skuPage = Math.floor(skuOffset.value / skuLimit.value) + 1
    if (skuSearch.value) query.sku_q = skuSearch.value
    if (skuActiveFilter.value) query.sku_active = skuActiveFilter.value
    if (skuPage > 1) query.sku_page = String(skuPage)
    if (skuLimit.value !== 25) query.sku_limit = String(skuLimit.value)
  }
  return query
}

async function setRoute(
  overrides: { plan?: number | null; editor?: string | null; sku?: string | null } = {},
  replace = false,
) {
  const location = { query: ownedQuery(overrides) }
  await (replace ? router.replace(location) : router.push(location))
}

async function syncListURL(replace = false) {
  await setRoute({}, replace)
}

async function loadDetail(id: number) {
  const sequence = ++detailRequestSequence
  detailController?.abort()
  const controller = new AbortController()
  detailController = controller
  detailLoading.value = true
  detailError.value = ''
  try {
    const detail = await fetchPlanDetail(id, { signal: controller.signal })
    if (sequence !== detailRequestSequence) return
    detailPlan.value = detail
  } catch (cause: any) {
    if (sequence !== detailRequestSequence || cause?.name === 'CanceledError' || cause?.name === 'AbortError') return
    detailPlan.value = null
    detailError.value = cause?.response?.data?.message || '套餐详情加载失败。'
  } finally {
    if (sequence === detailRequestSequence) detailLoading.value = false
  }
}

async function syncDetailAndEditorsFromRoute() {
  const nextPlanID = parsePositiveID(route.query.plan)
  const planChanged = expandedPlanID.value !== nextPlanID
  expandedPlanID.value = nextPlanID
  if (!nextPlanID) {
    detailRequestSequence++
    detailController?.abort()
    skuDetailController?.abort()
    invalidateSKUs()
    planSKUs.value = []
    skuTotal.value = 0
    detailPlan.value = null
    detailLoading.value = false
    detailError.value = ''
    planEditorOpen.value = false
    planRevisionConflict.value = false
    skuOpen.value = false
    return
  }
  if (planChanged) {
    invalidateSKUs()
    planSKUs.value = []
    skuTotal.value = 0
  }
  if (detailPlan.value?.id !== nextPlanID) await loadDetail(nextPlanID)
  if (planChanged || !skuHasLoaded.value) await loadSKUs()
  const editor = String(route.query.editor || '')
  if (editor === 'plan' && detailPlan.value?.id === nextPlanID) {
    if (!planEditorOpen.value || planDraft.id !== nextPlanID) {
      assignPlanDraft(detailPlan.value)
      planRevisionConflict.value = false
      planErrors.clear()
      planEditorState.markClean()
    }
    planEditorOpen.value = true
  } else {
    planEditorOpen.value = false
  }
  const skuKey = String(route.query.sku || '')
  if (skuKey && detailPlan.value?.id === nextPlanID) {
    let source: PlanSKU | ReturnType<typeof emptySKU> | null = skuKey === 'new' ? emptySKU(nextPlanID) : null
    if (!source) {
      const skuID = parsePositiveID(skuKey)
      if (!skuID) {
        await setRoute({ sku: null }, true)
        return
      }
      skuDetailController?.abort()
      skuDetailController = new AbortController()
      try {
        source = await fetchPlanSKU(skuID, { signal: skuDetailController.signal })
      } catch (cause: any) {
        if (cause?.name === 'CanceledError' || cause?.name === 'AbortError') return
        error.value = cause?.response?.data?.message || '销售规格详情加载失败。'
      }
    }
    if (source && source.plan_id !== nextPlanID) source = null
    if (!source) {
      await setRoute({ sku: null }, true)
      return
    }
    if (!skuOpen.value || skuDraft.id !== source.id || (skuKey === 'new' && skuDraft.plan_id !== nextPlanID)) {
      skuRecoveryConflict.value = false
      Object.assign(skuDraft, JSON.parse(JSON.stringify(source)))
      skuDraft.allowed_operations = skuOperationsFor(skuDraft)
      skuDraft.billing_mode = skuDraft.billing_mode || (skuDraft.billing_unit === 'once' ? 'one_time' : 'periodic')
      skuDraft.entitlement_mode = skuDraft.entitlement_mode || (skuDraft.sku_type === 'traffic_reset' ? 'traffic_reset' : skuDraft.sku_type === 'traffic_pack' ? 'traffic_addon' : 'plan')
      syncSKUCommerceFields(skuDraft)
      skuDraftBaseline.value = source.id ? JSON.stringify({ fields: pickSKUDraft(skuDraft), updatedAt: source.updated_at || '' }) : ''
      skuErrors.clear()
      skuState.markClean()
    }
    skuOpen.value = true
  } else {
    skuOpen.value = false
  }
}

function skuOperationsFor(sku: Pick<PlanSKU, 'sku_type' | 'allowed_operations'>) {
  if (sku.allowed_operations !== undefined) return sku.allowed_operations
  const legacyOperation = ({ new: 'purchase', renewal: 'renew', upgrade: 'change', traffic_pack: 'addon', traffic_reset: 'reset' } as const)[sku.sku_type as 'new' | 'renewal' | 'upgrade' | 'traffic_pack' | 'traffic_reset']
  return [legacyOperation || 'purchase'] as Array<'purchase' | 'renew' | 'change' | 'addon' | 'reset'>
}

function operationSummary(operations?: PlanSKU['allowed_operations']) {
  const values = operations?.length ? operations : ['purchase']
  const labels: Record<string, string> = { purchase: '新购', renew: '续费', change: '套餐切换', addon: '附加购买', reset: '重置流量' }
  return values.map(value => labels[value] || value).join('、')
}

function syncSKUCommerceFields(sku: PlanSKU | ReturnType<typeof emptySKU>) {
  if (sku.entitlement_mode === 'traffic_reset') {
    sku.billing_mode = 'one_time'
    sku.billing_unit = 'once'
    sku.billing_value = 1
    sku.allowed_operations = ['reset']
    sku.sku_type = 'traffic_reset'
    sku.renewal_effect = 'none'
    sku.grant_traffic_bytes = 0
    return
  }
  if (sku.entitlement_mode === 'traffic_addon') {
    sku.billing_mode = 'one_time'
    sku.billing_unit = 'once'
    sku.billing_value = 1
    sku.allowed_operations = ['addon']
    sku.sku_type = 'traffic_pack'
    sku.renewal_effect = 'none'
    return
  }
  sku.entitlement_mode = 'plan'
  if (sku.billing_mode === 'periodic' && sku.billing_unit === 'once') sku.billing_unit = 'month'
  if (sku.billing_unit === 'once') sku.billing_value = 1
  const previousOperations = skuOperationsFor(sku)
  const operations = previousOperations.some(operation => operation === 'addon' || operation === 'reset')
    ? ['purchase'] as NonNullable<PlanSKU['allowed_operations']>
    : previousOperations
  sku.allowed_operations = operations
  if (!sku.allowed_operations.includes('renew')) {
    sku.renewal_effect = 'none'
  } else if (sku.billing_unit === 'once') {
    sku.renewal_effect = 'add_quota_only'
  } else if (!['extend_only', 'extend_and_add_quota'].includes(sku.renewal_effect)) {
    sku.renewal_effect = 'extend_only'
  }
  sku.sku_type = sku.allowed_operations.includes('purchase')
    ? 'new'
    : sku.allowed_operations.includes('renew')
      ? 'renewal'
      : 'upgrade'
  sku.grant_traffic_bytes = 0
}

function skuOperationAvailable(
  sku: PlanSKU | ReturnType<typeof emptySKU>,
  operation: 'purchase' | 'renew' | 'change' | 'addon' | 'reset',
) {
  return sku.entitlement_mode === 'traffic_reset' ? operation === 'reset' : sku.entitlement_mode === 'traffic_addon' ? operation === 'addon' : operation !== 'addon' && operation !== 'reset'
}

function toggleSKUOperation(
  sku: PlanSKU | ReturnType<typeof emptySKU>,
  operation: 'purchase' | 'renew' | 'change' | 'addon' | 'reset',
  enabled: boolean,
) {
  if (!skuOperationAvailable(sku, operation)) return
  const operations = new Set(skuOperationsFor(sku))
  if (enabled) operations.add(operation)
  else operations.delete(operation)
  sku.allowed_operations = Array.from(operations)
  syncSKUCommerceFields(sku)
}

function planPurchasePrices(plan: PlanSummary) {
  const prices = (plan.sales_options ?? [])
    .filter(option => option.operation === 'purchase')
    .map(option => formatCurrency(option.min_price_cents, option.currency) + (option.max_price_cents > option.min_price_cents ? ' 起' : ''))
  return prices.join(' · ') || '—'
}

function billingLabel(sku: PlanSKU) {
  const unit = ({ day: '天', month: '月', year: '年', once: '次' } as Record<string, string>)[sku.billing_unit] || sku.billing_unit
  if (sku.entitlement_mode === 'traffic_reset') return '一次性重置流量'
  if (sku.entitlement_mode === 'traffic_addon') return '一次性流量加购'
  if (sku.billing_unit === 'once') return '永久有效 · 流量用完为止'
  const period = `${sku.billing_value} ${unit}`
  return sku.billing_mode === 'one_time' ? `一次性付费 · ${period}有效` : period
}

function billingUnitHint(sku: PlanSKU | ReturnType<typeof emptySKU>) {
  if (sku.entitlement_mode === 'traffic_reset') return '恢复目标订阅的本周期套餐额度，保持原到期和自动重置日期；不会累加剩余流量。'
  if (sku.entitlement_mode === 'traffic_addon') return '一次性增加目标订阅的可用流量。'
  if (sku.billing_unit === 'once') return '永久有效，不按日历重置流量，套餐额度消耗完为止。'
  return sku.billing_mode === 'one_time'
    ? '一次性支付所选天、月或年的固定服务期。'
    : '按所选天、月或年持续计费。'
}

function renewalEffectOptions(sku: PlanSKU | ReturnType<typeof emptySKU>) {
  return sku.billing_unit === 'once' ? permanentRenewalEffectOptions : timedRenewalEffectOptions
}

function renewalEffectHint(sku: PlanSKU | ReturnType<typeof emptySKU>) {
  return sku.billing_unit === 'once'
    ? '永久套餐没有可延长的时间，再次购买会给同一订阅补充一份套餐流量。'
    : sku.renewal_effect === 'extend_and_add_quota'
      ? '延长所选服务期，同时把一份套餐流量加入当前剩余额度。'
      : '只延长所选服务期；流量额度仍由套餐的重置策略管理。'
}

function renewalEffectLabel(sku: PlanSKU | ReturnType<typeof emptySKU>) {
  return ({
    none: '不适用',
    extend_only: '只延长有效期',
    extend_and_add_quota: '延长有效期并增加套餐流量',
    add_quota_only: '只补充套餐流量',
  } as Record<string, string>)[sku.renewal_effect] || formatUnknownValue('再次购买效果', sku.renewal_effect)
}

function resetPolicyLabel(value: number) {
  return resetPolicyOptions.find(option => option.value === value)?.label || formatUnknownValue('重置策略', value)
}

function trafficModeLabel(value: number) {
  return trafficCalcOptions.find(option => option.value === value)?.label || formatUnknownValue('流量计算方式', value)
}

function normalizeSKUInput(sku: Pick<PlanSKU, 'name' | 'code' | 'currency'>) {
  sku.name = String(sku.name || '').trim()
  sku.code = String(sku.code || '').trim().toLowerCase()
  sku.currency = String(sku.currency || '').trim().toUpperCase()
}

function skuValidation(sku: PlanSKU | ReturnType<typeof emptySKU>, prefix = '') {
  const field = (name: string) => `${prefix}${name}`
  const billingMode = sku.billing_mode || (sku.billing_unit === 'once' ? 'one_time' : 'periodic')
  const entitlementMode = sku.entitlement_mode || (sku.sku_type === 'traffic_reset' ? 'traffic_reset' : sku.sku_type === 'traffic_pack' ? 'traffic_addon' : 'plan')
  const operations = skuOperationsFor(sku)
  const billingUnitValid = isOneOf(sku.billing_unit, billingUnits)
  const operationsValid = operations.length > 0 && operations.every(operation => isOneOf(operation, skuOperations))
  return collectFieldErrors({
    [field('name')]: !isUtf8LengthInRange(sku.name, 1, 80, true) && '规格名称需包含 1–80 个 UTF-8 字节。',
    [field('code')]: !isSlug(sku.code, 80) && 'SKU 编码只能包含小写字母、数字和单个连字符。',
    [field('currency')]: !isUtf8LengthInRange(sku.currency, 1, 8, true) && '币种需包含 1–8 个 UTF-8 字节。',
    [field('billing_mode')]: !isOneOf(billingMode, billingModes) && '请选择有效的计费方式。',
    [field('entitlement_mode')]: !isOneOf(entitlementMode, entitlementModes) && '请选择有效的权益用途。',
    [field('renewal_effect')]: !isOneOf(sku.renewal_effect, renewalEffects)
      ? '请选择有效的再次购买效果。'
      : operations.includes('renew') && sku.billing_unit === 'once' && sku.renewal_effect !== 'add_quota_only'
        ? '永久套餐再次购买只能补充套餐流量。'
        : operations.includes('renew') && sku.billing_unit !== 'once' && !['extend_only', 'extend_and_add_quota'].includes(sku.renewal_effect)
          ? '限时套餐请选择只延长时间，或延长时间并增加套餐流量。'
          : !operations.includes('renew') && sku.renewal_effect !== 'none'
            ? '未启用续费时，再次购买效果必须为不适用。'
            : false,
    [field('allowed_operations')]: !operationsValid
      ? '请至少选择一个有效的可用场景。'
      : entitlementMode === 'traffic_addon' && (operations.length !== 1 || operations[0] !== 'addon')
        ? '流量加购只能用于附加购买。'
        : entitlementMode === 'traffic_reset' && (operations.length !== 1 || operations[0] !== 'reset')
          ? '重置流量只能用于重置操作。'
        : entitlementMode === 'plan' && (operations.includes('addon') || operations.includes('reset'))
          ? '套餐权益不能用于附加购买。'
          : false,
    [field('billing_unit')]: !billingUnitValid
      ? '请选择有效的计费单位。'
      : (entitlementMode === 'traffic_addon' || entitlementMode === 'traffic_reset') && sku.billing_unit !== 'once'
        ? '流量加购必须使用一次性单位。'
        : entitlementMode === 'plan' && billingMode === 'periodic' && sku.billing_unit === 'once'
          ? '按周期付费不能使用永久有效；请改为一次性付费。'
          : false,
    [field('billing_value')]: !isIntegerInRange(sku.billing_value, 1, Number.MAX_SAFE_INTEGER) && '周期数量必须为大于 0 的整数。',
    [field('price_cents')]: !isIntegerInRange(sku.price_cents, 0, Number.MAX_SAFE_INTEGER) && '价格必须为不小于 0 的整数分。',
    [field('grant_traffic_bytes')]: entitlementMode === 'traffic_addon' && !isIntegerInRange(sku.grant_traffic_bytes, 1, Number.MAX_SAFE_INTEGER) && '附加购买的流量必须大于 0。',
    [field('sort_order')]: !isIntegerInRange(sku.sort_order, Number.MIN_SAFE_INTEGER, Number.MAX_SAFE_INTEGER) && '排序必须为整数。',
  })
}

async function openDetails(id: number) {
  skuSearch.value = ''
  skuActiveFilter.value = ''
  skuOffset.value = 0
  skuLimit.value = 25
  await setRoute({ plan: id, editor: null, sku: null })
}

async function closeDetails() {
  await setRoute({ plan: null, editor: null, sku: null })
}

async function retryDetail() {
  if (expandedPlanID.value) await loadDetail(expandedPlanID.value)
}

async function applyFilters() {
  offset.value = 0
  await setRoute({ plan: null, editor: null, sku: null })
  await refresh()
}

async function clearFilters() {
  search.value = ''
  activeFilter.value = ''
  await applyFilters()
}

async function changePage(value: { offset: number; limit: number }) {
  offset.value = value.offset
  limit.value = value.limit
  await setRoute({ plan: null, editor: null, sku: null })
  await refresh()
}

async function applySKUFilters() {
  skuOffset.value = 0
  await setRoute()
  await loadSKUs()
}

async function clearSKUFilters() {
  skuSearch.value = ''
  skuActiveFilter.value = ''
  await applySKUFilters()
}

async function changeSKUPage(value: { offset: number; limit: number }) {
  skuOffset.value = value.offset
  skuLimit.value = value.limit
  await setRoute()
  await loadSKUs()
}

async function refreshAll() {
  await refresh()
  if (expandedPlanID.value) await Promise.all([loadDetail(expandedPlanID.value), loadSKUs()])
}

function openCreate() {
  Object.assign(form, emptyPlanForm())
  createErrors.clear()
  createState.markClean()
  createOpen.value = true
}

async function create() {
  form.name = form.name.trim()
  form.slug = form.slug.trim().toLowerCase()
  form.summary = form.summary.trim()
  form.description = form.description.trim()
  normalizeSKUInput(form.sku)
  syncSKUCommerceFields(form.sku)
  const firstSKUValidation = skuValidation(form.sku, 'sku.')
  delete firstSKUValidation['sku.sort_order']
  const valid = await createErrors.applyValidation({
    ...collectFieldErrors({
      name: !isUtf8LengthInRange(form.name, 1, 80, true) && '套餐名称需包含 1–80 个 UTF-8 字节。',
      slug: !isSlug(form.slug, 80) && '套餐 Slug 只能包含小写字母、数字和单个连字符。',
      summary: !isUtf8LengthInRange(form.summary, 0, 255) && '摘要不能超过 255 个 UTF-8 字节。',
      description: !isUtf8LengthInRange(form.description, 0, 20_000) && '详细说明不能超过 20,000 个 UTF-8 字节。',
      node_group_ids: !form.node_group_ids.length && '请选择节点组。',
      traffic_bytes: !isIntegerInRange(form.traffic_bytes, 1, Number.MAX_SAFE_INTEGER) && '流量配额必须大于 0。',
      speed_limit_mbps: !isIntegerInRange(form.speed_limit_mbps, 0, Number.MAX_SAFE_INTEGER) && '速率限制必须为不小于 0 的整数。',
      device_limit: !isIntegerInRange(form.device_limit, 1, Number.MAX_SAFE_INTEGER) && '设备数必须为大于 0 的整数。',
      max_active_subscriptions: !isIntegerInRange(form.max_active_subscriptions, 0, Number.MAX_SAFE_INTEGER) && '最大有效订阅数不能小于 0。',
      family_limit: !isIntegerInRange(form.family_limit, 0, Number.MAX_SAFE_INTEGER) && '家庭共享人数不能小于 0。',
      reset_policy: !isOneOf(form.reset_policy, resetPolicies) && '请选择有效的流量重置策略。',
      traffic_calc_mode: !isOneOf(form.traffic_calc_mode, trafficCalcModes) && '请选择有效的流量计算方式。',
    }),
    ...firstSKUValidation,
  }, createFormElement, '请更正标记字段后再创建套餐。')
  if (!valid) {
    notify('无法创建套餐', createErrors.formError.value, 'danger')
    return
  }
  saving.value = true
  message.value = ''
  try {
    const created = await createPlan({
      name: form.name,
      slug: form.slug,
      summary: form.summary,
      description: form.description,
      is_active: form.is_active,
      node_group_ids: [...form.node_group_ids],
      traffic_bytes: form.traffic_bytes,
      speed_limit_mbps: form.speed_limit_mbps,
      device_limit: form.device_limit,
      max_active_subscriptions: form.max_active_subscriptions,
      is_renewable: form.is_renewable,
      family_limit: form.family_limit,
      reset_policy: form.reset_policy,
      traffic_calc_mode: form.traffic_calc_mode,
      skus: [{
        code: form.sku.code,
        name: form.sku.name,
        billing_mode: form.sku.billing_mode,
        entitlement_mode: form.sku.entitlement_mode,
        renewal_effect: form.sku.renewal_effect,
        allowed_operations: skuOperationsFor(form.sku),
        billing_unit: form.sku.billing_unit,
        billing_value: form.sku.billing_value,
        price_cents: form.sku.price_cents,
        currency: form.sku.currency,
        grant_traffic_bytes: form.sku.entitlement_mode === 'traffic_addon' ? form.sku.grant_traffic_bytes : 0,
        is_active: true,
        sort_order: form.sku.sort_order,
      }],
    })
    createState.markClean()
    createOpen.value = false
    message.value = '套餐和首个 SKU 已创建。'
    await refresh()
    if (created?.id) await setRoute({ plan: Number(created.id), editor: null, sku: null }, true)
  } catch (cause: any) {
    const failure = await createErrors.applyApiError(cause, '套餐创建失败，请检查表单内容。', createFormElement, createPlanFieldMap)
    notify('无法创建套餐', failure.message, 'danger')
  } finally {
    saving.value = false
  }
}

async function openPlanEditor() {
  if (!detailPlan.value) return
  await setRoute({ editor: 'plan', sku: null })
}

async function closePlanEditor() {
  planEditorState.markClean()
  planRevisionConflict.value = false
  planEditorOpen.value = false
  await setRoute({ editor: null })
}

function planGroups(plan: PlanSummary): PlanNodeGroupSummary[] {
  const summaries = plan.node_groups || (plan.node_group ? [plan.node_group] : [])
  return (plan.node_group_ids || [plan.node_group_id]).map(id =>
    summaries.find(group => group.id === id) || { id, name: `节点组 #${id}`, code: '', is_enabled: false },
  )
}

function assignPlanDraft(detail: PlanDetail) {
  planDraftBaseline.value = JSON.stringify(pickPlanDraft(detail)) || ''
  Object.assign(planDraft, {
    sync_traffic_quota: false,
    sync_reset_policy: false,
    id: detail.id,
    name: detail.name,
    slug: detail.slug,
    summary: detail.summary,
    description: detail.description,
    node_group_ids: planGroups(detail).map(group => group.id),
    traffic_bytes: detail.traffic_bytes,
    speed_limit_mbps: detail.speed_limit_mbps,
    max_active_subscriptions: detail.max_active_subscriptions,
    is_renewable: detail.is_renewable,
    device_limit: detail.device_limit,
    family_limit: detail.family_limit,
    reset_policy: detail.reset_policy,
    traffic_calc_mode: detail.traffic_calc_mode,
    is_active: detail.is_active,
    sort_order: detail.sort_order,
    revision: detail.revision,
    updated_at: detail.updated_at,
  })
}

async function reloadPlanEditor() {
  if (!planDraft.id) return
  await loadDetail(planDraft.id)
  if (!detailPlan.value || detailPlan.value.id !== planDraft.id) return
  assignPlanDraft(detailPlan.value)
  planRevisionConflict.value = false
  planErrors.clear()
  planEditorState.markClean()
}

function planValidation() {
  return collectFieldErrors({
    name: !isUtf8LengthInRange(planDraft.name, 1, 80, true) && '套餐名称需包含 1–80 个 UTF-8 字节。',
    slug: !isSlug(planDraft.slug, 80) && '套餐 Slug 只能包含小写字母、数字和单个连字符。',
    summary: !isUtf8LengthInRange(planDraft.summary, 0, 255) && '摘要不能超过 255 个 UTF-8 字节。',
    description: !isUtf8LengthInRange(planDraft.description, 0, 20_000) && '详细说明不能超过 20,000 个 UTF-8 字节。',
    node_group_ids: !planDraft.node_group_ids.length && '请选择节点组。',
    traffic_bytes: !isIntegerInRange(planDraft.traffic_bytes, 1, Number.MAX_SAFE_INTEGER) && '流量配额必须大于 0。',
    speed_limit_mbps: !isIntegerInRange(planDraft.speed_limit_mbps, 0, Number.MAX_SAFE_INTEGER) && '速率限制必须为不小于 0 的整数。',
    max_active_subscriptions: !isIntegerInRange(planDraft.max_active_subscriptions, 0, Number.MAX_SAFE_INTEGER) && '最大有效订阅数不能小于 0。',
    device_limit: !isIntegerInRange(planDraft.device_limit, 1, Number.MAX_SAFE_INTEGER) && '设备数必须为大于 0 的整数。',
    family_limit: !isIntegerInRange(planDraft.family_limit, 0, Number.MAX_SAFE_INTEGER) && '家庭共享人数不能小于 0。',
    reset_policy: !isOneOf(planDraft.reset_policy, resetPolicies) && '请选择有效的流量重置策略。',
    traffic_calc_mode: !isOneOf(planDraft.traffic_calc_mode, trafficCalcModes) && '请选择有效的流量计算方式。',
    sort_order: !isIntegerInRange(planDraft.sort_order, Number.MIN_SAFE_INTEGER, Number.MAX_SAFE_INTEGER) && '排序必须为整数。',
  })
}

async function savePlan() {
  if (planRevisionConflict.value) return
  const syncTrafficQuota = planDraft.sync_traffic_quota
  const syncResetPolicy = planDraft.sync_reset_policy
  planDraft.name = planDraft.name.trim()
  planDraft.slug = planDraft.slug.trim().toLowerCase()
  planDraft.summary = planDraft.summary.trim()
  planDraft.description = planDraft.description.trim()
  const valid = await planErrors.applyValidation(planValidation(), planFormElement, '请更正标记字段后再保存套餐。')
  if (!valid) {
    notify('无法保存套餐', planErrors.formError.value, 'danger')
    return
  }
  saving.value = true
  try {
    await updatePlan(planDraft.id, {
      name: planDraft.name,
      slug: planDraft.slug,
      summary: planDraft.summary,
      description: planDraft.description,
      node_group_ids: [...planDraft.node_group_ids],
      traffic_bytes: planDraft.traffic_bytes,
      sync_traffic_quota: syncTrafficQuota,
      sync_reset_policy: syncResetPolicy,
      speed_limit_mbps: planDraft.speed_limit_mbps,
      max_active_subscriptions: planDraft.max_active_subscriptions,
      is_renewable: planDraft.is_renewable,
      device_limit: planDraft.device_limit,
      family_limit: planDraft.family_limit,
      reset_policy: planDraft.reset_policy,
      traffic_calc_mode: planDraft.traffic_calc_mode,
      is_active: planDraft.is_active,
      sort_order: planDraft.sort_order,
      expected_revision: planDraft.revision,
    })
    planEditorState.markClean()
    planEditorOpen.value = false
    await setRoute({ editor: null }, true)
    message.value = syncResetPolicy ? '套餐及所选现有订阅设置已保存。' : syncTrafficQuota ? '套餐已保存，符合条件的历史订阅流量配额已同步。' : '套餐信息和套餐策略已保存。'
    await refreshAll()
  } catch (cause: any) {
    if (cause?.response?.status === 409 || cause?.response?.status === 428) {
      planRevisionConflict.value = true
      planErrors.formError.value = '服务器版本已变化。请重新加载最新套餐信息后再保存。'
      notify('无法保存套餐', planErrors.formError.value, 'danger')
    } else if (cause?.response?.status === 503
      && cause.response.data?.error?.version === 1
      && cause.response.data.error.code === 'unavailable'
      && cause.response.data.error.retryable === true) {
      planErrors.set({}, '服务暂不可用，已保留当前表单、节点组选择和原版本。请稍后再次点击“保存套餐”重试。')
      notify('无法保存套餐', planErrors.formError.value, 'danger')
    } else {
      const failure = await planErrors.applyApiError(cause, '套餐保存失败，请检查表单内容。', planFormElement, planFieldMap)
      notify('无法保存套餐', failure.message, 'danger')
    }
  } finally {
    saving.value = false
  }
}

async function openCreateSKU() {
  if (!detailPlan.value) return
  await setRoute({ editor: null, sku: 'new' })
}

async function openSKU(sku: PlanSKU) {
  await setRoute({ editor: null, sku: String(sku.id) })
}

async function closeSKU() {
  skuState.markClean()
  skuOpen.value = false
  await setRoute({ sku: null })
}

function skuPayload() {
  return {
    code: skuDraft.code,
    name: skuDraft.name,
    billing_mode: skuDraft.billing_mode,
    entitlement_mode: skuDraft.entitlement_mode,
    renewal_effect: skuDraft.renewal_effect,
    allowed_operations: skuOperationsFor(skuDraft),
    billing_unit: skuDraft.billing_unit,
    billing_value: skuDraft.billing_value,
    price_cents: skuDraft.price_cents,
    currency: skuDraft.currency,
    grant_traffic_bytes: skuDraft.entitlement_mode === 'traffic_addon' ? skuDraft.grant_traffic_bytes : 0,
    is_active: skuDraft.is_active,
    sort_order: skuDraft.sort_order,
  }
}

async function saveSKU() {
  if (skuRecoveryConflict.value) return
  normalizeSKUInput(skuDraft)
  syncSKUCommerceFields(skuDraft)
  const valid = await skuErrors.applyValidation(skuValidation(skuDraft), skuFormElement, '请更正标记字段后再保存 SKU。')
  if (!valid) {
    notify('无法保存规格', skuErrors.formError.value, 'danger')
    return
  }
  if (!expandedPlanID.value) return
  saving.value = true
  try {
    if (skuDraft.id) {
      await updatePlanSKU(skuDraft.id, skuPayload())
    } else {
      await createPlanSKU(expandedPlanID.value, skuPayload())
    }
    const action = skuDraft.id ? '保存' : '创建'
    const code = skuDraft.code
    skuState.markClean()
    skuOpen.value = false
    await setRoute({ sku: null }, true)
    message.value = `SKU ${code} 已${action}。`
    await refreshAll()
  } catch (cause: any) {
    const failure = await skuErrors.applyApiError(cause, 'SKU 保存失败，请检查表单内容。', skuFormElement, skuFieldMap)
    notify('无法保存规格', failure.message, 'danger')
  } finally {
    saving.value = false
  }
}

const deletingResource = ref<{ id: number; name: string } | null>(null)
const deletingKind = ref<'plan' | 'plan-sku'>('plan')

function removePlan(plan: PlanDetail) {
  if (deleting.value) return
  deletingKind.value = 'plan'
  deletingResource.value = { id: plan.id, name: plan.name }
}
function removeSKU(sku: PlanSKU) {
  if (deleting.value) return
  deletingKind.value = 'plan-sku'
  deletingResource.value = { id: sku.id, name: sku.name }
}
async function onCatalogDeleted() {
  const kind = deletingKind.value
  deletingResource.value = null
  if (kind === 'plan') {
    await closeDetails()
    await refresh()
    notify('套餐已删除', '', 'success')
  } else {
    skuOffset.value = 0
    await refreshAll()
    notify('销售规格已删除', '', 'success')
  }
}

async function toggleActive(plan: PlanDetail) {
  const publishing = !plan.is_active
  const confirmed = await confirmAction({
    title: publishing ? '发布套餐？' : '将套餐转为草稿？',
    message: publishing
      ? `发布“${plan.name}”后，所有可售 SKU 将进入用户可购买目录。`
      : `转为草稿后，“${plan.name}”将立即从新购目录中移除，已有订单和订阅不受影响。`,
    confirmText: publishing ? '确认发布' : '转为草稿',
    tone: publishing ? 'primary' : 'danger',
  })
  if (!confirmed) return
  statusUpdating.value = true
  error.value = ''
  try {
    await updatePlan(plan.id, { is_active: publishing, expected_revision: plan.revision })
    message.value = publishing ? '套餐已发布。' : '套餐已转为草稿。'
    await refreshAll()
  } catch (cause: any) {
    error.value = cause?.response?.data?.message || '套餐状态更新失败。'
  } finally {
    statusUpdating.value = false
  }
}

watch(() => route.fullPath, async () => {
  const nextSearch = String(route.query.q || '')
  const nextActive = String(route.query.active || '')
  const rawLimit = Number(route.query.limit)
  const nextLimit = allowedPageSizes.includes(rawLimit) ? rawLimit : 50
  const nextOffset = (Math.max(1, Number(route.query.page) || 1) - 1) * nextLimit
  const listChanged = nextSearch !== search.value
    || nextActive !== activeFilter.value
    || nextLimit !== limit.value
    || nextOffset !== offset.value
  if (listChanged) {
    search.value = nextSearch
    activeFilter.value = nextActive
    limit.value = nextLimit
    offset.value = nextOffset
    await refresh()
  }
  const nextSKUSearch = String(route.query.sku_q || '')
  const nextSKUActive = String(route.query.sku_active || '')
  const rawSKULimit = Number(route.query.sku_limit)
  const nextSKULimit = allowedPageSizes.includes(rawSKULimit) ? rawSKULimit : 25
  const nextSKUOffset = (Math.max(1, Number(route.query.sku_page) || 1) - 1) * nextSKULimit
  const skuListChanged = nextSKUSearch !== skuSearch.value
    || nextSKUActive !== skuActiveFilter.value
    || nextSKULimit !== skuLimit.value
    || nextSKUOffset !== skuOffset.value
  if (skuListChanged) {
    skuSearch.value = nextSKUSearch
    skuActiveFilter.value = nextSKUActive
    skuLimit.value = nextSKULimit
    skuOffset.value = nextSKUOffset
  }
  const previousPlanID = expandedPlanID.value
  await syncDetailAndEditorsFromRoute()
  if (skuListChanged && expandedPlanID.value && previousPlanID === expandedPlanID.value) await loadSKUs()
})

onBeforeRouteUpdate(async (to, from) => {
  const planEditorChanging = String(to.query.editor || '') !== String(from.query.editor || '')
  const skuEditorChanging = String(to.query.sku || '') !== String(from.query.sku || '')
  if (planEditorChanging && planEditorOpen.value && planEditorState.dirty.value) {
    const confirmed = await confirmAction({
      title: '放弃未保存的套餐修改？',
      message: '离开套餐编辑器后，当前套餐信息和套餐策略草稿将丢失。',
      confirmText: '放弃修改',
      tone: 'danger',
    })
    if (!confirmed) return false
    planEditorState.markClean()
  }
  if (skuEditorChanging && skuOpen.value && skuState.dirty.value) {
    const confirmed = await confirmAction({
      title: '放弃未保存的 SKU 修改？',
      message: '离开销售规格编辑器后，当前 SKU 草稿将丢失。',
      confirmText: '放弃修改',
      tone: 'danger',
    })
    if (!confirmed) return false
    skuState.markClean()
  }
  return true
})

onMounted(async () => {
  await refresh()
  await syncDetailAndEditorsFromRoute()
  recoveryReady.value = true
})

onBeforeUnmount(() => {
  detailRequestSequence++
  detailController?.abort()
  skuDetailController?.abort()
  invalidateSKUs()
})
</script>

<style scoped>
.detail-loading {
  display: grid;
  min-height: 180px;
  place-items: center;
}

.detail-toolbar {
  display: flex;
  flex-wrap: wrap;
  gap: 8px;
  margin-bottom: 14px;
}

.editor-version-meta {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.detail-kv {
  display: grid;
  grid-template-columns: repeat(2, minmax(0, 1fr));
  margin: 0 0 14px;
  border-block: 1px solid var(--line);
}

.detail-kv > div {
  min-width: 0;
  padding: 11px 4px;
}

.detail-kv > div:nth-child(even) {
  padding-left: 14px;
  border-left: 1px solid var(--line);
}

.detail-kv > div:nth-child(n + 3) {
  border-top: 1px solid var(--line);
}

.detail-kv dt {
  color: var(--muted);
  font-size:12px;
}

.detail-kv dd {
  min-width: 0;
  margin: 4px 0 0;
  overflow-wrap: anywhere;
  font-size: 11px;
  font-weight:600;
}

.plan-description {
  margin: 0 0 16px;
  padding: 12px 0;
  color: var(--muted);
  border-bottom: 1px solid var(--line);
  font-size: 11px;
  line-height: 1.65;
  white-space: pre-wrap;
}

.detail-section-heading {
  display: flex;
  align-items: flex-end;
  justify-content: space-between;
  gap: 12px;
  margin: 0 0 10px;
}

.detail-section-heading h3,
.detail-section-heading p {
  margin: 0;
}

.detail-section-heading h3 {
  font-size: 13px;
}

.detail-section-heading p,
.detail-section-heading > span {
  color: var(--muted);
  font-size:12px;
}

.detail-section-heading p {
  margin-top: 3px;
}

.form-section {
  display: grid;
  gap: 16px;
  padding: 18px 0;
  border-block: 1px solid var(--line);
}

.form-section + .form-section {
  border-top: 0;
}

.form-section-title {
  display: flex;
  gap: 10px;
}

.form-section-title > span {
  width: 27px;
  height: 27px;
  display: grid;
  place-items: center;
  flex: 0 0 auto;
  border-radius: 50%;
  color: var(--text-inverse);
  background: var(--primary);
  font-size: 11px;
  font-weight:600;
}

.form-section-title h3 {
  margin: 1px 0 2px;
  font-size: 14px;
}

.form-section-title p {
  margin: 0;
  color: var(--muted);
  font-size: 11px;
}

@media (max-width: 520px) {
  .detail-kv {
    grid-template-columns: 1fr;
  }

  .detail-kv > div:nth-child(even) {
    padding-left: 4px;
    border-left: 0;
  }

  .detail-kv > div:nth-child(n + 2) {
    border-top: 1px solid var(--line);
  }

  .detail-toolbar > :deep(.ui-button) {
    flex: 1 1 auto;
  }
}
</style>
