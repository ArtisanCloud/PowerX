import { cpSync, lstatSync, readFileSync, readdirSync, readlinkSync, realpathSync, unlinkSync } from 'node:fs';
import { basename, dirname, join, relative, resolve, sep } from 'node:path';
import { pathToFileURL } from 'node:url';

// Nitro links different dependency versions into their respective consumers.
// The export manifest must cover every runtime file without following links.
export function prepareNitroExport(output) {
  const modules = resolve(output, 'server/node_modules');
  const store = join(modules, '.nitro');
  if (realpathSync(modules) !== modules) throw new Error('Unexpected Nitro output path');
  const links = [];
  function scan(dir) {
    for (const name of readdirSync(dir)) {
      const file = join(dir, name);
      const stat = lstatSync(file);
      if (stat.isDirectory()) scan(file);
      else if (stat.isSymbolicLink()) {
        if (file === store || file.startsWith(store + sep)) throw new Error('Link inside Nitro store');
        links.push(file);
      } else if (!stat.isFile() || stat.nlink !== 1) {
        throw new Error('Unexpected Nitro dependency file');
      }
    }
  }
  scan(modules);

  // Validate all destinations before replacing even one link. No aliases,
  // absolute paths, chained links, or packages outside this output tree.
  const copies = links.map(file => {
    const parent = dirname(file);
    const dir = basename(parent).startsWith('@') ? dirname(parent) : parent;
    const name = relative(dir, file).split(sep).join('/');
    const link = readlinkSync(file);
    const target = resolve(parent, link);
    if (basename(dir) !== 'node_modules' || relative(parent, target) !== link ||
        !target.startsWith(store + sep + name + '@') || realpathSync(target) !== target ||
        !lstatSync(target).isDirectory()) {
      throw new Error('Unexpected Nitro package link');
    }
    const pkg = JSON.parse(readFileSync(join(target, 'package.json'), 'utf8'));
    if (pkg.name !== name || typeof pkg.version !== 'string' || !pkg.version ||
        pkg.version.includes('/') || pkg.version.includes('\\') || target !== join(store, name + '@' + pkg.version)) {
      throw new Error('Nitro package identity mismatch');
    }
    return { file, target };
  });
  for (const { file, target } of copies) {
    unlinkSync(file);
    cpSync(target, file, { recursive: true, force: false, errorOnExist: true });
  }
  return copies.length;
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href &&
    process.env.XDOCKER_BUILD_OUT && !process.env.POWERX_NITRO_OUTPUT_DIR) {
  console.log('Nitro package links materialized', prepareNitroExport('.output'));
}
