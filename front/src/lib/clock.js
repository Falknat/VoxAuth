// Часы страницы: одна секундная метка на все таймеры вопросов.
import { ref } from 'vue'
import { lang, t } from './i18n.js'

export const now = ref(Math.floor(Date.now() / 1000))
setInterval(() => (now.value = Math.floor(Date.now() / 1000)), 1000)

export function left(sec) {
  if (sec <= 0) return '0:00'
  const m = Math.floor(sec / 60)
  const s = String(sec % 60).padStart(2, '0')
  if (m < 60) return `${m}:${s}`
  return t('{h} ч {m} мин', { h: Math.floor(m / 60), m: m % 60 })
}

const months = lang === 'en'
  ? ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec']
  : ['янв', 'фев', 'мар', 'апр', 'мая', 'июн', 'июл', 'авг', 'сен', 'окт', 'ноя', 'дек']

export function when(ts) {
  const d = new Date(ts * 1000)
  const today = new Date()
  const hm = `${d.getHours()}:${String(d.getMinutes()).padStart(2, '0')}`
  if (d.toDateString() === today.toDateString()) return t('сегодня, {hm}', { hm })
  const y = new Date(today)
  y.setDate(today.getDate() - 1)
  if (d.toDateString() === y.toDateString()) return t('вчера, {hm}', { hm })
  const date = `${d.getDate()} ${months[d.getMonth()]}`
  return d.getFullYear() === today.getFullYear() ? `${date}, ${hm}` : `${date} ${d.getFullYear()}`
}
