<template>
  <div class="admin-navigation" :class="{ 'admin-navigation-collapsed': collapsed }">
    <nav class="domain-list" aria-label="管理端业务分区">
      <section v-for="domain in sidebarNavigation" :key="domain.id" class="domain-group" :class="{ selected: domain.id === currentDomain?.id, expanded: !collapsed && isExpanded(domain.id) }">
        <RouterLink v-if="domain.to" :to="domain.to" class="domain-link" :title="collapsed ? domain.label : undefined" :aria-label="domain.label" :aria-current="domain.id === currentDomain?.id ? 'page' : undefined" @click="$emit('selectPage')"><UiIcon :name="domain.icon" /><span v-if="!collapsed">{{ domain.label }}</span></RouterLink>
        <button v-else type="button" class="domain-link"
          :title="collapsed ? domain.label : undefined"
          :aria-label="domain.label" :aria-expanded="!collapsed && isExpanded(domain.id)"
          :aria-controls="!collapsed && isExpanded(domain.id) ? `domain-pages-${domain.id}` : undefined"
          @click="handleDomainClick(domain.id)">
          <UiIcon :name="domain.icon" /><span v-if="!collapsed">{{ domain.label }}</span><UiIcon v-if="!collapsed" name="chevron" class="domain-chevron" />
        </button>
        <Transition name="domain-reveal">
        <div v-if="!collapsed && !domain.to && isExpanded(domain.id)" :id="`domain-pages-${domain.id}`" class="domain-panel">
          <nav class="domain-pages" :aria-label="`${domain.label}页面`">
            <section v-for="section in domain.sections" :key="section.id" class="page-section">
              <RouterLink v-if="section.workspace?.entry_path" :to="section.workspace.entry_path" class="page-link" :class="{ selected: current?.section.id === section.id }" :aria-current="currentPage?.to === section.workspace.entry_path ? 'page' : undefined" @click="$emit('selectPage')"><UiIcon :name="section.icon" />{{ section.label }}</RouterLink>
              <template v-else><RouterLink v-for="page in section.pages.filter(page => !page.footer)" :key="page.to" :to="page.to"
                class="page-link" :class="{ selected: currentPage?.to === page.to }"
                :aria-current="currentPage?.to === page.to ? 'page' : undefined"
                @click="$emit('selectPage')"><UiIcon :name="section.icon" />{{ page.label }}</RouterLink></template>
            </section>
          </nav>
        </div>
        </Transition>
      </section>
    </nav>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useRoute } from 'vue-router'
import UiIcon from './UiIcon.vue'
import { resolveAdminNavigation } from '../utils/adminNavigation'
import { adminNavigation } from '../stores/navigation'

const props = withDefaults(defineProps<{ collapsed?: boolean }>(), { collapsed: false })
const emit = defineEmits<{ selectPage: []; expandSidebar: [] }>()
const route = useRoute()
const sidebarNavigation = computed(() => adminNavigation.value.map(domain => ({ ...domain, sections: domain.sections.filter(section => section.pages.some(page => !page.footer)) })).filter(domain => domain.sections.length))
const current = computed(() => resolveAdminNavigation(route.path, adminNavigation.value))
const currentDomain = computed(() => current.value?.domain)
const currentPage = computed(() => current.value?.page)
const expandedDomainIds = ref<string[]>(currentDomain.value?.id ? [currentDomain.value.id] : [])

function isExpanded(id: string) {
  return expandedDomainIds.value.includes(id)
}

function handleDomainClick(id: string) {
  if (props.collapsed) {
    if (!isExpanded(id)) expandedDomainIds.value = [...expandedDomainIds.value, id]
    emit('expandSidebar')
    return
  }
  expandedDomainIds.value = isExpanded(id)
    ? expandedDomainIds.value.filter(item => item !== id)
    : [...expandedDomainIds.value, id]
}

watch(() => currentDomain.value?.id, id => {
  if (id && !expandedDomainIds.value.includes(id)) {
    expandedDomainIds.value = [...expandedDomainIds.value, id]
  }
})
</script>

<style scoped>
.admin-navigation { min-height: 0; flex: 1; overflow-y: auto; overscroll-behavior: contain; padding: 10px 8px 14px; }
.admin-navigation-collapsed { padding: 10px 6px 14px; }
.domain-list { display: grid; gap: 2px; }
.domain-group { min-width: 0; }
.domain-link { width: 100%; min-height: 32px; display: flex; align-items: center; gap: 9px; padding: 0 9px; border: 0; border-radius: 6px; background: transparent; color: var(--text-secondary); cursor: pointer; font: inherit; font-size: 13px; font-weight: 500; text-align: left; text-decoration: none; }
.admin-navigation-collapsed .domain-link { justify-content: center; padding: 0; }
.domain-link > .ui-icon:first-child { width: 16px; flex: none; color: var(--sidebar-icon); font-size: 15px; text-align: center; }
.domain-link .domain-chevron { width: 12px; margin-left: auto; color: var(--muted-foreground); transform: rotate(90deg); }
.domain-group.expanded .domain-chevron { transform: rotate(-90deg); }
.domain-link:hover, .page-link:hover { background: var(--sidebar-hover); color: var(--foreground); }
.domain-group.selected > .domain-link { color: var(--foreground); font-weight: 600; }
.domain-group.selected > a.domain-link,
.admin-navigation-collapsed .domain-group.selected > .domain-link { background: var(--sidebar-active); }
.domain-group.expanded > .domain-link { background: transparent; color: var(--foreground); }
.domain-group.selected > .domain-link > .ui-icon:first-child { color: var(--foreground); }
.domain-panel { min-width: 0; margin: 2px 0 8px 16px; padding-left: 8px; border-left: 1px solid var(--border); }
.domain-pages { min-width: 0; display: grid; gap: 1px; }
.page-section + .page-section { margin-top: 1px; }
.page-link { min-height: 30px; display: flex; align-items: center; gap: 8px; padding: 4px 9px; border: 0; border-radius: 5px; color: var(--text-secondary); font-size: 12px; font-weight: 400; line-height: 1.4; text-decoration: none; }
.page-link .ui-icon { width: 14px; height: 14px; color: var(--muted-foreground); }
.page-link.selected { color: var(--foreground); background: var(--sidebar-active); font-weight: 600; }
.page-link.selected .ui-icon { color: var(--foreground); }
.domain-link:focus-visible, .page-link:focus-visible { outline: 2px solid var(--ring); outline-offset: -2px; }
</style>
