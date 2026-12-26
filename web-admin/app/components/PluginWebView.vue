<script setup lang="ts">
import { ref, computed, onMounted, onBeforeUnmount, watch, nextTick } from "vue";
import { usePluginBridge } from '~/composables/usePluginBridge'
import { isAuthSessionCurrent, readAuthSession } from '~/utils/auth-session'

const { prepareFrame, recoverFrameAuth, register, unregister, navigateFrame } = usePluginBridge()
// Document requests need the host cookie before Vue mounts or reloads the iframe.
prepareFrame()
const { t } = useI18n()
const frameInstanceId = ref('')

type TrustLevel = "trusted" | "untrusted";

const props = withDefaults(
  defineProps<{
    src: string | { href: string } // e.g. /_p/com.powerx.demo.hello_world/admin/
    trust?: TrustLevel;            // 'trusted' => same-origin 测量; 'untrusted' => 强沙箱
    min?: number;                  // 最小高度 px
    max?: number;                  // 最大高度 px
    viewOffset?: number;           // 视口高度模式减去的顶部/头部高度(px)
    autoResize?: boolean;          // 是否按 iframe 内容高度自适应
    constrainToViewport?: boolean; // 固定为宿主可视高度，滚动交给 iframe 内部
    title?: string;
    pluginId: string
    instanceId?: string
    navigatePath?: string
    requestHostNavigation?: (path: string) => Promise<void>
  }>(),
  {
    title: undefined,
    instanceId: undefined,
    navigatePath: undefined,
    requestHostNavigation: undefined,
    trust: "trusted",
    min: 400,
    max: 4096,
    viewOffset: 0,
    autoResize: true,
    constrainToViewport: false,
  }
);

// 从 nuxt.config.ts -> runtimeConfig.public.upstream 读取后端基址
const runtimeConfig = useRuntimeConfig()
const upstream = typeof runtimeConfig.public.upstream === 'string'
  ? runtimeConfig.public.upstream
  : 'http://127.0.0.1:8077'
const route = useRoute()

const debugEnabled = computed(() => {
  const q = route.query.px_debug
  if (q === "1" || q === "true") return true
  if (q === "0" || q === "false") return false
  const flag = runtimeConfig.public.pluginConsoleDebug
  return flag === true || flag === "true"
})

/**
 * 可信模式：
 *  - 不设置 sandbox（同源受信任插件），避免浏览器对 allow-same-origin+allow-scripts 的警告
 * 不可信模式：
 *  - 去掉 same-origin，无法读内部文档，降级为“填满视口”，iframe 自身滚动
 */
const sandbox = computed(() =>
  props.trust === "trusted"
    ? undefined
    : "allow-scripts allow-forms allow-popups allow-downloads"
);

const iframeRef = ref<HTMLIFrameElement|null>(null)
const loading = ref(true);
const error = ref<string | null>(null);
const height = ref<number>(props.min);
const canMeasure = ref<boolean>(false); // 是否能同域测量
const retryNonce = ref(0);
const retryAttempts = ref(0);
let authRecoveryAttempts = 0;
let authRecoveryGeneration = 0;
let ro: ResizeObserver | null = null;
let pollTimer: ReturnType<typeof setInterval> | null = null;
let retryTimer: ReturnType<typeof setTimeout> | null = null;

function getViewportAvailableHeight() {
  const vh = Math.max(document.documentElement.clientHeight, window.innerHeight || 0);
  const iframeTop = iframeRef.value?.getBoundingClientRect().top || 0;
  const main = iframeRef.value?.closest("main") as HTMLElement | null;
  const mainBottom = main?.getBoundingClientRect().bottom || vh;
  const availableByContainer = Math.floor(mainBottom - iframeTop - (props.viewOffset || 0));
  const availableByViewport = Math.floor(vh - iframeTop - (props.viewOffset || 0));
  const candidates = [availableByContainer, availableByViewport].filter((value) => Number.isFinite(value) && value > 0);
  return candidates.length ? Math.min(...candidates) : props.max;
}

function clamp(h: number, constrainToViewport = false) {
  const maxHeight = constrainToViewport
    ? Math.min(props.max, getViewportAvailableHeight())
    : props.max;
  return Math.max(props.min, Math.min(maxHeight, h));
}

/** 视口填充（降级方案）：用 100vh 减去可选偏移 */
function applyViewportFill() {
  height.value = clamp(getViewportAvailableHeight(), true);
}

// 只让 html 作为 iframe 文档的滚动容器：body 若也设 overflow:auto 会成为一个不可滚动的滚动容器，
// 新版 Chrome 会对它应用 overscroll-behavior:contain，滚轮落在 body 上既滚不动也无法传给 html（拖滚动条正常）。
function ensureIframeDocumentScroll(doc: Document) {
  doc.documentElement.style.overflowY = "auto";
  doc.documentElement.style.overflowX = "hidden";
  doc.documentElement.style.overscrollBehavior = "contain";
}

function measureDocumentContentHeight(doc: Document) {
  const body = doc.body;
  const root = doc.documentElement;
  const scrollY = doc.defaultView?.scrollY || 0;

  let contentBottom = 0;
  for (const child of Array.from(body.children)) {
    const rect = child.getBoundingClientRect();
    contentBottom = Math.max(contentBottom, rect.bottom + scrollY);
  }

  // scrollHeight/clientHeight 会受 iframe 当前 viewport 影响，只作为空文档兜底。
  if (contentBottom > 0) {
    return Math.ceil(contentBottom);
  }

  return Math.max(body.scrollHeight, root.scrollHeight, props.min);
}

/** 同域测量：读取 iframe 内文档高度 */
function measureOnce() {
  if (!iframeRef.value) return;
  if (!props.autoResize) {
    canMeasure.value = false;
    applyViewportFill();
    return;
  }
  try {
    const win = iframeRef.value.contentWindow;
    const doc = win?.document;
    if (!win || !doc) throw new Error("no access");

    // 访问成功 => 确认是可测量
    canMeasure.value = true;

    if (props.constrainToViewport) {
      ensureIframeDocumentScroll(doc);
      applyViewportFill();
      return;
    }

    const h = measureDocumentContentHeight(doc);

    height.value = clamp(h || props.min, false);
  } catch {
    // 跨域/被 CSP 限制等 => 降级
    canMeasure.value = false;
    applyViewportFill();
  }
}

/** 持续观察：同域时用 ResizeObserver + 兜底轮询 */
function setObservers() {
  clearObservers();

  if (props.constrainToViewport || !props.autoResize || !canMeasure.value) {
    // 跨域降级：监听窗口尺寸变化，更新视口填充高度
    window.addEventListener("resize", applyViewportFill);
    applyViewportFill();
    return;
  }

  try {
    const doc = iframeRef.value!.contentWindow!.document;
    ro = new ResizeObserver(() => measureOnce());
    ro.observe(doc.documentElement);
    ro.observe(doc.body);

    // 兜底：某些渲染变化不触发 ResizeObserver，定时再测一次
    pollTimer = setInterval(measureOnce, 800);
  } catch {
    canMeasure.value = false;
    applyViewportFill();
  }
}

function clearObservers() {
  if (ro) {
    ro.disconnect();
    ro = null;
  }
  if (pollTimer) {
    clearInterval(pollTimer);
    pollTimer = null;
  }
  window.removeEventListener("resize", applyViewportFill);
}

function clearRetryTimer() {
  if (retryTimer) {
    clearTimeout(retryTimer);
    retryTimer = null;
  }
}

function iframeShowsAdminNotReady() {
  try {
    const text = iframeRef.value?.contentWindow?.document?.body?.innerText || "";
    return text.includes("PLUGIN_ADMIN_UPSTREAM_NOT_READY") ||
      text.includes("plugin admin upstream not ready");
  } catch {
    return false;
  }
}

function scheduleAdminReadyRetry() {
  if (retryAttempts.value >= 12) {
    loading.value = false;
    clearRetryTimer();
    error.value = 'PLUGIN_ADMIN_UPSTREAM_NOT_READY';
    unregister(iframeRef.value);
    return;
  }
  retryAttempts.value += 1;
  loading.value = true;
  error.value = null;
  clearRetryTimer();
  retryTimer = setTimeout(() => {
    retryNonce.value += 1;
  }, 1000);
}

async function onLoad() {
  let rejectedDocument = false;
  try {
    const body = iframeRef.value?.contentWindow?.document?.body;
    rejectedDocument = body?.getAttribute?.('data-powerx-plugin-frame-error') === 'PLUGIN_FRAME_AUTH_REQUIRED';
  } catch {
    // A cross-origin document cannot expose a checked load error to the host.
  }
  if (rejectedDocument) {
    await recoverRejectedDocument();
    return;
  }
  if (iframeShowsAdminNotReady()) {
    scheduleAdminReadyRetry();
    applyViewportFill();
    return;
  }
  clearRetryTimer();
  await nextTick();
  silenceIframeBridgeLogsIfNeeded();
  measureOnce();
  setObservers();
}

async function recoverRejectedDocument() {
  clearRetryTimer();
  clearObservers();
  unregister(iframeRef.value);
  const generation = ++authRecoveryGeneration;
  const frame = iframeRef.value;
  const current = () => generation === authRecoveryGeneration && frame === iframeRef.value;
  let code = 'PLUGIN_FRAME_AUTH_REQUIRED';
  if (authRecoveryAttempts === 0) {
    authRecoveryAttempts += 1;
    loading.value = true; error.value = null;
    try {
      const stamp = await recoverFrameAuth();
      if (!current()) return;
      if (stamp && isAuthSessionCurrent(stamp)) {
        retryNonce.value += 1;
        registerFrame();
        return;
      }
    } catch (cause) {
      if (!current()) return;
      if (!(cause && typeof cause === 'object' && 'code' in cause && cause.code === 'AUTH_SESSION_CHANGED')) {
        code = 'PLUGIN_HOST_AUTH_UNAVAILABLE';
      }
    }
  }
  if (readAuthSession()?.status !== 'active') code = 'PLUGIN_AUTH_REQUIRED';
  loading.value = false;
  error.value = code;
  applyViewportFill();
}

function onError() {
  loading.value = false;
  error.value = 'PLUGIN_FRAME_LOAD_FAILED';
  // 出错也给个可用高度，避免空白
  applyViewportFill();
}

/** 归一化 src
 * - /_p/** 保持同源，交给 Nuxt 中间件按请求类型决定是否转发后端
 * - 其他相对路径基于 upstream（http://127.0.0.1:8077）
 * - 绝对路径原样使用
 */
const cleanSrc = computed(() => {
  const raw = typeof props.src === "string" ? props.src : props.src?.href || "/"

  try {
    if (raw.startsWith("/_p/")) {
      const u = new URL(raw, "http://localhost")
      u.pathname = u.pathname.replace(/\/admin(?!\/)/, "/admin/")
      u.pathname = u.pathname.replace(/\/{2,}/g, "/")
      return `${u.pathname}${u.search}${u.hash}`
    }

    if (raw.startsWith("/__up/")) {
      const u = new URL(raw, "http://localhost")
      u.pathname = u.pathname.replace(/\/admin(?!\/)/, "/admin/")
      u.pathname = u.pathname.replace(/\/{2,}/g, "/")
      return `${u.pathname}${u.search}${u.hash}`
    }

    const u =
      raw.startsWith("http://") || raw.startsWith("https://")
        ? new URL(raw)
        : new URL(raw, upstream)

    // 2) /admin 强制补尾斜杠
    u.pathname = u.pathname.replace(/\/admin(?!\/)/, "/admin/")

    // 3) 清理重复斜杠（不影响协议头部）
    u.pathname = u.pathname.replace(/\/{2,}/g, "/")

    return u.toString()
  } catch (e) {
    if (debugEnabled.value) {
      console.warn("[WebView] bad src:", raw, e)
    }
    return raw
  }
})

function silenceIframeBridgeLogsIfNeeded() {
  if (debugEnabled.value || !iframeRef.value) return
  try {
    const win = iframeRef.value.contentWindow as (Window & { console: Console; __PX_CONSOLE_FILTER_INSTALLED__?: boolean }) | null
    if (!win || !win.console) return
    if (win.__PX_CONSOLE_FILTER_INSTALLED__) return

    const prefixes = ["[Bridge][Plugin]", "[embedded]"]
    const shouldDrop = (args: unknown[]) => {
      const first = String(args?.[0] ?? "")
      return prefixes.some((p) => first.startsWith(p))
    }
    const patchMethod = (name: "log" | "info" | "debug") => {
      const original = win.console[name]
      if (typeof original !== "function") return
      win.console[name] = (...args: unknown[]) => {
        if (shouldDrop(args)) return
        return original.apply(win.console, args)
      }
    }

    patchMethod("log")
    patchMethod("info")
    patchMethod("debug")
    win.__PX_CONSOLE_FILTER_INSTALLED__ = true
  } catch {
    // Cross-origin 或受限时无法注入，静默忽略
  }
}

/** 首次挂载：高度兜底 + 桥注册 */
onMounted(() => {
  if (props.constrainToViewport || !props.autoResize) {
    applyViewportFill();
  }
  window.addEventListener("resize", measureOnce);
  if (iframeRef.value) {
    registerFrame();
  }
})

onBeforeUnmount(() => {
  authRecoveryGeneration += 1;
  clearObservers();
  clearRetryTimer();
  window.removeEventListener("resize", measureOnce);
  unregister(iframeRef.value);
})

function registerFrame() {
  if (!iframeRef.value) return;
  frameInstanceId.value = crypto.randomUUID();
  register(iframeRef.value, {
    pluginId: props.pluginId, instanceId: frameInstanceId.value,
    onNavigationRequest: props.requestHostNavigation,
    onStatus: status => {
      if (retryTimer) return;
      loading.value = status.state === 'loading';
      error.value = status.code || null;
    },
  });
  navigateFrame(iframeRef.value, props.navigatePath || '/');
}

watch(() => props.navigatePath, path => {
  if (iframeRef.value) navigateFrame(iframeRef.value, path || '/');
});

// Only an explicit document entry change may reset the startup budget.
watch(cleanSrc, async () => {
  authRecoveryGeneration += 1; authRecoveryAttempts = 0;
  prepareFrame();
  loading.value = true; error.value = null;
  retryAttempts.value = 0; retryNonce.value = 0;
  clearRetryTimer(); clearObservers();
  await nextTick();
  registerFrame();
});

function retryManually() {
  authRecoveryGeneration += 1; authRecoveryAttempts = 0;
  prepareFrame();
  clearRetryTimer();
  retryAttempts.value = 0;
  loading.value = true; error.value = null;
  retryNonce.value += 1;
  registerFrame();
}

const frameSrc = computed(() => {
  if (!retryNonce.value) return cleanSrc.value;
  try {
    const u = new URL(cleanSrc.value, "http://localhost");
    u.searchParams.set("__px_retry", String(retryNonce.value));
    return `${u.pathname}${u.search}${u.hash}`;
  } catch {
    const joiner = cleanSrc.value.includes("?") ? "&" : "?";
    return `${cleanSrc.value}${joiner}__px_retry=${retryNonce.value}`;
  }
})

</script>

<template>
  <div class="relative w-full">
    <div
      v-if="loading"
      class="pointer-events-none absolute inset-x-0 top-0 z-10 h-40 animate-pulse rounded-xl bg-gray-200 dark:bg-gray-700"
    />
    <div v-if="error" class="text-red-600 dark:text-red-400 text-sm my-2 p-4 bg-red-50 dark:bg-red-900/20 rounded-lg">
      {{ t(`pluginFrame.errors.${error}`) }}
      <button type="button" class="ml-3 underline" @click="retryManually">{{ t('common.retry') }}</button>
    </div>

    <iframe
      ref="iframeRef"
      :src="frameSrc"
      :title="title || t('pluginFrame.title')"
      :sandbox="sandbox"
      allow="clipboard-read *; clipboard-write *; fullscreen *"
      referrerpolicy="strict-origin-when-cross-origin"
      scrolling="auto"
      class="block w-full border-0 bg-transparent rounded-lg"
      :class="{ 'invisible pointer-events-none': Boolean(error) || loading }"
      :style="{ height: height + 'px' }"
      @load="onLoad"
      @error="onError"
    />
  </div>
</template>
