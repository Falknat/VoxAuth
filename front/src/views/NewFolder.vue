<script setup>
import { ref, onMounted, onBeforeUnmount } from 'vue'
import { store, refresh, toast } from '../lib/store.js'
import { api } from '../lib/api.js'
import Icon from '../components/Icon.vue'
import { t } from '../lib/i18n.js'

const name = ref('')
const busy = ref(false)
const input = ref(null)

function close() {
  if (!busy.value) store.newFolder = false
}

async function create() {
  const v = name.value.trim()
  if (!v || busy.value) return
  busy.value = true
  try {
    await api.createFolder(v)
    toast(t('Папка «{name}» создана', { name: v }))
    await refresh()
    store.newFolder = false
  } catch (e) {
    toast(e.message, 'error')
  } finally {
    busy.value = false
  }
}

function onKey(e) {
  if (e.key === 'Escape') close()
}

// фокус после выезда листа: иначе страница прокручивается к полю посреди анимации
onMounted(() => {
  document.addEventListener('keydown', onKey)
  setTimeout(() => input.value?.focus(), 260)
})
onBeforeUnmount(() => document.removeEventListener('keydown', onKey))
</script>

<template>
  <div class="sheet">
    <div class="page">
      <div class="page-head" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Закрыть')" @click="close"><Icon name="close" /></button>
        <h1>{{ t('Новая папка') }}</h1>
      </div>

      <form class="body" @submit.prevent="create">
        <div class="preview">
          <span class="ficon"><Icon name="folder" :size="44" /></span>
          <span class="pname" :class="{ muted: !name.trim() }">{{ name.trim() || t('Название папки') }}</span>
        </div>

        <input ref="input" v-model="name" class="field big" maxlength="64" :placeholder="t('Например, «Серверы» или «Работа»')"
          autocomplete="off" enterkeyhint="done">
        <p class="muted small hint">{{ t('Перетаскивайте в папку проекты из общего списка. Папки есть только на этом устройстве — проекты о них не знают.') }}</p>

        <button class="btn primary block" type="submit" :disabled="busy || !name.trim()">
          <span v-if="busy" class="spinner" /><Icon v-else name="folderPlus" :size="20" />{{ t('Создать папку') }}
        </button>
      </form>
    </div>
  </div>
</template>

<style scoped>
.sheet {
  position: absolute;
  inset: 0;
  z-index: 30;
  background: radial-gradient(120% 60% at 100% 0%, rgba(31, 201, 131, .16), transparent 60%), var(--bg);
}
.sheet .page { padding-bottom: calc(var(--bottom) + 24px); }
.body { display: flex; flex-direction: column; gap: 14px; margin-top: 8px; }
.preview {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 18px;
  border-radius: 22px;
  border: 1px solid rgba(52, 232, 158, .18);
  background: rgba(52, 232, 158, .06);
}
.ficon {
  flex: none;
  width: 72px;
  height: 72px;
  border-radius: 22px;
  display: grid;
  place-items: center;
  color: var(--accent);
  background: rgba(52, 232, 158, .1);
  filter: drop-shadow(0 0 14px var(--glow));
}
.pname {
  min-width: 0;
  font-size: 20px;
  font-weight: 700;
  overflow-wrap: anywhere;
  letter-spacing: -.01em;
}
.field.big { font-size: 17px; }
.hint { margin: -4px 4px 4px; line-height: 1.45; }
</style>
