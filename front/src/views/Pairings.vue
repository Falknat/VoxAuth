<script setup>
import { ref, reactive, computed, watch, nextTick, onMounted, onBeforeUnmount } from 'vue'
import { store, refresh, toast, title } from '../lib/store.js'
import { api } from '../lib/api.js'
import Icon from '../components/Icon.vue'
import WinButtons from '../components/WinButtons.vue'
import ProjectIcon from '../components/ProjectIcon.vue'
import { plural, t } from '../lib/i18n.js'

const editing = ref('') // id привязки или папки, чьё имя правят
const label = ref('')
const askingFolder = ref(null) // папка, которую спрашивают удалить
const choosing = ref(false) // «+»: привязать проект или создать папку
const busy = ref(false)

const stateText = { online: t('Онлайн'), connecting: t('Подключение…'), offline: t('Офлайн') }

// Папки — только на этом устройстве (core/folders.go). Порядок: order (с 1), без него — после
// расставленных по времени привязки.
const folders = computed(() => store.state.folders || [])
const openFolder = computed(() => folders.value.find((f) => f.id === store.folder) || null)
watch(openFolder, (f) => { if (!f) store.folder = '' })

function byPlace(a, b) {
  const ao = a.order || Infinity
  const bo = b.order || Infinity
  if (ao !== bo) return ao < bo ? -1 : 1
  return a.created - b.created
}

// folderOf — папка привязки; ссылка на удалённую папку — общий список
function folderOf(p) {
  return p.folder && folders.value.some((f) => f.id === p.folder) ? p.folder : ''
}

// entries — строки открытого списка: в общем — папки и привязки без папки, в папке — её привязки
const entries = computed(() => {
  const fid = openFolder.value?.id || ''
  const out = store.state.pairings.filter((p) => folderOf(p) === fid)
    .map((p) => ({ id: p.id, kind: 'pairing', p, order: p.order, created: p.created }))
  if (!fid) for (const f of folders.value) out.push({ id: f.id, kind: 'folder', f, order: f.order, created: f.created })
  return out.sort(byPlace)
})

function folderItems(f) {
  return store.state.pairings.filter((p) => p.folder === f.id)
}

function folderRequests(f) {
  return folderItems(f).reduce((n, p) => n + p.requests.length, 0)
}

// Переход в папку и обратно: список — заново (ключ pane), со сдвигом в сторону перехода.
// Анимации строк при этом нет: уходящие строки иначе на миг остаются рядом с новыми.
const dir = ref('')

function enter(f) {
  if (editing.value === f.id) return
  dir.value = 'fwd'
  store.folder = f.id
  pageEl.value?.scrollTo({ top: 0 })
}

function leave() {
  dir.value = 'bwd'
  store.folder = ''
  pageEl.value?.scrollTo({ top: 0 })
}

// Нажатие на строку. Мышь ведёт строку сразу; палец — подержать LIFT_MS (лёгкая вибрация) и вести,
// а сдвиг раньше — прокрутка. Отпустить строку на папке — проект в папку, на «Назад» в папке —
// обратно в общий список, между строками — новый порядок. После перетаскивания щелчок под пальцем
// не проходит.
const LIFT_MS = 200
const MOVE_PX = 8
const EDGE_PX = 72 // у края списка во время перетаскивания он прокручивается

const ready = ref('') // строку подержали — её можно вести: она приподнимается
const drag = reactive({ id: '', kind: '', ids: [], from: '', over: '', back: false })
const listEl = ref(null)
const backEl = ref(null)
let press = null
let swallow = false
let last = null
let raf = 0

const shown = computed(() => {
  if (!drag.id) return entries.value
  const m = new Map(entries.value.map((e) => [e.id, e]))
  return drag.ids.map((id) => m.get(id)).filter(Boolean)
})

function down(entry, e) {
  if (e.button > 0 || busy.value || editing.value === entry.id || drag.id) return
  release()
  swallow = false
  press = { entry, x: e.clientX, y: e.clientY, mouse: e.pointerType === 'mouse', timers: [] }
  press.lifted = press.mouse
  press.timers.push(setTimeout(lift, LIFT_MS))
  window.addEventListener('pointermove', move)
  window.addEventListener('pointerup', up)
  window.addEventListener('pointercancel', cancel)
}

// lift — строку подержали: она приподнимается, палец дальше ведёт её, а не прокручивает страницу
// (мышь ведёт и раньше — подъём ей только подсказка)
function lift() {
  if (!press) return
  press.lifted = true
  ready.value = press.entry.id
  if (!press.mouse) navigator.vibrate?.(15)
}

// block — прокрутка пальцем, пока он ведёт строку. Слушатель стоит постоянно: iOS решает, можно ли
// отменить прокрутку, в начале касания, и добавленный посреди жеста не сработает.
function block(e) {
  if (press?.lifted || drag.id) e.preventDefault()
}

const pageEl = ref(null)
onMounted(() => pageEl.value.addEventListener('touchmove', block, { passive: false }))

function move(e) {
  if (!press) return
  if (drag.id) {
    last = { x: e.clientX, y: e.clientY }
    place()
    return
  }
  if (Math.hypot(e.clientX - press.x, e.clientY - press.y) < MOVE_PX) return
  if (!press.lifted) return release()
  press.timers.forEach(clearTimeout)
  press.timers = []
  swallow = true
  drag.id = press.entry.id
  drag.kind = press.entry.kind
  drag.ids = entries.value.map((x) => x.id)
  drag.from = drag.ids.join()
  last = { x: e.clientX, y: e.clientY }
  place()
  raf = requestAnimationFrame(scrollTick)
}

function up() {
  if (drag.id) drop()
  release()
}

function cancel() {
  stopDrag()
  release()
}

function release() {
  if (press) press.timers.forEach(clearTimeout)
  press = null
  ready.value = ''
  window.removeEventListener('pointermove', move)
  window.removeEventListener('pointerup', up)
  window.removeEventListener('pointercancel', cancel)
}

function stopDrag() {
  cancelAnimationFrame(raf)
  last = null
  drag.id = ''
  drag.kind = ''
  drag.over = ''
  drag.back = false
}

onBeforeUnmount(() => {
  stopDrag()
  release()
})

function inside(r, x, y, pad = 0) {
  return x >= r.left - pad && x <= r.right + pad && y >= r.top - pad && y <= r.bottom + pad
}

// place — куда сейчас ляжет строка. Места считаются по offsetTop: он не сдвигается анимацией
// перестановки, и строки не дёргаются туда-обратно.
function place() {
  const list = listEl.value
  if (!list || !last) return
  const back = backEl.value?.getBoundingClientRect()
  drag.back = drag.kind === 'pairing' && !!back && inside(back, last.x, last.y, 12)
  drag.over = ''
  if (drag.back) return
  const y = last.y - list.getBoundingClientRect().top
  const rows = [...list.children].filter((el) => el.dataset.id)
  if (drag.kind === 'pairing') {
    for (const el of rows) {
      if (el.dataset.kind !== 'folder') continue
      if (y > el.offsetTop + el.offsetHeight * .2 && y < el.offsetTop + el.offsetHeight * .8) {
        drag.over = el.dataset.id
        return
      }
    }
  }
  let at = 0
  for (const el of rows) {
    if (el.dataset.id !== drag.id && y > el.offsetTop + el.offsetHeight / 2) at++
  }
  const ids = drag.ids.filter((id) => id !== drag.id)
  ids.splice(at, 0, drag.id)
  if (ids.join() !== drag.ids.join()) drag.ids = ids
}

function scrollTick() {
  raf = requestAnimationFrame(scrollTick)
  const page = pageEl.value
  if (!page || !last) return
  const r = page.getBoundingClientRect()
  let dy = 0
  if (last.y < r.top + EDGE_PX) dy = -Math.ceil((r.top + EDGE_PX - last.y) / 6)
  else if (last.y > r.bottom - EDGE_PX) dy = Math.ceil((last.y - r.bottom + EDGE_PX) / 6)
  if (!dy) return
  const before = page.scrollTop
  page.scrollTop += dy
  if (page.scrollTop !== before) place()
}

async function drop() {
  const { id, kind, ids, from, over, back } = drag
  const fid = openFolder.value?.id || ''
  const items = new Map(entries.value.map((e) => [e.id, e.p || e.f]))
  stopDrag()
  const to = over || (back ? '' : null)
  try {
    if (kind === 'pairing' && to !== null) {
      const p = items.get(id)
      p.folder = to
      p.order = 0
      await api.moveTo(id, to)
      const f = folders.value.find((x) => x.id === to)
      toast(f ? t('«{name}» — в папке «{folder}»', { name: title(p), folder: f.name }) : t('«{name}» — в общем списке', { name: title(p) }))
    } else if (ids.join() !== from) {
      ids.forEach((x, i) => { const it = items.get(x); if (it) it.order = i + 1 })
      await api.layout(fid ? { folders: { [fid]: ids } } : { root: ids })
    } else {
      return
    }
  } catch (e) {
    toast(e.message, 'error')
  }
  refresh()
}

function eatClick(e) {
  if (!swallow) return
  swallow = false
  e.stopPropagation()
  e.preventDefault()
}

function startEdit(id, name) {
  editing.value = id
  label.value = name
  nextTick(() => document.getElementById('label-' + id)?.select())
}

async function saveLabel(p) {
  if (editing.value !== p.id) return
  editing.value = ''
  const v = label.value.trim()
  if (!v || v === title(p)) return
  try {
    await api.rename(p.id, v === p.name ? '' : v)
    refresh()
  } catch (e) {
    toast(e.message, 'error')
  }
}

async function saveFolderName(f) {
  if (editing.value !== f.id) return
  editing.value = ''
  const v = label.value.trim()
  if (!v || v === f.name) return
  try {
    await api.renameFolder(f.id, v)
    refresh()
  } catch (e) {
    toast(e.message, 'error')
  }
}

// openLinks — щелчок по строке: тестовый проект присылает вопрос, остальные открывают список
// привязок, если проект его ведёт
function openLinks(p) {
  if (editing.value === p.id) return
  if (p.demo) demoAsk(p)
  else if (p.links?.items?.length) store.linksFor = p.id
}

// demoAsk — тестовый проект присылает вопрос: карточка откроется событием open, как от настоящего
async function demoAsk(p) {
  try {
    await api.demoAsk(p.id)
  } catch (e) {
    toast(e.message, 'error')
  }
}

// plus — в папке сразу привязка (новый проект ляжет в неё), в общем списке — выбор
function plus() {
  if (openFolder.value) store.adding = true
  else choosing.value = true
}

function choosePair() {
  choosing.value = false
  store.adding = true
}

function chooseFolder() {
  choosing.value = false
  store.newFolder = true
}

async function deleteFolder() {
  const f = askingFolder.value
  if (!f || busy.value) return
  busy.value = true
  try {
    await api.deleteFolder(f.id)
    toast(t('Папка «{name}» удалена', { name: f.name }))
    askingFolder.value = null
    refresh()
  } catch (e) {
    toast(e.message, 'error')
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <div ref="pageEl" class="page">
    <div class="page-head top" data-vwebview-drag>
      <template v-if="openFolder">
        <button ref="backEl" class="icon-btn back" :class="{ target: drag.kind === 'pairing', over: drag.back }" data-vwebview-drag="false"
          :aria-label="t('Назад')" :title="drag.kind === 'pairing' ? t('Отпустите здесь — проект вернётся в общий список') : t('Назад')"
          @click="leave"><Icon name="back" :size="26" /></button>
        <h1 class="ellipsis">{{ openFolder.name }}</h1>
      </template>
      <template v-else>
        <h1>{{ t('Проекты') }}</h1>
        <button v-if="store.state.pairings.length" class="icon-btn" data-vwebview-drag="false" :aria-label="t('Перенести на другое устройство')"
          :title="t('Перенести на другое устройство')" @click="store.transfer = true"><Icon name="transfer" :size="22" /></button>
        <button v-else class="icon-btn" data-vwebview-drag="false" :aria-label="t('Перенести с другого устройства')"
          :title="t('Перенести с другого устройства')" @click="store.adding = true"><Icon name="transfer" :size="22" /></button>
      </template>
      <button class="icon-btn accent" data-vwebview-drag="false" :aria-label="openFolder ? t('Привязать') : t('Создать')" @click="plus"><Icon name="plus" :size="26" /></button>
      <WinButtons />
    </div>

    <div :key="openFolder?.id || 'root'" class="pane" :class="dir">
    <div v-if="shown.length" ref="listEl" class="list-in" :class="{ dragging: drag.id }">
      <TransitionGroup name="move">
        <div v-for="e in shown" :key="e.id" :data-id="e.id" :data-kind="e.kind" class="item row"
          :class="{ ready: ready === e.id, lifted: drag.id === e.id, over: drag.over === e.id, target: e.kind === 'folder' && drag.kind === 'pairing' }"
          @pointerdown="down(e, $event)" @click.capture="eatClick" @contextmenu.prevent>
          <template v-if="e.kind === 'folder'">
            <span class="picon folder"><Icon name="folder" :size="30" /></span>
            <span class="grow tap" @click="enter(e.f)">
              <span class="name-row">
                <button class="pen" :aria-label="t('Переименовать')" @click.stop="startEdit(e.f.id, e.f.name)"><Icon name="edit" :size="15" /></button>
                <input v-if="editing === e.f.id" :id="'label-' + e.f.id" v-model="label" class="name-edit" maxlength="64"
                  @click.stop @keydown.enter="saveFolderName(e.f)" @keydown.esc="editing = ''" @blur="saveFolderName(e.f)">
                <span v-else class="name ellipsis">{{ e.f.name }}</span>
              </span>
              <span class="sub row small">
                <span class="ellipsis">{{ folderItems(e.f).length ? plural(folderItems(e.f).length, ['проект', 'проекта', 'проектов'], ['project', 'projects']) : t('пусто') }}</span>
              </span>
            </span>
            <span v-if="folderRequests(e.f)" class="count">{{ folderRequests(e.f) }}</span>
            <button class="act" :aria-label="t('Открыть')" @click="enter(e.f)"><Icon name="chevron" :size="20" /></button>
            <button class="act del" :disabled="busy" :aria-label="t('Удалить папку')" :title="t('Удалить папку')" @click="askingFolder = e.f">
              <Icon name="trash" :size="19" />
            </button>
          </template>
          <template v-else>
            <button class="picon" :aria-label="t('Сменить иконку')" @click="store.iconFor = e.p.id"><ProjectIcon :name="e.p.icon" :size="30" /></button>
            <span class="grow" :class="{ tap: e.p.demo || e.p.links?.items?.length }" @click="openLinks(e.p)">
              <span class="name-row">
                <button class="pen" :aria-label="t('Переименовать')" @click.stop="startEdit(e.p.id, e.p.label || e.p.name)"><Icon name="edit" :size="15" /></button>
                <input v-if="editing === e.p.id" :id="'label-' + e.p.id" v-model="label" class="name-edit" maxlength="64"
                  @keydown.enter="saveLabel(e.p)" @keydown.esc="editing = ''" @blur="saveLabel(e.p)">
                <span v-else class="name ellipsis">{{ title(e.p) }}</span>
              </span>
              <span class="sub row small" :class="e.p.state">
                <span class="dot" :class="e.p.state" />
                <span class="ellipsis">{{ stateText[e.p.state] || e.p.state }}<template v-if="e.p.comment"><span class="muted"> · {{ e.p.comment }}</span></template></span>
              </span>
            </span>
            <button v-if="e.p.links?.items?.length" class="people" :aria-label="e.p.links.title || t('Привязки')" @click="store.linksFor = e.p.id">
              <Icon name="user" :size="16" />{{ e.p.links.items.length }}
            </button>
            <button v-if="e.p.demo" class="people ask-demo" :aria-label="t('Прислать тестовый вопрос')" :title="t('Прислать тестовый вопрос')"
              @click="demoAsk(e.p)"><Icon name="bell" :size="17" /></button>
            <span v-if="e.p.requests.length" class="count">{{ e.p.requests.length }}</span>
            <button class="act del" :disabled="busy" :aria-label="t('Удалить')" :title="t('Удалить')" @click="store.removeFor = e.p.id">
              <Icon name="trash" :size="19" />
            </button>
          </template>
        </div>
      </TransitionGroup>
    </div>

    <div v-else-if="openFolder" class="empty">
      <div class="hero"><Icon name="folder" :size="80" /></div>
      <h2>{{ t('Папка пуста') }}</h2>
      <p>{{ t('Перетащите сюда проекты из общего списка или привяжите новый — он появится в этой папке.') }}</p>
      <button class="btn primary" @click="store.adding = true"><Icon name="plus" :size="20" />{{ t('Привязать') }}</button>
    </div>

    <div v-else class="empty">
      <div class="hero"><Icon name="layers" :size="88" /></div>
      <h2>{{ t('Проектов нет') }}</h2>
      <p>{{ t('Привяжите сайт или сервис, который поддерживает vAuth.') }}</p>
      <button class="btn primary" @click="store.adding = true"><Icon name="plus" :size="20" />{{ t('Привязать') }}</button>
    </div>
    </div>

    <Teleport to=".shell">
      <Transition name="ask">
        <div v-if="askingFolder" class="ask-back" @click.self="!busy && (askingFolder = null)">
          <div class="ask">
            <div class="ask-icon"><Icon name="trash" :size="26" /></div>
            <h2>{{ t('Удалить папку «{name}»?', { name: askingFolder.name }) }}</h2>
            <p>{{ t('Проекты из неё вернутся в общий список — отвязывать их не нужно.') }}</p>
            <button class="btn danger block" :disabled="busy" @click="deleteFolder">
              <span v-if="busy" class="spinner" />{{ t('Удалить') }}
            </button>
            <button class="btn ghost block" :disabled="busy" @click="askingFolder = null">{{ t('Отмена') }}</button>
          </div>
        </div>
      </Transition>

      <Transition name="ask">
        <div v-if="choosing" class="ask-back" @click.self="choosing = false">
          <div class="ask">
            <h2>{{ t('Что создать?') }}</h2>
            <p>{{ t('Папки помогают держать вместе привязки одного проекта и расставлять их как удобно.') }}</p>
            <button class="btn primary block" @click="choosePair"><Icon name="link" :size="20" />{{ t('Привязать проект') }}</button>
            <button class="btn block" @click="chooseFolder"><Icon name="folderPlus" :size="20" />{{ t('Создать папку') }}</button>
            <button class="btn ghost block" @click="choosing = false">{{ t('Отмена') }}</button>
          </div>
        </div>
      </Transition>
    </Teleport>
  </div>
</template>

<style scoped>
.page-head.top { padding: 0 22px 0 26px; }
.page-head .back { margin-left: -12px; flex: none; transition: background .15s, color .15s, box-shadow .15s; }
/* перетаскивают проект в папке: «Назад» — место, куда его отпустить */
.page-head .back.target { color: var(--accent); background: rgba(52, 232, 158, .1); box-shadow: 0 0 0 1px rgba(52, 232, 158, .35); }
.page-head .back.over { background: rgba(52, 232, 158, .25); box-shadow: 0 0 0 2px var(--accent), 0 0 18px var(--glow); }
.list-in { position: relative; padding: 0 22px 0 26px; }
.item {
  position: relative;
  gap: 10px;
  padding: 14px 0;
  -webkit-touch-callout: none;
  -webkit-user-select: none;
  user-select: none;
  isolation: isolate;
}
/* подсветка строки — шире её на поле списка, чтобы не резала иконку и кнопки у краёв */
.item::before {
  content: '';
  position: absolute;
  inset: 0 -14px;
  z-index: -1;
  border-radius: 16px;
  pointer-events: none;
  transition: background .12s, box-shadow .12s, transform .12s;
}
/* подержали — строка приподнята: теперь её можно вести */
.item.ready::before, .item.lifted::before {
  background: var(--surface-2);
  box-shadow: 0 6px 20px rgba(0, 0, 0, .35), 0 0 0 1.5px rgba(52, 232, 158, .55);
  transform: scale(1.02);
}
.item.lifted::before { box-shadow: 0 12px 32px rgba(0, 0, 0, .5), 0 0 0 1.5px var(--accent); }
.item + .item { border-top: 1px solid var(--line); }
.list-in.dragging { cursor: grabbing; }
.item.ready, .item.lifted { z-index: 2; }
.item.ready, .item.ready + .item, .item.lifted, .item.lifted + .item { border-top-color: transparent; }
.item.target .picon.folder { filter: drop-shadow(0 0 6px var(--glow)); }
.item.over::before { background: rgba(52, 232, 158, .14); box-shadow: 0 0 0 2px var(--accent); }
.item.over, .item.over + .item { border-top-color: transparent; }
.move-move { transition: transform .2s ease; }
/* строка ушла (в папку, отвязана) — сразу из вёрстки, без ожидания переходов фона */
.move-enter-active, .move-leave-active { transition: none; }
.move-leave-active { display: none; }
.pane.fwd { animation: pane-fwd .22s ease-out; }
.pane.bwd { animation: pane-bwd .22s ease-out; }
@keyframes pane-fwd { from { opacity: 0; transform: translateX(28px); } }
@keyframes pane-bwd { from { opacity: 0; transform: translateX(-28px); } }
.picon {
  flex: none;
  display: grid;
  place-items: center;
  margin: 0 4px 0 -2px; /* у иконок Lucide поле 2/24 внутри — рисунок вровень с заголовком */
  color: var(--accent);
  transition: filter .15s;
}
.picon:hover { filter: drop-shadow(0 0 8px var(--glow)); }
.name-row { display: flex; align-items: center; gap: 6px; min-width: 0; }
.name { min-width: 0; font-weight: 600; font-size: 16px; }
.pen { flex: none; display: grid; place-items: center; color: var(--muted); transition: color .15s; }
.pen:hover { color: var(--accent); }
.name-edit {
  -webkit-user-select: text;
  user-select: text;
  flex: 1;
  min-width: 0;
  padding: 0;
  border: 0;
  border-bottom: 1px solid var(--accent);
  background: none;
  color: var(--text);
  font: inherit;
  font-weight: 600;
  font-size: 16px;
  outline: none;
}
.sub { gap: 6px; margin-top: 3px; color: var(--muted); }
.sub.online { color: var(--accent); }
.sub.connecting { color: var(--warn); }
.act {
  flex: none;
  width: 34px;
  height: 34px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--muted);
  transition: color .15s, background .15s;
}
.act:hover { color: var(--text); background: var(--surface-2); }
.del:hover { color: var(--danger); background: rgba(248, 113, 113, .14); }
.ask-back {
  position: absolute;
  inset: 0;
  z-index: 60;
  display: flex;
  align-items: flex-end;
  padding: 16px 16px calc(var(--bottom) + 16px);
  background: rgba(0, 0, 0, .55);
}
.ask {
  width: 100%;
  padding: 24px 20px 12px;
  border-radius: 26px;
  border: 1px solid var(--line);
  background: #15211c;
  text-align: center;
  box-shadow: 0 -10px 40px rgba(0, 0, 0, .4);
}
.ask-icon {
  width: 56px;
  height: 56px;
  margin: 0 auto 14px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  color: var(--danger);
  background: rgba(248, 113, 113, .14);
}
.ask h2 { margin: 0 0 8px; font-size: 20px; overflow-wrap: anywhere; }
.ask p { margin: 0 0 20px; color: var(--muted); font-size: 14px; line-height: 1.45; }
.ask .btn + .btn { margin-top: 6px; }
.ask-enter-active, .ask-leave-active { transition: opacity .2s; }
.ask-enter-active .ask, .ask-leave-active .ask { transition: transform .25s ease; }
.ask-enter-from, .ask-leave-to { opacity: 0; }
.ask-enter-from .ask, .ask-leave-to .ask { transform: translateY(24px); }
.empty p { margin: 0 0 24px; }
.grow.tap { cursor: pointer; }
.people {
  flex: none;
  display: flex;
  align-items: center;
  gap: 4px;
  height: 26px;
  padding: 0 9px 0 7px;
  border-radius: 13px;
  background: rgba(52, 232, 158, .12);
  color: var(--accent);
  font-size: 13px;
  font-weight: 700;
  transition: background .15s;
}
.people:hover { background: rgba(52, 232, 158, .2); }
.ask-demo { width: 34px; height: 34px; padding: 0; border-radius: 50%; justify-content: center; }
.count {
  min-width: 22px;
  height: 22px;
  padding: 0 6px;
  border-radius: 11px;
  background: var(--danger);
  color: #fff;
  font-size: 12px;
  font-weight: 700;
  line-height: 22px;
  text-align: center;
}
</style>
