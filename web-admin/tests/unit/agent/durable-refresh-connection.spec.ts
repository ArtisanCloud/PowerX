import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { createApp, defineComponent, ref, type App } from 'vue'
import { useDualChannelConnection, type DualChannelConnection } from '~/composables/agent/useDualChannelConnection'
import { pendingDurableRuns, savePendingDurableRun } from '~/utils/agent/pendingDurableRun'
import { plannedBusinessMeta } from '../../support/agentBusinessReply'
import { businessReplyView } from '~/utils/agent/businessReply'
import { AUTH_SESSION_KEY } from '~/utils/auth-session'

vi.mock('~/stores/envStore', () => ({ useEnvStore: () => ({ currentEnv: 'dev' }) }))
vi.mock('~/stores/user', () => ({ useUserStore: () => ({ user: { id: 1 }, currentTenantUuid: 'tenant' }) }))
vi.mock('~/stores/message', () => ({ useMessageStore: () => ({ setMessages: vi.fn(), getMessagesBySession: () => [] }) }))

const runId = '2a07c49a-02fb-45ef-b9ee-af6aa23ba132'
let app: App | undefined
let chat: DualChannelConnection
const host = document.createElement('div')
beforeEach(() => {
	vi.stubGlobal('process', { ...process, client: true })
  localStorage.clear()
	localStorage.setItem(AUTH_SESSION_KEY, JSON.stringify({version:1,status:'active',sessionId:'fixture-session',revision:1,accessToken:'test-only-token',refreshToken:'test-only-refresh',tokenType:'Bearer',expiresAt:Date.now()+60000,scope:'access',tenantUuid:'tenant'}))
  localStorage.setItem('access_token', 'test-only-token')
  localStorage.setItem('px_current_tenant_uuid', 'tenant')
  vi.stubGlobal('useRuntimeConfig', () => ({ public: { apiBase: 'http://core/api/v1' } }))
  vi.stubGlobal('useI18n', () => ({ t: (key: string) => key }))
  vi.stubGlobal('WebSocket', class { constructor() { throw new Error('probe disabled in unit test') } })
})
afterEach(() => { app?.unmount(); app = undefined; vi.unstubAllGlobals() })
const mount = () => {
  app = createApp(defineComponent({ setup() { chat = useDualChannelConnection(ref('marketing'), ref('42')); return () => null } }))
  app.mount(host)
}

it('restores a verified assessment over the final SSE event without submitting another prompt', async () => {
  const pending = { runId, agentId: 'marketing', sessionId: '42', updatedAt: Date.now() }
  savePendingDurableRun(localStorage, '1:tenant:dev', pending)
  const meta = plannedBusinessMeta([['dataConflict', 'review']])
  const coverage = [{ role: 'requirement', stage: 'conflict', result: 'unused', earlier: false, optional: false }]
  const { business_reply, response_envelope, ...metadata } = meta
  const payload = { success: true, metadata, data: {
    content: '规则冲突', business_reply: { ...business_reply, coverage }, response_envelope,
  } }
  const calls: URL[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    const parsed = new URL(url)
    if (parsed.searchParams.has('probe')) return new Response(': connected\n\n')
    calls.push(parsed)
    return new Response('event: meta\ndata: ' + JSON.stringify({ durable_run: true, run_id: runId, session_id: '42', message_id: '9' }) +
      '\n\nevent: final\ndata: ' + JSON.stringify(payload) + '\n\n')
  }))
  mount()
  chat.messages.value = [{ id: 9, role: 'user', content: '历史输入', done: true }]
  await chat.resumePendingRun()
  await chat.resumePendingRun()
  const answers = chat.messages.value.filter(message => message.role === 'assistant')
  expect(answers).toHaveLength(1)
  expect(businessReplyView(answers[0]?.meta ?? {}, key => key)?.coverage).toEqual(coverage)
  expect(calls).toHaveLength(1)
  expect(calls[0]?.searchParams.has('q')).toBe(false)
})

it('rebuilds from an accepted checkpoint, resumes without q, and renders exactly one result', async () => {
  savePendingDurableRun(localStorage, '1:tenant:dev', { runId, agentId: 'marketing', sessionId: '42', updatedAt: Date.now() })
  const requests: URL[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    const parsed = new URL(url); requests.push(parsed)
    const body = parsed.searchParams.has('probe') ? ': connected\n\n' :
      `event: meta\ndata: ${JSON.stringify({ durable_run: true, run_id: runId, session_id: '42', message_id: '9' })}\n\nid: 1\nevent: agent_run.task_status\ndata: ${JSON.stringify({ run_id: runId, payload: { task_id: 'analysis', status: 'completed' } })}\n\nevent: final\ndata: ${JSON.stringify({ success: true, data: { content: '营销复盘结果' } })}\n\n`
    return new Response(new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode(body)); controller.close() } }), { status: 200 })
  }))
  mount()
  chat.messages.value = [{ id: 9, role: 'user', content: '历史输入', done: true }]
  await chat.resumePendingRun()
  const resumed = requests.filter((url) => !url.searchParams.has('probe'))
  expect(resumed).toHaveLength(1)
  expect(resumed[0]!.searchParams.get('run_id')).toBe(runId)
  expect(resumed[0]!.searchParams.has('q')).toBe(false)
  expect(resumed[0]!.searchParams.has('client_msg_id')).toBe(false)
  expect(chat.messages.value.filter((message) => message.role === 'user')).toHaveLength(1)
  const answers = chat.messages.value.filter((message) => message.role === 'assistant')
  expect(answers).toHaveLength(1)
  expect(answers[0].content).toBe('营销复盘结果')
  expect(chat.isGenerating.value).toBe(false)
  expect(pendingDurableRuns(localStorage, '1:tenant:dev')).toEqual([])
})

it.each([
  { status: 'completed', fragmented: false },
  { status: 'failed', fragmented: false },
  { status: 'completed', fragmented: true },
  { status: 'failed', fragmented: true },
])('keeps one assistant for the real final → ended → end sequence ($status, fragmented=$fragmented)', async ({ status, fragmented }) => {
  if (!fragmented) savePendingDurableRun(localStorage, '1:tenant:dev', { runId, agentId: 'marketing', sessionId: '42', updatedAt: Date.now() })
  const success = status === 'completed'
  const envelope = {
    schema: 'powerx.agent.response/v4', kind: 'analysis', outcome: 'needs_action',
    presentation: { reported: [], computed: [], conflicts: [], hypotheses: [], gaps: ['复购客户数'], actions: ['补充客户数'] },
  }
  const task = { task_id: 'analysis', status }
  const frame = (event: string, data: unknown) => `event: ${event}\ndata: ${JSON.stringify(data)}\n\n`
  const body = [
    frame('meta', { durable_run: true, run_id: runId, session_id: '42', message_id: '9' }),
    frame('agent_run.task_status', { run_id: runId, payload: { ...task, status: 'running' } }),
    frame('meta', { assistant_message_id: 10, run_id: runId }),
    frame('final', {
      success,
      data: { content: success ? '' : '本轮执行未完成，请查看运行追踪。', ...(success ? { response_envelope: envelope } : {}) },
      metadata: { run_id: runId, status, run_state: { tasks: [task], ended: true, status } },
    }),
    frame('agent_run.ended', { run_id: runId, payload: { status, success } }),
    frame('end', { success }),
  ].join('')
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    if (new URL(url).searchParams.has('probe')) return new Response(': connected\n\n')
    const split = body.indexOf('event: final') + 10
    const tail = body.indexOf('event: agent_run.ended')
    const chunks = fragmented ? [body.slice(0, split), body.slice(split, tail), body.slice(tail)] : [body]
    return new Response(new ReadableStream({ start(controller) {
      for (const chunk of chunks) controller.enqueue(new TextEncoder().encode(chunk))
      controller.close()
    } }))
  }))
  mount()
  if (fragmented) await chat.sendMessage('营销复盘问题')
  else {
    chat.messages.value = [{ id: 9, role: 'user', content: '历史输入', done: true }]
    await chat.resumePendingRun()
  }
  await vi.waitFor(() => expect(chat.isGenerating.value).toBe(false))
  const answers = chat.messages.value.filter(message => message.role === 'assistant')
  expect(answers).toHaveLength(1)
  expect(answers[0].meta?.runState).toMatchObject({ ended: true, status, tasks: [task] })
  expect(answers[0]).toMatchObject({ done: true, isThinking: false, isStreaming: false, isError: !success })
  if (success) expect(answers[0].meta?.responseEnvelope).toEqual(envelope)
  else expect(answers[0].content).toBe('本轮执行未完成，请查看运行追踪。')
  expect(pendingDurableRuns(localStorage, '1:tenant:dev')).toEqual([])
})

it('uses an already persisted final message without creating another subscription', async () => {
  savePendingDurableRun(localStorage, '1:tenant:dev', { runId, agentId: 'marketing', sessionId: '42', updatedAt: Date.now() })
  const fetchMock = vi.fn(async () => new Response(': connected\n\n'))
  vi.stubGlobal('fetch', fetchMock)
  mount()
  chat.messages.value = [{ id: 10, role: 'assistant', content: '已完成', meta: { run_id: runId } }]
  await chat.resumePendingRun()
  expect(fetchMock.mock.calls.filter(([url]: any[]) => !new URL(url).searchParams.has('probe'))).toHaveLength(0)
  expect(chat.messages.value).toHaveLength(1)
  expect(pendingDurableRuns(localStorage, '1:tenant:dev')).toEqual([])
})

it('creates a distinct admission key on each explicit retry and replaces the old Run trace', async () => {
  const requests: URL[] = []
  let attempts = 0
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    const parsed = new URL(url)
    if (parsed.searchParams.has('probe')) return new Response(': connected\n\n')
    requests.push(parsed)
    attempts++
    const nextRun = attempts === 1 ? runId : '4acb2efc-c4b9-4fba-9027-6577bcc4aeb9'
    const body = `event: meta\ndata: ${JSON.stringify({ durable_run: true, run_id: nextRun, session_id: '42', message_id: '9' })}\n\nevent: final\ndata: ${JSON.stringify({ success: true, data: { content: '本次结果' } })}\n\n`
    return new Response(new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode(body)); controller.close() } }))
  }))
  mount()
  chat.messages.value = [
    { id: 9, role: 'user', content: '复盘原问题', done: true },
    { id: 10, role: 'assistant', content: '旧失败', isError: true, meta: { trace: { run_id: 'old-run', trace_id: 'old-trace' } } },
  ]
  await chat.regenerateFrom(9, 'chat', undefined, { team_id: '3', client_msg_id: 'old-key' })
  await chat.regenerateFrom(9, 'chat', undefined, { team_id: '3', client_msg_id: 'old-key' })
  expect(requests).toHaveLength(2)
  const keys = requests.map(url => url.searchParams.get('client_msg_id'))
  expect(keys[0]).toMatch(/^retry_/)
  expect(keys[1]).toMatch(/^retry_/)
  expect(keys[0]).not.toBe(keys[1])
  for (const url of requests) {
    expect(url.searchParams.get('regen_from_message_id')).toBe('9')
    expect(url.searchParams.get('team_id')).toBe('3')
    expect(url.searchParams.has('run_id')).toBe(false)
  }
  expect(chat.messages.value.filter(message => message.role === 'user')).toHaveLength(1)
  const answers = chat.messages.value.filter(message => message.role === 'assistant')
  expect(answers).toHaveLength(1)
  expect(answers[0].meta?.trace?.run_id).toBe('4acb2efc-c4b9-4fba-9027-6577bcc4aeb9')
  expect(answers[0].meta?.trace?.trace_id).not.toBe('old-trace')
  expect(chat.isGenerating.value).toBe(false)
})

it('stops thinking and clears the checkpoint when a failed historical Run has no final message', async () => {
  savePendingDurableRun(localStorage, '1:tenant:dev', { runId, agentId: 'marketing', sessionId: '42', updatedAt: Date.now() })
  const requests: URL[] = []
  vi.stubGlobal('fetch', vi.fn(async (url: string) => {
    const parsed = new URL(url)
    if (parsed.searchParams.has('probe')) return new Response(': connected\n\n')
    requests.push(parsed)
    const body = `event: meta\ndata: ${JSON.stringify({ durable_run: true, run_id: runId, session_id: '42' })}\n\nevent: agent_run.task_status\ndata: ${JSON.stringify({ run_id: runId, payload: { task_id: 'plan', status: 'failed' } })}\n\nevent: agent_run.ended\ndata: ${JSON.stringify({ run_id: runId, payload: { status: 'failed', success: false } })}\n\nevent: end\ndata: {"success":false}\n\n`
    return new Response(new ReadableStream({ start(controller) { controller.enqueue(new TextEncoder().encode(body)); controller.close() } }))
  }))
  mount()
  chat.messages.value = [{ id: 9, role: 'user', content: '原问题', done: true }]
  await chat.resumePendingRun()
  expect(requests).toHaveLength(1)
  expect(chat.isGenerating.value).toBe(false)
  const answer = chat.messages.value.find(message => message.role === 'assistant')!
  expect(answer.isThinking).toBe(false)
  expect(answer.isStreaming).toBe(false)
  expect(answer.done).toBe(true)
  expect(answer.isError).toBe(true)
  expect(answer.meta?.runState?.ended).toBe(true)
  expect(pendingDurableRuns(localStorage, '1:tenant:dev')).toEqual([])
  await chat.resumePendingRun()
  expect(requests).toHaveLength(1)
})
