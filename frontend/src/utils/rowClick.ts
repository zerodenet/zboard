export function shouldOpenRowDetail(event: MouseEvent): boolean {
  if (event.defaultPrevented || event.button !== 0 || event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) {
    return false
  }
  const selection = typeof window !== 'undefined' ? window.getSelection?.()?.toString() : ''
  if (selection && selection.trim().length > 0) return false
  const target = event.target instanceof Element ? event.target : null
  if (!target) return true
  return !target.closest('a, button, input, select, textarea, label, [role="button"], [role="switch"], [role="checkbox"], [role="menuitem"], [data-row-ignore]')
}
