<script setup>
// Крестик окна на компьютере (окно без рамки) — в шапке страницы. Прячет окно в трей — решает
// программа. В iOS и Android его нет.
import { nativeWindow } from '../lib/bridge.js'
import Icon from './Icon.vue'
import { t } from '../lib/i18n.js'
</script>

<template>
  <button v-if="nativeWindow" class="wb" data-vwebview-drag="false" :aria-label="t('Закрыть')" @click="nativeWindow.close()">
    <Icon name="close" :size="20" :stroke="2" />
  </button>
</template>

<style scoped>
.wb {
  width: 34px;
  height: 34px;
  display: grid;
  place-items: center;
  color: var(--muted);
  cursor: default;
  transition: color .15s, filter .15s;
}
.wb:hover { color: var(--danger); filter: drop-shadow(0 0 8px rgba(248, 113, 113, .5)); }
</style>
