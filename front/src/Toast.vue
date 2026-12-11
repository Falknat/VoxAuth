<script setup>
// Карточка уведомления на компьютере (Windows, Linux) — отдельное окно без рамки в углу экрана
// (notify_toast.go). Данные — window.__TOAST__, ответы окну — vwebview.invoke('toast').
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import ProjectIcon from './components/ProjectIcon.vue'
import Icon from './components/Icon.vue'
import { t as tr } from './lib/i18n.js'

const t = window.__TOAST__ || {}
const out = ref(false)
const now = ref(Date.now())

const call = (args) => window.vwebview?.invoke?.('toast', args)
const open = () => call({ do: 'open' })
const close = () => call({ do: 'close' })

const total = computed(() => Math.max(1, (t.expires - t.created) * 1000))
const left = computed(() => (t.expires ? Math.max(0, t.expires * 1000 - now.value) : 0))
const urgent = computed(() => t.expires && left.value < 10000)

let tick
onMounted(() => {
  window.__TOAST__.hide = () => (out.value = true)
  tick = setInterval(() => (now.value = Date.now()), 250)
})
onBeforeUnmount(() => clearInterval(tick))
</script>

<template>
  <div class="toast" :class="{ out, urgent }" @click="open">
    <div class="tile">
      <span class="ring" />
      <ProjectIcon :name="t.icon" :size="22" :stroke="2" />
    </div>
    <div class="who">
      <div class="project">{{ t.project }}</div>
      <div class="app"><Icon name="logo" :size="12" :stroke="2" /> {{ tr('vAuth · запрос') }}</div>
    </div>
    <button class="x" :title="tr('Скрыть')" @click.stop="close"><Icon name="close" :size="14" /></button>
    <div v-if="t.expires" class="bar">
      <i :style="{ transform: `scaleX(${left / total})` }" />
    </div>
  </div>
</template>

<style scoped>
.toast {
  position: absolute;
  inset: 14px;
  display: flex;
  align-items: center;
  gap: 12px;
  padding: 0 14px 2px 16px;
  border-radius: 22px;
  overflow: hidden;
  cursor: pointer;
  color: var(--text);
  background:
    radial-gradient(120% 140% at 0% 0%, rgba(52, 232, 158, .16), transparent 55%),
    linear-gradient(165deg, #15241e, #0d1613 70%);
  border: 1px solid rgba(255, 255, 255, .08);
  box-shadow:
    inset 0 1px 0 rgba(255, 255, 255, .07),
    0 10px 24px -6px rgba(0, 0, 0, .55);
  animation: in .45s cubic-bezier(.2, 1.2, .3, 1) both;
  transition: transform .28s cubic-bezier(.4, 0, .6, 1), opacity .24s ease, border-color .2s ease;
}
.toast:hover { border-color: rgba(52, 232, 158, .28); }
.toast.out {
  animation: none;
  transform: translateX(110%) scale(.96);
  opacity: 0;
}
@keyframes in {
  from { transform: translateX(110%) scale(.96); opacity: 0; }
  to { transform: none; opacity: 1; }
}

.tile {
  position: relative;
  flex: none;
  width: 42px;
  height: 42px;
  border-radius: 13px;
  display: grid;
  place-items: center;
  background: linear-gradient(160deg, #3ff0a8, #14a86c);
  color: #04281a;
  box-shadow: 0 8px 22px -8px var(--glow);
}
.ring {
  position: absolute;
  inset: -1px;
  border-radius: inherit;
  border: 2px solid var(--accent);
  animation: ring 2.2s ease-out infinite;
  pointer-events: none;
}
@keyframes ring {
  0% { transform: scale(1); opacity: .7; }
  70%, 100% { transform: scale(1.45); opacity: 0; }
}
.who { flex: 1; min-width: 0; }
.project {
  font-weight: 700;
  font-size: 15px;
  line-height: 1.2;
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
}
.app {
  display: flex;
  align-items: center;
  gap: 5px;
  margin-top: 3px;
  font-size: 12px;
  color: var(--muted);
}
.app :deep(svg) { color: var(--accent); }

.x {
  flex: none;
  width: 28px;
  height: 28px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--muted);
  transition: background .15s ease, color .15s ease;
}
.x:hover { background: rgba(255, 255, 255, .08); color: var(--text); }

.bar {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  height: 3px;
  background: rgba(255, 255, 255, .05);
}
.bar i {
  display: block;
  height: 100%;
  transform-origin: left center;
  background: linear-gradient(90deg, var(--accent-2), var(--accent));
  box-shadow: 0 0 10px var(--glow);
  transition: transform .25s linear;
}
.urgent .bar i { background: linear-gradient(90deg, #f59e0b, var(--warn)); box-shadow: none; }
</style>
