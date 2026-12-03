import { createRouter, createWebHashHistory } from 'vue-router'
import { ref } from 'vue'
import { state } from './store.js'

// depth 表示页面层级：同级之间切换用交叉淡化，进入更深层用“推入”，返回用“弹回”
const routes = [
  { path: '/', component: () => import('./views/Home.vue'), meta: { depth: 0 } },
  { path: '/login', component: () => import('./views/Login.vue'), meta: { public: true, depth: 0 } },
  { path: '/setup', component: () => import('./views/Setup.vue'), meta: { public: true, depth: 0 } },
  { path: '/library/:id', component: () => import('./views/Library.vue'), props: true, meta: { depth: 0 } },
  { path: '/item/:id', component: () => import('./views/Item.vue'), props: true, meta: { depth: 1 } },
  { path: '/play/:id', component: () => import('./views/Player.vue'), props: true, meta: { fullscreen: true, depth: 2, section: 'player' } },
  { path: '/search', component: () => import('./views/Search.vue'), meta: { depth: 0 } },
  { path: '/history', component: () => import('./views/History.vue'), meta: { depth: 0 } },
  { path: '/settings', component: () => import('./views/Settings.vue'), meta: { depth: 0 } },
  {
    // 管理后台共用一个布局：标签栏常驻，切换时只有内容区过渡，指示器可以平滑滑动
    path: '/admin',
    component: () => import('./views/admin/AdminLayout.vue'),
    meta: { admin: true, depth: 0, section: 'admin' },
    children: [
      { path: '', component: () => import('./views/admin/Dashboard.vue') },
      { path: 'users', component: () => import('./views/admin/Users.vue') },
      { path: 'libraries', component: () => import('./views/admin/Libraries.vue') },
      { path: 'genres', component: () => import('./views/admin/Genres.vue') },
      { path: 'server', component: () => import('./views/admin/Server.vue') },
      { path: 'backup', component: () => import('./views/admin/Backup.vue') },
      { path: 'update', component: () => import('./views/admin/Update.vue') },
    ],
  },
  { path: '/:pathMatch(.*)*', redirect: '/' },
]

// 当前页面切换动画的名字（App.vue 里的 <Transition> 使用）
export const transitionName = ref('page-tab')

// 页面切换时，等旧页面离场后再滚动到顶部 / 恢复位置，避免动画过程中页面跳动
let scrollResolver = null
export function onPageLeft() {
  scrollResolver?.()
  scrollResolver = null
}

// 返回上一页时，页面内容可能还在加载（例如详情页重新请求数据），高度不够就滚不到原来的位置。
// 每帧检查一次，等页面撑开（或最多等 1.5 秒）再滚动。
function whenScrollable(pos) {
  const top = pos.top || 0
  if (!top) return Promise.resolve(pos)
  return new Promise((resolve) => {
    const start = performance.now()
    const check = () => {
      const max = document.documentElement.scrollHeight - window.innerHeight
      if (max >= top - 1 || performance.now() - start > 1500) return resolve(pos)
      requestAnimationFrame(check)
    }
    check()
  })
}

const router = createRouter({
  history: createWebHashHistory(),
  routes,
  scrollBehavior(to, from, saved) {
    if (to.path === from.path) return false // 只改了查询参数（筛选条件）：保持位置
    if (to.meta.section && to.meta.section === from.meta.section && to.meta.section === 'player') return false
    const target = saved || { top: 0 }
    return new Promise((resolve) => {
      scrollResolver = () => resolve(whenScrollable(target))
      setTimeout(() => {
        if (scrollResolver) onPageLeft()
      }, 260)
    })
  },
})

router.beforeEach((to) => {
  if (state.wechat) return true // 保留原始链接，方便用户跳转浏览器或复制链接后直达原页面
  if (state.needsSetup && to.path !== '/setup') return '/setup'
  // 初始化完成后，管理员仍可以打开设置向导（从“服务器设置”这一步开始），刷新页面也不会中断向导
  if (!state.needsSetup && to.path === '/setup' && !state.me?.isAdmin) return state.me ? '/' : '/login'
  if (!to.meta.public && !state.me) return { path: '/login', query: to.fullPath !== '/' ? { next: to.fullPath } : {} }
  if (to.meta.admin && !state.me?.isAdmin) return '/'
  if (to.path === '/login' && state.me) return '/'
})

router.afterEach((to, from) => {
  if (!from.matched.length) {
    transitionName.value = 'page-tab'
    return
  }
  const a = from.meta.depth ?? 0
  const b = to.meta.depth ?? 0
  if (to.meta.fullscreen) transitionName.value = 'page-zoom'
  else if (b > a) transitionName.value = 'page-push'
  else if (b < a) transitionName.value = 'page-pop'
  else transitionName.value = 'page-tab'
})

export default router
