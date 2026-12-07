import { describe, expect, it } from 'vitest'
import type { MenuItem } from '~/composables/api/services/menuService'
import { projectAdminMenu } from '~/utils/admin-profile-menu'

const users: MenuItem = { id: 'users', title: 'Users', path: '/settings/users', visible: true, origin: 'system' }
const tracks: MenuItem = { id: 'plugin:craft:tracks', title: 'Tracks', path: '/tracks', visible: true, origin: 'plugin' }

describe('customer navigation', () => {
  const groups = [{ title: 'Team', items: [{ id: 'users', title: 'Members' }, tracks.id, 'market'] }]
  it('uses only returned targets and preserves the original plugin identity', () => {
    const tree = [{ ...users, children: [tracks] }]
    const result = projectAdminMenu(groups, tree)
    expect(result[0].children.map(item => [item.id, item.title, item.path, item.origin])).toEqual([
      ['users', 'Members', '/settings/users', 'system'], [tracks.id, 'Tracks', '/tracks', 'plugin'],
    ])
    expect(result[0].children[0].children).toEqual([])
    expect(tree[0].children).toEqual([tracks])
  })
  it('omits empty groups and hidden ancestors', () => {
    expect(projectAdminMenu(groups, [{ ...users, visible: false, children: [tracks] }])).toEqual([])
  })
})
