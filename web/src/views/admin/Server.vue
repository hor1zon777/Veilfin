<script setup>
import { ref, computed, onMounted, watch } from 'vue'
import { state, rpc, toast, toastError, connectionStatus, applyCaptcha } from '../../store.js'
import CopyField from '../../components/CopyField.vue'

const s = ref(null)
const ffmpeg = ref(true)
const ffmpegInfo = ref('')
const encoders = ref([]) // 实际可用的 H.264 编码器（服务端试编码检测）
const busy = ref(false)
const info = ref(null)
const serverUrl = ref('')
const serverZone = ref('')
const scanMode = ref('off')
const scanEvery = ref(6)
const scanAt = ref('03:00')
const ipPresets = ref([])
// 华为云需要手动设置回源头，不把自定义头加入全局自动识别列表。
const huaweiHeader = 'X-Visitor-IP'
const ipMode = ref('')
const customHeader = ref('')
const startupProxies = ref('')
const proxies = computed({
  get: () => s.value?.trustedProxies ?? startupProxies.value,
  set: (value) => { s.value.trustedProxies = value },
})
const ipHeader = computed(() => ipMode.value === 'custom' ? customHeader.value.trim() : ipMode.value)
const ipCheck = ref(null)
const checkingIP = ref(false)
watch([proxies, ipHeader], () => { ipCheck.value = null })

const pageOrigin = window.location.origin
const captchaCheck = ref(null)
const checkingCaptcha = ref(false)
watch(
  () => [s.value?.captchaService, s.value?.captchaSite, s.value?.captchaSecret, s.value?.captchaAction],
  () => { captchaCheck.value = null },
)

async function testCaptcha() {
  if (!s.value) return
  const params = {
    captchaService: s.value.captchaService || '',
    captchaSite: s.value.captchaSite || '',
    captchaSecret: s.value.captchaSecret || '',
    captchaAction: s.value.captchaAction || '',
    origin: pageOrigin,
  }
  checkingCaptcha.value = true
  captchaCheck.value = null
  try {
    const r = await rpc('admin.settings.testCaptcha', params)
    captchaCheck.value = { ok: true, ...r }
  } catch (e) {
    captchaCheck.value = { ok: false, message: e?.message || String(e) }
  } finally {
    checkingCaptcha.value = false
  }
}

async function testLoginIP() {
  const params = { trustedProxies: proxies.value, clientIPHeader: ipHeader.value }
  checkingIP.value = true
  ipCheck.value = null
  try {
    const check = await rpc('admin.settings.testLoginIP', params)
    if (proxies.value === params.trustedProxies && ipHeader.value === params.clientIPHeader) ipCheck.value = check
  } catch (e) {
    toastError(e)
  } finally {
    checkingIP.value = false
  }
}

function syncIPMode() {
  const header = s.value.clientIPHeader || ''
  const custom = header && header !== 'auto' && !ipPresets.value.some(p => p.header === header)
  ipMode.value = custom ? 'custom' : header
  customHeader.value = custom ? header : ''
}

// 本地客户端的启动命令：固定信任当前服务端公钥
const clientCmd = computed(() =>
  info.value ? `veilfin client -server ${serverUrl.value || 'https://你的域名'} -server-key '${info.value.publicKey}'` : '',
)

onMounted(async () => {
  rpc('sys.info')
    .then((i) => (info.value = i))
    .catch(() => {})
  connectionStatus()
    .then((c) => (serverUrl.value = c.mode === 'local' ? c.server : c.serverUrl))
    .catch(() => {})
  try {
    const r = await rpc('admin.settings.get')
    s.value = r.settings
    if (r.clientIPPresets?.length) {
      ipPresets.value = [...r.clientIPPresets, { provider: '华为云 CDN + Lucky（需设置回源）', header: huaweiHeader }]
    }
    startupProxies.value = r.defaultTrustedProxies || ''
    syncIPMode()
    serverZone.value = r.serverZone
    const { scanDailyAt, scanIntervalMinutes, scanIntervalHours } = r.settings
    scanMode.value = scanDailyAt ? 'daily' : scanIntervalMinutes ? 'minutes' : scanIntervalHours ? 'hours' : 'off'
    scanEvery.value = scanIntervalMinutes || scanIntervalHours || 6
    scanAt.value = scanDailyAt || '03:00'
    ffmpeg.value = r.ffmpeg
    ffmpegInfo.value = r.ffmpegInfo
    encoders.value = r.encoders || []
  } catch (e) {
    toastError(e)
  }
})

async function save() {
  busy.value = true
  try {
    s.value = await rpc('admin.settings.set', {
      ...s.value,
      clientIPHeader: ipHeader.value,
      scanIntervalHours: scanMode.value === 'hours' ? scanEvery.value : 0,
      scanIntervalMinutes: scanMode.value === 'minutes' ? scanEvery.value : 0,
      scanDailyAt: scanMode.value === 'daily' ? scanAt.value : '',
      metadataWorkers: Math.round(Number(s.value.metadataWorkers)) || 4,
      trickplayWorkers: Math.round(Number(s.value.trickplayWorkers)) || 4,
      transcodeMax: Math.round(Number(s.value.transcodeMax)) || 2,
    })
    syncIPMode()
    state.serverName = s.value.serverName
    if (state.me) state.me.keepPageTitle = s.value.keepPageTitle
    applyCaptcha(
      s.value.captchaEnabled
        ? { enabled: true, service: s.value.captchaService, site: s.value.captchaSite }
        : { enabled: false },
    )
    toast('设置已保存', 'ok')
  } catch (e) {
    toastError(e)
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="admin-body">
    <p v-if="!ffmpeg" class="warn card-panel">服务端没有找到 ffmpeg / ffprobe：视频可以播放，但不会生成截图、字幕和进度条预览图。请安装 ffmpeg 或启动时用 -ffmpeg 指定目录。</p>
    <form v-if="s" class="settings" @submit.prevent="save">
      <section v-if="info?.publicKey" class="card-panel d1">
        <h2>服务端身份</h2>
        <div class="field">
          <label>服务端公钥</label>
          <CopyField :text="info.publicKey" label="服务端公钥" />
        </div>
        <div class="field">
          <label>公钥指纹（给人工核对用）</label>
          <CopyField :text="info.fingerprint" label="公钥指纹" />
        </div>
        <div class="field">
          <label>本地客户端启动命令</label>
          <CopyField :text="clientCmd" label="启动命令" />
          <span class="hint">在电脑上运行这条命令，客户端会固定信任这个公钥；服务端被替换或遭到中间人攻击时会拒绝连接。</span>
        </div>
      </section>

      <section id="scan" class="card-panel d2">
        <h2>媒体库扫描</h2>
        <div class="field">
          <label for="scan-mode">定时增量扫描</label>
          <div class="row">
            <select id="scan-mode" v-model="scanMode" class="input short">
              <option value="off">关闭</option>
              <option value="minutes">按分钟间隔</option>
              <option value="hours">按小时间隔</option>
              <option value="daily">每天定时</option>
            </select>
            <input v-if="scanMode === 'daily'" v-model="scanAt" class="input short" type="time" required aria-label="每日扫描时间" />
            <label v-else-if="scanMode !== 'off'" class="row">
              每 <input v-model.number="scanEvery" class="input interval" type="number" min="1" step="1" required inputmode="numeric" aria-label="扫描间隔" />
              {{ scanMode === 'minutes' ? '分钟' : '小时' }}
            </label>
          </div>
          <span v-if="scanMode === 'daily'" class="hint">按服务器时间执行（{{ serverZone }}）。</span>
          <span v-else-if="scanMode !== 'off'" class="hint">从各媒体库上次扫描时间起算。保存后，已到期的媒体库会自动扫描。</span>
          <span class="hint">自动同步新增、修改和删除的视频，跳过已处理且未变化的条目。关闭定时扫描后，服务启动时仍会扫描一次。</span>
        </div>
        <label class="check"><input v-model="s.watchEnabled" type="checkbox" /> 监听目录变化，自动触发增量扫描</label>
      </section>

      <section class="card-panel d2">
        <h2>常规</h2>
        <div class="field"><label>服务器名称</label><input v-model="s.serverName" class="input" /></div>
        <div class="field">
          <label>元数据处理线程数（1–32）</label>
          <input v-model="s.metadataWorkers" class="input short" type="number" min="1" max="32" step="1" inputmode="numeric" />
          <span class="hint">同时刮削、下载封面、截图的条目数，默认 4。刮削服务限流或服务器性能较弱时可以调低；修改后立即生效。</span>
        </div>
        <div class="field">
          <label>进度条预览图生成线程数（1–16）</label>
          <input v-model="s.trickplayWorkers" class="input short" type="number" min="1" max="16" step="1" inputmode="numeric" />
          <span class="hint">是否生成进度条预览图在每个媒体库的设置里单独开关。预览图一次处理一个视频，这里是同时截图的 ffmpeg 数，默认 4。线程越多越快，但更占 CPU；机械硬盘或网络存储上调高收益有限，建议不超过 CPU 核数的一半；修改后立即生效。</span>
        </div>
        <label class="check"><input v-model="s.keepPageTitle" type="checkbox" /> 播放视频时网页标题保持不变（不显示正在播放的视频名称）</label>
        <label class="check"><input v-model="s.autoCheckUpdate" type="checkbox" /> 自动检查更新（每 12 小时访问一次 GitHub，只提示，不会自动安装）</label>
        <p v-if="ffmpegInfo" class="hint ff">正在使用：{{ ffmpegInfo }}</p>
      </section>

      <section class="card-panel d3">
        <h2>播放时转码</h2>
        <p v-if="ffmpeg && !encoders.length" class="warn">
          当前使用的 ffmpeg 没有可用的 H.264 编码器，播放时不能切换画质。
          需要转码请安装带 libx264 的 ffmpeg（或有显卡硬件编码的版本），或启动时用 -ffmpeg 指定；内置 ffmpeg 的服务端版本自带 OpenH264，也可以改用它。然后重启服务端。
        </p>
        <template v-if="encoders.length">
          <label class="check"><input v-model="s.transcodeEnabled" type="checkbox" /> 允许播放时选择较低画质（服务端实时转码）</label>
          <p class="hint sub">网络慢、或浏览器不支持原始编码（例如 HEVC）时可以转成 1080P / 720P / 480P / 360P 的 H.264 播放。转码很占 CPU，原画播放不受影响；也可以在「用户」页按用户单独开关。</p>
          <div class="field">
            <label>编码器</label>
            <select v-model="s.transcodeEncoder" class="input short">
              <option value="">自动（{{ encoders[0].label }}）</option>
              <option v-for="e in encoders" :key="e.id" :value="e.id">{{ e.label }}</option>
            </select>
            <span class="hint">这里只列出能用的编码器。显卡硬件编码几乎不占 CPU，转码更快；OpenH264（内置 ffmpeg 自带）画质不如 libx264，只在没有其他编码器时自动选用。</span>
          </div>
          <div class="field">
            <label>同时转码的播放数上限（1–16）</label>
            <input v-model="s.transcodeMax" class="input short" type="number" min="1" max="16" step="1" inputmode="numeric" />
            <span class="hint">默认 2。达到上限后，新的播放只能看原画；软件编码时建议按 CPU 性能设置（一路 1080P 大约要占满 2～4 个核）。</span>
          </div>
        </template>
      </section>

      <section class="card-panel d4">
        <h2>TMDB（普通电影）</h2>
        <div class="field">
          <label>API Key 或读访问令牌</label>
          <input v-model="s.tmdbKey" class="input" type="password" autocomplete="off" placeholder="在 themoviedb.org 的账户设置中申请" />
        </div>
        <div class="field"><label>语言</label><input v-model="s.tmdbLang" class="input short" placeholder="zh-CN" /></div>
      </section>

      <section class="card-panel d5">
        <h2>MetaTube（番号刮削）</h2>
        <div class="field">
          <label>服务地址</label>
          <input v-model="s.metatubeUrl" class="input" placeholder="http://127.0.0.1:8080" />
          <span class="hint">需要自行部署 MetaTube 服务端（metatube-community/metatube-sdk-go），本程序通过它的 HTTP API 查询。</span>
        </div>
        <div class="field"><label>访问令牌（可选）</label><input v-model="s.metatubeToken" class="input" type="password" autocomplete="off" /></div>
      </section>

      <section v-if="ipPresets.length" id="login-ip" class="card-panel d6">
        <h2>登录来源 IP</h2>
        <div class="field">
          <label for="trusted-proxies">可信代理 IP 或网段</label>
          <input id="trusted-proxies" v-model="proxies" class="input" placeholder="例如 127.0.0.1,::1" spellcheck="false" autocomplete="off" />
          <span class="hint">填写服务端实际连接的代理地址，支持 IPv4、IPv6 和 CIDR，多个地址用英文逗号分隔。只信任自己管理或确认过的代理。</span>
          <button v-if="startupProxies && s.trustedProxies != null" type="button" class="restore-proxies" @click="s.trustedProxies = null">恢复启动时的可信代理</button>
        </div>
        <div class="field">
          <label for="ip-mode">CDN / 反向代理透传头</label>
          <select id="ip-mode" v-model="ipMode" class="input">
            <option value="">通用代理链 · X-Forwarded-For（腾讯云 CDN、华为云等）</option>
            <option value="auto">自动识别内置透传头</option>
            <option v-for="p in ipPresets" :key="p.header" :value="p.header">{{ p.provider }} · {{ p.header }}</option>
            <option value="custom">自定义请求头</option>
          </select>
          <span v-if="ipMode === 'auto'" class="hint">按列表顺序读取有效地址。X-Real-IP 与直连地址相同时，改查代理链。仅在上游会清理外部同名头时使用。</span>
          <span v-else-if="ipMode === huaweiHeader" class="hint">请在华为云 CDN 的「回源配置 → 回源请求头」中选择「设置」，名称填 <code>X-Visitor-IP</code>，值填 <code>${remote_addr}</code>。Lucky 保留该头，并确保仅接受可信 CDN 的回源请求。</span>
          <span v-else-if="!ipMode" class="hint">从右向左跳过可信代理，取第一个不在可信列表内的地址。多层部署时，请把各层可信代理都填入上方列表。</span>
        </div>
        <div v-if="ipMode === 'custom'" class="field">
          <label for="custom-ip-header">自定义访客 IP 请求头</label>
          <input id="custom-ip-header" v-model="customHeader" class="input" placeholder="例如 X-Visitor-IP" spellcheck="false" autocomplete="off"
            required maxlength="128" pattern="[A-Za-z0-9_\-]+" title="只填写一个头名，可包含字母、数字、连字符和下划线" />
        </div>
        <p v-if="!proxies.trim()" class="hint warn">未设置信任的代理，只会记录直连 IP。若使用 Lucky，先检测并核对下方的直连地址是否属于你的反代。</p>
        <p v-else class="hint">保存后对新登录立即生效。指定的透传头缺失、重复或无效时，回退到 X-Forwarded-For 代理链。</p>
        <div class="row ip-test">
          <button type="button" class="btn" :disabled="checkingIP || (ipMode === 'custom' && !ipHeader)" @click="testLoginIP">{{ checkingIP ? '检测中…' : '检测当前请求' }}</button>
          <span class="hint">使用上方配置预览，不会保存。请通过实际的 CDN 域名访问。</span>
        </div>
        <div v-if="ipCheck" class="ip-result" role="status">
          <dl>
            <dt>预计记录 IP</dt><dd><b>{{ ipCheck.result.ip || '未知' }}</b> · {{ ipCheck.result.source || '直连地址' }}</dd>
            <dt>直连地址</dt><dd>{{ ipCheck.result.peer || '未知' }}（{{ ipCheck.result.trusted ? '已信任' : '未信任' }}）</dd>
            <dt>X-Forwarded-For</dt><dd>{{ ipCheck.forwardedFor.join(' → ') || '未收到' }}</dd>
            <dt>X-Real-IP</dt><dd>{{ ipCheck.realIP || '未收到有效地址' }}</dd>
          </dl>
          <p v-if="!ipCheck.result.trusted" class="hint warn">直连地址不在可信列表内，透传头未被采用。仅在确认该地址属于反代后，将它填入上方列表并重新检测。</p>
          <p v-else-if="ipHeader === huaweiHeader && ipCheck.result.source !== huaweiHeader" class="hint warn">没有收到有效的 X-Visitor-IP。请确认华为云回源配置已生效，并检查 Lucky 是否保留了该头。</p>
          <p v-else-if="!ipCheck.result.source" class="hint warn">未取得有效的透传地址。请检查反代是否保留了 CDN 发来的请求头。</p>
          <p v-else-if="ipCheck.result.source === 'X-Real-IP'" class="hint">如果这里显示的是华为云节点 IP，请配置并选择「华为云 CDN + Lucky」后再检测。</p>
          <p v-else-if="ipCheck.result.source === 'X-Forwarded-For' && ipCheck.forwardedFor.length > 1" class="hint">若结果仍为 CDN 节点，请核对代理链中的可信节点，或使用由 CDN 覆盖写入的专用头。</p>
        </div>
      </section>

      <section id="captcha" class="card-panel d6">
        <h2>登录验证码（ProofGate）</h2>
        <label class="check"><input id="captcha-enabled" v-model="s.captchaEnabled" type="checkbox" /> 启用登录安全验证（工作量证明）</label>
        <p class="hint sub">接入自部署的 ProofGate（hor1zon777/ProofGate）防护登录接口。开启后，所有账号密码登录均需先通过服务端票据核销，已记住的自动登录不受影响。</p>
        <div class="field">
          <label for="captcha-service">ProofGate 服务地址</label>
          <input id="captcha-service" v-model="s.captchaService" class="input" placeholder="https://proofgate.example.com" spellcheck="false" autocomplete="off" />
          <span class="hint">只填精确来源（协议、域名与端口，不带路径）。公网须使用 HTTPS，本机调试可使用 <code>http://127.0.0.1:8787</code>。</span>
        </div>
        <div class="field">
          <label for="captcha-site">站点标识（Site Key）</label>
          <input id="captcha-site" v-model="s.captchaSite" class="input" placeholder="pc_..." spellcheck="false" autocomplete="off" />
        </div>
        <div class="field">
          <label for="captcha-secret">站点密钥（Secret Key）</label>
          <input id="captcha-secret" v-model="s.captchaSecret" class="input" type="password" autocomplete="off" placeholder="仅保存在服务端，不会下发给浏览器" />
          <span class="hint">需具备 <code>challenges</code>、<code>siteverify</code>（以及可选的 <code>feedback</code>）权限。</span>
        </div>
        <div class="field">
          <label for="captcha-action">业务动作（Action）</label>
          <input id="captcha-action" v-model="s.captchaAction" class="input short" placeholder="login" spellcheck="false" autocomplete="off" />
          <span class="hint">默认 <code>login</code>，需与 ProofGate 站点里配置的业务动作一致。</span>
        </div>
        <p class="hint">请在 ProofGate 站点的「允许来源」中添加当前访问地址 <code>{{ pageOrigin }}</code>；如果也通过本地客户端登录，请一并添加本地客户端地址（例如 <code>http://127.0.0.1:8096</code>）。</p>
        <div class="row ip-test">
          <button type="button" class="btn" :disabled="checkingCaptcha || !s.captchaService?.trim() || !s.captchaSite?.trim() || !s.captchaSecret?.trim()" @click="testCaptcha">
            {{ checkingCaptcha ? '测试中…' : '测试连接' }}
          </button>
          <span class="hint">使用上方配置检查服务连通性、密钥权限与来源授权，不会保存，也不消耗配额。</span>
        </div>
        <div v-if="captchaCheck" class="ip-result" role="status">
          <p v-if="captchaCheck.ok" class="hint captcha-ok">连接正常：已验证服务地址 <code>{{ captchaCheck.service }}</code>、当前来源 <code>{{ captchaCheck.origin }}</code> 与动作 <code>{{ captchaCheck.action }}</code> 均已授权。</p>
          <p v-else class="hint warn">{{ captchaCheck.message }}</p>
        </div>
        <p class="hint captcha-tip">保存启用前建议先点击「测试连接」。若因验证服务故障无法登录，可在服务器上执行 <code>veilfin captcha disable</code> 后重启服务端应急关闭。</p>
      </section>

      <section class="card-panel d6">
        <h2>网络</h2>
        <div class="field">
          <label>外网代理（可选）</label>
          <input v-model="s.scraperProxy" class="input" placeholder="http://127.0.0.1:7890 或 socks5://127.0.0.1:1080" />
          <span class="hint">用于在线刮削、下载封面，以及检查和下载更新，不影响视频播放。</span>
        </div>
      </section>

      <div class="actions"><button class="btn primary big" :disabled="busy">保存设置</button></div>
    </form>
  </div>
</template>

<style scoped>
.settings { max-width: 760px; display: grid; gap: 14px; }
#login-ip, #login-ip .field, #ip-mode { min-width: 0; }
#login-ip .hint { margin: 0; overflow-wrap: anywhere; }
.restore-proxies { justify-self: start; color: var(--accent); font-size: 13px; }
.ip-test { margin-top: 12px; }
.ip-result { margin-top: 12px; padding: 14px; background: var(--bg2); border-radius: 10px; font-size: 13px; }
.ip-result dl { margin: 0; display: grid; grid-template-columns: auto minmax(0, 1fr); gap: 8px 14px; }
.ip-result dt { color: var(--muted); }
.ip-result dd { margin: 0; overflow-wrap: anywhere; }
.ip-result b { color: var(--accent); }
#login-ip .ip-result .hint { margin-top: 10px; }
#captcha .hint { margin: 0; overflow-wrap: anywhere; }
#captcha .sub { margin: 2px 0 12px 24px; }
#captcha .captcha-ok { color: var(--accent); }
#captcha .captcha-tip { margin-top: 12px; }
h2 { font-size: 16px; margin-bottom: 14px; }
.short { max-width: 200px; }
.interval { width: 96px; }
select.short { width: auto; max-width: 100%; }
.check { display: flex; margin-bottom: 8px; }
.sub { margin: 2px 0 12px 24px; }
.warn { color: var(--warn); margin-bottom: 14px; }
.ff { margin-top: 6px; word-break: break-all; }
</style>
