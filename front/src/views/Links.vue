<script setup>
// Список привязок проекта (разрешённые IP, сессии — что проект в него положил): срок строки,
// продление и отзыв. Сроки уже по часам устройства — Go пересчитал.
import { ref, computed, watch, onMounted, onUnmounted } from 'vue'
import { store, toast, title, actionErrors } from '../lib/store.js'
import { api } from '../lib/api.js'
import { sign } from '../lib/bridge.js'
import Icon from '../components/Icon.vue'
import ProjectIcon from '../components/ProjectIcon.vue'
import { t } from '../lib/i18n.js'

const pairing = computed(() => store.state.pairings.find((p) => p.id === store.linksFor))
const links = computed(() => pairing.value?.links || null)
const heading = computed(() => links.value?.title || t('Привязки'))
const revokeLabel = computed(() => links.value?.action || t('Отменить'))
const extendLabel = computed(() => links.value?.extend || '')

// таймеры: секунды тикают сами, истёкшая строка уходит сразу, не дожидаясь проекта
const now = ref(Date.now() / 1000)
let timer = 0
onMounted(() => { timer = setInterval(() => { now.value = Date.now() / 1000 }, 1000) })
onUnmounted(() => clearInterval(timer))

const items = computed(() => (links.value?.items || []).filter((it) => !it.expires || it.expires > now.value))

const asking = ref(null) // { item, type } — что спрашивают подтвердить
const busy = ref(false)

const ask = computed(() => {
  const a = asking.value
  if (!a) return null
  return a.type === 'extend'
    ? { label: extendLabel.value, icon: 'renew', kind: 'primary' }
    : { label: revokeLabel.value, icon: 'close', kind: 'danger' }
})

// проект отвязан или строка истекла, пока экран открыт
watch(pairing, (p) => { if (!p) close() })
watch(items, (list) => {
  if (asking.value && !busy.value && !list.some((it) => it.id === asking.value.item.id)) asking.value = null
})

function close() {
  store.linksFor = ''
}

function left(it) {
  const s = Math.max(0, Math.floor(it.expires - now.value))
  const d = Math.floor(s / 86400)
  const h = Math.floor((s % 86400) / 3600)
  const m = Math.floor((s % 3600) / 60)
  if (d > 0) return t('{d} д {h} ч', { d, h })
  if (h > 0) return t('{h} ч {m} мин', { h, m })
  return `${m}:${String(s % 60).padStart(2, '0')}`
}

// флаг по коду страны строки (country — ISO 3166-1, «SE»). В Windows флагов-эмодзи нет: там код.
const emojiFlags = store.state.platform !== 'windows'

function flag(it) {
  const c = typeof it.country === 'string' ? it.country.trim().toUpperCase() : ''
  if (!/^[A-Z]{2}$/.test(c)) return ''
  if (!emojiFlags) return c
  return String.fromCodePoint(...[...c].map((ch) => 0x1f1e6 + ch.charCodeAt(0) - 65))
}

function until(ts) {
  const d = new Date(ts * 1000)
  const time = d.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  return d.toDateString() === new Date().toDateString() ? time : `${d.toLocaleDateString()} ${time}`
}

// действие — после подтверждения. На Android подписывает страница: Go присылает, что подписать.
async function run() {
  const a = asking.value
  if (!a || busy.value) return
  busy.value = true
  try {
    let input = { pairing: pairing.value.id, type: a.type, link: a.item.id }
    for (let i = 0; i < 3; i++) {
      const out = await api.action(input)
      if (out.sign) {
        const sig = await sign(out.sign)
        input = { ...input, message: out.sign.message, sig, ts: out.sign.ts }
        continue
      }
      if (out.error) toast(actionErrors[out.error] || out.error, 'error')
      else if (out.ok && out.expires) toast(t('«{title}» — до {time}', { title: a.item.title, time: until(out.expires) }))
      else if (out.ok) toast(t('«{title}» — готово', { title: a.item.title }))
      break
    }
    asking.value = null
  } catch (e) {
    if (e.code !== 'canceled') toast(e.message, 'error')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="sheet">
    <div class="bar">
      <div class="page-head top" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Назад')" @click="close"><Icon name="back" /></button>
        <h1 class="ellipsis">{{ heading }}</h1>
      </div>
      <div v-if="pairing" class="project row small muted">
        <ProjectIcon :name="pairing.icon" :size="18" />
        <span class="ellipsis">{{ title(pairing) }}</span>
        <span class="people"><Icon name="user" :size="14" />{{ items.length }}</span>
      </div>
    </div>
    <div class="scroll">
      <div v-for="it in items" :key="it.id" class="item">
        <span class="grow">
          <span class="name">
            <span class="selectable">{{ it.title }}</span>
            <span v-if="it.expires" class="left small" :class="{ soon: it.expires - now < 300 }">
              <Icon name="clock" :size="13" />{{ left(it) }}
            </span>
          </span>
          <span v-if="it.text || flag(it)" class="sub small muted">
            <span v-if="flag(it)" class="flag" :class="{ code: !emojiFlags }" :title="it.country">{{ flag(it) }}</span>
            <span class="selectable">{{ it.text }}</span>
          </span>
        </span>
        <button v-if="extendLabel && it.expires" class="icon-btn act extend" :disabled="busy"
          :aria-label="extendLabel" :title="extendLabel" @click="asking = { item: it, type: 'extend' }">
          <Icon name="renew" :size="20" />
        </button>
        <button class="icon-btn act revoke" :disabled="busy"
          :aria-label="revokeLabel" :title="revokeLabel" @click="asking = { item: it, type: 'revoke' }">
          <Icon name="close" :size="20" />
        </button>
      </div>
      <p v-if="!items.length" class="muted none">{{ t('Список пуст') }}</p>
    </div>

    <Teleport to=".shell">
      <Transition name="ask">
        <div v-if="asking" class="ask-back" @click.self="!busy && (asking = null)">
          <div class="ask">
            <div class="ask-icon" :class="ask.kind"><Icon :name="ask.icon" :size="26" /></div>
            <h2>{{ t('{label} «{title}»?', { label: ask.label, title: asking.item.title }) }}</h2>
            <p v-if="asking.item.expires">{{ t('Осталось {left}', { left: left(asking.item) }) }}</p>
            <p v-else-if="asking.item.text">{{ asking.item.text }}</p>
            <p v-else>{{ pairing ? title(pairing) : '' }}</p>
            <button class="btn block" :class="ask.kind" :disabled="busy" @click="run">
              <span v-if="busy" class="spinner" />{{ ask.label }}
            </button>
            <button class="btn ghost block" :disabled="busy" @click="asking = null">{{ t('Назад') }}</button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<style scoped>
.sheet {
  position: absolute;
  inset: 0;
  z-index: 30;
  display: flex;
  flex-direction: column;
  background: var(--bg);
}
.bar { flex: none; padding: calc(var(--top) + 8px) 22px 4px 26px; }
.top { margin-left: -12px; }
.project { gap: 8px; margin: -4px 0 8px; color: var(--muted); }
.project :deep(svg) { flex: none; color: var(--accent); }
.people {
  flex: none;
  display: flex;
  align-items: center;
  gap: 3px;
  margin-left: auto;
  color: var(--accent);
  font-weight: 700;
}
.scroll { flex: 1; min-height: 0; overflow-y: auto; padding: 0 22px calc(var(--bottom) + 28px) 26px; }
.item { display: flex; align-items: center; gap: 4px; padding: 12px 0; }
.item + .item { border-top: 1px solid var(--line); }
.grow { flex: 1; display: flex; flex-direction: column; min-width: 0; margin-right: 6px; }
.name {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  column-gap: 10px;
  row-gap: 2px;
  font-weight: 600;
  font-size: 15px;
  overflow-wrap: anywhere;
}
.sub { margin-top: 3px; overflow-wrap: anywhere; white-space: pre-line; }
.flag { margin-right: 6px; font-size: 15px; line-height: 1; vertical-align: -1px; }
.flag.code {
  padding: 1px 4px;
  border-radius: 4px;
  border: 1px solid var(--line);
  font-size: 10px;
  font-weight: 700;
  letter-spacing: .04em;
  vertical-align: 1px;
}
.left {
  display: inline-flex;
  align-items: center;
  gap: 4px;
  align-self: center;
  color: var(--accent);
  font-variant-numeric: tabular-nums;
  font-weight: 600;
  white-space: nowrap;
}
.left.soon { color: var(--warn); }
.act { flex: none; }
.act:disabled { opacity: .4; }
.extend { color: var(--accent); }
.revoke { color: var(--danger); }
.none { text-align: center; margin-top: 40px; }
.ask-back {
  position: absolute;
  inset: 0;
  z-index: 60;
  display: flex;
  align-items: flex-end;
  padding: 16px 16px calc(var(--bottom) + 16px);
  background: rgba(0, 0, 0, .55);
}
.ask {
  width: 100%;
  padding: 24px 20px 12px;
  border-radius: 26px;
  border: 1px solid var(--line);
  background: #15211c;
  text-align: center;
  box-shadow: 0 -10px 40px rgba(0, 0, 0, .4);
}
.ask-icon {
  width: 56px;
  height: 56px;
  margin: 0 auto 14px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--danger);
  background: rgba(248, 113, 113, .14);
}
.ask-icon.primary { color: var(--accent); background: rgba(52, 232, 158, .14); }
.ask h2 { margin: 0 0 8px; font-size: 20px; overflow-wrap: anywhere; }
.ask p { margin: 0 0 20px; color: var(--muted); font-size: 14px; line-height: 1.45; overflow-wrap: anywhere; }
.ask .btn + .btn { margin-top: 6px; }
.ask-enter-active, .ask-leave-active { transition: opacity .2s; }
.ask-enter-active .ask, .ask-leave-active .ask { transition: transform .25s ease; }
.ask-enter-from, .ask-leave-to { opacity: 0; }
.ask-enter-from .ask, .ask-leave-to .ask { transform: translateY(24px); }
</style>
