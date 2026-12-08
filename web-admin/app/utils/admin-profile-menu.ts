import type { MenuCategory, MenuItem } from '~/composables/api/services/menuService'
import type { AdminMenuGroup } from '~/composables/useAdminInterface'

export function projectAdminMenu(groups: AdminMenuGroup[], roots: MenuItem[]): MenuCategory[] {
  const byID = new Map<string, MenuItem>()
  function visit(items: MenuItem[]) {
    for (const item of items) {
      if (!item.visible) continue
      if (item.path) byID.set(item.id, item)
      if (item.children) visit(item.children)
    }
  }
  visit(roots)
  return groups.flatMap((group, index) => {
    const id = 'profile-group-' + index
    const children = group.items.flatMap((entry, order) => {
      const rule = typeof entry === 'string' ? { id: entry } : entry
      const item = byID.get(rule.id) ?? (rule.fallbackId ? byID.get(rule.fallbackId) : undefined)
      if (!item) return []
      return [{
        ...item, order, parentId: id, children: [],
        title: rule.title ?? item.title,
        titleI18n: rule.title ? undefined : item.titleI18n,
        icon: rule.icon ?? item.icon,
      }]
    })
    return children.length ? [{ id, title: group.title, order: index, origin: 'mixed', children }] : []
  })
}
