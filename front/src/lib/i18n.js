// Язык программы — язык системы: WebView отдаёт его в navigator.languages на всех платформах.
// Система на русском — русский, иначе английский; то же правило у Go (core/lang.go), язык ему
// уходит заголовком X-Lang (api.js). Тексты в коде — русские: t('…') берёт перевод из en, нет
// перевода — русский как есть. {имя} в тексте — подстановка из vars.
const first = navigator.languages?.[0] || navigator.language || 'en'
export const lang = /^ru\b/i.test(first) ? 'ru' : 'en'
document.documentElement.lang = lang

export function t(text, vars) {
  const s = lang === 'en' ? (en[text] ?? text) : text
  return vars ? s.replace(/\{(\w+)\}/g, (_, k) => vars[k] ?? '') : s
}

// plural — «n слово» с нужной формой: ru — [1, 2–4, 5+] (проект, проекта, проектов), en — [1, много]
export function plural(n, ru, en) {
  if (lang === 'en') return `${n} ${n === 1 ? en[0] : en[1]}`
  const m10 = n % 10
  const m100 = n % 100
  if (m10 === 1 && m100 !== 11) return `${n} ${ru[0]}`
  if (m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14)) return `${n} ${ru[1]}`
  return `${n} ${ru[2]}`
}

const en = {
  // вкладки, шапки
  'Запросы': 'Requests',
  'Проекты': 'Projects',
  'Закрыть': 'Close',
  'Назад': 'Back',
  'Дальше': 'Next',
  'Готово': 'Done',
  'Отмена': 'Cancel',
  'Хорошо': 'OK',
  'или': 'or',

  // тестовый проект
  'Прислать тестовый вопрос': 'Send a test request',

  // экран ожидания
  'Привяжите проект': 'Pair a project',
  'Отсканируйте QR-код на сайте или вставьте ключ привязки — и проект сможет спрашивать вас о входах и действиях.':
    'Scan the QR code on the site or paste a pairing key, and the project will be able to ask you about logins and actions.',
  'Привязать': 'Pair',
  'Перенести с другого устройства': 'Transfer from another device',
  'Перенести на другое устройство': 'Transfer to another device',
  'Готов к запросам': 'Ready for requests',
  'Ожидаю подтверждения': 'Waiting for confirmations',
  'от ваших проектов': 'from your projects',

  // вопрос
  'Инфо': 'Info',
  'Действительно ещё': 'Valid for',
  '{h} ч {m} мин': '{h} h {m} m',
  '{d} д {h} ч': '{d} d {h} h',
  'сегодня, {hm}': 'today, {hm}',
  'вчера, {hm}': 'yesterday, {hm}',

  // карточка уведомления
  'vAuth · запрос': 'vAuth · request',
  'Скрыть': 'Hide',

  // ошибки ответа, действия, привязки
  'Вопрос уже снят': 'The question was withdrawn',
  'Время на ответ вышло': 'Time to answer is up',
  'На вопрос уже ответили': 'The question has already been answered',
  'Такой кнопки больше нет': 'This button no longer exists',
  'Проект не принял подпись': 'The project rejected the signature',
  'Нет связи с проектом — попробуйте ещё раз': 'No connection to the project — try again',
  'Проект не принял ответ': 'The project rejected the answer',
  'Этой строки уже нет': 'This entry is already gone',
  'Проект не принял запрос': 'The project rejected the request',
  'Проект этого не умеет': "The project doesn't support this",
  'Неверный PIN': 'Wrong PIN',
  'Код привязки устарел или уже использован — попросите новый': 'The pairing code has expired or was already used — ask for a new one',
  'Проект не принял привязку': 'The project rejected the pairing',
  'программа не отвечает': 'the app is not responding',
  'ошибка {code}': 'error {code}',

  // отпечаток и ключи
  'отменено': 'canceled',
  'биометрия заблокирована — разблокируйте телефон кодом и попробуйте снова': 'biometrics locked — unlock the phone with its passcode and try again',
  'отпечаток не настроен на телефоне': 'no fingerprint is set up on this phone',
  'ключ пропал: сменились отпечатки. Привяжите проект заново': 'the key is gone: fingerprints changed. Pair the project again',
  'не удалось подписать': 'could not sign',

  // камера
  'Нет доступа к камере': 'No camera access',
  'Фонарик': 'Flashlight',
  'Выключить фонарик': 'Turn off flashlight',

  // привязка
  'Привязать проект': 'Pair a project',
  'Перенос': 'Transfer',
  'Проект требует подтверждать отпечатком, а на телефоне он не настроен': 'The project requires fingerprint confirmation, but no fingerprint is set up on this phone',
  'PIN — 6 цифр': 'The PIN is 6 digits',
  'Неверный PIN, осталось попыток: {n}': 'Wrong PIN, attempts left: {n}',
  'В буфере обмена пусто': 'The clipboard is empty',
  'Буфер обмена недоступен — вставьте ключ в поле': 'Clipboard unavailable — paste the key into the field',
  'На картинке не найден QR-код': 'No QR code found in the image',
  'Наведите камеру на QR-код привязки или переноса': 'Point the camera at a pairing or transfer QR code',
  'Вставьте ключ привязки vauth1:…': 'Paste a pairing key vauth1:…',
  'Продолжить': 'Continue',
  'Из буфера': 'Paste',
  'Картинка': 'Image',
  'Камера': 'Camera',
  'Каждый ответ этому проекту — только по {how}.': 'Every answer to this project requires {how}.',
  'отпечатку': 'a fingerprint',
  'PIN-код': 'PIN code',
  'Проект показал его рядом с QR-кодом': 'The project shows it next to the QR code',
  'Если на старом устройстве было несколько кодов — отсканируйте и остальные.': 'If the old device showed several codes, scan the rest too.',
  'Привязано: {name}': 'Paired: {name}',
  'Вопросы от проекта будут открываться здесь.': "The project's questions will open here.",
  'Вопросы от проекта будут приходить сюда и в уведомлениях.': "The project's questions will arrive here and as notifications.",

  // проекты
  'Онлайн': 'Online',
  'Подключение…': 'Connecting…',
  'Офлайн': 'Offline',
  '«{name}» отвязан': '“{name}” unpaired',
  'Сменить иконку': 'Change icon',
  'Переименовать': 'Rename',
  'Привязки': 'Links',
  'Отвязать': 'Unpair',
  'Проектов нет': 'No projects',
  'Привяжите сайт или сервис, который поддерживает vAuth.': 'Pair a site or service that supports vAuth.',
  'Удалить «{name}»?': 'Delete “{name}”?',
  'Только отсюда': 'This device only',
  'Способ удаления': 'How to delete',
  'Проект узнает об этом и перестанет присылать вопросы на это устройство. Вернуть можно только новой привязкой.':
    'The project is told and stops sending questions to this device. Only a new pairing can bring it back.',
  'Проект об этом не узнает и будет считать устройство привязанным, но его вопросы сюда больше не придут. Подходит, если проект недоступен или устройство уже отвязали на его стороне.':
    'The project is not told and still considers this device paired, but its questions will no longer arrive here. Use this if the project is unreachable or the device was already unpaired on its side.',
  'Отвязать проект': 'Unpair project',
  'Убрать с устройства': 'Remove from device',
  '«{name}» убран с устройства': '“{name}” removed from this device',

  // папки
  'Создать': 'Create',
  'Что создать?': 'What to create?',
  'Папки помогают держать вместе привязки одного проекта и расставлять их как удобно.': 'Folders keep pairings of one project together and let you arrange them the way you like.',
  'Создать папку': 'Create a folder',
  'Новая папка': 'New folder',
  'Название папки': 'Folder name',
  'Например, «Серверы» или «Работа»': 'E.g. “Servers” or “Work”',
  'Перетаскивайте в папку проекты из общего списка. Папки есть только на этом устройстве — проекты о них не знают.': 'Drag projects into the folder from the main list. Folders exist only on this device — projects don’t know about them.',
  'Папка «{name}» создана': 'Folder “{name}” created',
  'Открыть': 'Open',
  'пусто': 'empty',
  'Удалить': 'Delete',
  'Удалить папку': 'Delete folder',
  'Удалить папку «{name}»?': 'Delete folder “{name}”?',
  'Проекты из неё вернутся в общий список — отвязывать их не нужно.': 'Its projects go back to the main list — they stay paired.',
  'Папка «{name}» удалена': 'Folder “{name}” deleted',
  'Папка пуста': 'The folder is empty',
  'Перетащите сюда проекты из общего списка или привяжите новый — он появится в этой папке.': 'Drag projects here from the main list, or pair a new one — it will land in this folder.',
  'Отпустите здесь — проект вернётся в общий список': 'Drop here to move the project back to the main list',
  '«{name}» — в папке «{folder}»': '“{name}” moved to “{folder}”',
  '«{name}» — в общем списке': '“{name}” moved to the main list',

  // список привязок
  'Отменить': 'Revoke',
  '«{title}» — до {time}': '“{title}” — until {time}',
  '«{title}» — готово': '“{title}” — done',
  '{label} «{title}»?': '{label} “{title}”?',
  'Осталось {left}': '{left} left',
  'Список пуст': 'The list is empty',

  // перенос
  'Перенести нечего': 'Nothing to transfer',
  'Отменено': 'Canceled',
  'Все проекты с ключами окажутся в QR-коде. Отсканируйте его на другом устройстве:':
    'All projects with their keys will be put into a QR code. Scan it on the other device:',
  'Проекты → +': 'Projects → +',
  'Оба устройства будут работать.': 'Both devices will keep working.',
  'Кто увидит код — получит доступ к вашим подтверждениям. Не показывайте его никому и не делайте снимков.':
    'Anyone who sees the code gets access to your confirmations. Do not show it to anyone or take pictures of it.',
  'Показать QR-код': 'Show QR code',
  'Код {n} из {total}': 'Code {n} of {total}',
  'Отсканируйте все коды по очереди.': 'Scan all the codes one by one.',
  'Не переносятся:': 'Not transferred:',

  // иконка
  'Иконка': 'Icon',
  'Поиск: shield, server, cloud…': 'Search: shield, server, cloud…',
  'Ничего не нашлось': 'Nothing found',
}
