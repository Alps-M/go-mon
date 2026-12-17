<template>
  <button
    ref="triggerRef" type="button" role="combobox" aria-haspopup="listbox" :aria-expanded="open"
    class="ddsel-trigger" :class="triggerClass" :style="$attrs.style" v-bind="triggerAttrsRest"
    :disabled="disabled" @click.stop="toggle" @keydown="onTriggerKey" @mousedown.stop
  >
    <span :class="{ ph: !current }" :title="current ? current.label : placeholder">{{ current ? current.label : placeholder }}</span>
  </button>
  <Teleport to="body">
    <!-- 隐形测量器：以最长选项文本量出弹层理想宽（默认只随当前项宽会跳变） -->
    <div ref="sizerRef" class="ddsel-sizer" aria-hidden="true">
      <span v-for="(o, i) in options" :key="'sz' + i">{{ o.group || (o.label != null ? o.label : o.value) }}</span>
    </div>
    <div
      v-if="open && !disabled" ref="panelRef" class="ddsel-panel" :style="panelStyle"
      role="listbox" tabindex="-1" @keydown="onPanelKey" @mousedown.stop
    >
      <template v-for="row in rows" :key="row.key">
        <div v-if="row.type === 'group'" class="ddsel-group">{{ row.text }}</div>
        <div
          v-else class="ddsel-opt" role="option"
          :class="{ on: String(row.o.value) === String(modelValue), act: row.idx === activeIdx }"
          :aria-selected="String(row.o.value) === String(modelValue)"
          @click="pick(row.o)" @mouseenter="activeIdx = row.idx"
        >
          <span v-if="String(row.o.value) === String(modelValue)" class="ddsel-check">✓</span><span class="ddsel-txt">{{ row.o.label != null ? row.o.label : row.o.value }}</span>
        </div>
      </template>
      <div v-if="!options.length" class="ddsel-opt ph">无选项</div>
    </div>
  </Teleport>
</template>

<script>
import { Teleport } from 'vue';

// DropdownSelect：圆角弹出面板的列表选择器（替代原生 <select>）。
// 原生 select 的弹层由浏览器绘制，圆角/阴影不可控；本组件沿用表单控件触发样式
// （bg-input + ring + 下拉箭头）与 popup-panel 弹层语言（同心圆角 + ring 影 + 行 hover）。
//   options: [{ value, label?, group?, dim? }]  —— group 为分组标题行（不可选）；
//   v-model 严格按替换点的值类型（字符串/数字）回传；change 事件复刻原生语义。
export default {
  name: 'DropdownSelect',
  components: { Teleport },
  inheritAttrs: false,
  props: {
    modelValue: { type: [String, Number], default: '' },
    options: { type: Array, default: () => [] },
    disabled: { type: Boolean, default: false },
    placeholder: { type: String, default: '' },
  },
  emits: ['update:modelValue', 'change'],
  data() {
    return { open: false, activeIdx: 0, pos: { left: 0, top: 0, width: 0, up: false }, panelW: 0 };
  },
  computed: {
    triggerAttrs() { return this.$attrs; },
    triggerClass() { return this.$attrs.class; },
    triggerAttrsRest() {
      // class/style 已单独绑定，其余属性（data-v、data-cf 等）透传到触发按钮
      const { class: _c, style: _s, ...rest } = this.$attrs;
      return rest;
    },
    current() {
      const hit = this.options.find((o) => !(o.group && o.value == null) && String(o.value) === String(this.modelValue));
      if (hit) return { label: hit.label != null ? hit.label : hit.value, dim: !!hit.dim };
      if (this.modelValue !== '' && this.modelValue != null) {
        return { label: String(this.modelValue) }; // 值不在候选中：照实显示
      }
      return null;
    },
    realIndexes() { return this.options.map((o, i) => (o.group && o.value == null ? null : i)).filter((i) => i != null); },
    // 渲染行序：value 存在 = 选项行（group 字段此时只表示「归属组」，
    // 组名与上一选项不同时自动插一页组头行）；value 为空且带 group = 纯标题行（旧式）。
    rows() {
      const out = [];
      let curGroup = null;
      let inGroup = false;
      this.options.forEach((o, idx) => {
        if (o.group && o.value == null) {
          out.push({ type: 'group', key: 'gh' + idx, text: o.group });
          curGroup = null; inGroup = false;
          return;
        }
        if (o.group && (!inGroup || o.group !== curGroup)) {
          out.push({ type: 'group', key: 'gb' + idx, text: o.group });
          curGroup = o.group;
        } else if (!o.group) {
          curGroup = null;
        }
        inGroup = true;
        out.push({ type: 'opt', key: 'o' + idx, idx, o });
      });
      return out;
    },
    // 弹层宽 = max(触发行宽, 最长选项文本)，上限取 max(420, 触发行宽)，再不越出视口
    finalPanelWidth() {
      let w = this.panelW || Math.max(this.pos.width, 140);
      w = Math.min(w, Math.max(420, this.pos.width));
      return Math.max(140, Math.min(w, window.innerWidth - 16));
    },
    panelStyle() {
      return {
        left: this.pos.left + 'px',
        top: this.pos.up ? undefined : this.pos.top + 'px',
        bottom: this.pos.up ? (window.innerHeight - this.pos.top + 4) + 'px' : undefined,
        width: this.finalPanelWidth + 'px',
      };
    },
  },
  watch: {
    open(v) {
      if (v) {
        this.measure();
        this.position();
        window.addEventListener('scroll', this.position, true);
        window.addEventListener('resize', this.repositionAll);
        document.addEventListener('mousedown', this.onDocDown, true);
      } else {
        window.removeEventListener('scroll', this.position, true);
        window.removeEventListener('resize', this.repositionAll);
        document.removeEventListener('mousedown', this.onDocDown, true);
      }
    },
    // 选项变化（如级联的指标列表）后重测理想宽
    options() { this.$nextTick(this.measure); },
  },
  mounted() { this.measure(); },
  unmounted() {
    this.open = false;
    window.removeEventListener('scroll', this.position, true);
    window.removeEventListener('resize', this.repositionAll);
    document.removeEventListener('mousedown', this.onDocDown, true);
  },
  methods: {
    repositionAll() { this.measure(); this.position(); },
    // 以隐形测量器量出最长选项的文本宽（字体跟随触发行：各场景 12/12.5/13px 不等）
    measure() {
      const t = this.$refs.triggerRef; const s = this.$refs.sizerRef;
      if (!t) { this.panelW = 0; return; }
      if (s && this.options.length) {
        const cs = getComputedStyle(t);
        s.style.fontSize = cs.fontSize;
        s.style.fontFamily = cs.fontFamily;
        // absolute 元素 shrink-to-fit = 最宽子节点（每行一个 nowrap span）；+26 行内边距 +22 选中行 ✓ 号余量
        this.panelW = Math.round(s.offsetWidth + 48);
      } else {
        this.panelW = 0;
      }
    },
    toggle() {
      if (this.disabled) return;
      this.open ? this.close(true) : this.show();
    },
    show() {
      if (this.disabled || this.open) return;
      // 定位先算好（同帧打开避免弹层闪跳）
      const hi = this.options.findIndex((o) => !(o.group && o.value == null) && String(o.value) === String(this.modelValue));
      const reals = this.realIndexes;
      this.activeIdx = hi >= 0 ? hi : ((reals[0] != null) ? reals[0] : 0);
      this.open = true;
      this.$nextTick(() => this.$refs.panelRef && this.$refs.panelRef.focus());
    },
    close(refocus) {
      this.open = false;
      if (refocus && this.$refs.triggerRef) this.$refs.triggerRef.focus();
    },
    pick(o) {
      this.$emit('update:modelValue', o.value);
      this.$emit('change', o.value);
      this.close(true);
    },
    position() {
      const t = this.$refs.triggerRef;
      if (!t) return;
      const r = t.getBoundingClientRect();
      const need = Math.min(240, Math.max(this.options.length, 1) * 30 + 8);
      const W = this.finalPanelWidth;
      this.pos = {
        left: Math.max(8, Math.min(r.left, window.innerWidth - W - 8)),
        top: r.bottom + 4,
        width: Math.max(r.width, 140),
        up: window.innerHeight - r.bottom < need + 12 && r.top > need + 12,
      };
    },
    onDocDown(e) {
      if (!this.$refs.panelRef || !this.$refs.triggerRef) return;
      if (this.$refs.panelRef.contains(e.target) || this.$refs.triggerRef.contains(e.target)) return;
      this.close(false);
    },
    moveActive(dir) {
      const reals = this.realIndexes;
      if (!reals.length) return;
      const at = reals.indexOf(this.activeIdx);
      const next = at < 0 ? 0 : ((at + dir) % reals.length + reals.length) % reals.length;
      this.activeIdx = reals[next];
      this.$nextTick(() => {
        const el = this.$refs.panelRef && this.$refs.panelRef.querySelector('.ddsel-opt.act');
        if (el) el.scrollIntoView({ block: 'nearest' });
      });
    },
    pickActive() {
      const o = this.options[this.activeIdx];
      if (o && !(o.group && o.value == null)) this.pick(o);
    },
    onTriggerKey(e) {
      if (this.disabled) return;
      if (['ArrowDown', 'ArrowUp', 'Enter', ' ', 'Spacebar'].includes(e.key)) {
        e.preventDefault();
        if (!this.open) this.show();
        else this.moveActive(e.key === 'ArrowUp' ? -1 : 1);
      }
    },
    onPanelKey(e) {
      if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
        e.preventDefault();
        this.moveActive(e.key === 'ArrowDown' ? 1 : -1);
      } else if (e.key === 'Enter' || e.key === ' ' || e.key === 'Spacebar') {
        e.preventDefault();
        const o = this.options[this.activeIdx];
        if (o && !(o.group && o.value == null)) this.pick(o);
      } else if (e.key === 'Escape') {
        e.preventDefault(); e.stopPropagation();
        this.close(true);
      } else if (e.key === 'Tab') {
        this.close(false);
      }
    },
  },
};
</script>

<style scoped>
/* 触发器：与原生 select 同一视觉（bg-input + ring + 右侧箭头），替换后行高不变 */
.ddsel-trigger {
  display: inline-flex;
  align-items: center; justify-content: flex-start;
  background: var(--bg-input);
  color: var(--text);
  border-radius: calc(var(--radius) - 3px);
  box-shadow: 0 0 0 1px var(--border-strong);
  padding: 0 30px 0 11px;
  height: 34px;
  font-size: 13px;
  font-family: inherit;
  font: inherit;
  width: 100%;
  cursor: pointer;
  appearance: none;
  -webkit-appearance: none;
  background-image: url("data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='12' height='12' viewBox='0 0 12 12'%3E%3Cpath d='M2 4l4 4 4-4' stroke='%23888' stroke-width='1.5' fill='none' stroke-linecap='round' stroke-linejoin='round'/%3E%3C/svg%3E");
  background-repeat: no-repeat;
  background-position: right 10px center;
  padding-right: 30px;
  background-color: var(--bg-input);
  transition: box-shadow 0.12s;
  /* 单行契约：过窄时像原生 select 一样省略，绝不折行 */
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
  /* 全局 button 规则带 1px 边框，与 ring 双重描边 —— 关掉，示能仅由 ring 承担 */
  border: none;
}
.ddsel-trigger:focus {
  outline: none;
  border-color: transparent;
  box-shadow: 0 0 0 1px var(--accent), 0 0 0 4px var(--accent-soft);
}
.ddsel-trigger > span {
  display: block; min-width: 0;
  overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
}
.ddsel-trigger:focus-visible { outline: none; box-shadow: 0 0 0 1px var(--accent), 0 0 0 4px var(--accent-soft); }
.ddsel-trigger:disabled { opacity: 0.45; cursor: not-allowed; }
.ddsel-trigger .ph { color: var(--text-dim); }

/* 隐形测量器：量最长选项文本，让弹层宽度=内容理想宽（而非只跟触发行） */
.ddsel-sizer {
  position: absolute; left: -99999px; top: 0;
  visibility: hidden; white-space: nowrap;
  pointer-events: none;
}
.ddsel-sizer > span { display: block; }

/* 弹层：popup-panel 同一语言（同心圆角 + 1px ring 影 + 行 hover/选中强调） */
.ddsel-panel {
  position: fixed; z-index: 130;
  max-height: 240px; overflow-y: auto;
  min-height: 30px;
  background: var(--bg-panel);
  border-radius: var(--radius-in);
  box-shadow: var(--shadow-md);
  padding: 4px;
}
.ddsel-group {
  padding: 6px 10px 4px;
  font-size: 11px; color: var(--text-dim);
  pointer-events: none;
}
.ddsel-opt {
  display: flex; align-items: center; gap: 6px;
  padding: 6px 10px;
  border-radius: calc(var(--radius-in) - 3px);
  font-size: 13px; color: var(--text);
  cursor: pointer;
}
.ddsel-check { flex: none; color: var(--accent); font-weight: 700; line-height: 1; }
.ddsel-txt { flex: 1; min-width: 0; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.ddsel-opt.act { background: var(--bg-hover); }
.ddsel-opt.on { background: var(--accent-soft); color: var(--accent); font-weight: 600; }
.ddsel-opt.ph { color: var(--text-dim); }
</style>
