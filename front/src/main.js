import { createApp } from 'vue'
import App from './App.vue'
import Toast from './Toast.vue'
import { nativeWindow } from './lib/bridge.js'
import './styles.css'

// карточка уведомления (notify_toast.go): то же содержимое сайта, своё окно
if (window.__TOAST__) {
  document.documentElement.classList.add('toast')
  createApp(Toast).mount('#app')
} else {
  // окно на компьютере — без рамки: форма и шапка свои (styles.css, html.desk)
  if (nativeWindow) document.documentElement.classList.add('desk')
  if (nativeWindow && /Macintosh/.test(navigator.userAgent)) document.documentElement.classList.add('mac')
  createApp(App).mount('#app')
}
