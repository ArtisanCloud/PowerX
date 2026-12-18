// @vitest-environment node
import { afterEach, beforeEach, expect, it } from 'vitest'
import { linkSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { dirname, join, relative } from 'node:path'
import { prepareNitroExport } from '../../../scripts/prepare-nitro-export.mjs'

let root: string
let modules: string
beforeEach(() => {
  root = mkdtempSync(join(tmpdir(), 'nitro-export-'))
  modules = join(root, 'server/node_modules')
  mkdirSync(modules, { recursive: true })
})
afterEach(() => rmSync(root, { recursive: true, force: true }))

function fixture(version: string, name = 'entities') {
  const dir = join(modules, '.nitro', name + '@' + version)
  mkdirSync(dir, { recursive: true })
  writeFileSync(join(dir, 'package.json'), JSON.stringify({ name, version }))
  writeFileSync(join(dir, 'index.js'), version)
  return dir
}

function install(path: string, target: string) {
  const dest = join(modules, path)
  mkdirSync(dirname(dest), { recursive: true })
  symlinkSync(relative(dirname(dest), target), dest)
  return dest
}

it('为每个使用方保留自己的版本，重复执行不再改动', () => {
  const v4 = fixture('4.5.0')
  const v6 = fixture('6.0.1')
  const top = install('entities', v6)
  const vue = install('@vue/compiler-core/node_modules/entities', v4)
  const parser = install('parse5/node_modules/entities', v6)
  const scoped = install('@test/codec', fixture('1.0.0', '@test/codec'))
  expect(prepareNitroExport(root)).toBe(4)
  for (const [path, version] of [[top, '6.0.1'], [vue, '4.5.0'], [parser, '6.0.1'], [scoped, '1.0.0']]) {
    expect(lstatSync(path).isDirectory()).toBe(true)
    expect(readFileSync(join(path, 'index.js'), 'utf8')).toBe(version)
    expect(lstatSync(join(path, 'index.js')).nlink).toBe(1)
  }
  expect(prepareNitroExport(root)).toBe(0)
})

it.each(['outside', 'absolute', 'chained', 'mismatch', 'hardlink', 'dangling'])('拒绝 %s，保留原链接', kind => {
  const good = install('entities', fixture('4.5.0'))
  const dir = fixture('6.0.1')
  const file = join(modules, 'parse5/node_modules/entities')
  mkdirSync(dirname(file), { recursive: true })
  if (kind === 'outside') install('outside', root)
  if (kind === 'absolute') symlinkSync(dir, file)
  if (kind === 'chained') symlinkSync(good, join(dir, 'next'))
  if (kind === 'hardlink') linkSync(join(dir, 'index.js'), join(dir, 'copy.js'))
  if (kind === 'dangling') install('missing', join(modules, '.nitro/missing@1.0.0'))
  if (kind === 'mismatch') {
    install('parse5/node_modules/entities', dir)
    writeFileSync(join(dir, 'package.json'), JSON.stringify({ name: 'entities', version: '4.5.0' }))
  }
  expect(() => prepareNitroExport(root)).toThrow()
  expect(lstatSync(good).isSymbolicLink()).toBe(true)
})
