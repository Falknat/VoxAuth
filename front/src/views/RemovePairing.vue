<script setup>
import { ref, computed, watch, onMounted, onBeforeUnmount } from 'vue'
import { store, refresh, toast, title } from '../lib/store.js'
import { api } from '../lib/api.js'
import { removeKey } from '../lib/bridge.js'
import Icon from '../components/Icon.vue'
import ProjectIcon from '../components/ProjectIcon.vue'
import { t } from '../lib/i18n.js'

// Удаление проекта: выбрать способ, затем подтвердить кнопкой. unpair — сообщить проекту и
// отвязать, forget — убрать только с устройства (проект недоступен или устройство уже отвязали на
// его стороне).
const p = computed(() => store.state.pairings.find((x) => x.id === store.removeFor) || null)
const how = ref('unpair')
const busy = ref(false)

const stateText = { online: t('Онлайн'), connecting: t('Подключение…'), offline: t('Офлайн') }

const ways = [
  { id: 'unpair', label: t('Отвязать'), icon: 'link' },
  { id: 'forget', label: t('Только отсюда'), icon: 'offline' },
]

const explain = computed(() => how.value === 'forget'
  ? t('Проект об этом не узнает и будет считать устройство привязанным, но его вопросы сюда больше не придут. Подходит, если проект недоступен или устройство уже отвязали на его стороне.')
  : t('Проект узнает об этом и перестанет присылать вопросы на это устройство. Вернуть можно только новой привязкой.'))

// привязку убрали (другое окно, перенос) — экран не нужен
watch(p, (v) => { if (!v && !busy.value) store.removeFor = '' })

function close() {
  if (!busy.value) store.removeFor = ''
}

async function remove() {
  const v = p.value
  if (!v || !how.value || busy.value) return
  const forget = how.value === 'forget'
  busy.value = true
  try {
    if (forget) await api.forget(v.id)
    else await api.unpair(v.id)
    if (v.biometric) removeKey(v.alias)
    toast(forget ? t('«{name}» убран с устройства', { name: title(v) }) : t('«{name}» отвязан', { name: title(v) }))
    store.removeFor = ''
    refresh()
  } catch (e) {
    toast(e.message, 'error')
  } finally {
    busy.value = false
  }
}

function onKey(e) {
  if (e.key === 'Escape') close()
}

onMounted(() => document.addEventListener('keydown', onKey))
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <div class="sheet">
    <div v-if="p" class="page">
      <div class="page-head" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Закрыть')" @click="close"><Icon name="close" /></button>
      </div>

      <div class="hero">
        <div class="halo" />
        <div class="disc">
          <ProjectIcon :name="p.icon" :size="52" />
          <span class="badge"><Icon name="trash" :size="18" :stroke="2.2" /></span>
        </div>
      </div>

      <h1>{{ t('Удалить «{name}»?', { name: title(p) }) }}</h1>
      <div class="state" :class="p.state">
        <span class="dot" :class="p.state" />{{ stateText[p.state] || p.state }}<template v-if="p.comment"><span class="muted"> · {{ p.comment }}</span></template>
      </div>

      <div class="seg-label">{{ t('Способ удаления') }}</div>
      <div class="seg" role="radiogroup">
        <span class="thumb" :class="how" />
        <button v-for="w in ways" :key="w.id" role="radio" :aria-checked="how === w.id" :class="{ on: how === w.id }"
          :disabled="busy" @click="how = w.id"><Icon :name="w.icon" :size="17" />{{ w.label }}</button>
      </div>

      <Transition name="fade" mode="out-in">
        <p :key="how" class="explain">{{ explain }}</p>
      </Transition>

      <div class="actions">
        <button class="btn cancel" :disabled="busy" @click="close">{{ t('Отмена') }}</button>
        <button class="btn go" :disabled="busy" @click="remove">
          <span v-if="busy" class="spinner" />
          {{ how === 'forget' ? t('Убрать с устройства') : t('Отвязать проект') }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.sheet {
  position: absolute;
  inset: 0;
  z-index: 30;
  background:
    radial-gradient(70% 45% at 50% 22%, rgba(248, 113, 113, .13), transparent 70%),
    var(--bg);
}
.sheet .page {
  display: flex;
  flex-direction: column;
  align-items: center;
  text-align: center;
  padding: calc(var(--top) + 8px) 22px calc(var(--bottom) + 24px) 26px; /* как у списков */
}
.page-head { align-self: stretch; margin-left: -10px; }

.hero { position: relative; margin: 4vh 0 26px; }
.halo {
  position: absolute;
  inset: -40px;
  border-radius: 50%;
  background: radial-gradient(circle, rgba(248, 113, 113, .28), transparent 65%);
  filter: blur(6px);
  animation: breathe 3.2s ease-in-out infinite;
}
.disc {
  position: relative;
  width: 112px;
  height: 112px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--accent);
  background: radial-gradient(circle at 30% 25%, rgba(255, 255, 255, .08), transparent 60%), var(--surface-2);
  box-shadow: 0 0 0 1px rgba(255, 255, 255, .06), 0 18px 50px rgba(0, 0, 0, .45);
}
.badge {
  position: absolute;
  right: -2px;
  bottom: -2px;
  width: 38px;
  height: 38px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: #fff;
  background: var(--danger);
  box-shadow: 0 0 0 4px var(--bg), 0 0 18px rgba(248, 113, 113, .6);
}
@keyframes breathe { 50% { opacity: .55; transform: scale(.94); } }

h1 {
  margin: 0 0 8px;
  max-width: 100%;
  font-size: 26px;
  letter-spacing: -.02em;
  overflow-wrap: anywhere;
}
.state { display: flex; align-items: center; justify-content: center; gap: 6px; color: var(--muted); font-size: 14px; }
.state.online { color: var(--accent); }
.state.connecting { color: var(--warn); }

/* выбор способа: одна капсула, ползунок под выбранной половиной; вторая половина — видимая
   кнопка, чтобы было ясно, что можно переключить */
.seg-label {
  margin-top: 32px;
  margin-bottom: 10px;
  color: var(--muted);
  font-size: 12px;
  font-weight: 700;
  letter-spacing: .08em;
  text-transform: uppercase;
}
.seg {
  position: relative;
  display: grid;
  grid-template-columns: 1fr 1fr;
  width: min(100%, 380px);
  padding: 4px;
  border-radius: 999px;
  background: rgba(255, 255, 255, .05);
  box-shadow: inset 0 0 0 1px var(--line);
}
.seg button {
  position: relative;
  z-index: 1;
  height: 46px;
  border-radius: 999px;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 7px;
  color: var(--text);
  opacity: .7;
  font-weight: 700;
  font-size: 15px;
  cursor: pointer;
  transition: color .2s, opacity .2s, background .2s;
}
.seg button:not(.on):hover { opacity: 1; background: rgba(255, 255, 255, .05); }
.seg button.on { color: #fff; opacity: 1; }
.thumb {
  position: absolute;
  top: 4px;
  bottom: 4px;
  left: 4px;
  width: calc(50% - 4px);
  border-radius: 999px;
  background: linear-gradient(180deg, #f87171, #e25555);
  box-shadow: 0 6px 20px -4px rgba(248, 113, 113, .6);
  transition: transform .25s cubic-bezier(.3, 1.3, .5, 1);
}
.thumb.forget { transform: translateX(100%); }

.explain {
  max-width: 360px;
  min-height: 4.4em;
  margin: 16px 0 0;
  color: var(--muted);
  font-size: 14px;
  line-height: 1.5;
}
.fade-enter-active, .fade-leave-active { transition: opacity .15s; }
.fade-enter-from, .fade-leave-to { opacity: 0; }

.actions {
  align-self: stretch;
  display: grid;
  grid-template-columns: 1fr 1.6fr;
  gap: 10px;
  margin-top: auto;
  padding-top: 24px;
}
.actions .btn { min-width: 0; padding: 0 12px; }
.cancel { color: var(--muted); }
.go {
  background: linear-gradient(180deg, #f87171, #e25555);
  border-color: transparent;
  color: #fff;
  font-weight: 700;
  box-shadow: 0 10px 30px -10px rgba(248, 113, 113, .7);
  transition: opacity .2s, box-shadow .2s, filter .15s;
}
.go:disabled { opacity: .6; }
</style>
