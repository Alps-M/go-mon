<script setup>
const props = defineProps({
  status: { type: String, default: 'unknown' },
})

const map = {
  available: { cls: 'ok', text: '在线' },
  unreachable: { cls: 'err', text: '不可达' },
  unknown: { cls: 'dim', text: '未知' },
}
const view = map[props.status] || map.unknown
</script>

<template>
  <span class="badge" :class="view.cls">{{ view.text }}</span>
</template>
