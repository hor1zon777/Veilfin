<script setup>
import { ref, onMounted, onBeforeUnmount, watch } from 'vue'
import { rpc } from '../store.js'

const sdkPromises = new Map()
let loadedService = ''

function loadProofGateSDK(service) {
  if (window.ProofGate?.render && loadedService === service) {
    return Promise.resolve(window.ProofGate)
  }
  if (sdkPromises.has(service)) return sdkPromises.get(service)
  const p = new Promise((resolve, reject) => {
    const script = document.createElement('script')
    script.src = `${service}/proofgate.js`
    script.async = true
    script.crossOrigin = 'anonymous'
    const timer = setTimeout(() => {
      cleanup()
      reject(new Error('验证码脚本加载超时'))
    }, 10000)
    const cleanup = () => {
      clearTimeout(timer)
      script.onload = null
      script.onerror = null
    }
    script.onload = () => {
      cleanup()
      if (window.ProofGate?.render) {
        loadedService = service
        resolve(window.ProofGate)
      } else {
        script.remove()
        reject(new Error('验证码脚本未正确初始化'))
      }
    }
    script.onerror = () => {
      cleanup()
      script.remove()
      reject(new Error('无法加载 ProofGate 验证码脚本，请检查网络或服务端配置'))
    }
    document.head.appendChild(script)
  }).catch((err) => {
    sdkPromises.delete(service)
    throw err
  })
  sdkPromises.set(service, p)
  return p
}

const props = defineProps({
  service: { type: String, required: true },
  site: { type: String, required: true },
  username: { type: String, default: '' },
})

const emit = defineEmits(['token', 'phase', 'error', 'need-username'])

const container = ref(null)
const loadErr = ref('')
const loading = ref(false)
let widget = null
let mountSeq = 0
let lastNormalizedUser = ''
let currentPhase = 'ready'
let currentToken = ''

function clearToken() {
  if (currentToken) {
    currentToken = ''
    emit('token', '')
  }
}

async function mountWidget() {
  const seq = ++mountSeq
  widget?.destroy()
  widget = null
  loadErr.value = ''
  currentPhase = 'ready'
  clearToken()
  emit('phase', 'ready')
  if (!props.service || !props.site || !container.value) return
  loading.value = true
  try {
    const pg = await loadProofGateSDK(props.service)
    if (seq !== mountSeq || !container.value) return
    widget = pg.render(container.value, {
      site: props.site,
      service: props.service,
      mode: 'click',
      theme: 'dark',
      language: 'zh-CN',
      refresh: 'manual',
      challenge: async (signal) => {
        const name = props.username.trim()
        if (!name) {
          emit('need-username')
          throw new Error('请先输入用户名')
        }
        const ch = await rpc('auth.captchaChallenge', {
          username: name,
          origin: window.location.origin,
        })
        if (signal?.aborted) {
          throw new DOMException('Aborted', 'AbortError')
        }
        return ch
      },
      onState(update) {
        currentPhase = update.phase
        emit('phase', update.phase)
      },
      onSuccess(token) {
        currentToken = token
        emit('token', token)
      },
      onExpire() {
        clearToken()
        emit('phase', 'expired')
      },
      onError(message, code) {
        clearToken()
        emit('error', message, code)
      },
    })
  } catch (e) {
    if (seq !== mountSeq) return
    loadErr.value = e?.message || '无法加载安全验证组件'
    emit('error', loadErr.value)
  } finally {
    if (seq === mountSeq) loading.value = false
  }
}

watch(() => [props.service, props.site], () => {
  mountWidget()
})

watch(
  () => props.username.trim().toLowerCase(),
  (next) => {
    if (next === lastNormalizedUser) return
    const prev = lastNormalizedUser
    lastNormalizedUser = next
    if (prev && (currentToken || currentPhase !== 'ready')) {
      reset()
    }
  },
)

onMounted(() => {
  lastNormalizedUser = props.username.trim().toLowerCase()
  mountWidget()
})

onBeforeUnmount(() => {
  mountSeq++
  widget?.destroy()
  widget = null
})

function execute() {
  if (loadErr.value) {
    mountWidget()
    return false
  }
  if (!widget) return false
  widget.execute()
  return true
}

function reset() {
  clearToken()
  currentPhase = 'ready'
  emit('phase', 'ready')
  widget?.reset()
}

function cancel() {
  clearToken()
  widget?.cancel()
}

defineExpose({ execute, reset, cancel })
</script>

<template>
  <div class="pg-wrap">
    <div v-if="loadErr" class="pg-fallback" role="alert">
      <p>{{ loadErr }}</p>
      <button type="button" class="btn pg-retry" @click="mountWidget">重试加载</button>
    </div>
    <div v-show="!loadErr" ref="container" class="pg-host" :class="{ loading }" />
  </div>
</template>

<style scoped>
.pg-wrap { margin: 14px 0 8px; display: flex; flex-direction: column; align-items: center; }
.pg-host { width: 100%; min-height: 60px; display: flex; justify-content: center; }
.pg-host.loading { opacity: 0.6; }
.pg-fallback { width: 100%; padding: 12px 14px; border-radius: 10px; background: rgba(120, 36, 36, 0.28); border: 1px solid rgba(255, 100, 100, 0.25); font-size: 13px; text-align: center; display: grid; gap: 10px; justify-items: center; }
.pg-fallback p { margin: 0; color: var(--warn); }
.pg-retry { padding: 6px 14px; font-size: 13px; }
</style>
