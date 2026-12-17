<script setup>
// DashBackdrop.vue：总览大屏沉浸式动态背景（按大屏配置 fx 切换动效）。
// 从 Dashboard.vue 抽出：fixed 全屏铺底沉入内容之下，纯装饰不响应交互；
// 6 种动效均为纯 CSS（粒子星链为 BgNetwork canvas 组件）。
import BgNetwork from '../BgNetwork.vue'

defineProps({ fx: { type: String, default: 'aurora' } })
</script>

<template>
  <div class="dash-bg" :data-fx="fx" aria-hidden="true">
    <template v-if="fx === 'aurora'">
      <i class="db-glow db-glow-1"></i>
      <i class="db-glow db-glow-2"></i>
      <i class="db-glow db-glow-3"></i>
      <i class="db-grid"></i>
    </template>
    <BgNetwork v-else-if="fx === 'network'" />
    <template v-else-if="fx === 'pulse'">
      <div class="db-pulse">
        <i v-for="n in 3" :key="n" class="db-ring" :style="{ '--n': n }"></i>
        <i class="db-core"></i>
      </div>
      <i class="db-grid"></i>
    </template>
    <template v-else-if="fx === 'sweep'">
      <i class="db-sweep"></i>
      <i class="db-grid"></i>
    </template>
    <template v-else-if="fx === 'mesh'">
      <i class="db-mesh"></i>
      <i class="db-grid"></i>
    </template>
    <template v-else-if="fx === 'stars'">
      <i class="db-stars db-stars-a"></i>
      <i class="db-stars db-stars-b"></i>
      <i class="db-meteor db-meteor-1"></i>
      <i class="db-meteor db-meteor-2"></i>
    </template>
  </div>
</template>

<style scoped>
.dash-bg {
  position: fixed;
  inset: 0;
  z-index: -1; /* 负层级沉入 .page 堆叠上下文底部，位于所有内容之下 */
  overflow: hidden;
  pointer-events: none;
  /* 底层色调：主背景向主题色轻晕过渡（暗色深邃、亮色近无痕） */
  background: radial-gradient(ellipse 120% 90% at 70% -10%,
    color-mix(in srgb, var(--accent) 7%, transparent), transparent 60%);
}
/* 漂浮光斑：大径向渐变柔边圆（动画仅 transform，走合成器不引起重绘） */
.db-glow {
  position: absolute;
  border-radius: 50%;
  will-change: transform;
}
.db-glow-1 {
  width: 56vw; height: 56vw;
  left: -12vw; top: -18vw;
  background: radial-gradient(circle,
    color-mix(in srgb, var(--accent) 17%, transparent), transparent 68%);
  animation: db-drift-1 26s ease-in-out infinite alternate;
}
.db-glow-2 {
  width: 44vw; height: 44vw;
  right: -10vw; top: 24vh;
  background: radial-gradient(circle,
    color-mix(in srgb, #8b5cf6 13%, transparent), transparent 68%);
  animation: db-drift-2 33s ease-in-out infinite alternate;
}
.db-glow-3 {
  width: 38vw; height: 38vw;
  left: 28vw; bottom: -16vw;
  background: radial-gradient(circle,
    color-mix(in srgb, var(--ok) 11%, transparent), transparent 68%);
  animation: db-drift-3 39s ease-in-out infinite alternate;
}
@keyframes db-drift-1 { to { transform: translate3d(9vw, 7vh, 0) scale(1.18); } }
@keyframes db-drift-2 { to { transform: translate3d(-7vw, -9vh, 0) scale(1.12); } }
@keyframes db-drift-3 { to { transform: translate3d(6vw, -6vh, 0) scale(1.2); } }
/* 科技网格：线色由 --text 派生自动适配双主题，radial mask 顶部浓、四周渐隐 */
.db-grid {
  position: absolute;
  inset: 0;
  background-image:
    linear-gradient(color-mix(in srgb, var(--text) 4.5%, transparent) 1px, transparent 1px),
    linear-gradient(90deg, color-mix(in srgb, var(--text) 4.5%, transparent) 1px, transparent 1px);
  background-size: 44px 44px;
  -webkit-mask-image: radial-gradient(ellipse 85% 65% at 50% 0%, #000 20%, transparent 75%);
  mask-image: radial-gradient(ellipse 85% 65% at 50% 0%, #000 20%, transparent 75%);
}

/* ---- 背景动效：声呐脉冲（同心圆环自中心扩散 + 呼吸核心点） ---- */
.db-pulse {
  position: absolute;
  left: 50%; top: 38%;
  width: 0; height: 0;
}
.db-ring {
  position: absolute;
  left: 0; top: 0;
  width: 44vmin; height: 44vmin;
  margin: -22vmin;
  border: 1.5px solid color-mix(in srgb, var(--accent) 30%, transparent);
  border-radius: 50%;
  opacity: 0;
  animation: db-ping 6.6s cubic-bezier(0.2, 0.55, 0.4, 1) infinite;
  animation-delay: calc(var(--n, 1) * 2.2s);
}
@keyframes db-ping {
  0% { transform: scale(0.1); opacity: 0; }
  10% { opacity: 0.8; }
  100% { transform: scale(2.8); opacity: 0; }
}
.db-core {
  position: absolute;
  left: 0; top: 0;
  width: 10px; height: 10px;
  margin: -5px;
  border-radius: 50%;
  background: color-mix(in srgb, var(--accent) 75%, transparent);
  box-shadow: 0 0 20px color-mix(in srgb, var(--accent) 55%, transparent);
  animation: db-core-glow 2.2s ease-in-out infinite;
}
@keyframes db-core-glow { 0%, 100% { opacity: 0.45; } 50% { opacity: 1; } }

/* ---- 背景动效：雷达扫描（锥形余辉扇面旋转 + 静态刻度环 + 中心核心点） ---- */
.db-sweep {
  position: absolute;
  left: 50%; top: 42%;
  width: 128vmin; height: 128vmin;
  margin: -64vmin;
  border-radius: 50%;
  background: conic-gradient(from 0deg,
    color-mix(in srgb, var(--accent) 24%, transparent) 0deg,
    transparent 62deg, transparent 360deg);
  animation: db-rotate 8.5s linear infinite;
}
/* 刻度环与核心点绘制在扫描容器的伪元素上（环对称，随容器旋转无感知） */
.db-sweep::before {
  content: '';
  position: absolute;
  inset: 6%;
  border-radius: 50%;
  background:
    radial-gradient(circle, transparent 0 33%, color-mix(in srgb, var(--accent) 16%, transparent) 33.4% 34%, transparent 34.4%),
    radial-gradient(circle, transparent 0 66%, color-mix(in srgb, var(--accent) 16%, transparent) 66.4% 66.8%, transparent 67.2%);
}
.db-sweep::after {
  content: '';
  position: absolute;
  left: 50%; top: 50%;
  width: 8px; height: 8px;
  margin: -4px;
  border-radius: 50%;
  background: color-mix(in srgb, var(--accent) 80%, transparent);
  box-shadow: 0 0 18px color-mix(in srgb, var(--accent) 55%, transparent);
}
@keyframes db-rotate { to { transform: rotate(360deg); } }

/* ---- 背景动效：流动光晕（四层大渐变整体旋转呼吸，与星云光斑相比色块更大更连续） ---- */
.db-mesh {
  position: absolute;
  inset: -22%;
  background:
    radial-gradient(38% 44% at 30% 36%, color-mix(in srgb, var(--accent) 20%, transparent), transparent 70%),
    radial-gradient(36% 40% at 70% 58%, color-mix(in srgb, #8b5cf6 16%, transparent), transparent 70%),
    radial-gradient(32% 36% at 56% 24%, color-mix(in srgb, var(--ok) 13%, transparent), transparent 70%),
    radial-gradient(30% 34% at 42% 76%, color-mix(in srgb, #ec4899 12%, transparent), transparent 70%);
  animation: db-mesh 22s ease-in-out infinite alternate;
}
@keyframes db-mesh {
  from { transform: rotate(0deg) scale(1); }
  to { transform: rotate(16deg) scale(1.25) translateY(-4%); }
}

/* ---- 背景动效：深空星野（双层星点错相闪烁 + 流星划过；星色由 --text 派生适配双主题） ---- */
.db-stars {
  position: absolute;
  inset: 0;
}
.db-stars-a {
  background-image:
    radial-gradient(1.5px 1.5px at 12% 22%, color-mix(in srgb, var(--text) 88%, transparent), transparent),
    radial-gradient(1px 1px at 28% 68%, color-mix(in srgb, var(--text) 70%, transparent), transparent),
    radial-gradient(1.6px 1.6px at 44% 14%, color-mix(in srgb, var(--text) 85%, transparent), transparent),
    radial-gradient(1px 1px at 58% 46%, color-mix(in srgb, var(--text) 65%, transparent), transparent),
    radial-gradient(1.4px 1.4px at 72% 76%, color-mix(in srgb, var(--text) 80%, transparent), transparent),
    radial-gradient(1px 1px at 86% 32%, color-mix(in srgb, var(--text) 72%, transparent), transparent),
    radial-gradient(1.2px 1.2px at 20% 88%, color-mix(in srgb, var(--text) 75%, transparent), transparent),
    radial-gradient(1px 1px at 92% 60%, color-mix(in srgb, var(--text) 68%, transparent), transparent),
    radial-gradient(1.5px 1.5px at 8% 52%, color-mix(in srgb, var(--text) 82%, transparent), transparent),
    radial-gradient(1px 1px at 64% 92%, color-mix(in srgb, var(--text) 70%, transparent), transparent);
  animation: db-twinkle 3.8s ease-in-out infinite alternate;
}
.db-stars-b {
  background-image:
    radial-gradient(1px 1px at 18% 40%, color-mix(in srgb, var(--accent) 75%, transparent), transparent),
    radial-gradient(1.2px 1.2px at 36% 26%, color-mix(in srgb, var(--accent) 60%, transparent), transparent),
    radial-gradient(1px 1px at 52% 74%, color-mix(in srgb, var(--accent) 70%, transparent), transparent),
    radial-gradient(1.3px 1.3px at 68% 18%, color-mix(in srgb, var(--accent) 65%, transparent), transparent),
    radial-gradient(1px 1px at 80% 54%, color-mix(in srgb, var(--accent) 60%, transparent), transparent),
    radial-gradient(1.1px 1.1px at 94% 84%, color-mix(in srgb, var(--accent) 68%, transparent), transparent),
    radial-gradient(1px 1px at 6% 76%, color-mix(in srgb, var(--accent) 62%, transparent), transparent);
  animation: db-twinkle 6.2s ease-in-out infinite alternate;
  animation-delay: 1.6s;
}
@keyframes db-twinkle { from { opacity: 0.3; } to { opacity: 1; } }
/* 流星：细长渐变光迹沿倾斜方向划过，两条错时错位 */
.db-meteor {
  position: absolute;
  width: 150px; height: 1.5px;
  background: linear-gradient(90deg, transparent, color-mix(in srgb, var(--text) 85%, transparent));
  opacity: 0;
  animation: db-meteor 7.5s ease-in infinite;
}
.db-meteor-1 { top: 14%; left: 66%; --tilt: 22deg; }
.db-meteor-2 { top: 34%; left: 20%; --tilt: 18deg; animation-delay: 3.4s; animation-duration: 9s; }
@keyframes db-meteor {
  0% { transform: rotate(var(--tilt, 20deg)) translate3d(0, 0, 0); opacity: 0; }
  4% { opacity: 0.85; }
  12%, 100% { transform: rotate(var(--tilt, 20deg)) translate3d(-40vw, 18vh, 0); opacity: 0; }
}

/* ---- 背景动效：无背景（隐藏背景层，回退纯色页面底） ---- */
.dash-bg[data-fx='none'] { display: none; }
</style>
