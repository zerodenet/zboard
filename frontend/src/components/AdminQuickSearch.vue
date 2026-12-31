<template>
  <button class="admin-search-trigger" type="button" aria-label="搜索管理页面" aria-keyshortcuts="Meta+K Control+K" @click="open = true">
    <UiIcon name="search" /><span>搜索菜单、路由或快捷命令...</span><kbd>⌘ K</kbd>
  </button>
  <ModalDialog :open="open" title="命令面板" description="输入页面名称、路由或快捷操作，按回车直接执行。" size="sm" @close="open = false">
    <div class="admin-quick-search">
      <div ref="searchField" class="admin-quick-search-field">
        <UiIcon name="search" />
        <UiInput
          v-model="query"
          type="search"
          aria-label="搜索管理页面"
          placeholder="搜索页面、路径（如 nodes / users）或快捷命令..."
          @keydown.down.prevent="moveActive(1)"
          @keydown.up.prevent="moveActive(-1)"
          @keydown.enter.prevent="executeActive()"
        />
      </div>
      <nav class="admin-quick-search-results" aria-label="搜索结果">
        <RouterLink
          v-for="(item, index) in matches"
          :key="item.to"
          :to="item.to"
          :class="{ active: index === activeIndex }"
          @mouseenter="activeIndex = index"
          @click="open = false"
          @keydown.down.prevent="moveActive(1)"
          @keydown.up.prevent="moveActive(-1)"
        >
          <span>{{ item.label }}</span>
          <small>{{ item.domain }}</small>
        </RouterLink>
        <div v-if="quickCommands.length" class="quick-commands-group">
          <div class="quick-commands-heading">快捷操作</div>
          <button
            v-for="(cmd, cmdIdx) in quickCommands"
            :key="cmd.id"
            type="button"
            class="quick-command-item"
            :class="{ active: matches.length + cmdIdx === activeIndex }"
            @mouseenter="activeIndex = matches.length + cmdIdx"
            @click="runQuickCommand(cmd)"
          >
            <span>{{ cmd.label }}</span>
            <small>{{ cmd.hint }}</small>
          </button>
        </div>
        <p v-if="!matches.length && !quickCommands.length">没有匹配的管理页面或快捷命令</p>
      </nav>
      <div class="quick-search-hints" aria-hidden="true">
        <span><kbd>↑</kbd><kbd>↓</kbd> 选择</span>
        <span><kbd>Enter</kbd> 直达</span>
        <span><kbd>Esc</kbd> 关闭</span>
      </div>
    </div>
  </ModalDialog>
</template>

<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { adminNavigation } from '../stores/navigation'
import { useAppearance } from '../theme/appearance'
import ModalDialog from './ModalDialog.vue'
import UiIcon from './UiIcon.vue'
import UiInput from './UiInput.vue'

const route = useRoute()
const router = useRouter()
const appearance = useAppearance()
const open = ref(false)
const query = ref('')
const activeIndex = ref(0)
const searchField = ref<HTMLElement | null>(null)
function focusSearch() { searchField.value?.querySelector('input')?.focus() }
const pages = computed(() => adminNavigation.value.flatMap(domain => domain.sections.flatMap(section =>
  [...section.pages, ...(section.workspace?.kind === 'hub' && section.workspace.entry_path ? [{ to: section.workspace.entry_path, label: section.label }] : [])].map(page => ({ ...page, domain: domain.label, section: section.label })),
)))
const matches = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  return (term ? pages.value.filter(page => `${page.label} ${page.domain} ${page.section} ${page.to}`.toLocaleLowerCase().includes(term)) : pages.value).slice(0, 10)
})

interface QuickCommand { id: string; label: string; hint: string; keywords: string; run: () => void }
const allQuickCommands = computed<QuickCommand[]>(() => [
  {
    id: 'toggle-theme',
    label: appearance.resolved.value === 'dark' ? '切换为极昼浅色主题' : '切换为曜石暗黑主题',
    hint: '外观主题',
    keywords: 'theme dark light 主题 暗黑 浅色 外观',
    run: () => appearance.setPreference(appearance.resolved.value === 'dark' ? 'light' : 'dark'),
  },
  {
    id: 'goto-account',
    label: '前往用户中心（个人服务视角）',
    hint: '/account',
    keywords: 'account user portal 个人中心 用户中心',
    run: () => { void router.push('/account') },
  },
  {
    id: 'goto-home',
    label: '查看公开站点首页',
    hint: '/',
    keywords: 'home public site 首页 公开站点',
    run: () => { void router.push('/') },
  },
])

const quickCommands = computed(() => {
  const term = query.value.trim().toLocaleLowerCase()
  if (!term) return allQuickCommands.value
  return allQuickCommands.value.filter(cmd => `${cmd.label} ${cmd.hint} ${cmd.keywords}`.toLocaleLowerCase().includes(term))
})

const totalSelectable = computed(() => matches.value.length + quickCommands.value.length)

function moveActive(delta: number) {
  const total = totalSelectable.value
  if (!total) return
  activeIndex.value = (activeIndex.value + delta + total) % total
}

function runQuickCommand(cmd: QuickCommand) {
  open.value = false
  cmd.run()
}

function executeActive() {
  if (!totalSelectable.value) return
  const idx = Math.min(activeIndex.value, totalSelectable.value - 1)
  if (idx < matches.value.length) {
    const target = matches.value[idx]
    if (target) {
      open.value = false
      void router.push(target.to)
    }
    return
  }
  const cmd = quickCommands.value[idx - matches.value.length]
  if (cmd) runQuickCommand(cmd)
}

function handleShortcut(event: KeyboardEvent) {
  if (event.key.toLowerCase() !== 'k' || !(event.metaKey || event.ctrlKey)) return
  event.preventDefault()
  open.value = !open.value
}
watch(query, () => { activeIndex.value = 0 })
watch(open, async value => {
  if (!value) { query.value = ''; activeIndex.value = 0; return }
  activeIndex.value = 0
  await nextTick()
  focusSearch()
})
watch(() => route.fullPath, () => { open.value = false })
onMounted(() => document.addEventListener('keydown', handleShortcut))
onBeforeUnmount(() => document.removeEventListener('keydown', handleShortcut))
</script>

<style scoped>
.admin-search-trigger { min-width: 250px; height: 32px; display: inline-flex; align-items: center; gap: 8px; padding: 0 8px 0 11px; border: 1px solid var(--border); border-radius: 8px; color: var(--muted-foreground); background: var(--surface-subtle); font-size: 12px; text-align: left; cursor: pointer; transition: border-color .14s ease, background-color .14s ease, color .14s ease; }
.admin-search-trigger:hover { border-color: var(--input-hover); background: var(--card); color: var(--foreground); }
.admin-search-trigger:focus-visible { outline: 2px solid var(--ring); outline-offset: 2px; }
.admin-search-trigger > span { flex: 1; }
.admin-search-trigger .ui-icon { font-size: 14px; }
.admin-search-trigger kbd { padding: 1px 5px; border: 1px solid var(--border); border-radius: 5px; background: var(--card); color: var(--muted-foreground); font-family: var(--font-mono); font-size: 11px; line-height: 1.4; }
.admin-quick-search { display: grid; gap: 10px; }
.admin-quick-search-field { height: 40px; display: flex; align-items: center; gap: 9px; padding: 0 12px; border: 1px solid var(--input); border-radius: 8px; background: var(--surface-subtle); }
.admin-quick-search-field:focus-within { border-color: var(--ring); background: var(--card); box-shadow: 0 0 0 3px var(--focus-ring); }
.admin-quick-search-field :deep(.ui-input) { width: 100%; min-height: 0; padding: 0; border: 0; outline: 0; box-shadow: none; background: transparent; color: var(--foreground); font-size: 13px; }
.admin-quick-search-results { max-height: min(360px, 50vh); display: grid; gap: 2px; overflow-y: auto; }
.admin-quick-search-results a, .quick-command-item { width: 100%; min-height: 36px; display: flex; align-items: center; justify-content: space-between; gap: 16px; padding: 7px 10px; border: 0; border-radius: 7px; color: var(--foreground); background: transparent; font: inherit; font-size: 13px; font-weight: 500; text-align: left; text-decoration: none; cursor: pointer; transition: background-color .12s ease, color .12s ease; }
.admin-quick-search-results a:hover, .admin-quick-search-results a:focus-visible, .admin-quick-search-results a.active,
.quick-command-item:hover, .quick-command-item:focus-visible, .quick-command-item.active { outline: 0; background: var(--primary-soft); color: var(--primary-strong); }
.admin-quick-search-results small, .quick-command-item small { color: var(--muted-foreground); font-size: 11px; font-weight: 400; }
.admin-quick-search-results p { margin: 0; padding: 12px; color: var(--muted-foreground); font-size: 12px; }
.quick-commands-group { margin-top: 6px; padding-top: 8px; border-top: 1px solid var(--border); display: grid; gap: 2px; }
.quick-commands-heading { padding: 2px 10px 4px; color: var(--muted-foreground); font-size: 11px; font-weight: 600; }
.quick-search-hints { display: flex; align-items: center; gap: 14px; padding-top: 8px; border-top: 1px solid var(--border); color: var(--muted-foreground); font-size: 11px; }
.quick-search-hints kbd { padding: 1px 4px; margin-right: 3px; border: 1px solid var(--border); border-radius: 4px; background: var(--surface-subtle); font-family: var(--font-mono); font-size: 11px; }
@media (max-width: 820px) { .admin-search-trigger { min-width: 32px; width: 32px; padding: 0; justify-content: center; } .admin-search-trigger > span, .admin-search-trigger kbd { display: none; } }
</style>
