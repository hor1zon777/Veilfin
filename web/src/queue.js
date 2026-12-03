// 播放队列（随机播放等）：保存在 sessionStorage，刷新播放页后仍然有效，关闭标签页即清除。
const KEY = 'vf.queue'
let memQueue = null

function save(q) {
  memQueue = q
  try {
    sessionStorage.setItem(KEY, JSON.stringify(q))
  } catch {}
}

export function setQueue(ids, label) {
  save({ ids, label, current: ids[0] ?? 0 })
}

export function getQueue() {
  try {
    const q = JSON.parse(sessionStorage.getItem(KEY) || 'null')
    if (q && Array.isArray(q.ids)) {
      memQueue = q
      return q
    }
  } catch {}
  return memQueue && Array.isArray(memQueue.ids) ? memQueue : null
}

// 记录队列当前播放到的条目：防止移动端浏览器（如 iOS Safari）在高频 replaceState 或标签页重载后把地址回退到队首。
export function setQueueCurrent(id) {
  const q = getQueue()
  const n = Number(id)
  if (!q || !q.ids.includes(n) || q.current === n) return
  save({ ...q, current: n })
}

// 如果地址回退到了队列中更早的位置（例如 iOS Safari 重载回退到第一个随机视频），返回实际正在播放的条目 ID。
export function queueResumeId(id) {
  const q = getQueue()
  const n = Number(id)
  if (!q || !q.current) return n
  const i = q.ids.indexOf(n)
  const curIdx = q.ids.indexOf(Number(q.current))
  if (i >= 0 && curIdx > i) return Number(q.current)
  return n
}

// 当前条目在队列中的位置和后续条目
export function queueAt(id) {
  const q = getQueue()
  if (!q) return null
  const i = q.ids.indexOf(Number(id))
  if (i < 0) return null
  return { label: q.label, index: i, total: q.ids.length, rest: q.ids.slice(i + 1, i + 51) }
}
