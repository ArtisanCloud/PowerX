<script setup lang="ts">
import { useApiClient } from '~/composables/api'

const api = useApiClient()
const { t } = useI18n()
const selected = ref('')
const available = ref('')
const saving = ref(false)
const error = ref('')
const confirmed = ref('')
const path = '/admin/system/admin-interface'

async function load() {
  try {
    const response = await api.get<{ data: { selected: string, available_profile: string } }>(path)
    selected.value = confirmed.value = response.data.selected
    available.value = response.data.available_profile
  } catch (cause) { error.value = String(cause) }
}
async function save() {
  saving.value = true
  error.value = ''
  try {
    await api.put(path, { selected: selected.value })
    confirmed.value = selected.value
    useToast().add({ title: t('adminInterface.saved'), color: 'success' })
  } catch (cause) { error.value = String(cause) }
  finally { saving.value = false }
}
onMounted(load)
</script>

<template>
  <div class="mb-6">
    <UFormField v-if="available" :label="t('adminInterface.label')">
      <div class="flex flex-wrap gap-2">
        <select v-model="selected" :disabled="saving" class="rounded border p-2">
          <option value="standard">PowerX</option>
          <option :value="available">{{ available }}</option>
        </select>
        <UButton :loading="saving" :disabled="confirmed === selected" @click="save">{{ t('common.save') }}</UButton>
      </div>
    </UFormField>
    <p v-if="error" role="alert">{{ error }}</p>
  </div>
</template>
