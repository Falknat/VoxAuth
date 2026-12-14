// Состояние страницы: то, что отдаёт /api/state, экран и всплывающие сообщения.
import { reactive, computed } from 'vue'
import { api } from './api.js'
import { t } from './i18n.js'

export const store = reactive({
  ready: false,
  error: '',
  state: { version: '', platform: '', external: false, biometry: '', pairings: [], folders: [] },
  tab: 'requests', // requests | pairings
  folder: '', // id открытой папки на вкладке проектов; '' — общий список
  adding: false,
  newFolder: false, // экран новой папки
  removeFor: '', // id привязки на экране удаления
  transfer: false, // экран переноса на другое устройство
  iconFor: '', // id привязки, которой выбирают иконку
  linksFor: '', // id привязки, чей список привязок открыт
  focus: '', // id вопроса, открытого из уведомления или пришедшего на iPhone
  toasts: [],
})

let loading = null
let again = false

// refresh — перечитать состояние; вызовы во время загрузки склеиваются в один повтор.
export async function refresh() {
  if (loading) {
    again = true
    return loading
  }
  loading = (async () => {
    do {
      again = false
      try {
        store.state = await api.state()
        store.error = ''
      } catch (e) {
        store.error = e.message
      }
    } while (again)
    store.ready = true
    loading = null
  })()
  return loading
}

export const requests = computed(() => {
  const out = []
  for (const p of store.state.pairings) {
    for (const r of p.requests) out.push({ pairing: p, request: r })
  }
  return out.sort((a, b) => b.request.created - a.request.created)
})

let toastSeq = 0

export function toast(text, kind = 'info') {
  const id = ++toastSeq
  store.toasts.push({ id, text, kind })
  setTimeout(() => {
    const i = store.toasts.findIndex((t) => t.id === id)
    if (i >= 0) store.toasts.splice(i, 1)
  }, kind === 'error' ? 5000 : 2800)
}

export function title(p) {
  return p.label || p.name
}

export const answerErrors = {
  not_found: t('Вопрос уже снят'),
  expired: t('Время на ответ вышло'),
  decided: t('На вопрос уже ответили'),
  bad_button: t('Такой кнопки больше нет'),
  bad_signature: t('Проект не принял подпись'),
  not_auth: t('Нет связи с проектом — попробуйте ещё раз'),
  bad_request: t('Проект не принял ответ'),
}

export const actionErrors = {
  not_found: t('Этой строки уже нет'),
  bad_signature: t('Проект не принял подпись'),
  not_auth: t('Нет связи с проектом — попробуйте ещё раз'),
  bad_request: t('Проект не принял запрос'),
  unsupported: t('Проект этого не умеет'),
}

export const pairErrors = {
  bad_pin: t('Неверный PIN'),
  bad_token: t('Код привязки устарел или уже использован — попросите новый'),
  bad_signature: t('Проект не принял подпись'),
  bad_request: t('Проект не принял привязку'),
}
