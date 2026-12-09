import { createHash } from 'node:crypto'
import { existsSync, readFileSync, readdirSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

const webRoot = fileURLToPath(new URL('../', import.meta.url))

export function readAdminOverlay(directory) {
  if (process.env.POWERX_ADMIN_BUILD === 'ops') return null
  if (!directory) {
    const workspace = resolve(webRoot, '../..')
    const candidates = readdirSync(workspace, { withFileTypes: true })
      .filter(entry => entry.isDirectory() && entry.name.endsWith('-powerx-admin'))
      .map(entry => join(workspace, entry.name))
      .filter(path => existsSync(join(path, 'powerx-admin.json')))
    if (candidates.length > 1) throw new Error('Multiple admin profiles found. Set POWERX_ADMIN_OVERLAY_DIR.')
    directory = candidates[0]
  }
  if (!directory) return null
  const root = resolve(webRoot, '..', directory)
  const manifestBytes = readFileSync(join(root, 'powerx-admin.json'))
  const manifest = JSON.parse(manifestBytes.toString('utf8'))
  const manifestDigest = createHash('sha256').update(manifestBytes).digest('hex')
  const { schemaVersion, id, name, menu } = manifest
  if (schemaVersion !== 1 || !/^[a-z][a-z0-9-]{0,63}$/.test(id) || id === 'standard'
      || typeof name !== 'string' || !name.trim() || menu?.mode !== 'explicit' || !Array.isArray(menu.groups)) {
    throw new Error('Invalid powerx-admin.json: expected v1, profile id, name and explicit menu groups')
  }
  const menuIds = new Set()
  const groups = menu.groups.map((group, index) => {
    if (typeof group.title !== 'string' || !group.title.trim() || !Array.isArray(group.items)) {
      throw new Error('Invalid menu group at index ' + index)
    }
    for (const item of group.items) {
      const key = typeof item === 'string' ? item : item?.id
      if (typeof key !== 'string' || !key.trim() || menuIds.has(key)) throw new Error('Invalid or duplicate menu ID: ' + key)
      if (typeof item === 'object' && Object.keys(item).some(field => !['id', 'title', 'icon', 'fallbackId'].includes(field) || typeof item[field] !== 'string')) {
        throw new Error('Unsupported menu presentation field on ' + key)
      }
      menuIds.add(key)
    }
    return { title: group.title, items: group.items }
  })
  const files = new Map()
  function collect(relative) {
    const absolute = join(root, relative)
    if (!existsSync(absolute)) return
    for (const entry of readdirSync(absolute, { withFileTypes: true })) {
      const path = join(relative, entry.name)
      if (entry.isDirectory()) collect(path)
      else if (entry.isFile() && path.endsWith('.vue')) {
        const original = join(webRoot, path)
        if (!existsSync(original)) throw new Error('Missing standard UI file: ' + path)
        files.set(original, join(root, path))
      }
    }
  }
  collect('app/layouts')
  collect('app/pages')
  collect('app/components')
  return { root, files, profile: { id, name, groups, manifestDigest } }
}

// Transform the compiled component so both alias imports and generated Nuxt
// imports select the same view. Leave route macros and SFC subrequests alone.
export function adminOverlayPlugin(overlay) {
  return {
    name: 'powerx-admin-overlay',
    enforce: 'post',
    transform(code, id) {
      const custom = overlay.files.get(id)
      if (!custom) return
      const statements = this.parse(code).body
      const direct = statements.find(node => node.type === 'ExportDefaultDeclaration')
      let original
      if (direct) {
        original = '__pxStandardView'
        code = code.slice(0, direct.start) + 'const ' + original + ' = ' + code.slice(direct.declaration.start)
      } else {
        const named = statements.find(node => node.type === 'ExportNamedDeclaration'
          && node.specifiers?.some(specifier => specifier.exported.name === 'default'))
        const spec = named?.specifiers.find(specifier => specifier.exported.name === 'default')
        if (!spec) this.error('Unable to identify standard Vue component in ' + id)
        original = spec.local.name
        const others = named.specifiers.filter(item => item !== spec)
        const exports = others.length ? 'export { ' + others.map(item => code.slice(item.start, item.end)).join(', ') + ' };' : ''
        code = code.slice(0, named.start) + exports + code.slice(named.end)
      }
      return {
        code: code + [
          "",
          "import { wrapAdminView as __pxWrap } from '~/utils/wrap-admin-view'",
          "export default __pxWrap(" + original + ", () => import(" + JSON.stringify(custom) + "))",
        ].join('\n'),
        map: null,
      }
    },
  }
}
