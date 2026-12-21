<script setup lang="ts">
import { computed, nextTick, ref, watch } from "vue";
import MessageItem from "./MessageItem.vue";
import {
  useChatSessions,
  type ChatSession,
} from "~/composables/agent/useChatSessions";
import type { ChatMessage } from "~/types/message";
import { findPreviousPersistedUserMessageId } from "~/utils/agent/messageActions";

const props = defineProps<{
  agentId: string;
  agentName?: string;
  tenantUuid: string;
}>();
const { t } = useI18n();
const open = ref(false);
const history = useChatSessions({
  scope: ref({ sessionType: "legacy" } as const),
  activateScope: false,
});
const sessions = computed(() => history.sessionsByAgent.value[props.agentId] || []);
const search = ref("");
const results = computed(() => {
  const term = search.value.trim().toLowerCase();
  return sessions.value.filter((s) =>
    [s.title, s.lastMessage].some((text) =>
      (text || "").toLowerCase().includes(term),
    ),
  );
});
const selected = ref<ChatSession | null>(null);
const messages = ref<ChatMessage[]>([]);
const loading = ref(false);
const failed = ref(false);
const trigger = ref<HTMLButtonElement>();
const back = ref<HTMLButtonElement>();
let previous: HTMLElement | null = null;
let request = 0;

// The dialog owns its selection. Never select an agent or session in the live chat.
async function load(session: ChatSession | null) {
  const id = ++request;
  selected.value = session;
  messages.value = [];
  failed.value = false;
  loading.value = true;
  try {
    if (!session) {
      await history.listSessions(props.agentId, true);
      return;
    }
    const items = await history.loadSessionMessages(session.id, true);
    if (id !== request) return;
    messages.value = items.map((item) => ({
      ...item,
      id: String(item.id),
      timestamp: new Date(item.timestamp),
      role: item.role === "tool" || item.role === "summary" ? "system" : item.role,
    }));
  } catch {
    if (id === request) failed.value = true;
  } finally {
    if (id === request) loading.value = false;
  }
}

watch(open, (value) => {
  if (value) {
    search.value = "";
    void load(null);
  } else {
    request++;
    previous = null;
  }
});

function select(session: ChatSession, event: MouseEvent) {
  previous = event.currentTarget as HTMLElement;
  void load(session);
  nextTick(() => back.value?.focus());
}

function returnToList() {
  request++;
  selected.value = null;
  failed.value = false;
  loading.value = false;
  nextTick(() => previous?.focus());
}

function restoreFocus() {
  if (!open.value) trigger.value?.focus({ preventScroll: true });
}
</script>

<template>
  <UModal
    v-model:open="open"
    :title="t('agent.chat.legacyReadOnlyTitle')"
    :description="t('agent.chat.legacyReadOnlyDescription')"
    :close="{ 'aria-label': t('common.close') }"
    @after:leave="restoreFocus"
    :ui="{
      content: 'w-[calc(100vw-1.5rem)] max-w-5xl max-h-[90dvh]',
      body: 'flex min-h-0 h-[65dvh] p-0 sm:p-0 overflow-hidden',
    }"
  >
    <button
      ref="trigger"
      type="button"
      :title="t('agent.chat.legacyReadOnlyTitle')"
      class="inline-flex min-h-8 items-center gap-1 rounded-md px-2 text-xs text-muted hover:bg-elevated hover:text-highlighted focus-visible:ring-2 focus-visible:ring-primary"
    >
      <UIcon name="i-heroicons-clock" class="size-3.5" aria-hidden="true" />
      {{ t("agent.chat.legacySessions") }}
    </button>
    <template #body>
      <div
        v-if="!selected && loading"
        role="status"
        class="w-full space-y-2 p-4"
      >
        <USkeleton v-for="n in 3" :key="n" class="h-10" />
      </div>
      <div
        v-else-if="!selected && failed"
        role="alert"
        class="m-auto space-y-3 p-4 text-center text-sm"
      >
        <p>{{ t("agent.chat.errors.loadSessionsFailed") }}</p>
        <UButton variant="outline" @click="load(null)">
          {{ t("common.retry") }}
        </UButton>
      </div>
      <p
        v-else-if="!sessions.length"
        role="status"
        class="m-auto p-4 text-sm text-muted"
      >
        {{ t("agent.chat.legacyEmpty") }}
      </p>
      <div
        v-else
        class="min-w-0 w-full flex-col md:flex md:w-64 md:shrink-0 md:border-r md:border-default"
        :class="selected ? 'hidden' : 'flex'"
      >
        <UInput
          v-model="search"
          :placeholder="t('agent.selector.searchSessions')"
          :aria-label="t('agent.selector.searchSessions')"
          icon="i-heroicons-magnifying-glass"
          class="m-3"
          type="search"
        />
        <div class="min-h-0 overflow-y-auto px-2 pb-2">
          <p v-if="!results.length" role="status" class="p-3 text-sm text-muted">
            {{ t("agent.chat.legacyNoMatch") }}
          </p>
          <button
            v-for="session in results"
            :key="session.id"
            type="button"
            :aria-current="selected?.id === session.id ? 'true' : undefined"
            class="block w-full rounded-md px-3 py-2.5 text-start text-sm break-words hover:bg-elevated focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-primary"
            :class="selected?.id === session.id ? 'bg-primary/10 text-primary' : 'text-default'"
            @click="select(session, $event)"
          >
            {{ session.title || t("agent.chat.untitledSession") }}
          </button>
        </div>
      </div>
      <div v-if="selected" class="flex min-w-0 flex-1 flex-col">
        <div class="flex items-center gap-2 border-b border-default px-4 py-3">
          <button
            ref="back"
            type="button"
            class="flex shrink-0 items-center gap-1 rounded py-1 text-sm text-primary md:hidden"
            @click="returnToList"
          >
            <UIcon name="i-heroicons-arrow-left" />
            {{ t("agent.chat.legacyBack") }}
          </button>
          <h3 class="truncate text-sm font-medium">{{ selected.title }}</h3>
        </div>
        <div :key="selected.id" class="min-h-0 flex-1 space-y-4 overflow-y-auto p-4">
          <USkeleton v-if="loading" class="h-14" role="status" />
          <div v-else-if="failed" role="alert" class="text-sm">
            <p>{{ t("agent.chat.errors.loadMessagesFailed") }}</p>
            <UButton class="mt-2" variant="outline" @click="load(selected)">
              {{ t("common.retry") }}
            </UButton>
          </div>
          <p v-else-if="!messages.length" role="status" class="text-sm text-muted">
            {{ t("agent.chat.legacyNoMessages") }}
          </p>
          <template v-else>
            <MessageItem
              v-for="message in messages"
              :key="message.id"
              read-only
              :message="message"
              :agent-name="agentName"
              :fallback-trace-tenant-uuid="tenantUuid"
              :fallback-trace-session-id="selected.id"
              :fallback-trace-message-id="findPreviousPersistedUserMessageId(messages, message.id) ?? undefined"
            />
          </template>
        </div>
      </div>
      <p
        v-else-if="!loading && !failed && results.length"
        class="hidden flex-1 items-center justify-center p-4 text-sm text-muted md:flex"
      >
        {{ t("agent.chat.legacyPick") }}
      </p>
    </template>
  </UModal>
</template>
