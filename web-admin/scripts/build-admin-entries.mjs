import { spawnSync } from 'node:child_process'
import { resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { readAdminOverlay } from './admin-overlay.mjs'

const cwd = fileURLToPath(new URL('../', import.meta.url))
const overlay = readAdminOverlay(process.env.POWERX_ADMIN_OVERLAY_DIR)
if (!overlay) throw new Error('A customer admin profile is required for a paired build')
for (const entry of ['ops', 'customer']) {
  const env = {
    ...process.env,
    POWERX_ADMIN_BUILD: entry,
    POWERX_NUXT_BUILD_DIR: resolve(cwd, '.nuxt-' + entry),
    POWERX_NITRO_OUTPUT_DIR: resolve(cwd, '.output-' + entry),
    NUXT_PUBLIC_ADMIN_ENTRY: entry,
  }
  const result = spawnSync(process.execPath, [resolve(cwd, 'node_modules/nuxt/bin/nuxt.mjs'), 'build'], { cwd, env, stdio: 'inherit' })
  if (result.error) throw result.error
  if (result.status !== 0) process.exit(result.status ?? 1)
}
console.log('Admin entries ready. Configure the shared backend with:')
console.log('POWERX_ADMIN_PROFILE_ID=' + overlay.profile.id)
console.log('POWERX_ADMIN_MANIFEST_SHA256=' + overlay.profile.manifestDigest)
