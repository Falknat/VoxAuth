<script setup>
import { ref, computed, onMounted, onBeforeUnmount } from 'vue'
import { store, refresh, toast, pairErrors } from '../lib/store.js'
import { api } from '../lib/api.js'
import { isAndroid, bioKind, devicePub, sign, clipboardText, deviceModel } from '../lib/bridge.js'
import Icon from '../components/Icon.vue'
import Scanner from '../components/Scanner.vue'
import { t } from '../lib/i18n.js'

// Телефон — сразу камера; компьютер — ключ, картинка или буфер (камеру можно включить).
const phone = isAndroid || store.state.platform === 'ios'
const step = ref('input') // input | confirm | imported | done
const camera = ref(phone)
// камеры нет или система её не даёт — кнопку «Камера» не показывать
const noCamera = ref(false)
const text = ref('')
const busy = ref(false)
const error = ref('')

const draft = ref(null)
const pin = ref('')
const pinError = ref('')
const doneName = ref('')
// ключ отпечатка из Keystore — один на черновик: bio.enable заводит новый при каждом вызове
let cur = { pub: '', lastSign: null }
// итог приёма QR переноса (Transfer.vue): { added, failed }
const imported = ref(null)

const host = computed(() => {
  try {
    return new URL(draft.value.urls[0]).host
  } catch {
    return draft.value?.urls?.[0] || ''
  }
})

function close() {
  if (draft.value && step.value !== 'done') api.pairCancel(draft.value.draft).catch(() => {})
  store.adding = false
}

// extract — ключ из вставленного текста: переносы внутри ключа (из письма) убираются
function extract(s) {
  const flat = (s || '').replace(/\s+/g, '')
  const m = /vauth1:[A-Za-z0-9_\-=]+/.exec(flat)
  return m ? m[0] : flat
}

async function begin(s) {
  const flat = (s || '').replace(/\s+/g, '')
  const at = flat.indexOf('vauthx1:')
  if (at >= 0) return importCode(flat.slice(at))
  const str = extract(s)
  if (!str || busy.value) return
  busy.value = true
  error.value = ''
  try {
    const d = await api.pairStart(str)
    if (isAndroid && d.biometric && !bioKind()) {
      api.pairCancel(d.draft).catch(() => {})
      throw new Error(t('Проект требует подтверждать отпечатком, а на телефоне он не настроен'))
    }
    draft.value = d
    cur = { pub: '', lastSign: null }
    pin.value = ''
    pinError.value = ''
    camera.value = false
    step.value = 'confirm'
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function finish() {
  const d = draft.value
  if (busy.value) return
  if (d.pin && !/^\d{6}$/.test(pin.value.trim())) {
    pinError.value = t('PIN — 6 цифр')
    return
  }
  busy.value = true
  pinError.value = ''
  try {
    const out = await complete(d, pin.value.trim(), cur)
    if (out.error === 'bad_pin') {
      pinError.value = out.left ? t('Неверный PIN, осталось попыток: {n}', { n: out.left }) : t('Неверный PIN')
    } else if (out.error) {
      draft.value = null
      step.value = 'input'
      error.value = pairErrors[out.error] || out.error
    } else if (out.pairing) {
      doneName.value = out.name
      step.value = 'done'
      // привязали из открытой папки — туда и кладём
      if (store.tab === 'pairings' && store.folder) await api.moveTo(out.pairing, store.folder).catch(() => {})
      refresh()
    }
  } catch (e) {
    if (e.code !== 'canceled') toast(e.message, 'error')
  } finally {
    busy.value = false
  }
}

// complete — привязка черновика d. Ключ ответов заводит Go; на Android страница даёт только
// ключ отпечатка (Keystore), если проект требует подтверждать им
async function complete(d, pinValue, ctx) {
  if (store.state.external && d.biometric && !ctx.pub) ctx.pub = devicePub(d.alias, true)
  let input = { draft: d.draft, pin: pinValue, device_pub: ctx.pub, model: deviceModel(), ...(ctx.lastSign || {}) }
  for (let i = 0; i < 3; i++) {
    const out = await api.pairFinish(input)
    if (!out.sign) return out
    const sig = await sign(out.sign)
    ctx.lastSign = { message: out.sign.message, sig }
    input = { ...input, ...ctx.lastSign }
  }
  return { error: t('не удалось подписать') }
}

// importCode — QR переноса: привязки с ключами другого устройства. На Android проектам с
// отпечатком страница заводит ключи отпечатка (Go называет, какие)
async function importCode(s) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const gates = {}
    for (let i = 0; i < 2; i++) {
      const out = await api.importCode({ string: s, gates })
      if (out.gates?.length) {
        for (const g of out.gates) gates[g.alias] = devicePub(g.alias, true)
        continue
      }
      imported.value = out
      camera.value = false
      step.value = 'imported'
      refresh()
      return
    }
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function fromClipboard() {
  try {
    if (!isAndroid && navigator.clipboard?.read) {
      const items = await navigator.clipboard.read()
      for (const it of items) {
        const type = it.types.find((t) => t.startsWith('image/'))
        if (type) return fromImage(await it.getType(type))
      }
    }
    const s = await clipboardText()
    if (!s) {
      error.value = t('В буфере обмена пусто')
      return
    }
    text.value = s
    begin(s)
  } catch {
    error.value = t('Буфер обмена недоступен — вставьте ключ в поле')
  }
}

async function fromImage(blob) {
  if (!blob) return
  busy.value = true
  error.value = ''
  try {
    const { text: s } = await api.qr(blob)
    busy.value = false
    if (!s) {
      error.value = t('На картинке не найден QR-код')
      return
    }
    begin(s)
  } catch (e) {
    busy.value = false
    error.value = e.message
  }
}

function onFile(e) {
  const f = e.target.files?.[0]
  e.target.value = ''
  fromImage(f)
}

// Ctrl+V на компьютере: ключ текстом или скриншот с QR
function onPaste(e) {
  if (step.value !== 'input') return
  const img = [...(e.clipboardData?.items || [])].find((i) => i.type.startsWith('image/'))
  if (img) {
    e.preventDefault()
    fromImage(img.getAsFile())
  }
}

function onKey(e) {
  if (e.key === 'Escape') close()
}

onMounted(() => {
  document.addEventListener('paste', onPaste)
  document.addEventListener('keydown', onKey)
})
onBeforeUnmount(() => {
  document.removeEventListener('paste', onPaste)
  document.removeEventListener('keydown', onKey)
})
</script>

<template>
  <div class="sheet">
    <div class="page">
      <div class="page-head" data-vwebview-drag>
        <button class="icon-btn" data-vwebview-drag="false" :aria-label="t('Закрыть')" @click="close"><Icon name="close" /></button>
        <h1>{{ step === 'done' ? t('Готово') : step === 'imported' ? t('Перенос') : t('Привязать проект') }}</h1>
      </div>

      <template v-if="step === 'input'">
        <Scanner v-if="camera" @found="begin" @fail="(m) => { error = m; camera = false }"
          @missing="camera = false; noCamera = true" />
        <p v-if="camera" class="muted small center">{{ t('Наведите камеру на QR-код привязки или переноса') }}</p>

        <div class="or" v-if="camera"><span>{{ t('или') }}</span></div>

        <form class="paste" @submit.prevent="begin(text)">
          <textarea v-model="text" class="field" rows="3" :placeholder="t('Вставьте ключ привязки vauth1:…')"
            spellcheck="false" autocapitalize="off" autocomplete="off" />
          <button class="btn primary block" type="submit" :disabled="busy || !text.trim()">
            <span v-if="busy" class="spinner" />{{ t('Продолжить') }}
          </button>
        </form>

        <div class="sources">
          <button class="btn" @click="fromClipboard"><Icon name="clipboard" :size="18" />{{ t('Из буфера') }}</button>
          <label class="btn"><Icon name="image" :size="18" />{{ t('Картинка') }}<input type="file" accept="image/*" hidden @change="onFile"></label>
          <button v-if="!camera && !noCamera" class="btn" @click="error = ''; camera = true"><Icon name="camera" :size="18" />{{ t('Камера') }}</button>
        </div>

        <div v-if="error" class="error">{{ error }}</div>
      </template>

      <template v-else-if="step === 'confirm'">
        <div class="card project">
          <div class="avatar">{{ draft.name.slice(0, 1).toUpperCase() }}</div>
          <h2>{{ draft.name }}</h2>
          <div v-if="draft.comment" class="muted">{{ draft.comment }}</div>
          <div class="muted small mono">{{ host }}</div>
        </div>

        <div v-if="draft.biometric" class="note card small">
          <Icon name="fingerprint" :size="20" />
          <span>{{ t('Каждый ответ этому проекту — только по {how}.', { how: store.state.platform === 'ios' ? 'Face ID / Touch ID' : t('отпечатку') }) }}</span>
        </div>

        <form @submit.prevent="finish">
          <label v-if="draft.pin" class="pin">
            <span class="label">{{ t('PIN-код') }}</span>
            <input v-model="pin" class="field pin-field" inputmode="numeric" maxlength="6" placeholder="••••••"
              autocomplete="one-time-code" autofocus>
            <span class="muted small">{{ t('Проект показал его рядом с QR-кодом') }}</span>
          </label>
          <div v-if="pinError" class="error">{{ pinError }}</div>
          <button class="btn primary block go" type="submit" :disabled="busy">
            <span v-if="busy" class="spinner" />{{ t('Привязать') }}
          </button>
          <button class="btn ghost block" type="button" :disabled="busy" @click="close">{{ t('Отмена') }}</button>
        </form>
      </template>

      <template v-else-if="step === 'imported'">
        <div class="blist">
          <div v-for="n in imported.added || []" :key="'a' + n" class="bitem ok">
            <span class="bmark"><Icon name="check" :size="18" :stroke="2.4" /></span>
            <span class="bname"><span class="ellipsis">{{ n }}</span></span>
          </div>
          <div v-for="(f, i) in imported.failed || []" :key="'f' + i" class="bitem error">
            <span class="bmark"><Icon name="close" :size="18" :stroke="2.4" /></span>
            <span class="bname">
              <span class="ellipsis">{{ f.name }}</span>
              <span class="small berr">{{ f.error }}</span>
            </span>
          </div>
        </div>
        <p v-if="imported.added?.length" class="muted small lead2">{{ t('Если на старом устройстве было несколько кодов — отсканируйте и остальные.') }}</p>
        <button class="btn primary block go" @click="store.adding = false; store.tab = 'pairings'">{{ t('Готово') }}</button>
      </template>

      <div v-else class="done">
        <div class="ok-icon"><Icon name="check" :size="40" /></div>
        <h2>{{ t('Привязано: {name}', { name: doneName }) }}</h2>
        <p class="muted">{{ ['ios', 'android'].includes(store.state.platform) ? t('Вопросы от проекта будут открываться здесь.') : t('Вопросы от проекта будут приходить сюда и в уведомлениях.') }}</p>
        <button class="btn primary block" @click="store.adding = false; store.tab = 'pairings'">{{ t('Хорошо') }}</button>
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
.sheet .page { padding-bottom: calc(var(--bottom) + 24px); }
.center { text-align: center; margin: 10px 0 0; }
.or { display: flex; align-items: center; gap: 12px; margin: 18px 0; color: var(--muted); font-size: 13px; }
.or::before, .or::after { content: ''; flex: 1; height: 1px; background: var(--line); }
.paste { display: flex; flex-direction: column; gap: 10px; }
.sources { display: flex; gap: 8px; margin-top: 10px; }
.sources .btn { flex: 1; min-height: 44px; padding: 0 8px; font-size: 14px; }
.error {
  margin-top: 12px;
  padding: 10px 14px;
  border-radius: 12px;
  background: rgba(248, 113, 113, .12);
  color: var(--danger);
  font-size: 14px;
}
.project { text-align: center; padding: 24px 16px; }
.project h2 { margin: 12px 0 4px; font-size: 22px; }
.avatar {
  width: 64px;
  height: 64px;
  margin: 0 auto;
  border-radius: 20px;
  display: grid;
  place-items: center;
  background: rgba(52, 232, 158, .1);
  border: 1px solid rgba(52, 232, 158, .18);
  color: var(--accent);
  font-size: 28px;
  font-weight: 700;
}
.mono { font-family: ui-monospace, Consolas, monospace; margin-top: 6px; }
.note { display: flex; gap: 10px; align-items: center; margin-top: 12px; color: var(--accent); }
.pin { display: flex; flex-direction: column; gap: 8px; margin-top: 18px; }
.label { font-weight: 600; }
.pin-field { font-size: 28px; letter-spacing: .5em; text-align: center; font-variant-numeric: tabular-nums; }
.go { margin-top: 18px; }
.lead2 { margin: 14px 0 0; line-height: 1.45; }
.blist { display: grid; gap: 4px; }
.bitem { display: flex; align-items: center; gap: 14px; padding: 12px 2px; }
.bmark {
  flex: none;
  width: 36px;
  height: 36px;
  border-radius: 12px;
  display: grid;
  place-items: center;
  background: var(--surface-2);
  color: var(--muted);
}
.bitem.ok .bmark { background: rgba(52, 232, 158, .14); color: var(--accent); }
.bitem.error .bmark { background: rgba(248, 113, 113, .12); color: var(--danger); }
.bname { display: grid; min-width: 0; font-weight: 600; }
.berr { color: var(--danger); font-weight: 400; }
.done { text-align: center; padding-top: 40px; }
.ok-icon {
  width: 84px;
  height: 84px;
  margin: 0 auto 18px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: linear-gradient(180deg, var(--accent), var(--accent-2));
  color: var(--accent-ink);
  box-shadow: 0 0 40px var(--glow);
}
.done h2 { margin: 0 0 8px; }
.done p { margin: 0 0 28px; }
</style>
