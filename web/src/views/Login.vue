<script setup>
import { ref, computed, onMounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { state, rpc, refreshSysInfo, ensureCaptchaCSP } from '../store.js'
import Icon from '../components/Icon.vue'
import ProofGateWidget from '../components/ProofGateWidget.vue'

const router = useRouter()
const route = useRoute()
const username = ref('')
const password = ref('')
const err = ref('')
const busy = ref(false)
const user = ref(null)
const captchaRef = ref(null)
const captchaToken = ref('')
const captchaPhase = ref('ready')
const pendingSubmit = ref(false)

const captchaOn = computed(() => Boolean(state.captcha?.enabled && state.captcha?.service && state.captcha?.site))
const captchaMounted = ref(false)
const verifying = computed(() => captchaOn.value && ['issuing', 'working', 'solving'].includes(captchaPhase.value))

onMounted(async () => {
  user.value?.focus()
  if (ensureCaptchaCSP()) return
  try {
    await refreshSysInfo()
    if (ensureCaptchaCSP()) return
  } catch {}
  captchaMounted.value = true
})

function onCaptchaToken(token) {
  captchaToken.value = token
  if (token) {
    err.value = ''
    if (pendingSubmit.value && !busy.value) {
      pendingSubmit.value = false
      doLogin()
    }
  }
}

function onCaptchaPhase(phase) {
  captchaPhase.value = phase
  if (['cancelled', 'expired', 'error', 'confirm'].includes(phase)) {
    pendingSubmit.value = false
  }
}

function onCaptchaError(msg) {
  pendingSubmit.value = false
  if (msg) err.value = msg
}

function onNeedUsername() {
  pendingSubmit.value = false
  err.value = '请先输入用户名'
  user.value?.focus()
}

async function doLogin() {
  err.value = ''
  busy.value = true
  try {
    const params = { username: username.value, password: password.value }
    if (captchaOn.value) params.captchaToken = captchaToken.value
    state.me = await rpc('auth.login', params)
    state.serverName = state.me.serverName
    router.replace(route.query.next || '/')
  } catch (e) {
    err.value = e.message
    if (captchaOn.value) {
      captchaToken.value = ''
      captchaRef.value?.reset()
    }
    if (e.code !== 'captcha_required') password.value = ''
  } finally {
    busy.value = false
  }
}

async function submit() {
  err.value = ''
  if (captchaOn.value && !captchaToken.value) {
    if (!username.value.trim()) {
      err.value = '请先输入用户名'
      user.value?.focus()
      return
    }
    pendingSubmit.value = true
    if (!captchaRef.value?.execute()) {
      pendingSubmit.value = false
      err.value = '安全验证组件尚未就绪，请稍候重试'
    }
    return
  }
  await doLogin()
}
</script>

<template>
  <div class="auth-page">
    <form class="auth-box" @submit.prevent="submit">
      <div class="brand"><Icon name="play" :size="34" class="logo" /> {{ state.serverName }}</div>
      <h2>登录</h2>
      <div class="field">
        <label for="u">用户名</label>
        <input id="u" ref="user" v-model="username" class="input" autocomplete="username" required />
      </div>
      <div class="field">
        <label for="p">密码</label>
        <input id="p" v-model="password" class="input" type="password" autocomplete="current-password" required />
      </div>
      <ProofGateWidget
        v-if="captchaOn && captchaMounted"
        ref="captchaRef"
        :service="state.captcha.service"
        :site="state.captcha.site"
        :username="username"
        @token="onCaptchaToken"
        @phase="onCaptchaPhase"
        @error="onCaptchaError"
        @need-username="onNeedUsername"
      />
      <div class="err">{{ err }}</div>
      <button class="btn primary big wide" type="submit" :disabled="busy || verifying">
        {{ busy ? '登录中…' : verifying ? '安全验证中…' : '登录' }}
      </button>
      <p class="hint sec"><Icon name="shield" :size="14" /> 端到端加密：{{ state.mode === 'local' ? '本地客户端模式' : '网页模式' }}</p>
    </form>
  </div>
</template>
