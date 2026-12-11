<script setup>
// Ответ свайпом, как «Swipe to send» в Exodus: ползунок тянут до края дорожки. С left — ползунок
// посередине: вправо — right, влево — left. Без left — ползунок слева, тянут вправо. Не дотянул —
// возвращается.
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import Icon from './Icon.vue'

const props = defineProps({
  left: { type: Object, default: null },
  right: { type: Object, required: true },
  busy: { type: String, default: '' },
  disabled: Boolean,
})
const emit = defineEmits(['pick'])

const KNOB = 56
const PAD = 5
const track = ref(null)
const width = ref(0)
const dx = ref(0)
const dragging = ref(false)
const picked = ref(null)
let startX = 0

const dual = computed(() => !!props.left)
const max = computed(() => Math.max(1, dual.value ? (width.value - KNOB) / 2 - PAD : width.value - KNOB - PAD * 2))
const rest = computed(() => (dual.value ? (width.value - KNOB) / 2 : PAD))
const share = computed(() => Math.min(1, Math.abs(dx.value) / max.value))
const side = computed(() => (dx.value > 0 ? 'right' : dx.value < 0 ? 'left' : ''))
const tone = computed(() => {
  const b = side.value === 'left' ? props.left : side.value === 'right' ? props.right : null
  return b ? (b.style === 'danger' ? 'deny' : 'ok') : ''
})

let ro = null
onMounted(() => {
  ro = new ResizeObserver(() => (width.value = track.value.clientWidth))
  ro.observe(track.value)
})
onBeforeUnmount(() => ro?.disconnect())

function down(e) {
  if (props.disabled || props.busy || picked.value) return
  startX = e.clientX - dx.value
  dragging.value = true
  e.currentTarget.setPointerCapture(e.pointerId)
}

function move(e) {
  if (!dragging.value) return
  const v = e.clientX - startX
  dx.value = Math.max(dual.value ? -max.value : 0, Math.min(max.value, v))
}

function up() {
  if (!dragging.value) return
  dragging.value = false
  if (share.value < 0.85) {
    dx.value = 0
    return
  }
  dx.value = Math.sign(dx.value) * max.value
  picked.value = dx.value > 0 ? props.right : props.left
  emit('pick', picked.value)
}

// ответ не ушёл (ошибка) — ползунок назад
watch(
  () => props.busy,
  (v) => {
    if (!v && picked.value) {
      picked.value = null
      dx.value = 0
    }
  },
)

const fillStyle = computed(() => {
  const w = Math.abs(dx.value) + KNOB / 2
  return side.value === 'left'
    ? { right: `calc(50% - ${KNOB / 2}px)`, width: `${w}px` }
    : dual.value
      ? { left: `calc(50% - ${KNOB / 2}px)`, width: `${w}px` }
      : { left: `${PAD}px`, width: `${dx.value + KNOB}px` }
})
</script>

<template>
  <div ref="track" class="swipe" :class="[tone, { dual, dragging, off: disabled, ready: width > 0 }]">
    <div v-if="side" class="fill" :class="tone" :style="fillStyle" />
    <span v-if="dual" class="label left" :style="{ opacity: side === 'right' ? 1 - share : 1 }">
      <Icon name="back" :size="16" :stroke="2.2" /><span class="text">{{ left.label }}</span>
    </span>
    <span class="label right" :class="{ solo: !dual }" :style="{ opacity: side === 'left' ? 1 - share : 1 - share * 0.6 }">
      <span class="text">{{ right.label }}</span><Icon name="chevron" :size="16" :stroke="2.2" />
    </span>
    <div class="knob" :class="tone" :style="{ transform: `translateX(${rest + dx}px)` }"
      @pointerdown="down" @pointermove="move" @pointerup="up" @pointercancel="up">
      <span v-if="busy" class="spinner" />
      <Icon v-else-if="tone === 'deny'" name="close" :size="24" :stroke="2.4" />
      <Icon v-else-if="tone === 'ok'" name="check" :size="24" :stroke="2.4" />
      <Icon v-else :name="dual ? 'grip' : 'chevron'" :size="22" :stroke="2.2" />
    </div>
  </div>
</template>

<style scoped>
.swipe {
  position: relative;
  height: 66px;
  border-radius: 33px;
  background: rgba(255, 255, 255, .05);
  border: 1px solid rgba(255, 255, 255, .09);
  box-shadow: inset 0 2px 10px rgba(0, 0, 0, .35);
  overflow: hidden;
  user-select: none;
  touch-action: none;
}
.swipe.off { opacity: .5; }
.fill {
  position: absolute;
  top: 0;
  bottom: 0;
  border-radius: 33px;
  opacity: .9;
}
.fill.ok { background: linear-gradient(90deg, rgba(43, 200, 135, .15), rgba(43, 200, 135, .55)); }
.fill.deny { background: linear-gradient(270deg, rgba(226, 85, 85, .15), rgba(226, 85, 85, .6)); }
.dual .fill.ok { background: linear-gradient(90deg, rgba(43, 200, 135, .1), rgba(43, 200, 135, .55)); }
.label {
  position: absolute;
  top: 0;
  bottom: 0;
  display: flex;
  align-items: center;
  gap: 4px;
  font-size: 16px;
  font-weight: 700;
  pointer-events: none;
}
/* с ползунком посередине подпись — по центру своей половины, между краем и ползунком: на узкой
   дорожке длинная подпись обрезается, а не уходит под ползунок */
.label.left { left: 12px; right: calc(50% + 34px); justify-content: center; --lc: #f08585; }
.label.right { right: 12px; left: calc(50% + 34px); justify-content: center; --lc: #5fe0a8; }
.label.solo { right: 0; left: 0; }
.label .text { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; line-height: 1.25; }
/* флекс центрирует блоки, а не буквы: середина строчных ниже середины строки — стрелку туда же */
.label :deep(svg) { flex: none; display: block; transform: translateY(1.5px); }
/* бегущий блик по надписям — подсказка «тяни» */
.label {
  color: transparent;
  background: linear-gradient(90deg, var(--lc) 0%, var(--lc) 40%, #fff 50%, var(--lc) 60%, var(--lc) 100%);
  background-size: 250% 100%;
  -webkit-background-clip: text;
  background-clip: text;
  animation: shine 2.6s linear infinite;
}
.label :deep(svg) { color: var(--lc); }
.label.left { animation-direction: reverse; }
.knob {
  position: absolute;
  top: 4px;
  left: 0;
  width: 56px;
  height: 56px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: linear-gradient(180deg, #2a3a34, #1c2924);
  border: 1px solid rgba(255, 255, 255, .14);
  box-shadow: 0 6px 18px rgba(0, 0, 0, .45), inset 0 1px 0 rgba(255, 255, 255, .1);
  color: var(--text);
  cursor: grab;
  transition: transform .35s cubic-bezier(.2, 1.2, .4, 1), background .2s, box-shadow .2s;
  z-index: 2;
}
.dragging .knob { transition: background .2s, box-shadow .2s; cursor: grabbing; }
.swipe:not(.ready) .knob { visibility: hidden; transition: none; }
.knob.ok { background: linear-gradient(180deg, #34e89e, #1fa46c); color: #03241a; box-shadow: 0 0 22px rgba(52, 232, 158, .45); }
.knob.deny { background: linear-gradient(180deg, #ef6464, #bf3a3a); color: #fff; box-shadow: 0 0 22px rgba(248, 113, 113, .45); }
@keyframes shine { from { background-position: 100% 0; } to { background-position: -150% 0; } }
</style>
