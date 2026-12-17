import { createRouter, createWebHistory } from 'vue-router'
import { auth } from './store/auth.js'
import Login from './views/Login.vue'
import SetupWizard from './views/SetupWizard.vue'
import Dashboard from './views/Dashboard.vue'
import Devices from './views/Devices.vue'
import LatestData from './views/LatestData.vue'
import DeviceDetail from './views/DeviceDetail.vue'
import CardGrid from './views/CardGrid.vue'
// 拓扑按需加载：G6 体积大（~700KB gzip 前），非拓扑访问不下载
const TopoMaps = () => import('./views/TopoMaps.vue')
const TopoMapView = () => import('./views/TopoMapView.vue')
const TopoIcons = () => import('./views/TopoIcons.vue')
import Templates from './views/Templates.vue'
import CardTemplates from './views/CardTemplates.vue'
import Agents from './views/Agents.vue'
import Logs from './views/Logs.vue'
import Alerts from './views/Alerts.vue'
import Reports from './views/Reports.vue'
import Discovery from './views/Discovery.vue'
import TemplateEdit from './views/TemplateEdit.vue'
import TemplateTriggers from './views/TemplateTriggers.vue'
import GlobalVars from './views/GlobalVars.vue'
import GlobalTransforms from './views/GlobalTransforms.vue'
import Settings from './views/Settings.vue'
import GlobalConfig from './views/GlobalConfig.vue'
import Users from './views/Users.vue'

export const router = createRouter({
  history: createWebHistory(),
  routes: [
    { path: '/login', component: Login },
    // 安装向导（setup-wizard）：hub 安装模式专用入口；安装完成（API 404）时
    // 组件自跳登录页，无需额外守卫。
    { path: '/setup', component: SetupWizard },
    { path: '/', redirect: '/dashboard' },
    { path: '/dashboard', component: Dashboard },
    { path: '/devices', component: Devices },
    { path: '/latest', component: LatestData },
    { path: '/devices/:id', component: DeviceDetail, props: true },
    { path: '/devices/:id/cards/:cardKey', component: CardGrid, props: true },
    { path: '/topology', component: TopoMaps },
    { path: '/topology/:id', component: TopoMapView, props: true },
    { path: '/topo-icons', component: TopoIcons, meta: { nav: 'config' } },
    { path: '/templates', component: Templates, meta: { nav: 'config' } },
    { path: '/templates/new', name: 'template-new', component: TemplateEdit, meta: { nav: 'config' } },
    { path: '/templates/:id/edit', component: TemplateEdit, props: true, meta: { nav: 'config' } },
    { path: '/templates/:id/triggers', component: TemplateTriggers, props: true, meta: { nav: 'config' } },
    { path: '/card-templates', component: CardTemplates, meta: { nav: 'config' } },
    { path: '/global-vars', component: GlobalVars, meta: { nav: 'config' } },
    { path: '/global-transforms', component: GlobalTransforms, meta: { nav: 'config' } },
    { path: '/settings', component: Settings, meta: { nav: 'settings' } },
    { path: '/global-config', component: GlobalConfig, meta: { nav: 'settings' } },
    { path: '/users', component: Users, meta: { nav: 'settings' } },
    { path: '/agents', component: Agents },
    { path: '/alerts', component: Alerts },
    { path: '/reports', component: Reports },
    { path: '/discover', component: Discovery },
    { path: '/logs', component: Logs },
  ],
})

// 前端路由守卫：未认证一律导向登录页。
router.beforeEach(async (to) => {
  if (to.path === '/login' || to.path === '/setup') return true
  if (!auth.checked) await auth.check()
  return auth.loggedIn ? true : '/login'
})
