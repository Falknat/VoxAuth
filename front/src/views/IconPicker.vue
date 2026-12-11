<script setup>
// Выбор иконки проекта — экран поверх всего: поиск по названию и сетка иконок Lucide.
import { ref, computed } from 'vue'
import { icons } from 'lucide-vue-next'
import { store, refresh, toast, title } from '../lib/store.js'
import { api } from '../lib/api.js'
import Icon from '../components/Icon.vue'
import { t } from '../lib/i18n.js'

const all = Object.keys(icons)
const query = ref('')
const pairing = computed(() => store.state.pairings.find((p) => p.id === store.iconFor))
const shown = computed(() => {
  const q = query.value.trim().toLowerCase().replace(/[\s-]/g, '')
  return q ? all.filter((n) => n.toLowerCase().includes(q)) : all
})

function close() {
  store.iconFor = ''
}

async function pick(name) {
  const id = store.iconFor
  close()
  try {
    await api.setIcon(id, name === 'Layers' ? '' : name)
    refresh()
  } catch (e) {
    toast(e.message, 'error')
  }
}
</script>

<template>
  <div class="sheet">
    <div class="bar">
      <div class="page-head top" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Назад')" @click="close"><Icon name="back" /></button>
        <h1 class="ellipsis">{{ pairing ? title(pairing) : t('Иконка') }}</h1>
      </div>
      <input v-model="query" class="field search" :placeholder="t('Поиск: shield, server, cloud…')" autofocus>
    </div>
    <div class="scroll">
      <div class="grid">
        <button v-for="n in shown" :key="n" class="cell" :class="{ on: (pairing?.icon || 'Layers') === n }" :title="n" @click="pick(n)">
          <component :is="icons[n]" :size="24" :stroke-width="1.8" />
        </button>
      </div>
      <p v-if="!shown.length" class="muted none">{{ t('Ничего не нашлось') }}</p>
    </div>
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
/* шапка и поиск стоят на месте, листается только сетка */
.bar { flex: none; padding: calc(var(--top) + 8px) 22px 12px 26px; }
.top { margin-left: -12px; }
.search { margin: 0; }
.scroll { flex: 1; min-height: 0; overflow-y: auto; padding: 4px 22px calc(var(--bottom) + 28px) 26px; }
.grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(52px, 1fr));
  gap: 6px;
  padding: 0 4px;
  content-visibility: auto;
}
.cell {
  aspect-ratio: 1;
  display: grid;
  place-items: center;
  border-radius: 14px;
  color: var(--muted);
  transition: color .15s, background .15s;
}
.cell:hover { color: var(--text); background: var(--surface-2); }
.cell.on { color: var(--accent); background: rgba(52, 232, 158, .12); }
.none { text-align: center; }
</style>
