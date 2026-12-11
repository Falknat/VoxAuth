<script setup>
import { ref, computed } from 'vue'
import { api } from '../lib/api.js'
import { sign } from '../lib/bridge.js'
import { toast, title, answerErrors } from '../lib/store.js'
import { now, left } from '../lib/clock.js'
import Icon from './Icon.vue'
import ProjectIcon from './ProjectIcon.vue'
import Swipe from './Swipe.vue'
import { t } from '../lib/i18n.js'

const props = defineProps({ pairing: Object, request: Object })
const emit = defineEmits(['done'])
const busy = ref('')

const remaining = computed(() => props.request.expires - now.value)
const info = computed(() => [title(props.pairing), props.pairing.comment].filter(Boolean).join(' · '))

// pair — обычный вопрос «да / нет» (две кнопки: одна danger): один ползунок в обе стороны
const pair = computed(() => {
  const bs = props.request.buttons
  if (bs.length !== 2) return null
  const deny = bs.find((b) => b.style === 'danger')
  const allow = bs.find((b) => b !== deny)
  return deny && allow ? { allow, deny } : null
})
// fieldIcon — иконка строки по названию поля: проект пишет поля как хочет, угадываем по словам
const fieldIcons = [
  [/ip|адрес/i, 'pin'],
  [/учёт|учет|логин|пользоват|аккаунт|account|user|login/i, 'user'],
  [/устройств|браузер|device|browser|ос\b|os\b/i, 'laptop'],
  [/стран|город|регион|country|city/i, 'globe'],
  [/время|дата|time|date/i, 'clock'],
]
function fieldIcon(name) {
  return fieldIcons.find(([re]) => re.test(name))?.[1] || 'info'
}

// press — ответ кнопкой. На Android подписывает страница: Go присылает, что подписать, и
// получает подпись вторым запросом.
async function press(btn) {
  if (busy.value) return
  busy.value = btn.id
  try {
    let input = { pairing: props.pairing.id, request: props.request.id, button: btn.id }
    for (let i = 0; i < 3; i++) {
      const out = await api.answer(input)
      if (out.sign) {
        const sig = await sign(out.sign)
        input = { ...input, message: out.sign.message, sig, ts: out.sign.ts }
        continue
      }
      if (out.error) toast(answerErrors[out.error] || out.error, 'error')
      else if (out.ok) emit('done', btn)
      break
    }
  } catch (e) {
    if (e.code !== 'canceled') toast(e.message, 'error')
  } finally {
    busy.value = ''
  }
}
</script>

<template>
  <article class="req">
    <h2><ProjectIcon :name="pairing.icon" :size="38" :stroke="1.8" class="picon" /><span>{{ request.title }}</span></h2>
    <p v-if="request.text" class="text selectable">{{ request.text }}</p>

    <div class="rows selectable">
      <div v-for="(f, i) in request.fields || []" :key="i" class="line">
        <Icon :name="fieldIcon(f[0])" :size="24" :stroke="1.6" class="ico" />
        <span class="key">{{ f[0] }}</span>
        <span class="val">{{ f[1] }}</span>
      </div>
      <div class="line">
        <Icon name="info" :size="24" :stroke="1.6" class="ico" />
        <span class="key">{{ t('Инфо') }}</span>
        <span class="val">{{ info }}</span>
      </div>
      <div class="line">
        <Icon name="clock" :size="24" :stroke="1.6" class="ico" />
        <span class="key">{{ t('Действительно ещё') }}</span>
        <span class="val left" :class="{ soon: remaining < 30 }">{{ left(remaining) }}</span>
      </div>
    </div>

    <div class="buttons">
      <Swipe v-if="pair" :left="pair.deny" :right="pair.allow" :busy="busy" :disabled="remaining <= 0" @pick="press" />
      <template v-else>
        <Swipe v-for="b in request.buttons" :key="b.id" :right="b" :busy="busy === b.id ? b.id : ''"
          :disabled="remaining <= 0 || (!!busy && busy !== b.id)" @pick="press" />
      </template>
    </div>
  </article>
</template>

<style scoped>
.req { padding: 8px 4px 12px; text-align: center; }
h2 {
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 12px;
  margin: 0 0 6px;
  font-size: 30px;
  line-height: 1.2;
  letter-spacing: -.02em;
}
h2 span { min-width: 0; word-break: break-word; }
.picon { flex: none; color: var(--accent); filter: drop-shadow(0 0 12px var(--glow)); }
.text { margin: 0; color: var(--muted); font-size: 15px; line-height: 1.45; white-space: pre-wrap; word-break: break-word; }
.rows { margin: 22px 0 26px; text-align: left; }
.line {
  display: flex;
  align-items: center;
  gap: 16px;
  padding: 11px 2px;
  font-size: 15px;
}
.ico { color: var(--muted); flex: none; }
.key { flex: 1; color: var(--muted); }
.val { font-weight: 700; font-size: 16px; text-align: right; word-break: break-word; }
.left { color: var(--accent); font-size: 22px; font-variant-numeric: tabular-nums; }
.left.soon { color: var(--danger); }
.buttons { display: flex; flex-direction: column; gap: 14px; }
</style>
