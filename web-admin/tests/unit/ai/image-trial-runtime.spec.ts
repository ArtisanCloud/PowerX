import { mount } from "@vue/test-utils";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defineComponent } from "vue";
import { useImageTrial } from "~/composables/useImageTrial";
import type {
  Trial,
  TrialTask,
} from "~/composables/api/services/aiProtocolService";

const api = vi.hoisted(() => ({
  submit: vi.fn(),
  subscribe: vi.fn(),
  task: vi.fn(),
}));
vi.mock("~/composables/api/services/aiProtocolService", async (original) => ({
  ...(await original<
    typeof import("~/composables/api/services/aiProtocolService")
  >()),
  useAIProtocolService: () => api,
}));

const input: Trial = {
  env: "dev",
  kind: "text_to_image",
  binding_uuid: "11111111-1111-4111-8111-111111111111",
  config_digest: "a".repeat(64),
  model_key: "openai/fixture",
  idempotency_key: "22222222-2222-4222-8222-222222222222",
  confirm_cost: true,
  inputs: [{ type: "text", content: "blue" }],
};
const queued: TrialTask = {
  contract_version: 2,
  task_uuid: "33333333-3333-4333-8333-333333333333",
  model_key: input.model_key,
  capability: "image_generation",
  revision: 1,
  status: "queued",
};
const done: TrialTask = { ...queued, revision: 3, status: "succeeded" };
function runtime() {
  const sync = vi.fn();
  let trial!: ReturnType<typeof useImageTrial>;
  const wrapper = mount(
    defineComponent({
      setup() {
        trial = useImageTrial(sync);
        return () => null;
      },
    }),
  );
  return { trial, sync, unmount: () => wrapper.unmount() };
}

describe("image trial delivery and recovery", () => {
  beforeEach(() => {
    vi.useFakeTimers();
    vi.resetAllMocks();
  });
  afterEach(() => vi.useRealTimers());
  it("never submits a new key after losing the acknowledgement", async () => {
    const { trial, sync, unmount } = runtime();
    api.submit
      .mockRejectedValueOnce(new Error("network"))
      .mockResolvedValueOnce(done);
    await trial.submit(input);
    expect(trial.pending.value).toBe(input);
    await vi.advanceTimersByTimeAsync(60000);
    await trial.submit({ ...input, idempotency_key: "another" });
    expect(api.submit).toHaveBeenCalledTimes(1);
    await trial.submit(trial.pending.value!);
    expect(api.submit.mock.calls[1]![0]).toBe(input);
    expect(trial.pending.value).toBeUndefined();
    expect(sync).toHaveBeenCalledTimes(1);
    expect(api.subscribe).not.toHaveBeenCalled();
    expect(api.task).not.toHaveBeenCalled();
    unmount();
  });
  it("resumes SSE from the last revision and does not poll the task or resubmit", async () => {
    const { trial, sync, unmount } = runtime();
    api.submit.mockResolvedValueOnce(queued);
    api.subscribe
      .mockImplementationOnce(async (_id, _r, _signal, update) => {
        update({ ...queued, revision: 2, status: "running" });
        throw new Error("AI_EVENT_RECONNECT");
      })
      .mockImplementationOnce(async (_id, _r, _signal, update) => {
        update(done);
      });
    await trial.submit(input);
    await vi.advanceTimersByTimeAsync(499);
    expect(api.subscribe).toHaveBeenCalledTimes(1);
    expect(trial.status.value).toBe("reconnecting");
    await trial.submit(input);
    await vi.advanceTimersByTimeAsync(1);
    expect(api.subscribe.mock.calls[1]!.slice(0, 2)).toEqual([
      queued.task_uuid,
      2,
    ]);
    expect(trial.task.value).toEqual(done);
    expect(sync).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(60000);
    expect(api.subscribe).toHaveBeenCalledTimes(2);
    expect(api.submit).toHaveBeenCalledTimes(1);
    expect(api.task).not.toHaveBeenCalled();
    unmount();
  });
  it("bounds retries, retains the original task and stops old subscriptions on exit", async () => {
    const { trial, sync, unmount } = runtime();
    api.submit.mockResolvedValueOnce(queued);
    api.subscribe.mockRejectedValue(new Error("network"));
    await trial.submit(input);
    await vi.advanceTimersByTimeAsync(60000);
    expect(api.subscribe).toHaveBeenCalledTimes(5);
    expect(trial.status.value).toBe("disconnected");
    expect(trial.task.value).toEqual(queued);
    expect(api.task).not.toHaveBeenCalled();
    trial.reconnect(queued.task_uuid);
    const [, , signal, update] = api.subscribe.mock.calls[5]!;
    unmount();
    expect(signal.aborted).toBe(true);
    expect(trial.signal.aborted).toBe(true);
    update(done);
    await vi.advanceTimersByTimeAsync(60000);
    expect(api.subscribe).toHaveBeenCalledTimes(6);
    expect(sync).not.toHaveBeenCalled();
  });
  it("leaves rejected drafts editable and stops event retries on access loss", async () => {
    const { trial, unmount } = runtime();
    api.submit
      .mockRejectedValueOnce({ statusCode: 422 })
      .mockResolvedValueOnce(queued);
    api.subscribe.mockRejectedValue({ response: { status: 403 } });
    await trial.submit(input);
    expect(trial.pending.value).toBeUndefined();
    await trial.submit(input);
    await vi.advanceTimersByTimeAsync(60000);
    expect(trial.status.value).toBe("disconnected");
    expect(api.subscribe).toHaveBeenCalledTimes(1);
    expect(api.task).not.toHaveBeenCalled();
    unmount();
  });
});
