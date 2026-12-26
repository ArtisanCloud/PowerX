import { ref, shallowRef, onBeforeUnmount, computed } from "vue";
import {
  useAIProtocolService,
  isTerminal,
  type Trial,
  type TrialTask,
} from "~/composables/api/services/aiProtocolService";
import { protocolError } from "~/utils/ai-protocols";

function responseStatus(error: unknown) {
  const e = error as {
    status?: number;
    statusCode?: number;
    response?: { status?: number };
  };
  return Number(e?.status || e?.statusCode || e?.response?.status || 0);
}
function reconnectDelay(ms: number, signal: AbortSignal) {
  return new Promise<void>((resolve) => {
    const finish = () => {
      clearTimeout(timer);
      signal.removeEventListener("abort", finish);
      resolve();
    };
    const timer = setTimeout(finish, ms);
    signal.addEventListener("abort", finish, { once: true });
  });
}

export function useImageTrial(completed: () => void) {
  const service = useAIProtocolService();
  const request = new AbortController();
  const task = shallowRef<TrialTask>();
  const pending = shallowRef<Trial>();
  const status = ref<
    "idle" | "connecting" | "subscribed" | "reconnecting" | "disconnected"
  >("idle");
  const failure = shallowRef<unknown>();
  const sending = ref(false);
  const active = computed(() => !!task.value && !isTerminal(task.value));
  let subscription: AbortController | undefined;
  const watchTask = async (id: string) => {
    subscription?.abort();
    subscription = new AbortController();
    const { signal } = subscription;
    status.value = "connecting";
    failure.value = undefined;
    let failures = 0;
    while (!signal.aborted) {
      try {
        await service.subscribe(
          id,
          task.value?.task_uuid === id ? task.value.revision : 0,
          signal,
          (state) => {
            if (signal.aborted) return;
            if (
              task.value?.task_uuid === id &&
              state.revision < task.value.revision
            )
              return;
            if (
              task.value?.task_uuid === id &&
              state.model_key !== task.value.model_key
            )
              throw new Error("AI_PROTOCOL_RESPONSE_INVALID");
            if (!task.value || state.revision > task.value.revision)
              failures = 0;
            task.value = state;
            status.value = isTerminal(state) ? "idle" : "subscribed";
            failure.value = undefined;
            if (isTerminal(state)) completed();
          },
        );
        return;
      } catch (err) {
        if (signal.aborted) return;
        const code = protocolError(err).code;
        if (
          [
            "AI_EVENT_ACCESS_REVOKED",
            "AI_PROTOCOL_RESPONSE_INVALID",
            "AI_FORBIDDEN",
            "AI_TASK_NOT_FOUND",
          ].includes(code) ||
          [401, 403, 404].includes(responseStatus(err)) ||
          failures >= 4
        ) {
          status.value = "disconnected";
          failure.value = err;
          return;
        }
        status.value = "reconnecting";
        await reconnectDelay(500 * 2 ** failures++, signal);
      }
    }
  };
  const submit = async (input: Trial) => {
    if (
      sending.value ||
      active.value ||
      status.value !== "idle" ||
      request.signal.aborted
    )
      return;
    // After a lost acknowledgement, only the previously confirmed object may be replayed.
    if (pending.value && pending.value !== input) return;
    task.value = undefined;
    sending.value = true;
    failure.value = undefined;
    pending.value = input;
    try {
      const next = await service.submit(input, request.signal);
      if (request.signal.aborted) return;
      task.value = next;
      pending.value = undefined;
      if (isTerminal(next)) completed();
      else void watchTask(next.task_uuid);
    } catch (err) {
      if (request.signal.aborted) return;
      failure.value = err;
      const statusCode = responseStatus(err);
      // Keep the identical request for a lost response or enqueue-pending outcome.
      if (statusCode >= 400 && statusCode < 500 && statusCode !== 408)
        pending.value = undefined;
    } finally {
      sending.value = false;
    }
  };
  const reconnect = (id: string) => {
    if (id && !request.signal.aborted) void watchTask(id);
  };
  onBeforeUnmount(() => {
    request.abort();
    subscription?.abort();
    pending.value = undefined;
  });
  return {
    task,
    sending,
    pending,
    failure,
    status,
    active,
    reconnect,
    submit,
    signal: request.signal,
  };
}
