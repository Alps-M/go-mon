<script setup>
// 登录页：参考 guohaolian/animatedlogin（互动动画角色）改造为 Vue3 组合式实现。
// 左侧 4 个纯 CSS 角色跟随鼠标/输入状态变化：空闲眼球跟随、随机眨眼、
// 输入用户名时互相对视、输入密码时转头回避、显示密码时紫色角色偷看、
// 登录失败时沮丧表情 + 摇头。右侧表单保留原有 api.login 登录逻辑。
import { onBeforeUnmount, onMounted, ref } from 'vue'
import { useRouter } from 'vue-router'
import { api } from '../api/index.js'
import { toast } from '../toast.js'
import { auth } from '../store/auth.js'

const router = useRouter()
// 构建版本（F-7）：Makefile/Dockerfile 构建时经 VITE_BUILD_VERSION 注入
// （vite 静态替换 import.meta.env），本地直接 npm run build 未注入时显示 dev。
const BUILD_VERSION = import.meta.env.VITE_BUILD_VERSION || 'dev'
const username = ref('admin')
const password = ref('')
const busy = ref(false)
const loginOk = ref(false)
const showPassword = ref(false)
const loginError = ref('')
const pwdErr = ref(false)

// ---- 角色状态（与参考项目状态机一致） ----
const mouseX = ref(0)
const mouseY = ref(0)
const isTyping = ref(false)
const isLookingAtEachOther = ref(false)
const isPurpleBlinking = ref(false)
const isBlackBlinking = ref(false)
const isPurplePeeking = ref(false)
const isPasswordFocused = ref(false)
const isLoginError = ref(false)
const isLoginSuccess = ref(false)

// ---- 模板 refs ----
const purple = ref(null)
const black = ref(null)
const orange = ref(null)
const yellow = ref(null)
const purpleEyes = ref(null)
const purpleEyeL = ref(null)
const purpleEyeR = ref(null)
const purplePupilL = ref(null)
const purplePupilR = ref(null)
const blackEyes = ref(null)
const blackEyeL = ref(null)
const blackEyeR = ref(null)
const blackPupilL = ref(null)
const blackPupilR = ref(null)
const orangeEyes = ref(null)
const orangePupilL = ref(null)
const orangePupilR = ref(null)
const orangeMouth = ref(null)
const yellowEyes = ref(null)
const yellowPupilL = ref(null)
const yellowPupilR = ref(null)
const yellowMouth = ref(null)

let typingTimer = null
let errorRecoverTimer = null
let blinkTimerP = null
let blinkTimerB = null
let peekTimer = null

function onMove(e) {
  mouseX.value = e.clientX
  mouseY.value = e.clientY
  if (!isTyping.value && !isLoginError.value) updateCharacters()
}

function setTyping(typing) {
  clearLoginErrorFace()
  isTyping.value = typing
  if (typing) {
    isLookingAtEachOther.value = true
    clearTimeout(typingTimer)
    typingTimer = setTimeout(() => {
      isLookingAtEachOther.value = false
      updateCharacters()
    }, 800)
  } else {
    isLookingAtEachOther.value = false
  }
  updateCharacters()
}

function togglePassword() {
  showPassword.value = !showPassword.value
  if (showPassword.value && password.value.length > 0) schedulePeek()
  updateCharacters()
}

function scheduleBlink(which) {
  const flag = which === 'p' ? isPurpleBlinking : isBlackBlinking
  const t = setTimeout(() => {
    flag.value = true
    updateCharacters()
    setTimeout(() => {
      flag.value = false
      updateCharacters()
      scheduleBlink(which)
    }, 150)
  }, Math.random() * 4000 + 3000)
  if (which === 'p') blinkTimerP = t
  else blinkTimerB = t
}

function schedulePeek() {
  peekTimer = setTimeout(() => {
    if (password.value.length > 0 && showPassword.value) {
      isPurplePeeking.value = true
      updateCharacters()
      setTimeout(() => {
        isPurplePeeking.value = false
        updateCharacters()
        schedulePeek()
      }, 800)
    }
  }, Math.random() * 3000 + 2000)
}

// calcPosition 根据鼠标位置计算角色视线偏移与身体倾斜（与参考公式一致）
function calcPosition(elm) {
  if (!elm) return { faceX: 0, faceY: 0, bodySkew: 0 }
  const rect = elm.getBoundingClientRect()
  const cx = rect.left + rect.width / 2
  const cy = rect.top + rect.height / 3
  const dx = mouseX.value - cx
  const dy = mouseY.value - cy
  return {
    faceX: Math.max(-15, Math.min(15, dx / 20)),
    faceY: Math.max(-10, Math.min(10, dy / 30)),
    bodySkew: Math.max(-6, Math.min(6, -dx / 120)),
  }
}

function calcPupilOffset(elm, maxDist) {
  if (!elm) return { x: 0, y: 0 }
  const rect = elm.getBoundingClientRect()
  const dx = mouseX.value - (rect.left + rect.width / 2)
  const dy = mouseY.value - (rect.top + rect.height / 2)
  const dist = Math.min(Math.sqrt(dx * dx + dy * dy), maxDist)
  const angle = Math.atan2(dy, dx)
  return { x: Math.cos(angle) * dist, y: Math.sin(angle) * dist }
}

function updateCharacters() {
  if (!purple.value) return
  const pPos = calcPosition(purple.value)
  const bPos = calcPosition(black.value)
  const oPos = calcPosition(orange.value)
  const yPos = calcPosition(yellow.value)

  const pwdLen = password.value.length
  const isShowingPwd = pwdLen > 0 && showPassword.value
  const isLookingAway = isPasswordFocused.value && !showPassword.value

  // ---- 紫色身体 ----
  if (isLoginSuccess.value) {
    purple.value.style.transform = 'skewX(0deg)'
    purple.value.style.height = '410px'
    purpleEyeL.value.style.height = '5px'
    purpleEyeR.value.style.height = '5px'
    purpleEyes.value.style.left = '45px'
    purpleEyes.value.style.top = '30px'
    purplePupilL.value.style.transform = 'translate(0px, 0px)'
    purplePupilR.value.style.transform = 'translate(0px, 0px)'
  } else if (isShowingPwd) {
    purple.value.style.transform = 'skewX(0deg)'
    purple.value.style.height = '370px'
  } else if (isLookingAway) {
    purple.value.style.transform = 'skewX(-14deg) translateX(-20px)'
    purple.value.style.height = '410px'
  } else if (isTyping.value) {
    purple.value.style.transform = `skewX(${pPos.bodySkew - 12}deg) translateX(40px)`
    purple.value.style.height = '410px'
  } else {
    purple.value.style.transform = `skewX(${pPos.bodySkew}deg)`
    purple.value.style.height = '370px'
  }

  // 紫色眼睛
  purpleEyeL.value.style.height = isPurpleBlinking.value ? '2px' : '18px'
  purpleEyeR.value.style.height = isPurpleBlinking.value ? '2px' : '18px'
  if (isLoginError.value) {
    purpleEyes.value.style.left = '30px'
    purpleEyes.value.style.top = '55px'
    purplePupilL.value.style.transform = 'translate(-3px, 4px)'
    purplePupilR.value.style.transform = 'translate(-3px, 4px)'
  } else if (isLookingAway) {
    purpleEyes.value.style.left = '20px'
    purpleEyes.value.style.top = '25px'
    purplePupilL.value.style.transform = 'translate(-5px, -5px)'
    purplePupilR.value.style.transform = 'translate(-5px, -5px)'
  } else if (isShowingPwd) {
    purpleEyes.value.style.left = '20px'
    purpleEyes.value.style.top = '35px'
    const px = isPurplePeeking.value ? 4 : -4
    const py = isPurplePeeking.value ? 5 : -4
    purplePupilL.value.style.transform = `translate(${px}px, ${py}px)`
    purplePupilR.value.style.transform = `translate(${px}px, ${py}px)`
  } else if (isLookingAtEachOther.value) {
    purpleEyes.value.style.left = '55px'
    purpleEyes.value.style.top = '65px'
    purplePupilL.value.style.transform = 'translate(3px, 4px)'
    purplePupilR.value.style.transform = 'translate(3px, 4px)'
  } else {
    purpleEyes.value.style.left = 45 + pPos.faceX + 'px'
    purpleEyes.value.style.top = 40 + pPos.faceY + 'px'
    const po = calcPupilOffset(purpleEyeL.value, 5)
    purplePupilL.value.style.transform = `translate(${po.x}px, ${po.y}px)`
    purplePupilR.value.style.transform = `translate(${po.x}px, ${po.y}px)`
  }

  // ---- 黑色身体 ----
  if (isLoginSuccess.value) {
    black.value.style.transform = 'skewX(0deg)'
  } else if (isShowingPwd) {
    black.value.style.transform = 'skewX(0deg)'
  } else if (isLookingAway) {
    black.value.style.transform = 'skewX(12deg) translateX(-10px)'
  } else if (isLookingAtEachOther.value) {
    black.value.style.transform = `skewX(${bPos.bodySkew * 1.5 + 10}deg) translateX(20px)`
  } else if (isTyping.value) {
    black.value.style.transform = `skewX(${bPos.bodySkew * 1.5}deg)`
  } else {
    black.value.style.transform = `skewX(${bPos.bodySkew}deg)`
  }

  // 黑色眼睛
  if (isLoginSuccess.value) {
    blackEyeL.value.style.height = '4px'
    blackEyeR.value.style.height = '4px'
    blackEyes.value.style.left = '26px'
    blackEyes.value.style.top = '22px'
    blackPupilL.value.style.transform = 'translate(0px, 0px)'
    blackPupilR.value.style.transform = 'translate(0px, 0px)'
  } else {
    blackEyeL.value.style.height = isBlackBlinking.value ? '2px' : '16px'
    blackEyeR.value.style.height = isBlackBlinking.value ? '2px' : '16px'
    if (isLoginError.value) {
      blackEyes.value.style.left = '15px'
      blackEyes.value.style.top = '40px'
      blackPupilL.value.style.transform = 'translate(-3px, 4px)'
      blackPupilR.value.style.transform = 'translate(-3px, 4px)'
    } else if (isLookingAway) {
      blackEyes.value.style.left = '10px'
      blackEyes.value.style.top = '20px'
      blackPupilL.value.style.transform = 'translate(-4px, -5px)'
      blackPupilR.value.style.transform = 'translate(-4px, -5px)'
    } else if (isShowingPwd) {
      blackEyes.value.style.left = '10px'
      blackEyes.value.style.top = '28px'
      blackPupilL.value.style.transform = 'translate(-4px, -4px)'
      blackPupilR.value.style.transform = 'translate(-4px, -4px)'
    } else if (isLookingAtEachOther.value) {
      blackEyes.value.style.left = '32px'
      blackEyes.value.style.top = '12px'
      blackPupilL.value.style.transform = 'translate(0px, -4px)'
      blackPupilR.value.style.transform = 'translate(0px, -4px)'
    } else {
      blackEyes.value.style.left = 26 + bPos.faceX + 'px'
      blackEyes.value.style.top = 32 + bPos.faceY + 'px'
      const bo = calcPupilOffset(blackEyeL.value, 4)
      blackPupilL.value.style.transform = `translate(${bo.x}px, ${bo.y}px)`
      blackPupilR.value.style.transform = `translate(${bo.x}px, ${bo.y}px)`
    }
  }

  // ---- 橙色 ----
  if (isLoginError.value) {
    orangeMouth.value.style.left = 80 + oPos.faceX + 'px'
    orangeMouth.value.style.top = '130px'
  }
  orange.value.style.transform = isLoginSuccess.value || isShowingPwd ? 'skewX(0deg)' : `skewX(${oPos.bodySkew}deg)`

  if (isLoginSuccess.value) {
    orangeEyes.value.style.left = '82px'
    orangeEyes.value.style.top = '78px'
    orangePupilL.value.style.transform = 'scale(0.25)'
    orangePupilR.value.style.transform = 'scale(0.25)'
  } else if (isLoginError.value) {
    orangeEyes.value.style.left = '60px'
    orangeEyes.value.style.top = '95px'
    orangePupilL.value.style.transform = 'translate(-3px, 4px)'
    orangePupilR.value.style.transform = 'translate(-3px, 4px)'
  } else if (isLookingAway) {
    orangeEyes.value.style.left = '50px'
    orangeEyes.value.style.top = '75px'
    orangePupilL.value.style.transform = 'translate(-5px, -5px)'
    orangePupilR.value.style.transform = 'translate(-5px, -5px)'
  } else if (isShowingPwd) {
    orangeEyes.value.style.left = '50px'
    orangeEyes.value.style.top = '85px'
    orangePupilL.value.style.transform = 'translate(-5px, -4px)'
    orangePupilR.value.style.transform = 'translate(-5px, -4px)'
  } else {
    orangeEyes.value.style.left = 82 + oPos.faceX + 'px'
    orangeEyes.value.style.top = 90 + oPos.faceY + 'px'
    const oo = calcPupilOffset(orangePupilL.value, 5)
    orangePupilL.value.style.transform = `translate(${oo.x}px, ${oo.y}px)`
    orangePupilR.value.style.transform = `translate(${oo.x}px, ${oo.y}px)`
  }

  // ---- 黄色 ----
  yellow.value.style.transform = isLoginSuccess.value || isShowingPwd ? 'skewX(0deg)' : `skewX(${yPos.bodySkew}deg)`

  if (isLoginSuccess.value) {
    yellowEyes.value.style.left = '52px'
    yellowEyes.value.style.top = '28px'
    yellowPupilL.value.style.transform = 'scale(0.25)'
    yellowPupilR.value.style.transform = 'scale(0.25)'
    yellowMouth.value.style.left = '40px'
    yellowMouth.value.style.top = '88px'
    yellowMouth.value.style.transform = 'rotate(0deg)'
  } else if (isLoginError.value) {
    yellowEyes.value.style.left = '35px'
    yellowEyes.value.style.top = '45px'
    yellowPupilL.value.style.transform = 'translate(-3px, 4px)'
    yellowPupilR.value.style.transform = 'translate(-3px, 4px)'
    yellowMouth.value.style.left = '30px'
    yellowMouth.value.style.top = '92px'
    yellowMouth.value.style.transform = 'rotate(-8deg)'
  } else if (isLookingAway) {
    yellowEyes.value.style.left = '20px'
    yellowEyes.value.style.top = '30px'
    yellowPupilL.value.style.transform = 'translate(-5px, -5px)'
    yellowPupilR.value.style.transform = 'translate(-5px, -5px)'
    yellowMouth.value.style.left = '15px'
    yellowMouth.value.style.top = '78px'
    yellowMouth.value.style.transform = 'rotate(0deg)'
  } else if (isShowingPwd) {
    yellowEyes.value.style.left = '20px'
    yellowEyes.value.style.top = '35px'
    yellowPupilL.value.style.transform = 'translate(-5px, -4px)'
    yellowPupilR.value.style.transform = 'translate(-5px, -4px)'
    yellowMouth.value.style.left = '10px'
    yellowMouth.value.style.top = '88px'
    yellowMouth.value.style.transform = 'rotate(0deg)'
  } else {
    yellowEyes.value.style.left = 52 + yPos.faceX + 'px'
    yellowEyes.value.style.top = 40 + yPos.faceY + 'px'
    const yo = calcPupilOffset(yellowPupilL.value, 5)
    yellowPupilL.value.style.transform = `translate(${yo.x}px, ${yo.y}px)`
    yellowPupilR.value.style.transform = `translate(${yo.x}px, ${yo.y}px)`
    yellowMouth.value.style.left = 40 + yPos.faceX + 'px'
    yellowMouth.value.style.top = 88 + yPos.faceY + 'px'
    yellowMouth.value.style.transform = 'rotate(0deg)'
  }
}

// shakeEls 参与摇头动画的元素集合
function shakeEls() {
  return [purpleEyes.value, blackEyes.value, orangeEyes.value, yellowEyes.value, yellowMouth.value, orangeMouth.value]
}

// clearLoginErrorFace 用户重新交互时立即终止失败表情（不等 2.5s 自然恢复），
// 否则恢复窗口内的输入会一直沿用沮丧视线方向
function clearLoginErrorFace() {
  if (!isLoginError.value) return
  isLoginError.value = false
  clearTimeout(errorRecoverTimer)
  const els = shakeEls().filter(Boolean)
  // 摇头动画让其自然播完（约 0.85s）后再清 class：中途移除会骤停跳变，
  // 动画期间 translate 覆盖内联样式，结束后由 0.7s transition 平滑衔接复位
  setTimeout(() => els.forEach((el) => el.classList.remove('shake-head')), 850)
  orangeMouth.value?.classList.remove('visible')
  updateCharacters()
}

// triggerLoginError 失败表情：沮丧姿态 → 摇头 → 2.5s 恢复（与参考时序一致）
function triggerLoginError() {
  clearTimeout(errorRecoverTimer)
  const els = shakeEls().filter(Boolean)
  els.forEach((el) => el.classList.remove('shake-head'))
  void document.body.offsetHeight // 强制回流确保连续触发时动画重播

  isLoginError.value = true
  isPasswordFocused.value = false
  updateCharacters()
  orangeMouth.value.classList.add('visible')

  setTimeout(() => {
    els.forEach((el) => el.classList.add('shake-head'))
  }, 350)

  errorRecoverTimer = setTimeout(() => {
    isLoginError.value = false
    orangeMouth.value.classList.remove('visible')
    els.forEach((el) => el.classList.remove('shake-head'))
    updateCharacters()
  }, 2500)
}

// celebrate 登录成功：角色眯眼微笑 + 集体弹跳庆祝，随后整页淡出跳转
function celebrate() {
  clearLoginErrorFace()
  isLoginSuccess.value = true
  updateCharacters()
  ;[purple.value, black.value, orange.value, yellow.value].filter(Boolean).forEach((el, i) => {
    el.classList.remove('celebrate')
    void el.offsetHeight
    el.style.animationDelay = i * 90 + 'ms'
    el.classList.add('celebrate')
  })
}

// poke 点击角色的个体化小动画（squash & stretch，各自性格不同）
const pokeTimers = {}
const pokeDur = { p: 750, b: 650, o: 850, y: 700 }
function poke(name, el) {
  if (!el) return
  const cls = 'poke-' + name
  el.classList.remove(cls)
  void el.offsetHeight
  el.classList.add(cls)
  clearTimeout(pokeTimers[name])
  pokeTimers[name] = setTimeout(() => el.classList.remove(cls), pokeDur[name] + 50)
}

async function submit() {
  if (busy.value) return
  busy.value = true
  loginError.value = ''
  pwdErr.value = false
  try {
    await api.login(username.value, password.value)
    // 拉取 /api/auth/me 填充 role/permissions：导航按 hasPerm 显隐，
    // 不拉取则登录后导航全空，需刷新（路由守卫触发 check）才恢复
    await auth.check()
    toast.success('登录成功')
    loginOk.value = true
    celebrate()
    setTimeout(() => router.push('/dashboard'), 1200)
  } catch (e) {
    loginError.value = e.message || '登录失败'
    pwdErr.value = true
    triggerLoginError()
  } finally {
    busy.value = false
  }
}

onMounted(() => {
  document.addEventListener('mousemove', onMove)
  scheduleBlink('p')
  scheduleBlink('b')
  updateCharacters()
})

onBeforeUnmount(() => {
  document.removeEventListener('mousemove', onMove)
  clearTimeout(typingTimer)
  clearTimeout(errorRecoverTimer)
  clearTimeout(blinkTimerP)
  clearTimeout(blinkTimerB)
  clearTimeout(peekTimer)
  Object.values(pokeTimers).forEach(clearTimeout)
})
</script>

<template>
  <div class="login-page">
    <!-- 左侧：动画角色舞台（参考项目浅灰紫渐变，角色配色为其设计） -->
    <div class="left-panel">
      <div class="logo">
        <span class="logo-badge">G</span>
        <span>Go-mon</span>
      </div>
      <div class="characters-wrapper">
        <div class="characters-scene">
          <div ref="purple" class="character char-purple" title="戳一下" @click="poke('p', purple)">
            <div ref="purpleEyes" class="eyes" style="left: 45px; top: 40px; gap: 28px">
              <div ref="purpleEyeL" class="eyeball" style="width: 18px; height: 18px">
                <div ref="purplePupilL" class="pupil" style="width: 7px; height: 7px"></div>
              </div>
              <div ref="purpleEyeR" class="eyeball" style="width: 18px; height: 18px">
                <div ref="purplePupilR" class="pupil" style="width: 7px; height: 7px"></div>
              </div>
            </div>
          </div>
          <div ref="black" class="character char-black" title="戳一下" @click="poke('b', black)">
            <div ref="blackEyes" class="eyes" style="left: 26px; top: 32px; gap: 20px">
              <div ref="blackEyeL" class="eyeball" style="width: 16px; height: 16px">
                <div ref="blackPupilL" class="pupil" style="width: 6px; height: 6px"></div>
              </div>
              <div ref="blackEyeR" class="eyeball" style="width: 16px; height: 16px">
                <div ref="blackPupilR" class="pupil" style="width: 6px; height: 6px"></div>
              </div>
            </div>
          </div>
          <div ref="orange" class="character char-orange" title="戳一下" @click="poke('o', orange)">
            <div ref="orangeEyes" class="eyes" style="left: 82px; top: 90px; gap: 28px">
              <div ref="orangePupilL" class="bare-pupil"></div>
              <div ref="orangePupilR" class="bare-pupil"></div>
            </div>
            <div ref="orangeMouth" class="orange-mouth" style="left: 90px; top: 120px"></div>
          </div>
          <div ref="yellow" class="character char-yellow" title="戳一下" @click="poke('y', yellow)">
            <div ref="yellowEyes" class="eyes" style="left: 52px; top: 40px; gap: 20px">
              <div ref="yellowPupilL" class="bare-pupil"></div>
              <div ref="yellowPupilR" class="bare-pupil"></div>
            </div>
            <div ref="yellowMouth" class="yellow-mouth" style="left: 40px; top: 88px"></div>
          </div>
        </div>
      </div>
      <div class="footer-note">轻量 SNMP 采集监控系统</div>
    </div>

    <!-- 右侧：登录表单（项目暗色风格 + 参考项目下划线输入框与按钮动效） -->
    <div class="right-panel">
      <form class="form-container" @submit.prevent="submit">
        <div class="form-header">
          <h1>欢迎回来</h1>
          <p>请输入账号信息登录</p>
        </div>

        <div v-if="loginError" class="error-msg">{{ loginError }}</div>

        <div class="form-group">
          <label>用户名</label>
          <input v-model="username" type="text" autocomplete="username" @focus="setTyping(true)" @blur="setTyping(false)" />
        </div>

        <div class="form-group">
          <label :class="{ 'error-label': pwdErr }">密码</label>
          <div class="input-wrapper">
            <input
              v-model="password"
              :type="showPassword ? 'text' : 'password'"
              autocomplete="current-password"
              :class="{ error: pwdErr }"
              @focus="clearLoginErrorFace(); isPasswordFocused = true; updateCharacters()"
              @blur="isPasswordFocused = false; updateCharacters()"
              @input="clearLoginErrorFace()"
            />
            <button type="button" class="toggle-password" :title="showPassword ? '隐藏密码' : '显示密码'" @click="togglePassword">
              <svg v-if="!showPassword" width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z" />
                <circle cx="12" cy="12" r="3" />
              </svg>
              <svg v-else width="18" height="18" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round">
                <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19" />
                <path d="M14.12 14.12a3 3 0 1 1-4.24-4.24" />
                <line x1="1" y1="1" x2="23" y2="23" />
              </svg>
            </button>
          </div>
        </div>

        <!-- 登录按钮：悬停文字滑出、紫色层 + 箭头滑入；成功变绿显示对勾 -->
        <button type="submit" class="btn-login" :class="{ ok: loginOk }" :disabled="busy">
          <span class="btn-text">{{ loginOk ? '✓ 登录成功' : busy ? '登录中…' : '登 录' }}</span>
          <span class="btn-hover-content">
            <span>登 录</span>
            <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round">
              <line x1="5" y1="12" x2="19" y2="12" />
              <polyline points="12 5 19 12 12 19" />
            </svg>
          </span>
        </button>
      </form>
    </div>
    <!-- 构建版本（F-7 版本统一基建）：构建时经 VITE_BUILD_VERSION 注入（Makefile/Dockerfile），未注入显示 dev -->
    <p class="build-ver">Go-mon {{ BUILD_VERSION }}</p>
  </div>
</template>

<style scoped>
.login-page {
  display: grid;
  grid-template-columns: 1fr 1fr;
  min-height: 100vh;
}

/* ============ 左侧角色舞台（氛围玻璃语言：深空渐变 + 双光晕 + 舞台聚光） ============ */
.left-panel {
  position: relative;
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  background: linear-gradient(160deg, hsl(230 30% 13%) 0%, hsl(234 26% 10%) 55%, hsl(238 24% 8%) 100%);
  padding: 40px 48px;
  overflow: hidden;
}
/* 光晕 1：品牌蓝，右上（与全站 body::before 光晕同语言，密度更高） */
.left-panel::after {
  content: '';
  position: absolute;
  top: 12%;
  right: 8%;
  width: 320px;
  height: 320px;
  background: rgba(46, 141, 255, 0.16);
  border-radius: 50%;
  filter: blur(90px);
}
/* 光晕 2：深紫，左下 */
.left-panel::before {
  content: '';
  position: absolute;
  bottom: 10%;
  left: 6%;
  width: 380px;
  height: 380px;
  background: rgba(124, 82, 255, 0.14);
  border-radius: 50%;
  filter: blur(110px);
}
.logo {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 16px;
  font-weight: 600;
  color: #fff;
  z-index: 10;
  position: relative;
}
.logo-badge {
  width: 30px;
  height: 30px;
  display: inline-flex;
  align-items: center;
  justify-content: center;
  background: rgba(255, 255, 255, 0.18);
  backdrop-filter: blur(8px);
  border-radius: 8px;
  font-weight: 700;
}
.characters-wrapper {
  position: relative;
  z-index: 10;
  display: flex;
  align-items: flex-end;
  justify-content: center;
  height: 420px;
}
/* 舞台聚光：角色脚下柔光晕，暗背景上把黑色角色从底色里托出来 */
.characters-wrapper::before {
  content: '';
  position: absolute;
  bottom: -20px;
  left: 50%;
  transform: translateX(-50%);
  width: 520px;
  height: 160px;
  background: radial-gradient(50% 60% at 50% 100%, rgba(255, 255, 255, 0.10) 0%, transparent 72%);
  filter: blur(18px);
  pointer-events: none;
}
.footer-note {
  font-size: 13px;
  color: rgba(255, 255, 255, 0.5);
  z-index: 10;
  position: relative;
}

/* ============ 角色（纯 CSS 图形，规格与参考项目一致） ============ */
.characters-scene { position: relative; width: 480px; height: 360px; }
.character {
  position: absolute;
  bottom: 0;
  transition: all 0.7s ease-in-out;
  transform-origin: bottom center;
  cursor: pointer;
  user-select: none;
  -webkit-tap-highlight-color: transparent;
}

/* 点击角色（poke）：squash & stretch，各角色性格不同 */
@keyframes pokeSquash {
  0%, 100% { transform: scale(1, 1); }
  30% { transform: scale(1.08, 0.87); }
  60% { transform: scale(0.97, 1.05); }
}
@keyframes pokeShy {
  0%, 100% { transform: translateX(0) scale(1); }
  20% { transform: translateX(-7px) scale(0.96); }
  45% { transform: translateX(6px) scale(0.96); }
  70% { transform: translateX(-3px) scale(0.98); }
  85% { transform: translateX(1px) scale(1); }
}
@keyframes pokeWobble {
  0%, 100% { transform: rotate(0deg); }
  25% { transform: rotate(-4deg); }
  50% { transform: rotate(3.5deg); }
  75% { transform: rotate(-2deg); }
}
@keyframes pokeHop {
  0%, 100% { transform: translateY(0); }
  35% { transform: translateY(-18px); }
  62% { transform: translateY(0); }
  82% { transform: translateY(-6px); }
}
.char-purple.poke-p { animation: pokeSquash 0.7s cubic-bezier(0.36, 0.07, 0.19, 0.97); }
.char-black.poke-b { animation: pokeShy 0.6s cubic-bezier(0.36, 0.07, 0.19, 0.97); }
.char-orange.poke-o { animation: pokeWobble 0.8s cubic-bezier(0.36, 0.07, 0.19, 0.97); }
.char-yellow.poke-y { animation: pokeHop 0.65s cubic-bezier(0.36, 0.07, 0.19, 0.97); }
.char-purple { left: 60px; width: 170px; height: 370px; background: #6c3ff5; border-radius: 10px 10px 0 0; z-index: 1; }
.char-black { left: 220px; width: 115px; height: 290px; background: #2d2d2d; border-radius: 8px 8px 0 0; z-index: 2; box-shadow: 0 0 0 1px rgba(255, 255, 255, 0.08); }
.char-orange { left: 0; width: 230px; height: 190px; background: #ff9b6b; border-radius: 115px 115px 0 0; z-index: 3; }
.char-yellow { left: 290px; width: 135px; height: 215px; background: #e8d754; border-radius: 68px 68px 0 0; z-index: 4; }

.eyes { position: absolute; display: flex; transition: all 0.7s ease-in-out; }
.eyeball {
  border-radius: 50%;
  background: white;
  display: flex;
  align-items: center;
  justify-content: center;
  transition: height 0.15s ease;
  overflow: hidden;
}
.pupil { border-radius: 50%; background: #2d2d2d; transition: transform 0.1s ease-out; }
.bare-pupil { width: 12px; height: 12px; border-radius: 50%; background: #2d2d2d; transition: transform 0.7s ease-in-out; }
.yellow-mouth {
  position: absolute;
  width: 50px;
  height: 4px;
  background: #2d2d2d;
  border-radius: 2px;
  transition: all 0.7s ease-in-out;
}
.orange-mouth {
  position: absolute;
  width: 28px;
  height: 14px;
  border: 3px solid #2d2d2d;
  border-top: none;
  border-radius: 0 0 14px 14px;
  opacity: 0;
  transition: all 0.7s ease-in-out;
}
.orange-mouth.visible { opacity: 1; }

/* 摇头动画（失败表情第二阶段） */
@keyframes shakeHead {
  0%, 100% { translate: 0 0; }
  10% { translate: -9px 0; }
  20% { translate: 7px 0; }
  30% { translate: -6px 0; }
  40% { translate: 5px 0; }
  50% { translate: -4px 0; }
  60% { translate: 3px 0; }
  70% { translate: -2px 0; }
  80% { translate: 1px 0; }
  90% { translate: -0.5px 0; }
}
.eyes.shake-head,
.yellow-mouth.shake-head,
.orange-mouth.shake-head {
  animation: shakeHead 0.8s cubic-bezier(0.36, 0.07, 0.19, 0.97) both;
}

/* 登录成功：角色依次弹跳庆祝（动画覆盖内联 transform，结束回落无跳变） */
@keyframes celebrateJump {
  0%, 100% { transform: translateY(0) skewX(0deg); }
  30% { transform: translateY(-26px) skewX(0deg); }
  50% { transform: translateY(0) skewX(0deg); }
  70% { transform: translateY(-12px) skewX(0deg); }
  85% { transform: translateY(-3px) skewX(0deg); }
}
.character.celebrate {
  animation: celebrateJump 0.75s cubic-bezier(0.36, 0.07, 0.19, 0.97) 2 both;
}

/* ============ 右侧表单（氛围玻璃语言：全屏氛围背景 + 真玻璃卡承载表单） ============ */
.right-panel {
  display: flex;
  align-items: center;
  justify-content: center;
  background: transparent;
  padding: 40px;
}
.form-container {
  width: 100%;
  max-width: 400px;
  /* L3 真玻璃卡：backdrop blur + 顶部光泽线 + 白 alpha 描边（与全站 dialog 同式） */
  background: color-mix(in srgb, var(--bg-panel) 55%, transparent);
  backdrop-filter: blur(32px) saturate(1.5);
  -webkit-backdrop-filter: blur(32px) saturate(1.5);
  box-shadow: inset 0 1px 0 var(--sheen), 0 0 0 1px var(--edge), 0 24px 70px rgba(0, 0, 0, 0.30);
  border-radius: var(--radius, 1rem);
  padding: 44px 40px 36px;
}
.form-header { text-align: center; margin-bottom: 32px; }
.form-header h1 {
  font-size: 26px;
  font-weight: 700;
  color: var(--text);
  letter-spacing: -0.5px;
  margin: 0 0 6px;
}
.form-header p { font-size: 13px; color: var(--text-dim); }

.error-msg {
  padding: 10px 14px;
  font-size: 13px;
  color: var(--err);
  background: rgba(220, 38, 38, 0.08);
  border: 1px solid rgba(220, 38, 38, 0.2);
  border-radius: 10px;
  margin-bottom: 16px;
}

.form-group { margin-bottom: 22px; }
.form-group label {
  display: block;
  font-size: 13px;
  font-weight: 500;
  color: var(--text-dim);
  margin-bottom: 8px;
  transition: color 0.3s;
}
.form-group label.error-label { color: var(--err); }
.input-wrapper { position: relative; }
.form-group input {
  width: 100%;
  height: 44px;
  border: none;
  border-bottom: 1.5px solid var(--border);
  padding: 0 40px 0 2px;
  font-size: 15px;
  color: var(--text);
  background: transparent;
  outline: none;
  transition: border-color 0.3s;
}
.form-group input:focus { border-bottom-color: var(--accent); }
.form-group input.error { border-bottom-color: var(--err); }
.form-group input::placeholder { color: var(--text-dim); opacity: 0.6; }
.toggle-password {
  position: absolute;
  right: 0;
  top: 50%;
  transform: translateY(-50%);
  background: none;
  border: none;
  cursor: pointer;
  color: var(--text-dim);
  padding: 6px;
  transition: color 0.2s;
  display: inline-flex;
}
.toggle-password:hover { color: var(--text); }

/* 登录按钮：文字滑出 + 深蓝层箭头滑入；品牌渐变底 + 悬停辉光（--glow 同语言） */
.btn-login {
  position: relative;
  width: 100%;
  height: 48px;
  border-radius: 24px;
  border: 1px solid color-mix(in srgb, var(--accent) 80%, #000 10%);
  background: linear-gradient(135deg, var(--accent) 0%, color-mix(in srgb, var(--accent) 70%, #7c52ff) 100%);
  color: #fff;
  font-size: 15px;
  font-weight: 600;
  cursor: pointer;
  overflow: hidden;
  margin-top: 6px;
  transition: all 0.3s, box-shadow 0.25s;
}
.btn-login:hover:not(:disabled) { box-shadow: var(--glow, 0 4px 18px rgba(46, 141, 255, 0.32)); }
.btn-login:disabled { opacity: 0.65; cursor: not-allowed; }
.btn-login .btn-text { display: inline-block; transition: all 0.3s; }
.btn-login .btn-hover-content {
  position: absolute;
  inset: 0;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  background: color-mix(in srgb, var(--accent) 78%, #000);
  color: #fff;
  opacity: 0;
  transition: all 0.3s;
  border-radius: 24px;
}
.btn-login:hover:not(:disabled) .btn-text { transform: translateX(40px); opacity: 0; }
.btn-login:hover:not(:disabled) .btn-hover-content { opacity: 1; }
.btn-login.ok {
  pointer-events: none;
  background: #15803d;
  border-color: #15803d;
}

/* 响应式：窄屏隐藏角色舞台 */
@media (max-width: 900px) {
  .login-page { grid-template-columns: 1fr; }
  .left-panel { display: none; }
}
</style>
<style scoped>
/* 构建版本角标（F-7 版本统一基建）：登录页右下角小字，低调半透明 */
.build-ver {
  position: fixed;
  right: 14px;
  bottom: 10px;
  font-size: 12px;
  color: var(--text-dim, #8a93a5);
  opacity: 0.65;
  user-select: none;
}
</style>
