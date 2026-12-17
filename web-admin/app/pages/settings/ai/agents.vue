<template>
  <div class="space-y-6 p-4">
    <div class="flex flex-wrap items-center justify-between gap-3">
      <div>
        <h1 class="text-lg font-semibold text-[var(--text-primary)]">{{ t('agent.management.title') }}</h1>
        <p class="text-sm text-[var(--text-secondary)]">
          {{ t('agent.management.description') }}
        </p>
      </div>
      <div class="flex flex-wrap items-center gap-2">
		<UButton variant="soft" icon="i-heroicons-shield-check" :to="localePath('/settings/ai/capability-approvals')">
			{{ t('agentCapabilityApprovals.title') }}
		</UButton>
        <UButton variant="soft" icon="i-heroicons-shield-check" :to="localePath('/settings/ai/agent-access-grants')">
          {{ t('agent.management.accessGrants') }}
        </UButton>
        <UButton variant="soft" icon="i-heroicons-chat-bubble-left-right" :to="localePath('/agent/sessions')">
          {{ t('agent.management.enterChat') }}
        </UButton>
        <UButton color="primary" icon="i-heroicons-plus" @click="openCreateForm">
          {{ t('agent.management.create') }}
        </UButton>
      </div>
    </div>

    <div class="grid grid-cols-1 gap-3 rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-3 lg:grid-cols-12">
      <UInput
        v-model="agentSearch"
        class="lg:col-span-6"
        icon="i-heroicons-magnifying-glass"
        :placeholder="t('agent.management.filters.searchPlaceholder')"
      />
      <USelect v-model="agentSourceFilter" class="lg:col-span-3" :items="agentSourceItems" />
      <USelect v-model="agentStatusFilter" class="lg:col-span-3" :items="agentStatusItems" />
    </div>

    <UAlert
      v-if="agentCategoryLoadFailed"
      color="error"
      variant="soft"
      icon="i-heroicons-exclamation-triangle"
      :title="t('agent.management.categories.loadFailed')"
      :description="t('agent.management.categories.loadFailedDescription')"
    />

    <UAlert
      v-else-if="agentCategoryLoading"
      color="neutral"
      variant="soft"
      icon="i-heroicons-arrow-path"
      :title="t('agent.management.categories.loading')"
    />

    <div v-if="!agentCategoryLoading && !agentCategoryLoadFailed" class="space-y-4">
      <div class="flex gap-2 overflow-x-auto rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-2">
        <UButton
          v-for="item in agentCategoryFilterItems"
          :key="item.value"
          size="sm"
          :variant="activeAgentCategory === item.value ? 'solid' : 'soft'"
          :color="activeAgentCategory === item.value ? 'primary' : 'neutral'"
          class="shrink-0"
          @click="activeAgentCategory = item.value"
        >
          {{ item.label }}
          <UBadge size="xs" variant="soft" :color="activeAgentCategory === item.value ? 'neutral' : 'primary'">
            {{ item.count }}
          </UBadge>
        </UButton>
      </div>

      <section class="space-y-3">
        <div class="flex flex-wrap items-start justify-between gap-3">
          <div class="min-w-0">
            <h2 class="text-sm font-semibold text-[var(--text-primary)]">{{ activeCategorySummary.label }}</h2>
            <p class="text-xs text-[var(--text-secondary)]">{{ activeCategorySummary.description }}</p>
          </div>
          <UBadge variant="soft" color="neutral">{{ t('agent.management.categories.count', { count: visibleAgents.length }) }}</UBadge>
        </div>

        <div class="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-3">
          <UCard v-for="agent in paginatedVisibleAgents" :key="agent.uuid" class="border border-[var(--border-color)]">
            <div class="space-y-3">
              <div class="flex items-start justify-between gap-3">
                <div class="flex min-w-0 items-start gap-3">
                  <UAvatar
                    :src="agentAvatar(agent)"
                    :alt="agentDisplayName(agent)"
                    :text="agentInitials(agent)"
                    size="lg"
                    class="shrink-0"
                  />
                  <div class="min-w-0">
                    <div class="truncate text-base font-medium text-[var(--text-primary)]">{{ agentDisplayName(agent) }}</div>
                    <div class="break-all text-xs text-[var(--text-secondary)]">{{ agent.key }}</div>
                  </div>
                </div>
                <UBadge class="shrink-0" :color="agent.status === 'active' ? 'success' : 'neutral'" variant="soft">
                  {{ agentStatusLabel(agent.status) }}
                </UBadge>
              </div>

              <div class="flex flex-wrap items-center gap-2">
                <UBadge size="xs" variant="soft" :color="agentSourceColor(agent)">
                  {{ agentSourceLabel(agent) }}
                </UBadge>
                <UBadge v-if="isProtectedAgent(agent)" size="xs" variant="soft" color="neutral">
                  {{ t('agent.management.sources.protected') }}
                </UBadge>
                <UBadge v-if="teamLeadCount(agent) > 0" size="xs" variant="soft" color="primary">
                  {{ t('agent.management.teamRoles.coordinator', { count: teamLeadCount(agent) }) }}
                </UBadge>
                <UBadge v-if="teamMemberCount(agent) > 0" size="xs" variant="soft" color="secondary">
                  {{ t('agent.management.teamRoles.member', { count: teamMemberCount(agent) }) }}
                </UBadge>
                <span v-if="agentPluginID(agent)" class="break-all text-xs text-[var(--text-muted)]">
                  {{ agentPluginID(agent) }}
                </span>
              </div>

              <p class="line-clamp-2 text-sm text-[var(--text-secondary)]">
                {{ agentDescription(agent) }}
              </p>

              <div class="flex items-center gap-1">
                <UButton
                  size="xs"
                  variant="soft"
                  icon="i-heroicons-chat-bubble-left-right"
                  :to="`${localePath('/agent/sessions')}?agent_uuid=${encodeURIComponent(agent.uuid)}`"
                  :title="t('agent.management.actions.chat')"
                  :aria-label="t('agent.management.actions.chat')"
                />
                <UButton
                  size="xs"
                  variant="soft"
                  icon="i-heroicons-user-group"
                  :to="`${localePath('/settings/ai/agent-teams')}?parent_agent_uuid=${encodeURIComponent(agent.uuid)}`"
                  :title="t('agent.management.actions.team')"
                  :aria-label="t('agent.management.actions.team')"
                />
                <UButton
                  size="xs"
                  variant="soft"
                  icon="i-heroicons-shield-check"
                  :title="canEditAgent(agent) ? t('agent.management.actions.permissions') : t('agent.management.actions.locked')"
                  :aria-label="canEditAgent(agent) ? t('agent.management.actions.permissions') : t('agent.management.actions.locked')"
                  :disabled="!canEditAgent(agent)"
                  @click="openPermissionForm(agent)"
                />
                <UButton
                  v-if="canEditAgent(agent)"
                  size="xs"
                  variant="ghost"
                  icon="i-heroicons-pencil-square"
                  :title="t('agent.management.actions.edit')"
                  :aria-label="t('agent.management.actions.edit')"
                  @click="openEditForm(agent)"
                />
                <UButton
                  v-else
                  size="xs"
                  variant="ghost"
                  color="neutral"
                  icon="i-heroicons-lock-closed"
                  :title="t('agent.management.actions.locked')"
                  :aria-label="t('agent.management.actions.locked')"
                  disabled
                />
              </div>
            </div>
          </UCard>
        </div>
        <UAlert
          v-if="visibleAgents.length === 0"
          color="neutral"
          variant="soft"
          icon="i-heroicons-information-circle"
          :title="t('agent.management.categories.empty')"
        />
      </section>
    </div>

    <div v-if="visibleAgents.length > pageSize" class="flex items-center justify-between gap-3">
      <div class="text-sm text-[var(--text-secondary)]">
        {{ t('agent.management.pagination.total', { total: visibleAgents.length }) }}
      </div>
      <UPagination
        v-model:page="currentPage"
        :items-per-page="pageSize"
        :total="visibleAgents.length"
        :sibling-count="1"
        show-edges
      />
    </div>

    <UAlert
      v-if="errorText"
      color="error"
      variant="soft"
      icon="i-heroicons-exclamation-triangle"
      :title="errorText"
    />

    <UModal
      v-model:open="editOpen"
      :title="editUUID ? t('agent.management.edit.title') : t('agent.management.createForm.title')"
      :description="editUUID ? t('agent.management.edit.description') : t('agent.management.createForm.description')"
      :ui="{ content: 'sm:max-w-5xl' }"
    >
      <template #body>
        <div class="pr-1">
          <div class="mx-auto max-w-4xl space-y-5">
            <section class="space-y-3 rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-4">
              <div class="text-sm font-semibold text-[var(--text-primary)]">{{ t('agent.management.edit.basicInfo') }}</div>
              <div class="grid grid-cols-1 gap-4 lg:grid-cols-12">
                <UFormField class="lg:col-span-5" :label="t('agent.management.edit.name')" required>
                  <UInput v-model="editForm.name" class="w-full" :placeholder="t('agent.management.edit.namePlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-3" :label="t('agent.management.edit.typeId')">
                  <UInput v-model="editForm.typeId" class="w-full" :placeholder="t('agent.management.edit.typeIdPlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-2" :label="t('agent.management.edit.scene')">
                  <UInput v-model="editForm.scene" class="w-full" :placeholder="t('agent.management.edit.scenePlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-2" :label="t('agent.management.edit.status')">
                  <USelect v-model="editForm.status" class="w-full" :items="statusItems" />
                </UFormField>
                <UFormField class="lg:col-span-12" :label="t('agent.management.edit.publicDescription')" :description="t('agent.management.edit.publicDescriptionHelp')">
                  <UInput v-model="editForm.description" class="w-full" :placeholder="t('agent.management.edit.publicDescriptionPlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-12" :label="editUUID ? t('agent.management.edit.systemKey') : t('agent.management.createForm.systemKey')" :description="editUUID ? undefined : t('agent.management.createForm.systemKeyHelp')" :required="!editUUID">
                  <UInput v-model="editForm.key" class="w-full" :disabled="Boolean(editUUID)" :placeholder="editUUID ? undefined : t('agent.management.createForm.systemKeyPlaceholder')" />
                </UFormField>
              </div>
            </section>

            <section class="space-y-3 rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-4">
              <div class="text-sm font-semibold text-[var(--text-primary)]">{{ t('agent.management.edit.generationPolicy') }}</div>
              <div class="grid grid-cols-1 gap-4 lg:grid-cols-12">
                <UFormField class="lg:col-span-12" :label="t('agent.management.edit.promptSeed')" :description="editUUID ? t('agent.management.edit.promptSeedHelp') : t('agent.management.createForm.promptSeedHelp')">
                  <UTextarea v-model="editForm.promptSeed" class="w-full min-h-56" :rows="8" :placeholder="t('agent.management.edit.promptSeedPlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-12" :label="t('agent.management.edit.persona')" :description="t('agent.management.edit.personaHelp')">
                  <UTextarea v-model="editForm.persona" class="w-full min-h-40" :rows="5" :placeholder="t('agent.management.edit.personaPlaceholder')" />
                </UFormField>
              </div>
            </section>

            <section class="space-y-3 rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-4">
              <div class="text-sm font-semibold text-[var(--text-primary)]">{{ t('agent.management.edit.resourceBinding') }}</div>
              <div class="grid grid-cols-1 gap-4 lg:grid-cols-12">
                <UFormField class="lg:col-span-12" :label="t('agent.management.edit.skillIds')" :description="t('agent.management.edit.commaSeparated')">
                  <UInput v-model="editForm.skillIdsText" class="w-full" :placeholder="t('agent.management.edit.skillIdsPlaceholder')" />
                </UFormField>
                <UFormField class="lg:col-span-12" :label="t('agent.management.edit.knowledgeBaseIds')" :description="t('agent.management.edit.uuidCommaSeparated')">
                  <UInput v-model="editForm.knowledgeBaseIdsText" class="w-full" :placeholder="t('agent.management.edit.knowledgeBaseIdsPlaceholder')" />
                </UFormField>
              </div>
            </section>

            <section v-if="editUUID" class="space-y-3 rounded-lg border border-[var(--border-color)] bg-[var(--bg-muted)]/20 p-4">
              <div class="flex items-center justify-between gap-3">
                <div>
                  <div class="text-sm font-semibold text-[var(--text-primary)]">
                    {{ t('agent.management.grants.title') }}
                  </div>
                  <p class="text-xs text-[var(--text-secondary)]">
                    {{ t('agent.management.grants.description') }}
                  </p>
                </div>
                <UBadge variant="soft" color="neutral">
                  {{ selectedVisibleGrantCount }}/{{ visibleGrantableCapabilities.length }}
                </UBadge>
              </div>

              <UTabs v-model="grantCategoryTab" :items="grantCategoryItems" />

              <div class="grid grid-cols-1 gap-2 lg:grid-cols-12">
                <UInput
                  v-model="grantSearch"
                  class="lg:col-span-6"
                  icon="i-heroicons-magnifying-glass"
                  :placeholder="t('agent.management.grants.searchPlaceholder')"
                />
                <USelect v-model="grantPluginFilter" class="lg:col-span-2" :items="grantPluginItems" />
                <USelect v-model="grantAvailabilityFilter" class="lg:col-span-2" :items="grantAvailabilityItems" />
                <USelect v-model="grantSelectionFilter" class="lg:col-span-2" :items="grantSelectionItems" />
              </div>

              <UAlert
                v-if="showGrantCategoryHint"
                color="warning"
                variant="soft"
                icon="i-heroicons-information-circle"
                :title="grantCategoryHint"
              />

              <UAlert
                v-if="grantGroupHint"
                color="info"
                variant="soft"
                icon="i-heroicons-funnel"
                :title="grantGroupHint"
              />

              <UAlert
                v-if="grantError"
                color="error"
                variant="soft"
                icon="i-heroicons-exclamation-triangle"
                :title="grantError"
              />

              <div class="h-80 overflow-y-auto pr-1">
                <div v-if="grantLoading" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
                  {{ t('agent.management.grants.loading') }}
                </div>
                <div v-else-if="grantableCapabilities.length === 0" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
                  {{ t('agent.management.grants.empty') }}
                </div>
                <div v-else-if="visibleGrantableCapabilities.length === 0" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
                  {{ t('agent.management.grants.filteredEmpty') }}
                </div>
                <div v-else class="space-y-2">
                  <div
                    v-for="item in visibleGrantableCapabilities"
                    :key="grantKey(item)"
                    class="flex items-start justify-between gap-4 rounded-md border border-[var(--border-color)] bg-[var(--bg-elevated)] p-3"
                  >
                    <div class="min-w-0 space-y-1">
                      <div class="flex flex-wrap items-center gap-2">
                        <span class="font-medium text-[var(--text-primary)]">{{ grantCapabilityTitle(item) }}</span>
                        <UBadge v-if="grantRiskLabel(item)" size="xs" variant="soft" color="neutral">{{ grantRiskLabel(item) }}</UBadge>
                        <UBadge
                          size="xs"
                          variant="soft"
                          :color="item.tenant_enabled && item.agent_usable ? 'success' : 'warning'"
                        >
                          {{ item.tenant_enabled && item.agent_usable ? t('agent.management.grants.available') : t('agent.management.grants.unavailable') }}
                        </UBadge>
                      </div>
                      <p class="line-clamp-2 text-sm text-[var(--text-secondary)]">
                        {{ grantCapabilityDescription(item) }}
                      </p>
                      <div class="grid grid-cols-1 gap-1 text-xs text-[var(--text-muted)]">
                        <span class="break-all">
                          <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.permissionCode') }}</span>
                          <span class="font-mono">{{ item.permission_code }}</span>
                        </span>
                        <span class="break-all">
                          <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.capabilityId') }}</span>
                          <span class="font-mono">{{ item.capability_id }}</span>
                        </span>
                        <span v-if="item.plugin_id" class="break-all">
                          <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.pluginId') }}</span>
                          <span class="font-mono">{{ item.plugin_id }}</span>
                        </span>
                      </div>
                    </div>
                    <USwitch
                      :aria-label="item.permission_code"
                      :model-value="isGrantSelected(item)"
                      :disabled="isGrantBaselineLocked(item) || !item.tenant_enabled || !item.agent_usable"
                      @update:model-value="setGrantSelected(item, Boolean($event))"
                    />
                  </div>
                </div>
              </div>
            </section>
          </div>
        </div>
      </template>
      <template #footer>
        <div class="sticky bottom-0 z-10 -mx-6 -mb-6 flex justify-end gap-2 border-t border-[var(--border-color)] bg-[var(--bg-elevated)] px-6 py-4">
          <UButton variant="soft" @click="editOpen = false">{{ t('common.cancel') }}</UButton>
          <UButton color="primary" :loading="submitting" @click="submitEdit">{{ editUUID ? t('common.save') : t('agent.management.create') }}</UButton>
        </div>
      </template>
    </UModal>

    <UModal
      v-model:open="permissionOpen"
      :title="t('agent.management.grants.title')"
      :description="permissionAgentName"
      :ui="{ content: 'sm:max-w-4xl' }"
    >
      <template #body>
        <section class="space-y-3">
          <div class="flex items-center justify-between gap-3">
            <div class="min-w-0 space-y-2">
              <p class="text-sm text-[var(--text-secondary)]">
                {{ t('agent.management.grants.description') }}
              </p>
              <div class="flex flex-wrap items-center gap-2 text-xs">
                <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.ownerPlugin') }}</span>
                <UBadge v-if="activeAgentPluginID" color="warning" variant="soft" class="break-all">
                  {{ activeAgentPluginID }}
                </UBadge>
                <UBadge v-else color="info" variant="soft">
                  {{ t('agent.management.sources.core') }}
                </UBadge>
              </div>
            </div>
            <UBadge variant="soft" color="neutral">
              {{ selectedVisibleGrantCount }}/{{ visibleGrantableCapabilities.length }}
            </UBadge>
          </div>

          <UTabs v-model="grantCategoryTab" :items="grantCategoryItems" />

          <div class="grid grid-cols-1 gap-2 lg:grid-cols-12">
            <UInput
              v-model="grantSearch"
              class="lg:col-span-6"
              icon="i-heroicons-magnifying-glass"
              :placeholder="t('agent.management.grants.searchPlaceholder')"
            />
            <USelect v-model="grantPluginFilter" class="lg:col-span-2" :items="grantPluginItems" />
            <USelect v-model="grantAvailabilityFilter" class="lg:col-span-2" :items="grantAvailabilityItems" />
            <USelect v-model="grantSelectionFilter" class="lg:col-span-2" :items="grantSelectionItems" />
          </div>

          <UAlert
            v-if="showGrantCategoryHint"
            color="warning"
            variant="soft"
            icon="i-heroicons-information-circle"
            :title="grantCategoryHint"
          />

          <UAlert
            v-if="grantGroupHint"
            color="info"
            variant="soft"
            icon="i-heroicons-funnel"
            :title="grantGroupHint"
          />

          <UAlert
            v-if="grantError"
            color="error"
            variant="soft"
            icon="i-heroicons-exclamation-triangle"
            :title="grantError"
          />

          <div class="h-[28rem] overflow-y-auto pr-1">
            <div v-if="grantLoading" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
              {{ t('agent.management.grants.loading') }}
            </div>
            <div v-else-if="grantableCapabilities.length === 0" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
              {{ t('agent.management.grants.empty') }}
            </div>
            <div v-else-if="visibleGrantableCapabilities.length === 0" class="flex h-full items-center justify-center text-sm text-[var(--text-secondary)]">
              {{ t('agent.management.grants.filteredEmpty') }}
            </div>
            <div v-else class="space-y-2">
              <div
                v-for="item in visibleGrantableCapabilities"
                :key="grantKey(item)"
                class="flex items-start justify-between gap-4 rounded-md border border-[var(--border-color)] bg-[var(--bg-elevated)] p-3"
              >
                <div class="min-w-0 space-y-1">
                  <div class="flex flex-wrap items-center gap-2">
                    <span class="font-medium text-[var(--text-primary)]">{{ grantCapabilityTitle(item) }}</span>
                    <UBadge v-if="grantRiskLabel(item)" size="xs" variant="soft" color="neutral">{{ grantRiskLabel(item) }}</UBadge>
                    <UBadge
                      size="xs"
                      variant="soft"
                      :color="item.tenant_enabled && item.agent_usable ? 'success' : 'warning'"
                    >
                      {{ item.tenant_enabled && item.agent_usable ? t('agent.management.grants.available') : t('agent.management.grants.unavailable') }}
                    </UBadge>
                  </div>
                  <p class="line-clamp-2 text-sm text-[var(--text-secondary)]">
                    {{ grantCapabilityDescription(item) }}
                  </p>
                  <div class="grid grid-cols-1 gap-1 text-xs text-[var(--text-muted)]">
                    <span class="break-all">
                      <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.permissionCode') }}</span>
                      <span class="font-mono">{{ item.permission_code }}</span>
                    </span>
                    <span class="break-all">
                      <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.capabilityId') }}</span>
                      <span class="font-mono">{{ item.capability_id }}</span>
                    </span>
                    <span v-if="item.plugin_id" class="break-all">
                      <span class="text-[var(--text-secondary)]">{{ t('agent.management.grants.meta.pluginId') }}</span>
                      <span class="font-mono">{{ item.plugin_id }}</span>
                    </span>
                  </div>
                </div>
                <USwitch
                  :aria-label="item.permission_code"
                  :model-value="isGrantSelected(item)"
                  :disabled="isGrantBaselineLocked(item) || !item.tenant_enabled || !item.agent_usable"
                  @update:model-value="setGrantSelected(item, Boolean($event))"
                />
              </div>
            </div>
          </div>
        </section>
      </template>
      <template #footer>
        <div class="flex justify-end gap-2">
          <UButton variant="soft" @click="permissionOpen = false">{{ t('common.cancel') }}</UButton>
          <UButton color="primary" :loading="permissionSubmitting" :disabled="grantLoading || !!grantError || !dirtyGrantKeys.size" @click="submitPermissions">
            {{ t('common.save') }}
          </UButton>
        </div>
      </template>
    </UModal>
  </div>
</template>

<script setup lang="ts">
import { useAgentManager } from '~/composables/agent/useAgentManager'
import { useAgentTeamService } from '~/composables/api/services/agentTeamService'
import { useMetadataGovernanceService } from '~/composables/api/services/metadataGovernanceService'
import type { Agent, AgentGrantableCapability } from '~/types/agent'
import type { DictionaryItem } from '~/types/metadata-governance'

const AGENT_CATEGORY_MODULE = 'corex.agent'
const AGENT_CATEGORY_NAMESPACE = 'corex.agent.category'

const localePath = useLocalePath()
const { t, te, locale } = useI18n()
const toast = useToast()
const metadataService = useMetadataGovernanceService()
const teamService = useAgentTeamService()
const {
  agents,
  fetchAgents,
  createAgent,
  updateAgent,
  fetchGrantableCapabilities,
  fetchAgentGrants,
  updateAgentGrants,
} = useAgentManager()

const errorText = ref('')
const editOpen = ref(false)
const permissionOpen = ref(false)
const submitting = ref(false)
const permissionSubmitting = ref(false)
const grantLoading = ref(false)
const grantError = ref('')
const grantableCapabilities = ref<AgentGrantableCapability[]>([])
let grantRequest = 0
const initialGrantKeys = new Set<string>()
const selectedGrantKeys = reactive(new Set<string>())
const dirtyGrantKeys = reactive(new Map<string, boolean>())
const grantSearch = ref('')
const grantCategoryTab = ref<'own' | 'core' | 'other'>('own')
const grantPluginFilter = ref('__all__')
const grantAvailabilityFilter = ref<'all' | 'available' | 'unavailable'>('all')
const grantSelectionFilter = ref<'all' | 'selected' | 'unselected'>('all')
const agentCategoryLoading = ref(false)
const agentCategoryLoadFailed = ref(false)
const agentCategoryItems = ref<DictionaryItem[]>([])
const activeAgentCategory = ref('__all__')
const activeGrantAgent = ref<Agent | null>(null)
const editUUID = ref('')
const permissionUUID = ref('')
const permissionAgentName = ref('')
const currentPage = ref(1)
const pageSize = 9
const agentSearch = ref('')
const agentSourceFilter = ref<'all' | 'core' | 'plugin'>('all')
const agentStatusFilter = ref<'all' | 'active' | 'draft' | 'disabled'>('all')
const teamLeadCounts = ref<Record<number, number>>({})
const teamMemberCounts = ref<Record<number, number>>({})
const editForm = reactive({
  key: '',
  name: '',
  description: '',
  status: 'draft',
  typeId: '',
  scene: '',
  promptSeed: '',
  persona: '',
  skillIdsText: '',
  knowledgeBaseIdsText: '',
})
const statusItems = computed(() => [
  { label: t('agent.management.status.draft'), value: 'draft' },
  { label: t('agent.management.status.active'), value: 'active' },
  { label: t('agent.management.status.disabled'), value: 'disabled' },
])
const agentSourceItems = computed(() => [
  { label: t('agent.management.filters.allSources'), value: 'all' },
  { label: t('agent.management.sources.core'), value: 'core' },
  { label: t('agent.management.sources.plugin'), value: 'plugin' },
])
const agentStatusItems = computed(() => [
  { label: t('agent.management.filters.allStatuses'), value: 'all' },
  { label: t('agent.management.status.active'), value: 'active' },
  { label: t('agent.management.status.draft'), value: 'draft' },
  { label: t('agent.management.status.disabled'), value: 'disabled' },
])
const filteredAgents = computed(() => {
  const keyword = agentSearch.value.trim().toLowerCase()
  return agents.value.filter((agent) => {
    if (agentSourceFilter.value === 'core' && agentSourceType(agent) !== 'core') return false
    if (agentSourceFilter.value === 'plugin' && agentSourceType(agent) !== 'plugin') return false
    if (agentStatusFilter.value !== 'all' && agent.status !== agentStatusFilter.value) return false
    if (!keyword) return true
    return [
      agentDisplayName(agent),
      agent.key,
      agentDescription(agent),
      agent.name,
      agent.description,
      agent.source,
      agent.ownerPluginId,
      agentPluginID(agent),
    ].some((value) => String(value || '').toLowerCase().includes(keyword))
  })
})
const agentCategoryCounts = computed(() => {
  const counts = new Map<string, number>()
  for (const agent of filteredAgents.value) {
    const key = agentCategoryKey(agent)
    counts.set(key, (counts.get(key) || 0) + 1)
  }
  return counts
})
const agentCategoryFilterItems = computed(() => {
  const categories = Array.from(agentCategoryCounts.value.keys())
    .sort((a, b) => agentCategorySortOrder(a) - agentCategorySortOrder(b))
    .map((category) => ({
      value: category,
      label: agentCategoryLabel(category),
      count: agentCategoryCounts.value.get(category) || 0,
    }))
  return [
    {
      value: '__all__',
      label: t('agent.management.categories.all'),
      count: filteredAgents.value.length,
    },
    ...categories,
  ]
})
const visibleAgents = computed(() => {
  if (activeAgentCategory.value === '__all__') return filteredAgents.value
  return filteredAgents.value.filter((agent) => agentCategoryKey(agent) === activeAgentCategory.value)
})
const paginatedVisibleAgents = computed(() => {
  const start = (currentPage.value - 1) * pageSize
  return visibleAgents.value.slice(start, start + pageSize)
})
const activeCategorySummary = computed(() => {
  if (activeAgentCategory.value === '__all__') {
    return {
      label: t('agent.management.categories.all'),
      description: t('agent.management.categories.allDescription'),
    }
  }
  return {
    label: agentCategoryLabel(activeAgentCategory.value),
    description: agentCategoryDescription(activeAgentCategory.value),
  }
})
const activeAgentPluginID = computed(() => agentPluginID(activeGrantAgent.value))
const ownPluginGrantCapabilities = computed(() => {
  const pluginID = activeAgentPluginID.value
  if (!pluginID) return []
  return grantableCapabilities.value.filter((item) => item.plugin_id === pluginID)
})
const coreGrantCapabilities = computed(() =>
  grantableCapabilities.value.filter((item) => isCoreCapabilityPlugin(item.plugin_id))
)
const otherPluginGrantCapabilities = computed(() => {
  const pluginID = activeAgentPluginID.value
  return grantableCapabilities.value.filter((item) => {
    if (isCoreCapabilityPlugin(item.plugin_id)) return false
    if (pluginID && item.plugin_id === pluginID) return false
    return true
  })
})
const grantCategoryItems = computed(() => {
  const items = [
    { label: t('agent.management.grants.tabs.core', { count: coreGrantCapabilities.value.length }), value: 'core' },
    { label: t('agent.management.grants.tabs.other', { count: otherPluginGrantCapabilities.value.length }), value: 'other' },
  ]
  if (!activeAgentPluginID.value) return items
  return [
    { label: t('agent.management.grants.tabs.own', { count: ownPluginGrantCapabilities.value.length }), value: 'own' },
    ...items,
  ]
})
const categorizedGrantCapabilities = computed(() => {
  if (grantCategoryTab.value === 'own') return ownPluginGrantCapabilities.value
  if (grantCategoryTab.value === 'core') return coreGrantCapabilities.value
  return otherPluginGrantCapabilities.value
})
const grantCategoryHint = computed(() => {
  if (grantCategoryTab.value === 'own') {
    return activeAgentPluginID.value
      ? t('agent.management.grants.hints.ownEmpty', { pluginId: activeAgentPluginID.value })
      : t('agent.management.grants.hints.noOwnerPlugin')
  }
  if (grantCategoryTab.value === 'core') return t('agent.management.grants.hints.coreEmpty')
  return t('agent.management.grants.hints.otherEmpty')
})
const showGrantCategoryHint = computed(() =>
  grantableCapabilities.value.length > 0 && categorizedGrantCapabilities.value.length === 0
)
const grantPluginItems = computed(() => {
  if (grantCategoryTab.value === 'core') {
    const modules = Array.from(new Set(coreGrantCapabilities.value.map((item) => grantCapabilityModule(item)).filter(Boolean))).sort()
    return [
      { label: t('agent.management.grants.filters.selectModule'), value: '__all__' },
      ...modules.map((module) => ({ label: module, value: module })),
    ]
  }
  const plugins = Array.from(new Set(categorizedGrantCapabilities.value.map((item) => item.plugin_id).filter(Boolean))).sort()
  return [
    { label: t('agent.management.grants.filters.selectPlugin'), value: '__all__' },
    ...plugins.map((plugin) => ({ label: plugin, value: plugin })),
  ]
})
const grantAvailabilityItems = computed(() => [
  { label: t('agent.management.grants.filters.anyAvailability'), value: 'all' },
  { label: t('agent.management.grants.filters.available'), value: 'available' },
  { label: t('agent.management.grants.filters.unavailable'), value: 'unavailable' },
])
const grantSelectionItems = computed(() => [
  { label: t('agent.management.grants.filters.anySelection'), value: 'all' },
  { label: t('agent.management.grants.filters.selected'), value: 'selected' },
  { label: t('agent.management.grants.filters.unselected'), value: 'unselected' },
])
const visibleGrantableCapabilities = computed(() => {
  const keyword = grantSearch.value.trim().toLowerCase()
  if (grantCategoryTab.value === 'core' && grantPluginFilter.value === '__all__') return []
  if (grantCategoryTab.value === 'other' && grantPluginFilter.value === '__all__') return []
  return categorizedGrantCapabilities.value.filter((item) => {
    if (grantPluginFilter.value !== '__all__') {
      if (grantCategoryTab.value === 'core' && grantCapabilityModule(item) !== grantPluginFilter.value) return false
      if (grantCategoryTab.value !== 'core' && item.plugin_id !== grantPluginFilter.value) return false
    }
    const available = Boolean(item.tenant_enabled && item.agent_usable)
    if (grantAvailabilityFilter.value === 'available' && !available) return false
    if (grantAvailabilityFilter.value === 'unavailable' && available) return false
    const selected = isGrantSelected(item)
    if (grantSelectionFilter.value === 'selected' && !selected) return false
    if (grantSelectionFilter.value === 'unselected' && selected) return false
    if (!keyword) return true
    return [
      grantCapabilityTitle(item),
      grantCapabilityDescription(item),
      item.display_name,
      item.capability_id,
      item.permission_code,
      item.plugin_id,
      item.description,
    ].some((value) => String(value || '').toLowerCase().includes(keyword))
  })
})
const selectedVisibleGrantCount = computed(() =>
  visibleGrantableCapabilities.value.filter((item) => isGrantSelected(item)).length
)

const grantGroupHint = computed(() => {
  if (grantCategoryTab.value === 'core' && grantPluginFilter.value === '__all__') return t('agent.management.grants.hints.selectModuleFirst')
  if (grantCategoryTab.value === 'other' && grantPluginFilter.value === '__all__') return t('agent.management.grants.hints.selectPluginFirst')
  return ''
})

const grantCapabilityTitle = (item: AgentGrantableCapability) =>
  localizedCapabilityText(item.title_i18n) ||
  readableCapabilityText(item.display_name, item.capability_id) ||
  item.capability_id

const grantCapabilityDescription = (item: AgentGrantableCapability) =>
  localizedCapabilityText(item.description_i18n) ||
  readableCapabilityText(item.description, item.capability_id) ||
  t('agent.management.grants.noDescription')

const grantRiskLabel = (item: AgentGrantableCapability) => {
  const risk = String(item.risk_level || '').trim()
  if (!risk || risk.toLowerCase() === 'unknown') return ''
  return risk
}

const localizedCapabilityText = (values?: Record<string, string>) => {
  if (!values) return ''
  const current = String(locale.value || '').trim()
  const short = current.split('-')[0]
  for (const key of [current, current.replace('_', '-'), short, 'zh-CN', 'zh', 'en']) {
    const value = String(values[key] || '').trim()
    if (value) return value
  }
  return Object.values(values).map((value) => String(value || '').trim()).find(Boolean) || ''
}

const localizedAgentText = (agent: Agent, key: 'title_i18n' | 'description_i18n') => {
  const direct = (agent as any)[key]
  const fromMeta = (agent.meta as any)?.[key]
  return localizedCapabilityText(isLocaleTextMap(direct) ? direct : isLocaleTextMap(fromMeta) ? fromMeta : undefined)
}

const isLocaleTextMap = (value: unknown): value is Record<string, string> => {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return false
  return Object.values(value as Record<string, unknown>).every((item) => typeof item === 'string')
}

const agentDisplayName = (agent: Agent) =>
  localizedAgentText(agent, 'title_i18n') ||
  localizedAgentCatalogText(agent, 'title') ||
  String(agent.name || agent.key || t('agent.management.defaultInitial')).trim()

const agentDescription = (agent: Agent) =>
  localizedAgentText(agent, 'description_i18n') ||
  localizedAgentCatalogText(agent, 'description') ||
  String(agent.description || '').trim() ||
  t('agent.management.emptyDescription')

const localizedAgentCatalogText = (agent: Agent, field: 'title' | 'description') => {
  const key = agentCatalogI18nKey(agent, field)
  return key && te(key) ? String(t(key)).trim() : ''
}

const agentCatalogI18nKey = (agent: Agent, field: 'title' | 'description') => {
  const key = String(agent.key || '').trim()
  if (!key) return ''
  const normalized = key.replace(/[^a-zA-Z0-9]+/g, '_').replace(/^_+|_+$/g, '')
  if (!normalized) return ''
  return `agent.management.catalog.${normalized}.${field}`
}

const readableCapabilityText = (value?: string, capabilityID?: string) => {
  const text = String(value || '').trim()
  if (!text) return ''
  if (capabilityID && text.toLowerCase() === String(capabilityID).trim().toLowerCase()) return ''
  return text
}

const agentAvatar = (agent: Agent) => {
  const meta = agent.meta || {}
  return String(meta.avatar || meta.avatar_url || meta.icon_url || '').trim() || undefined
}

const agentInitials = (agent: Agent) => {
  const name = agentDisplayName(agent)
  return name.slice(0, 1).toUpperCase()
}

const agentStatusLabel = (status?: string) => {
  const normalized = String(status || '').trim()
  if (normalized === 'draft') return t('agent.management.status.draft')
  if (normalized === 'active') return t('agent.management.status.active')
  if (normalized === 'disabled') return t('agent.management.status.disabled')
  return t('common.unknown')
}

const agentSourceType = (agent: Agent) => agentPluginID(agent) ? 'plugin' : 'core'

const agentSourceLabel = (agent: Agent) => {
	if (agentSourceType(agent) === 'plugin') return t('agent.management.sources.plugin')
	if (isProtectedAgent(agent)) return t('agent.management.sources.builtin')
	return t('agent.management.sources.core')
}

const agentSourceColor = (agent: Agent) => agentSourceType(agent) === 'plugin' ? 'warning' : 'info'

const agentCategoryKey = (agent: Agent) => {
	const category = String((agent.meta as any)?.category || '').trim()
	if (category) return category
	if (agentSourceType(agent) === 'plugin') return 'plugin_managed'
	if (isProtectedAgent(agent)) return 'core_builtin'
	return 'custom'
}

const isProtectedAgent = (agent: Agent) => {
	const meta = agent.meta || {}
	return agentSourceType(agent) === 'core' && (
		Boolean((meta as any).protected) ||
		Boolean((meta as any).protect_from_delete) ||
		Boolean((meta as any).builtin)
	)
}

const agentNumericID = (agent: Agent) => Number((agent as any).id || 0)
const teamLeadCount = (agent: Agent) => teamLeadCounts.value[agentNumericID(agent)] || 0
const teamMemberCount = (agent: Agent) => teamMemberCounts.value[agentNumericID(agent)] || 0

const loadAgentTeamRelationships = async () => {
  const teams = await teamService.listTeams(undefined, true)
  const nextLeads: Record<number, number> = {}
  const nextMembers: Record<number, number> = {}
  await Promise.all(teams.items.map(async (team) => {
    const parentID = Number(team.parent_agent_id || 0)
    if (parentID > 0) nextLeads[parentID] = (nextLeads[parentID] || 0) + 1
    const members = await teamService.listMembers(team.id)
    for (const member of members.items) {
      if (!member.enabled) continue
      const childID = Number(member.child_agent_id || 0)
      if (childID > 0) nextMembers[childID] = (nextMembers[childID] || 0) + 1
    }
  }))
  teamLeadCounts.value = nextLeads
  teamMemberCounts.value = nextMembers
}

const canEditAgent = (agent: Agent) => !isProtectedAgent(agent)

const agentCategoryItem = (category: string) =>
  agentCategoryItems.value.find((item) => item.code === category)

const agentCategorySortOrder = (category: string) => {
  const item = agentCategoryItem(category)
  if (!item) return 999999
  return Number(item.sort_order || 999999)
}

const agentCategoryLabel = (category: string) => {
  const item = agentCategoryItem(category)
  if (!item) return t('agent.management.categories.unconfigured', { code: category })
  return dictionaryItemLabel(item)
}

const agentCategoryDescription = (category: string) => {
  const item = agentCategoryItem(category)
  if (!item) return t('agent.management.categories.unconfiguredDescription')
  return dictionaryItemDescription(item)
}

const dictionaryItemLabel = (item: DictionaryItem) =>
  localizedCapabilityText(item.label_i18n) || item.display_name

const dictionaryItemDescription = (item: DictionaryItem) =>
  localizedCapabilityText(item.description_i18n) || item.display_description || ''

const metadataLocale = () => {
  const value = String(locale.value || '')
  if (value.toLowerCase().startsWith('zh')) return 'zh-CN'
  if (value.toLowerCase().startsWith('en')) return 'en-US'
  return value || 'zh-CN'
}

const loadAgentCategories = async () => {
  agentCategoryLoading.value = true
  agentCategoryLoadFailed.value = false
  try {
    const namespaces = await metadataService.listDictionaries({
      module: AGENT_CATEGORY_MODULE,
      q: AGENT_CATEGORY_NAMESPACE,
      status: 'enabled',
      locale: metadataLocale(),
      page_size: 20,
    })
    const namespace = namespaces.items.find((item) => item.namespace === AGENT_CATEGORY_NAMESPACE)
    if (!namespace) {
      throw new Error('agent_category_dictionary_missing')
    }
    const items = await metadataService.listDictionaryItems(namespace.uuid, {
      status: 'enabled',
      locale: metadataLocale(),
      page_size: 100,
    })
    agentCategoryItems.value = items.items
  } catch (e: any) {
    agentCategoryItems.value = []
    agentCategoryLoadFailed.value = true
    toast.add({
      title: t('agent.management.categories.loadFailed'),
      description: e?.message || t('agent.management.categories.loadFailedDescription'),
      color: 'error',
    })
  } finally {
    agentCategoryLoading.value = false
  }
}

const load = async () => {
  try {
    errorText.value = ''
    await Promise.all([loadAgentCategories(), fetchAgents(), loadAgentTeamRelationships()])
  } catch (e: any) {
    errorText.value = e?.message || t('agent.list.loadFailed')
  }
}

const openCreateForm = () => {
  editUUID.value = ''
  Object.assign(editForm, {
    key: '',
    name: '',
    description: '',
    status: 'draft',
    typeId: '',
    scene: '',
    promptSeed: '',
    persona: '',
    skillIdsText: '',
    knowledgeBaseIdsText: '',
  })
  editOpen.value = true
}

const openEditForm = async (agent: Agent) => {
	if (!canEditAgent(agent)) {
		toast.add({ title: t('agent.management.actions.locked'), color: 'warning' })
		return
	}
	resetGrantFilters(agent)
  editUUID.value = agent.uuid
  editForm.key = agent.key || ''
  editForm.name = agent.name || ''
  editForm.description = agent.description || ''
  editForm.status = agent.status || 'draft'
  editForm.typeId = (agent as any).typeId || ''
  editForm.scene = (agent as any).scene || ''
  editForm.promptSeed = (agent as any).promptSeed || ''
  editForm.persona = (agent as any).persona || ''
  editForm.skillIdsText = normalizeArrayText((agent as any).skillIds)
  editForm.knowledgeBaseIdsText = normalizeArrayText((agent as any).knowledgeBaseIds)
  editOpen.value = true
  await loadAgentGrantState(agent.uuid)
}

const openPermissionForm = async (agent: Agent) => {
	if (!canEditAgent(agent)) {
		toast.add({ title: t('agent.management.actions.locked'), color: 'warning' })
		return
	}
	resetGrantFilters(agent)
  permissionUUID.value = agent.uuid
  permissionAgentName.value = agentDisplayName(agent)
  permissionOpen.value = true
  await loadAgentGrantState(agent.uuid)
}

const submitPermissions = async () => {
  if (!permissionUUID.value || grantLoading.value || grantError.value || permissionSubmitting.value || !dirtyGrantKeys.size) return
  try {
    permissionSubmitting.value = true
    await updateAgentGrants(permissionUUID.value, grantPayload())
    toast.add({ title: t('agent.management.grants.saved'), color: 'success' })
    permissionOpen.value = false
  } catch (e: any) {
    toast.add({
      title: t('agent.management.grants.saveFailed'),
      description: e?.message || '',
      color: 'error',
    })
  } finally {
    permissionSubmitting.value = false
  }
}

const submitEdit = async () => {
  if (!editForm.name.trim()) {
    toast.add({ title: t('agent.management.edit.nameRequired'), color: 'warning' })
    return
  }
  if (!editUUID.value && !editForm.key.trim()) {
    toast.add({ title: t('agent.management.createForm.keyRequired'), color: 'warning' })
    return
  }
  if (!editUUID.value && !/^[a-z0-9._-]{1,64}$/i.test(editForm.key.trim())) {
    toast.add({ title: t('agent.management.createForm.keyInvalid'), color: 'warning' })
    return
  }
  if (!editUUID.value && editForm.status === 'active' && !editForm.promptSeed.trim()) {
    toast.add({ title: t('agent.management.createForm.promptRequired'), color: 'warning' })
    return
  }
  try {
    submitting.value = true
    if (!editUUID.value) {
      await createAgent({
        key: editForm.key.trim(),
        name: editForm.name.trim(),
        description: editForm.description.trim(),
        status: editForm.status as 'draft' | 'active' | 'disabled',
        typeId: editForm.typeId.trim(),
        scene: editForm.scene.trim(),
        promptSeed: editForm.promptSeed.trim(),
        persona: editForm.persona.trim(),
        skillIds: parseCommaValues(editForm.skillIdsText),
        knowledgeBaseIds: parseCommaValues(editForm.knowledgeBaseIdsText),
      })
      toast.add({ title: t('agent.management.createForm.created'), color: 'success' })
      editOpen.value = false
      await load()
      return
    }
    await updateAgent(editUUID.value, {
      name: editForm.name.trim(),
      description: editForm.description.trim(),
      status: editForm.status,
      typeId: editForm.typeId.trim(),
      scene: editForm.scene.trim(),
      promptSeed: editForm.promptSeed.trim(),
      persona: editForm.persona.trim(),
      skillIds: parseCommaValues(editForm.skillIdsText),
      knowledgeBaseIds: parseCommaValues(editForm.knowledgeBaseIdsText),
    })
    if (dirtyGrantKeys.size) await updateAgentGrants(editUUID.value, grantPayload())
    toast.add({ title: t('agent.management.edit.updated'), color: 'success' })
    editOpen.value = false
    await load()
  } catch (e: any) {
    toast.add({ title: t(editUUID.value ? 'agent.management.edit.updateFailed' : 'agent.management.createForm.createFailed'), description: e?.message || t('common.unknown'), color: 'error' })
  } finally {
    submitting.value = false
  }
}

const loadAgentGrantState = async (agentUUID: string) => {
  const request = ++grantRequest
  try {
    grantableCapabilities.value = []
    initialGrantKeys.clear()
    grantLoading.value = true
    grantError.value = ''
    selectedGrantKeys.clear()
    dirtyGrantKeys.clear()
    const [catalog, grants] = await Promise.all([
      fetchGrantableCapabilities(),
      fetchAgentGrants(agentUUID),
    ])
    if (request !== grantRequest) return
    grantableCapabilities.value = catalog
    for (const grant of grants) {
      if (grant.status !== 'enabled' || grant.agent_uuid !== agentUUID) continue
      initialGrantKeys.add(grantKey(grant))
    }
    for (const item of catalog) {
      const key = grantKey(item)
      if (initialGrantKeys.has(key)) selectedGrantKeys.add(key)
    }
  } catch (e: any) {
    if (request === grantRequest) grantError.value = e?.message || t('agent.management.grants.loadFailed')
  } finally {
    if (request === grantRequest) grantLoading.value = false
  }
}

const resetGrantFilters = (agent: Agent) => {
  activeGrantAgent.value = agent
  grantSearch.value = ''
  grantCategoryTab.value = agentPluginID(agent) ? 'own' : 'core'
  grantPluginFilter.value = '__all__'
  grantAvailabilityFilter.value = 'all'
  grantSelectionFilter.value = 'all'
}

const agentPluginID = (agent?: Agent | null) => {
  if (!agent) return ''
  if (agent.ownerPluginId) return String(agent.ownerPluginId).trim()
  const source = String(agent.source || '').trim()
  if (source.toLowerCase().startsWith('plugin:')) return source.slice('plugin:'.length).trim()
  return ''
}

const isCoreCapabilityPlugin = (pluginID?: string) => {
  const normalized = String(pluginID || '').trim().toLowerCase()
  if (!normalized) return true
  return normalized === 'core' ||
    normalized === 'corex' ||
    normalized === 'corex.platform' ||
    normalized === 'powerx' ||
    normalized.startsWith('corex.') ||
    normalized === 'com.powerx.core' || normalized.startsWith('com.powerx.core.') ||
    normalized.startsWith('com.corex.')
}

const grantCapabilityModule = (item: AgentGrantableCapability) =>
  String(item.module || '').trim() ||
  String(item.permission_code || '').split(':')[0]?.trim() ||
  String(item.plugin_id || '').trim()

watch(categorizedGrantCapabilities, () => {
  if (grantPluginFilter.value === '__all__') return
  const exists = categorizedGrantCapabilities.value.some((item) =>
    grantCategoryTab.value === 'core'
      ? grantCapabilityModule(item) === grantPluginFilter.value
      : item.plugin_id === grantPluginFilter.value
  )
  if (!exists) {
    grantPluginFilter.value = '__all__'
  }
})

watch(grantCategoryTab, () => {
  grantPluginFilter.value = '__all__'
})

const grantKey = (item: { capability_uuid: string, capability_id: string, plugin_id?: string, permission_code: string }) =>
  JSON.stringify([item.capability_uuid, item.capability_id, item.plugin_id || '', item.permission_code])

// 所属插件只决定分组，实际勾选来自当前 Agent 的有效授权。
const isGrantBaselineLocked = (item: AgentGrantableCapability) =>
  isCoreCapabilityPlugin(item.plugin_id) && (!activeAgentPluginID.value || item.plugin_id !== activeAgentPluginID.value)

const isGrantSelected = (item: AgentGrantableCapability) =>
  isGrantBaselineLocked(item) || selectedGrantKeys.has(grantKey(item))

const setGrantSelected = (item: AgentGrantableCapability, selected: boolean) => {
  if (isGrantBaselineLocked(item) || !item.tenant_enabled || !item.agent_usable || grantLoading.value || permissionSubmitting.value) return
  const key = grantKey(item)
  if (selected) selectedGrantKeys.add(key)
  else selectedGrantKeys.delete(key)
  if (initialGrantKeys.has(key) === selected) dirtyGrantKeys.delete(key)
  else dirtyGrantKeys.set(key, selected)
}

const grantPayload = () =>
  grantableCapabilities.value
    .filter((item) => dirtyGrantKeys.has(grantKey(item)))
    .map((item) => ({
      capability_uuid: item.capability_uuid,
      permission_code: item.permission_code,
      enabled: Boolean(dirtyGrantKeys.get(grantKey(item))),
    }))

watch(
  () => visibleAgents.value.length,
  (total) => {
    const maxPage = Math.max(1, Math.ceil(total / pageSize))
    if (currentPage.value > maxPage) currentPage.value = maxPage
  }
)

watch([agentSearch, agentSourceFilter, agentStatusFilter], () => {
  activeAgentCategory.value = '__all__'
  currentPage.value = 1
})

watch(activeAgentCategory, () => {
  currentPage.value = 1
})

watch(agentCategoryFilterItems, (items) => {
  if (!items.some((item) => item.value === activeAgentCategory.value)) {
    activeAgentCategory.value = '__all__'
  }
})

onMounted(load)

const parseCommaValues = (raw: string): string[] => {
  if (!raw) return []
  const parts = raw.split(',').map((item) => item.trim()).filter(Boolean)
  return Array.from(new Set(parts))
}

const normalizeArrayText = (value: unknown): string => {
  if (!Array.isArray(value)) return ''
  return value.map((item) => String(item || '').trim()).filter(Boolean).join(',')
}
</script>
