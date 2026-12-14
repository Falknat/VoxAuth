<script setup>
import { onMounted } from 'vue'
import { store, refresh, requests } from './lib/store.js'
import { api } from './lib/api.js'
import { isAndroid, listen, stopAndroidService, nativeWindow, appReady, newRequestAlert } from './lib/bridge.js'
import Icon from './components/Icon.vue'
import Requests from './views/Requests.vue'
import Pairings from './views/Pairings.vue'
import AddPairing from './views/AddPairing.vue'
import IconPicker from './views/IconPicker.vue'
import Transfer from './views/Transfer.vue'
import Links from './views/Links.vue'
import NewFolder from './views/NewFolder.vue'
import RemovePairing from './views/RemovePairing.vue'
import { t } from './lib/i18n.js'

const tabs = [
  { id: 'requests', label: t('Запросы'), icon: 'zap' },
  { id: 'pairings', label: t('Проекты'), icon: 'layers' },
]

// вопрос — поверх всего: листы закрываются, где бы человек ни был
function openRequest(id) {
  store.adding = false
  store.newFolder = false
  store.removeFor = ''
  store.transfer = false
  store.iconFor = ''
  store.linksFor = ''
  store.tab = 'requests'
  store.focus = id || ''
}

// #request=<id> — открыть вопрос
function takeHash(hash) {
  const m = /request=([^&]+)/.exec(hash || '')
  if (!m) return
  openRequest(decodeURIComponent(m[1]))
  history.replaceState(null, '', location.pathname)
}

onMounted(async () => {
  listen((e) => {
    switch (e.type) {
      case 'changed':
        refresh()
        break
      case 'open':
        openRequest(e.request || '')
        if (e.alert) newRequestAlert()
        break
    }
  })
  takeHash(location.hash)
  window.addEventListener('hashchange', () => takeHash(location.hash))

  await refresh()
  appReady()
  if (isAndroid) {
    stopAndroidService()
    document.addEventListener('visibilitychange', () => api.active(!document.hidden).catch(() => {}))
  }
})
</script>

<template>
  <div class="shell" :class="{ glow: store.tab === 'requests' }">
    <div v-if="nativeWindow" class="drag-top" data-vwebview-drag />
    <main class="view">
      <div v-if="!store.ready" class="boot"><Icon name="logo" :size="56" /></div>
      <template v-else>
        <div v-if="store.error" class="offline-bar">{{ store.error }}</div>
        <Transition name="tab" mode="out-in">
          <Requests v-if="store.tab === 'requests'" />
          <Pairings v-else />
        </Transition>
      </template>
    </main>

    <nav class="tabbar">
      <button v-for="t in tabs" :key="t.id" :class="{ on: store.tab === t.id }" @click="store.tab = t.id">
        <span class="tab-icon">
          <Icon :name="t.icon" :size="28" />
          <span v-if="t.id === 'requests' && requests.length" class="badge">{{ requests.length }}</span>
        </span>
        <span class="tab-label">{{ t.label }}</span>
      </button>
      <span v-if="store.state.version" class="version">v{{ store.state.version }}</span>
    </nav>

    <Transition name="sheet">
      <AddPairing v-if="store.adding" />
    </Transition>
    <Transition name="sheet">
      <NewFolder v-if="store.newFolder" />
    </Transition>
    <Transition name="sheet">
      <RemovePairing v-if="store.removeFor" />
    </Transition>
    <Transition name="sheet">
      <IconPicker v-if="store.iconFor" />
    </Transition>
    <Transition name="sheet">
      <Transfer v-if="store.transfer" />
    </Transition>
    <Transition name="sheet">
      <Links v-if="store.linksFor" />
    </Transition>

    <div class="toasts">
      <TransitionGroup name="toast">
        <div v-for="t in store.toasts" :key="t.id" class="toast" :class="t.kind">{{ t.text }}</div>
      </TransitionGroup>
    </div>
  </div>
</template>

<style scoped>
.shell {
  height: 100%;
  position: relative;
  isolation: isolate;
  overflow: hidden;
  background:
    radial-gradient(80% 50% at 50% 0%, rgba(31, 201, 131, .1), transparent 70%),
    radial-gradient(90% 40% at 0% 100%, rgba(31, 201, 131, .06), transparent 70%),
    var(--bg);
}
/* телефон: весь экран — свой слой (как .pwa-safe-wrapper в vChat), иначе WebView Android
   не выводит кадр после изменений без касания */
html:not(.desk) .shell {
  position: fixed;
  inset: 0;
  height: auto;
  transform: translateZ(0);
}
/* отсвет справа — у волны экрана ожидания, только на «Запросах» */
.shell.glow {
  background:
    radial-gradient(60% 30% at 100% 22%, rgba(52, 232, 158, .18), transparent 70%),
    radial-gradient(80% 50% at 50% 0%, rgba(31, 201, 131, .1), transparent 70%),
    radial-gradient(90% 40% at 0% 100%, rgba(31, 201, 131, .06), transparent 70%),
    var(--bg);
}
.view { height: 100%; }
/* полоса над шапками страниц (их верхний отступ) — тоже тянет окно */
.drag-top {
  position: absolute;
  top: 0;
  left: 0;
  right: 0;
  z-index: 40;
  height: calc(var(--top) + 8px);
}
.boot { height: 100%; display: grid; place-items: center; color: var(--accent); }
.boot { filter: drop-shadow(0 0 22px var(--glow)); }
.offline-bar {
  position: absolute;
  top: var(--top);
  left: 0;
  right: 0;
  z-index: 5;
  padding: 6px 16px;
  background: var(--danger);
  color: var(--danger-ink);
  font-size: 13px;
  text-align: center;
}

.tabbar {
  position: absolute;
  left: 0;
  right: 0;
  bottom: 0;
  z-index: 10;
  display: flex;
  justify-content: center;
  gap: 16px;
  padding: 10px 24px calc(var(--bottom) + 22px);
  background: linear-gradient(180deg, rgba(13, 22, 19, 0), rgba(13, 22, 19, .92) 40%);
}
.tabbar button {
  width: 120px;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 6px;
  padding: 10px 0;
  color: var(--muted);
  border-radius: 18px;
  transition: color .15s;
}
.tabbar button.on { color: var(--accent); }
.tabbar button.on .tab-icon { filter: drop-shadow(0 0 8px var(--glow)); }
.tab-icon { position: relative; display: grid; place-items: center; }
.tab-label { font-size: 13px; font-weight: 600; }
.version {
  position: absolute;
  left: 0;
  right: 0;
  bottom: calc(var(--bottom) + 4px);
  color: var(--muted);
  opacity: .35;
  font-size: 10px;
  letter-spacing: .04em;
  text-align: center;
  pointer-events: none;
}
.badge {
  position: absolute;
  top: -5px;
  right: -11px;
  min-width: 18px;
  height: 18px;
  padding: 0 5px;
  border-radius: 9px;
  background: var(--danger);
  color: #fff;
  font-size: 11px;
  font-weight: 700;
  line-height: 18px;
  text-align: center;
}

.toasts {
  position: absolute;
  left: 16px;
  right: 16px;
  bottom: calc(var(--bottom) + 112px);
  z-index: 50;
  display: flex;
  flex-direction: column;
  align-items: center;
  gap: 8px;
  pointer-events: none;
}
.toast {
  max-width: 100%;
  padding: 10px 16px;
  border-radius: 12px;
  background: var(--surface-2);
  box-shadow: 0 8px 24px rgba(0, 0, 0, .4);
  font-size: 14px;
}
.toast.error { background: var(--danger); color: var(--danger-ink); }
.toast.ok { background: var(--accent); color: var(--accent-ink); }
.toast { background: #15211c; border: 1px solid var(--line); }
.toast-enter-active, .toast-leave-active { transition: all .2s; }
.toast-enter-from, .toast-leave-to { opacity: 0; transform: translateY(8px); }

.tab-enter-active, .tab-leave-active { transition: opacity .12s; }
.tab-enter-from, .tab-leave-to { opacity: 0; }

.sheet-enter-active, .sheet-leave-active { transition: transform .25s ease, opacity .25s; }
.sheet-enter-from, .sheet-leave-to { transform: translateY(24px); opacity: 0; }
</style>
