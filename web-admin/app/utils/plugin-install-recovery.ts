export interface InstallPackageIdentity { id: string; version: string }
export interface InstallInspection {
  plugin_id: string;
  installation: { version?: string; revision?: string; state?: string; ready: boolean; tenant_ready?: boolean; runtime_ready?: boolean; reason?: string };
}
export interface InstallRecovery {
  target?: InstallPackageIdentity;
  force: boolean;
  enable: boolean;
  baselineRevision?: string;
  receiptRevision?: string;
  inspection?: InstallInspection;
  outcome: 'unknown' | 'pending' | 'ready' | 'not_installed' | 'changed';
}

export function installPackageIdentity(id: unknown, version: unknown): InstallPackageIdentity | undefined {
  if (typeof id !== 'string' || typeof version !== 'string' || !/^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$/.test(id) || !/^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$/.test(version)) return;
  return { id, version };
}

const maxManifestBytes = 1024 * 1024;
const localPath = (file: File) => file.webkitRelativePath || file.name;
const hasManifest = (file: File) => /(^|\/)plugin\.yaml$/.test(localPath(file));

export function localInstallArchive(files: File[]) {
  // A directory with its own manifest can contain unrelated archives.
  if (files.some(hasManifest)) return;
  const archives = files.filter(file => /\.(tar\.gz|tgz)$/i.test(file.name));
  return archives.length === 1 ? archives[0] : undefined;
}

// Inspect only the manifest before creating a task. Core validates the entire original upload.
async function readArchiveIdentity(file: File, signal?: AbortSignal): Promise<InstallPackageIdentity | undefined> {
  if (file.size > 1024 ** 3 || typeof DecompressionStream === 'undefined') return;
  const { createTarDecoder } = await import('modern-tar');
  let bytes = 0;
  let count = 0;
  let manifest: string | undefined;
  let depth = Infinity;
  let ambiguous = false;
  const limit = new TransformStream<Uint8Array, Uint8Array>({
    transform(chunk, controller) {
      bytes += chunk.length;
      // Core accepts up to 1 GiB of files and 10,000 entries, plus tar headers and padding.
      if (bytes > 1024 ** 3 + 16 * 1024 ** 2) throw new Error('Archive exceeds upload limit');
      controller.enqueue(chunk);
    },
  });
  const reader = file.stream()
    .pipeThrough(new DecompressionStream('gzip'), { signal })
    .pipeThrough(limit)
    .pipeThrough(createTarDecoder({ strict: true }))
    .getReader();
  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) break;
      const { header, body } = value;
      const name = header.name.replace(/^(\.\/)+/, '');
      if (++count > 10000 || name.startsWith('/') || name.includes('\\') || name.split('/').includes('..')) return;
      if (header.type !== 'file' && header.type !== 'directory') return;
      const parts = name.split('/');
      if (header.type !== 'file' || parts.length > 2 || parts.at(-1) !== 'plugin.yaml' || parts.length > depth) {
        await body.cancel();
        continue;
      }
      if (header.size > maxManifestBytes) return;
      ambiguous = parts.length === depth;
      depth = parts.length;
      manifest = await new Response(body).text();
    }
    if (manifest && !ambiguous) return manifestIdentity(manifest);
  } catch (error) {
    if (signal?.aborted) throw error;
    return;
  } finally {
    await reader.cancel().catch(() => {});
  }
}

export async function readLocalInstallIdentity(files: File[], signal?: AbortSignal): Promise<InstallPackageIdentity | undefined> {
  const archive = localInstallArchive(files);
  if (archive) return readArchiveIdentity(archive, signal);
  const manifests = files.filter(hasManifest);
  const depth = (file: File) => localPath(file).split('/').length;
  manifests.sort((a, b) => depth(a) - depth(b));
  const file = manifests[0];
  if (!file || file.size > maxManifestBytes || (manifests[1] && depth(manifests[1]) === depth(file))) return;
  return manifestIdentity(await file.text());
}

function manifestIdentity(text: string) {
  const field = (key: string) => {
    const match = text.match(new RegExp(`^${key}:[ \\t]*(?:"([^"\\r\\n]+)"|'([^'\\r\\n]+)'|([^ \\t#\\r\\n]+))[ \\t]*(?:#.*)?\\r?$`, 'm'));
    return match?.[1] || match?.[2] || match?.[3];
  };
  return installPackageIdentity(field('id'), field('version'));
}

// 写入结果未知时只接受目标版本及本次提交的修订号，不能把同版本旧安装当成成功。
export function reconcileInstall(state: InstallRecovery, inspection: InstallInspection): InstallRecovery {
  const next = { ...state, inspection, outcome: 'unknown' as InstallRecovery['outcome'] };
  if (!state.target || inspection.plugin_id !== state.target.id) return next;
  const current = inspection.installation;
  if (current.reason === 'PLUGIN_NOT_INSTALLED' && !current.version) return { ...next, outcome: 'not_installed' };
  if (!current.version || !current.revision) return next;
  if (current.version !== state.target.version || (state.receiptRevision && current.revision !== state.receiptRevision)) return { ...next, outcome: 'changed' };
  if (!state.receiptRevision && state.force && state.baselineRevision === current.revision) return next;
  const ready = !state.enable || (current.ready === true && current.tenant_ready === true && current.runtime_ready === true);
  return { ...next, outcome: ready ? 'ready' : 'pending' };
}

export function canResumeInstall(state: InstallRecovery): boolean {
  return state.enable && state.outcome === 'pending' && !!state.target && !!state.inspection?.installation.revision;
}

function errorFields(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' ? value as Record<string, unknown> : {};
}

export function installErrorMessage(error: unknown): string {
  const { message } = errorFields(error);
  return typeof message === 'string' ? message : '';
}

export function installErrorStatus(error: unknown): number {
  const fields = errorFields(error);
  const status = fields.status || fields.statusCode || errorFields(fields.response).status;
  return typeof status === 'string' || typeof status === 'number' ? Number(status) : 0;
}

export function uncertainInstallError(error: unknown): boolean {
  const fields = errorFields(error);
  const cause = errorFields(fields.cause);
  return (installErrorStatus(error) || installErrorStatus(cause)) >= 500 || fields.name === 'AbortError' ||
    cause.name === 'AbortError' || cause.name === 'TimeoutError' ||
    /timeout|aborted|请求超时|网络错误|network error/i.test(installErrorMessage(error));
}
