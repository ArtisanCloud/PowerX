<script lang="ts">
interface DirectoryResult {
  directory: string
  id: string
  name: string
  digest: string
  available: boolean
  groups: string[]
  menu_count: number
  image?: string
}

export interface AdminDirectoryDraft {
  directory: string
  id: string
  digest: string
  result: DirectoryResult | null
}
</script>

<script setup lang="ts">
const draft = defineModel<AdminDirectoryDraft>({ required: true })
const { profile } = useAdminInterface()
const { t } = useI18n()
const error = ref('')
const busy = ref(false)
const dialog = ref<HTMLDialogElement>()
const result = computed(() => draft.value.result)
const compatible = computed(() => result.value?.available && profile?.id === result.value.id && profile.manifestDigest === result.value.digest)
const custom = computed(() => draft.value.id !== 'standard')
let revision = 0

function changeDirectory(directory: string) {
  revision++
  busy.value = false
  error.value = ''
  draft.value = { directory, id: 'standard', digest: '', result: null }
}

async function inspect() {
  const directory = draft.value.directory.trim()
  if (!directory) return
  const previous = draft.value
  changeDirectory(directory)
  const current = revision
  busy.value = true
  try {
    const response = await $fetch<{ data: DirectoryResult }>('/api/v1/admin/setup/admin-directory', {
      method: 'POST', body: { directory },
    })
    if (current !== revision) return
    draft.value = { ...draft.value, result: response.data }
    if (previous.id === response.data.id && previous.digest === response.data.digest && compatible.value) apply()
  } catch (cause: any) {
    if (current !== revision) return
    const code = cause?.data?.message
    error.value = ['directory', 'workspace', 'manifest', 'preview', 'installed'].includes(code) ? code : 'failed'
  } finally {
    if (current === revision) busy.value = false
  }
}

function apply() {
  const value = result.value
  if (!value || !compatible.value) return
  draft.value = { directory: value.directory, id: value.id, digest: value.digest, result: value }
}

onBeforeUnmount(() => { revision++ })
</script>

<template>
  <section class="mb-8 space-y-3" aria-labelledby="setup-interface-title">
    <div class="flex flex-wrap items-center justify-between gap-2">
      <h4 id="setup-interface-title" class="text-md font-medium">{{ t('adminInterface.label') }}</h4>
      <span class="text-sm text-muted" role="status">{{ t('adminInterface.current', { name: custom ? (result?.name || profile?.name || draft.id) : 'PowerX' }) }}</span>
    </div>
    <label for="setup-admin-directory" class="block text-sm font-medium">{{ t('adminInterface.directory') }}</label>
    <div class="flex flex-col gap-2 sm:flex-row">
      <input id="setup-admin-directory" :value="draft.directory" data-testid="setup-admin-directory" type="text" spellcheck="false" autocomplete="off"
        class="min-w-0 flex-1 rounded-md border border-default bg-default px-3 py-2 text-sm"
        :placeholder="t('adminInterface.placeholder')" aria-describedby="setup-directory-help"
        @input="changeDirectory(($event.target as HTMLInputElement).value)" @keydown.enter.prevent="inspect">
      <UButton :loading="busy" :disabled="!draft.directory.trim()" color="neutral" variant="outline" class="justify-center" @click="inspect">{{ t('adminInterface.detect') }}</UButton>
    </div>
    <p id="setup-directory-help" class="text-sm text-muted">{{ t('adminInterface.hint') }}</p>
    <p v-if="error" role="alert" class="text-sm text-error">{{ t('adminInterface.errors.' + error) }}</p>
    <div v-if="result" class="rounded-lg border border-default p-3" data-testid="setup-directory-result">
      <div class="flex flex-col items-start gap-4 sm:flex-row">
        <button v-if="result.image" type="button" class="w-full max-w-56 shrink-0 cursor-zoom-in overflow-hidden rounded-md border border-default" :aria-label="t('adminInterface.enlarge')" @click="dialog?.showModal()">
          <img :src="result.image" :alt="t('adminInterface.image', { name: result.name })" class="block h-auto w-full">
        </button>
        <div class="min-w-0 space-y-1">
          <h5 class="font-semibold">{{ result.name }}</h5>
          <p class="break-words text-sm text-muted">{{ t('adminInterface.menus', { count: result.menu_count }) }}<span v-if="result.groups.length"> · {{ result.groups.join(' / ') }}</span></p>
          <p v-if="!compatible" role="status" class="text-sm text-warning">{{ t('adminInterface.unbuilt') }}</p>
          <UButton v-else-if="!custom" size="sm" class="mt-2" @click="apply">{{ t('adminInterface.use', { name: result.name }) }}</UButton>
        </div>
      </div>
    </div>
    <UButton v-if="draft.directory || custom" color="neutral" variant="link" size="sm" class="px-0" @click="changeDirectory('')">{{ t('adminInterface.standard') }}</UButton>
    <dialog ref="dialog" class="m-auto w-[94vw] max-w-5xl rounded-xl border border-default bg-default p-4 text-default backdrop:bg-black/60" :aria-label="t('adminInterface.enlarge')">
      <div class="mb-3 flex items-center justify-between gap-2">
        <strong>{{ result?.name }}</strong>
        <UButton size="sm" color="neutral" variant="outline" @click="dialog?.close()">{{ t('adminInterface.close') }}</UButton>
      </div>
      <img v-if="result?.image" :src="result.image" :alt="t('adminInterface.image', { name: result.name })" class="mx-auto max-h-[76vh] max-w-full object-contain">
    </dialog>
  </section>
</template>
