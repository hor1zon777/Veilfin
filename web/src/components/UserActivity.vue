<script setup>
import { ref, computed, onMounted } from 'vue'
import { rpc } from '../store.js'
import { fmtDateTime, fmtTime } from '../util.js'
import Modal from './Modal.vue'

const props = defineProps({ user: { type: Object, required: true }, initialTab: String })
defineEmits(['close'])
const tab = ref(props.initialTab)
const history = computed(() => tab.value === 'history')
const days = ref(0)
const search = ref('')
const result = ref('')
const data = ref(null)
const loading = ref(false)
const error = ref('')
const page = ref(1)
const limit = 15
const pages = computed(() => Math.ceil((data.value?.total || 0) / limit))
const methods = { password: '密码登录', resume: '自动登录', setup: '首次设置', legacy: '旧版最近登录' }
const results = { success: '成功', wrong_password: '密码错误', locked: '账号锁定', disabled: '账号禁用', unknown: '结果未知' }
const timestamp = (at) => fmtDateTime(at) + ':' + String(new Date(at * 1000).getSeconds()).padStart(2, '0')

let request = 0
let appliedSearch = ''
async function load(n = 1) {
  const current = ++request
  if (history.value && appliedSearch !== search.value.trim()) {
    appliedSearch = search.value.trim()
    n = 1
  }
  loading.value = true
  error.value = ''
  data.value = null
  const start = new Date()
  start.setHours(0, 0, 0, 0)
  start.setDate(start.getDate() - days.value + 1)
  try {
    const response = await rpc('admin.users.' + tab.value, {
      id: props.user.id, limit, offset: (n - 1) * limit,
      since: days.value ? Math.floor(start.getTime() / 1000) : 0,
      ...(history.value ? { search: appliedSearch } : { result: result.value }),
    })
    if (current !== request) return
    page.value = n
    data.value = response
  } catch (e) {
    if (current === request) error.value = e.message
  } finally {
    if (current === request) loading.value = false
  }
}
function switchTab(next) {
  if (tab.value === next) return
  tab.value = next
  load()
}
onMounted(() => load())
</script>

<template>
  <Modal :title="user.username + ' 的记录'" width="740px" @close="$emit('close')">
    <div class="activity">
      <div class="tabs">
        <button :aria-pressed="history" @click="switchTab('history')">观看记录</button>
        <button :aria-pressed="!history" @click="switchTab('logins')">登录记录</button>
      </div>
      <form class="filters" @submit.prevent="load()">
        <select v-model="days" class="input" aria-label="时间范围" @change="load()">
          <option :value="0">全部时间</option>
          <option :value="1">今天</option>
          <option v-for="d in [7, 30, 90]" :key="d" :value="d">近 {{ d }} 天</option>
        </select>
        <input v-if="history" v-model="search" class="input" type="search" maxlength="200" aria-label="视频标题" placeholder="搜索视频标题" @search="!search && load()" />
        <select v-else v-model="result" class="input" aria-label="登录结果" @change="load()">
          <option value="">全部结果</option>
          <option value="success">登录成功</option>
          <option value="failure">登录失败</option>
        </select>
        <button class="btn primary" :disabled="loading">查询</button>
      </form>
      <p v-if="data?.locked" class="hint">管理员 PIN 尚未解锁，已隐藏受限媒体库的观看记录。</p>
      <p v-if="loading" class="status muted">正在查询…</p>
      <p v-else-if="error" class="status err">{{ error }}</p>
      <p v-else-if="!data?.items.length" class="status muted">没有符合条件的{{ history ? '观看' : '登录' }}记录</p>
      <div v-else class="entries">
        <template v-if="history">
          <div v-for="e in data.items" :key="e.id" class="entry watch">
            <div>
              <div class="title">{{ e.title }}</div>
              <div class="muted">{{ timestamp(e.startedAt) }} · {{ e.library }}</div>
            </div>
            <div class="stats">
              <div>观看 {{ fmtTime(e.watched) }}</div>
              <div class="muted">看到 {{ fmtTime(e.position) }}{{ e.duration ? ' / ' + fmtTime(e.duration) : '' }}</div>
            </div>
          </div>
        </template>
        <template v-else>
          <div v-for="e in data.items" :key="e.id" class="entry login">
            <span>{{ timestamp(e.at) }}</span>
            <span class="muted">{{ methods[e.method] }}</span>
            <span class="outcome" :class="e.result === 'success' ? 'success' : e.result === 'unknown' ? 'muted' : 'err'">{{ results[e.result] }}</span>
            <div class="source"><span class="muted">IP</span><bdi class="ip">{{ e.ip || '未记录' }}</bdi></div>
            <div class="source"><span class="muted">UA</span><bdi class="ua">{{ e.ua || '未记录' }}</bdi></div>
          </div>
        </template>
      </div>
    </div>
    <template #footer>
      <div class="pager row">
        <span class="muted total">{{ data ? '共 ' + data.total + ' 条' : '' }}</span>
        <template v-if="pages > 1">
          <button class="btn" :disabled="page <= 1" @click="load(page - 1)">上一页</button>
          <span>{{ page }} / {{ pages }}</span>
          <button class="btn" :disabled="page >= pages" @click="load(page + 1)">下一页</button>
        </template>
        <button v-else class="btn" @click="$emit('close')">关闭</button>
      </div>
    </template>
  </Modal>
</template>

<style scoped>
.tabs { display: flex; gap: 24px; border-bottom: 1px solid var(--line); }
.tabs button { padding: 8px 0; color: var(--muted); border-bottom: 2px solid transparent; }
.tabs button[aria-pressed="true"] { color: #fff; border-color: var(--accent); }
.filters { display: grid; grid-template-columns: auto minmax(0, 1fr) auto; gap: 10px; align-items: center; margin: 16px 0 10px; }
.filters .input { min-width: 0; }
.entries { max-height: 49vh; overflow-y: auto; font-variant-numeric: tabular-nums; }
.entry { display: grid; align-items: center; gap: 12px; padding: 13px 4px; }
.entry + .entry { border-top: 1px solid var(--line); }
.entry .muted, .total { font-size: 13px; }
.watch { grid-template-columns: minmax(0, 1fr) auto; overflow-wrap: anywhere; }
.title, .stats > :first-child { margin-bottom: 4px; }
.stats, .outcome { text-align: right; }
.login { grid-template-columns: 1.3fr 1fr auto; row-gap: 5px; }
.source { grid-column: 1 / -1; display: grid; grid-template-columns: 28px minmax(0, 1fr); font-size: 13px; overflow-wrap: anywhere; user-select: text; }
.ip { font-family: Consolas, monospace; }
.ua { color: #bbb; }
.success { color: var(--accent); }
.status { text-align: center; padding: 36px 0; }
.total { margin-right: auto; }
.pager { width: 100%; justify-content: flex-end; }
@media (max-width: 540px) {
  .pager .btn { padding-inline: 9px; }
  .filters { gap: 6px; font-size: 13px; }
  .filters .input, .filters .btn { padding-inline: 7px; }
  .watch, .login { grid-template-columns: 1fr; gap: 6px; }
  .stats { text-align: left; display: flex; flex-wrap: wrap; gap: 4px 12px; font-size: 13px; }
  .login { grid-template-columns: 1fr auto; }
  .outcome { grid-column: 2; grid-row: 1 / 3; }
}
</style>
