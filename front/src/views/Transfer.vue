<script setup>
// Перенос на другое устройство без сервера: привязки с ключами — в QR (core/transfer.go).
// Другое устройство сканирует его в «Привязать проект» и сохраняет их у себя.
import { ref } from 'vue'
import { store } from '../lib/store.js'
import { api } from '../lib/api.js'
import { sign } from '../lib/bridge.js'
import Icon from '../components/Icon.vue'
import { t } from '../lib/i18n.js'

const busy = ref(false)
const error = ref('')
const out = ref(null)
const page = ref(0)

function close() {
  store.transfer = false
}

// show — проекты с отпечатком отдают ключи только после него (на Android подписывает страница)
async function show() {
  busy.value = true
  error.value = ''
  out.value = null
  page.value = 0
  const sigs = {}
  try {
    for (let i = 0; i <= store.state.pairings.length; i++) {
      const r = await api.transfer({ sigs })
      if (r.sign) {
        sigs[r.pairing] = { message: r.sign.message, sig: await sign(r.sign) }
        continue
      }
      out.value = r
      if (!r.codes?.length) error.value = t('Перенести нечего')
      break
    }
  } catch (e) {
    error.value = e.code === 'canceled' ? t('Отменено') : e.message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div class="sheet">
    <div class="page">
      <div class="page-head top" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Назад')" @click="close"><Icon name="back" /></button>
        <h1>{{ t('Перенос') }}</h1>
      </div>

      <template v-if="!out">
        <div class="hero-ico"><Icon name="transfer" :size="44" :stroke="1.6" /></div>
        <p class="lead">{{ t('Все проекты с ключами окажутся в QR-коде. Отсканируйте его на другом устройстве:') }}
          <b>{{ t('Проекты → +') }}</b>. {{ t('Оба устройства будут работать.') }}</p>
        <div class="warn">
          <Icon name="key" :size="20" />
          <span>{{ t('Кто увидит код — получит доступ к вашим подтверждениям. Не показывайте его никому и не делайте снимков.') }}</span>
        </div>
        <button class="btn primary block go" :disabled="busy" @click="show">
          <span v-if="busy" class="spinner" />{{ t('Показать QR-код') }}
        </button>
      </template>

      <template v-else-if="out.codes?.length">
        <div class="qr-wrap">
          <div class="qr" v-html="out.codes[page]" />
        </div>

        <div v-if="out.codes.length > 1" class="pager">
          <button class="icon-btn" :disabled="page === 0" :aria-label="t('Назад')" @click="page--"><Icon name="back" /></button>
          <span>{{ t('Код {n} из {total}', { n: page + 1, total: out.codes.length }) }}</span>
          <button class="icon-btn" :disabled="page === out.codes.length - 1" :aria-label="t('Дальше')" @click="page++"><Icon name="chevron" /></button>
        </div>

        <div class="names">
          <span v-for="n in out.names[page]" :key="n" class="chip"><Icon name="check" :size="14" :stroke="2.4" />{{ n }}</span>
        </div>
        <p v-if="out.codes.length > 1" class="muted small note">{{ t('Отсканируйте все коды по очереди.') }}</p>
        <button class="btn block go" @click="close">{{ t('Готово') }}</button>
      </template>

      <div v-if="error" class="error">{{ error }}</div>

      <div v-if="out?.failed?.length" class="failed">
        <div class="muted small">{{ t('Не переносятся:') }}</div>
        <div v-for="f in out.failed" :key="f.id" class="fail-row">
          <span class="fname ellipsis">{{ f.name }}</span>
          <span class="muted small">{{ f.error }}</span>
        </div>
      </div>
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
.sheet .page { padding: calc(var(--top) + 8px) 22px calc(var(--bottom) + 24px) 26px; text-align: center; }
.top { margin-left: -12px; text-align: left; }
.hero-ico {
  width: 92px;
  height: 92px;
  margin: 18px auto 18px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--accent);
  background: rgba(52, 232, 158, .08);
  box-shadow: 0 0 50px -10px var(--glow);
}
.lead { margin: 0 0 18px; color: var(--muted); font-size: 15px; line-height: 1.5; }
.lead b { color: var(--text); }
.warn {
  display: flex;
  gap: 12px;
  align-items: flex-start;
  text-align: left;
  padding: 14px 16px;
  border-radius: 18px;
  background: rgba(251, 191, 36, .08);
  color: var(--warn);
  font-size: 13.5px;
  line-height: 1.45;
}
.warn :deep(svg) { flex: none; margin-top: 1px; }
.go { margin-top: 20px; }
.qr-wrap {
  width: min(100%, 300px);
  margin: 6px auto 0;
  padding: 14px;
  border-radius: 28px;
  background: #fff;
  box-shadow: 0 0 0 1px rgba(52, 232, 158, .25), 0 18px 50px -12px var(--glow);
}
.qr :deep(svg) { display: block; width: 100%; height: auto; }
.pager { display: flex; align-items: center; justify-content: center; gap: 14px; margin-top: 14px; font-weight: 600; }
.names { display: flex; flex-wrap: wrap; justify-content: center; gap: 8px; margin-top: 16px; }
.chip {
  display: inline-flex;
  align-items: center;
  gap: 6px;
  padding: 6px 12px;
  border-radius: 999px;
  background: rgba(52, 232, 158, .1);
  color: var(--accent);
  font-size: 13px;
  font-weight: 600;
}
.note { margin: 12px 0 0; }
.error {
  margin-top: 18px;
  padding: 10px 14px;
  border-radius: 12px;
  background: rgba(248, 113, 113, .12);
  color: var(--danger);
  font-size: 14px;
}
.failed { margin-top: 18px; text-align: left; display: grid; gap: 8px; }
.fail-row { display: flex; justify-content: space-between; gap: 12px; }
.fname { font-weight: 600; min-width: 0; flex: none; max-width: 40%; }
</style>
