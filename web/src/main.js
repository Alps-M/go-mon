import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router.js'
import { toast } from './toast.js'
import DropdownSelect from './components/DropdownSelect.vue'
import 'uplot/dist/uPlot.min.css'
import { permDirective } from './directives/perm.js'
import './styles.css'

const app = createApp(App).use(router)

// v-perm 指令：无权限元素隐藏（体验层；服务端 403 为安全边界）
app.directive('perm', permDirective)
app.component('DropdownSelect', DropdownSelect)

// 全局错误可视化：任何未捕获的渲染/逻辑错误以 toast 显示，
// 避免"页面空白/列表为空但控制台无感知"的静默失败。
app.config.errorHandler = (err, _instance, info) => {
  console.error('[app] unhandled error:', err, 'at', info)
  toast.error('页面渲染出错：' + (err?.message || err) + '（请强制刷新 Ctrl+Shift+R）')
}
// 捕获未处理的 Promise 拒绝与全局异常
window.addEventListener('unhandledrejection', (e) => {
  console.error('[app] unhandled rejection:', e.reason)
})
window.addEventListener('error', (e) => {
  // 资源加载失败（旧 hash 资产 404 等）单独提示，指向强刷
  const target = e.target
  if (target && (target.tagName === 'SCRIPT' || target.tagName === 'LINK')) {
    console.error('[app] resource load failed:', target.src || target.href)
    toast.error('页面资源加载失败（可能是旧缓存），请强制刷新 Ctrl+Shift+R')
  }
}, true)

app.mount('#app')
