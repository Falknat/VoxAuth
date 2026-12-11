<script setup>
import { ref, computed, onBeforeUnmount } from 'vue'
import { store, requests } from '../lib/store.js'
import Icon from '../components/Icon.vue'
import RequestCard from '../components/RequestCard.vue'
import WinButtons from '../components/WinButtons.vue'
import Hero from '../components/Hero.vue'
import Answered from '../components/Answered.vue'
import { t, plural } from '../lib/i18n.js'

const pairings = computed(() => store.state.pairings)
const projects = (n) => plural(n,
  ['проект подключён', 'проекта подключено', 'проектов подключено'],
  ['project connected', 'projects connected'])

// вопрос на экране один: открытый из уведомления, иначе первый; ответили — показывается следующий.
// Сколько их всего — на значке вкладки
const current = computed(() => requests.value.find((x) => x.request.id === store.focus) || requests.value[0])

// done — нажатая кнопка: 1,5 с анимации ответа вместо экрана
const done = ref(null)
let doneTimer = 0
function answered(btn) {
  clearTimeout(doneTimer)
  done.value = btn
  doneTimer = setTimeout(() => (done.value = null), 1500)
}
onBeforeUnmount(() => clearTimeout(doneTimer))
</script>

<template>
  <div class="page">
    <header class="page-head brand" data-vwebview-drag>
      <Icon name="logo" :size="28" :stroke="1.6" class="logo" />
      <span class="name">vAuth</span>
      <WinButtons />
    </header>

    <Answered v-if="done" :button="done" />

    <template v-else-if="current">
      <RequestCard :key="current.request.id" :pairing="current.pairing" :request="current.request" @done="answered" />
    </template>

    <div v-else-if="!pairings.length" class="empty">
      <Hero />
      <h2>{{ t('Привяжите проект') }}</h2>
      <p>{{ t('Отсканируйте QR-код на сайте или вставьте ключ привязки — и проект сможет спрашивать вас о входах и действиях.') }}</p>
      <button class="btn primary" @click="store.adding = true"><Icon name="plus" :size="20" />{{ t('Привязать') }}</button>
      <button class="btn ghost move" @click="store.adding = true"><Icon name="transfer" :size="18" />{{ t('Перенести с другого устройства') }}</button>
    </div>

    <div v-else class="empty">
      <Hero />
      <h2>{{ t('Готов к запросам') }}</h2>
      <p>{{ t('Ожидаю подтверждения') }}<br>{{ t('от ваших проектов') }}</p>
      <button class="pill" @click="store.tab = 'pairings'">
        <Icon name="servers" :size="18" class="accent" />
        <span>{{ projects(pairings.length) }}</span>
        <Icon name="chevron" :size="18" />
      </button>
    </div>
  </div>
</template>

<style scoped>
.page { position: relative; overflow: hidden; display: flex; flex-direction: column; }
.page > * { flex: none; }
/* вопрос — по центру между шапкой и вкладками, с отступами как у шапки */
.page > .req { margin: auto 0; padding-left: 26px; padding-right: 22px; }
.brand { gap: 2px; padding: 0 22px 0 26px; }
.brand .logo { margin-right: 2px; }
.logo { color: var(--accent); filter: drop-shadow(0 0 8px var(--glow)); }
.name { flex: 1; font-size: 22px; font-weight: 700; letter-spacing: -.01em; }
.empty { padding: 3vh 8px 0; }
.empty h2 { font-size: 26px; white-space: nowrap; letter-spacing: -.02em; margin-bottom: 12px; }
.empty p { max-width: 330px; margin: 0 auto min(15vh, 80px); font-size: 15px; line-height: 1.5; }
.move { display: flex; margin: 6px auto 0; min-height: 44px; font-size: 14px; }
@media (max-height: 800px) {
  .empty { padding-top: 1vh; }
  .empty p { margin-bottom: min(6vh, 80px); }
}
.pill {
  display: flex;
  align-items: center;
  gap: 14px;
  width: calc(100% - 32px);
  margin: 0 auto;
  padding: 16px 18px;
  border-radius: 18px;
  background: rgba(255, 255, 255, .05);
  border: 1px solid var(--line);
  color: var(--text);
  font-size: 15px;
  text-align: left;
}
.pill span { flex: 1; }
.pill .accent { color: var(--accent); }
.pill :last-child { color: var(--muted); }
</style>
