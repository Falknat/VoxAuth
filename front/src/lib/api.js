// HTTP API своей программы (platforms/app/core/http.go): тот же адрес, что у страницы.
import { lang, t } from './i18n.js'

export class ApiError extends Error {
  constructor(message, status) {
    super(message)
    this.status = status
  }
}

async function call(method, path, body) {
  // язык ошибок и текстов от Go (core/lang.go)
  const opt = { method, headers: { 'X-Lang': lang } }
  if (body instanceof Blob) {
    opt.body = body
    opt.headers['Content-Type'] = body.type || 'application/octet-stream'
  } else if (body !== undefined) {
    opt.body = JSON.stringify(body)
    opt.headers['Content-Type'] = 'application/json'
  }
  let res
  try {
    res = await fetch(path, opt)
  } catch {
    throw new ApiError(t('программа не отвечает'), 0)
  }
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new ApiError(data.error || t('ошибка {code}', { code: res.status }), res.status)
  return data
}

function base64(blob) {
  return new Promise((resolve, reject) => {
    const r = new FileReader()
    r.onload = () => resolve(String(r.result).slice(String(r.result).indexOf(',') + 1))
    r.onerror = () => reject(r.error)
    r.readAsDataURL(blob)
  })
}

export const api = {
  state: () => call('GET', '/api/state'),
  pairStart: (string) => call('POST', '/api/pair/start', { string }),
  pairFinish: (input) => call('POST', '/api/pair/finish', input),
  pairCancel: (draft) => call('POST', '/api/pair/cancel', { draft }),
  answer: (input) => call('POST', '/api/answer', input),
  action: (input) => call('POST', '/api/action', input),
  transfer: (input) => call('POST', '/api/transfer', input),
  importCode: (input) => call('POST', '/api/import', input),
  rename: (id, label) => call('PUT', `/api/pairings/${encodeURIComponent(id)}`, { label }),
  setIcon: (id, icon) => call('PUT', `/api/pairings/${encodeURIComponent(id)}/icon`, { icon }),
  unpair: (id) => call('DELETE', `/api/pairings/${encodeURIComponent(id)}`),
  // убрать только с устройства, проекту не сообщая
  forget: (id) => call('POST', `/api/pairings/${encodeURIComponent(id)}/forget`),
  // тестовый проект: прислать себе вопрос
  demoAsk: (id) => call('POST', `/api/pairings/${encodeURIComponent(id)}/demo`),
  // папки: только на этом устройстве; folder '' — общий список
  moveTo: (id, folder) => call('PUT', `/api/pairings/${encodeURIComponent(id)}/folder`, { folder }),
  createFolder: (name) => call('POST', '/api/folders', { name }),
  renameFolder: (id, name) => call('PUT', `/api/folders/${encodeURIComponent(id)}`, { name }),
  deleteFolder: (id) => call('DELETE', `/api/folders/${encodeURIComponent(id)}`),
  // порядок: { root: [id папок и привязок], folders: { id папки: [id привязок] } }
  layout: (layout) => call('PUT', '/api/layout', layout),
  // картинка в JSON base64: на iOS тело-Blob до программы не доходит
  qr: async (blob) => call('POST', '/api/qr', { image: await base64(blob) }),
  show: () => call('POST', '/api/show'),
  active: (active) => call('POST', '/api/active', { active }),
}
