import { readFileSync, readdirSync } from 'node:fs'
import { join } from 'node:path'
import { parse } from 'vue/compiler-sfc'
import { describe, expect, it } from 'vitest'

const root = join(import.meta.dirname, '..')
// Derive coverage from real admin routes, so a newly added page is checked too.
const adminRoutes = readFileSync(join(root, 'router/index.ts'), 'utf8').split("path: '/admin',")[1]
const adminPages = [...new Set(Array.from(adminRoutes.matchAll(/import\('\.\.\/views\/([^']+\.vue)'\)/g), match => match[1]))]

const accountPages = [...new Set(Array.from(readFileSync(join(root, 'router/index.ts'), 'utf8').matchAll(/import\('\.\.\/views\/(account\/[^']+\.vue)'\)/g), match => match[1]))]
const pages = [...new Set([...adminPages, ...accountPages])]

describe('admin and account UI standard v2', () => {
  it('keeps every routed console template valid and uses shared form controls', () => {
    const violations: string[] = []
    for (const page of pages) {
      const { descriptor, errors } = parse(readFileSync(join(root, 'views', page), 'utf8'))
      if (errors.length) violations.push(`${page}: invalid Vue template`)
      const template = descriptor.template?.content || ''
      if ((page.startsWith('account/') ? /<(?:input|select|textarea)\b/ : /<(?:button|input|select|textarea)\b/).test(template)) violations.push(`${page}: use a shared control`)
      if (/<(?:RouterLink|a)\b[^>]*\bclass="button(?:\s|")/.test(template)) violations.push(`${page}: use UiButton as-child for navigation actions`)
      if (/window\.(?:confirm|alert)\s*\(/.test(descriptor.scriptSetup?.content || '')) violations.push(`${page}: use shared feedback`)
    }
    expect(violations).toEqual([])
  })

  it('keeps text readable and primitive appearance out of page styles', () => {
    const violations: string[] = []
    const visualProperty = /(?:^|;)\s*(?:height|min-height|padding(?:-[a-z]+)?|font(?:-[a-z]+)?|color|background(?:-[a-z]+)?|border(?:-[a-z]+)?|box-shadow)\s*:/
    for (const page of pages) {
      const { descriptor } = parse(readFileSync(join(root, 'views', page), 'utf8'))
      for (const style of descriptor.styles) {
        if (/font-size:\s*(?:[6-9]|10)px\b/.test(style.content)) violations.push(`${page}: text below 11px`)
        if (/font-weight:\s*(?:6[1-9]\d|[7-9]\d\d)\b/.test(style.content)) violations.push(`${page}: use 400, 500 or 600`)
        for (const rule of style.content.matchAll(/([^{}]+)\{([^{}]*)\}/g)) {
          if (/\.ui-(?:button|input|select|textarea)\b/.test(rule[1]) && visualProperty.test(rule[2])) violations.push(`${page}: primitive appearance in ${rule[1].trim()}`)
        }
      }
    }
    expect(violations).toEqual([])
  })
})

function vueFiles(directory: string): string[] {
  return readdirSync(directory, { withFileTypes: true }).flatMap(entry => entry.isDirectory()
    ? vueFiles(join(directory, entry.name)) : entry.name.endsWith('.vue') ? [join(directory, entry.name)] : [])
}
it('keeps status cells free of action controls across admin, account and shared tables', () => {
  const violations: string[] = []
  for (const file of [...vueFiles(join(root, 'views')), ...vueFiles(join(root, 'components'))]) {
    const { descriptor } = parse(readFileSync(file, 'utf8'))
    for (const cell of (descriptor.template?.content || '').matchAll(/<td\b[^>]*>([\s\S]*?)<\/td>/g)) {
      if (/<StatusBadge\b/.test(cell[1]) && /<(?:UiButton|RowActions|RowActionMenu)\b/.test(cell[1])) violations.push(file.replace(root, ''))
    }
  }
  expect(violations).toEqual([])
})

it('avoids native titles that only repeat fully rendered text', () => {
  const violations: string[] = []
  for (const file of [...vueFiles(join(root, 'views')), ...vueFiles(join(root, 'components')), ...vueFiles(join(root, 'layouts'))]) {
    const { descriptor } = parse(readFileSync(file, 'utf8'))
    for (const element of (descriptor.template?.content || '').matchAll(/<(?:span|small|strong|p|a|RouterLink)\b([^>]*)>\s*{{\s*([^}]+?)\s*}}/g)) {
      const title = element[1].match(/:title="([^"]+)"/)
      if (title?.[1].trim() === element[2].trim()) violations.push(file.replace(root, ''))
    }
  }
  expect(violations).toEqual([])
})

it('keeps the shared console typography within the same weight scale', () => {
  const violations: string[] = []
  for (const file of vueFiles(join(root, 'components')).filter(file => !file.includes('/components/ui/'))) {
    const { descriptor } = parse(readFileSync(file, 'utf8'))
    if (descriptor.styles.some(style => /font-weight:\s*(?:6[1-9]\d|[7-9]\d\d)\b/.test(style.content))) violations.push(file.replace(root, ''))
  }
  for (const file of ['styles.css', 'styles/account.css', 'styles/commerce.css', 'styles/commerce-catalog.css', 'styles/commerce-storefront.css']) {
    if (/font-weight:\s*(?:6[1-9]\d|[7-9]\d\d)\b/.test(readFileSync(join(root, file), 'utf8'))) violations.push(file)
  }
  expect(violations).toEqual([])
})

type TemplateNode = NonNullable<import('vue/compiler-sfc').SFCTemplateBlock['ast']>['children'][number]
type TemplateElement = Extract<TemplateNode, { tag: string }>

function attribute(node: TemplateElement, name: string) {
  for (const prop of node.props) {
    if ('arg' in prop) {
      if (prop.name !== 'bind' || !prop.arg || !('content' in prop.arg) || !prop.arg.isStatic || prop.arg.content !== name) continue
      // Only reject known empty bindings. Component tests cover computed names.
      const expression = prop.exp?.loc.source.trim() ?? name
      return /^(?:false|null|undefined|'\s*'|"\s*")$/.test(expression) ? undefined : expression
    } else if (prop.name === name) {
      return prop.value?.content.trim() ?? ''
    }
  }
}

function hasName(node: TemplateElement) {
  return Boolean(attribute(node, 'aria-label') || attribute(node, 'aria-labelledby'))
}

function unnamedIconButtons(source: string): number[] {
  const { descriptor, errors } = parse(source)
  if (errors.length) throw errors[0]
  const lines: number[] = []
  function visit(node: TemplateNode) {
    if (!('tag' in node)) return
    if (node.tag === 'UiButton' || node.tag === 'ui-button') {
      const icon = attribute(node, 'icon')
      // With as-child the link itself can supply the accessible name.
      const namedLink = attribute(node, 'as-child') !== undefined && node.children.some(child =>
        'tag' in child && ['a', 'RouterLink', 'router-link'].includes(child.tag) && hasName(child))
      if (icon !== undefined && !hasName(node) && !namedLink) lines.push(node.loc.start.line)
    }
    node.children.forEach(visit)
  }
  descriptor.template?.ast?.children.forEach(visit)
  return lines
}

it('requires explicit accessible names on icon buttons across the console', () => {
  const violations = vueFiles(root).flatMap(file =>
    unnamedIconButtons(readFileSync(file, 'utf8')).map(line =>
      `${file.slice(root.length + 1)}:${line} UiButton icon needs aria-label or aria-labelledby. A title alone is insufficient.`))
  expect(violations).toEqual([])
})

it('checks nested icon controls and accepts labelled links rendered as the button', () => {
  expect(unnamedIconButtons(`<template>
    <div><UiButton icon title="刷新" /></div>
    <ui-button :icon="compact" aria-label=" " />
    <UiButton icon :aria-label="''" />
    <UiButton icon :as-child="false"><a aria-label="打开" /></UiButton>
    <UiButton :icon="false">保存</UiButton>
    <UiButton icon :aria-label="label" />
    <UiButton icon as-child><RouterLink aria-labelledby="label" to="/" /></UiButton>
    <UiButton>保存</UiButton>
  </template>`)).toEqual([2, 3, 4, 5])
})
