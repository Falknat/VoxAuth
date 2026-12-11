<script setup>
// Щит экрана ожидания: светящаяся волна идёт из-под него слева и уходит вверх к правому краю.
// Ширина — во всю страницу (выходит за её отступы).
import Icon from './Icon.vue'
</script>

<template>
  <div class="hero-wave">
    <svg class="wave" viewBox="0 0 400 260" preserveAspectRatio="none" aria-hidden="true">
      <defs>
        <radialGradient id="hw-fill" cx="400" cy="60" r="330" gradientUnits="userSpaceOnUse">
          <stop offset="0" stop-color="#34e89e" stop-opacity=".42" />
          <stop offset=".45" stop-color="#1fc983" stop-opacity=".14" />
          <stop offset="1" stop-color="#1fc983" stop-opacity="0" />
        </radialGradient>
        <linearGradient id="hw-line" x1="0" y1="0" x2="1" y2="0">
          <stop offset="0" stop-color="#34e89e" stop-opacity="0" />
          <stop offset=".35" stop-color="#34e89e" stop-opacity=".45" />
          <stop offset="1" stop-color="#7dffc9" stop-opacity="1" />
        </linearGradient>
        <filter id="hw-blur" x="-10%" y="-60%" width="120%" height="220%"><feGaussianBlur stdDeviation="5" /></filter>
        <linearGradient id="hw-fade" x1="0" y1="0" x2="0" y2="1">
          <stop offset=".75" stop-color="#fff" />
          <stop offset="1" stop-color="#000" />
        </linearGradient>
        <mask id="hw-mask" maskUnits="userSpaceOnUse" x="0" y="0" width="400" height="260">
          <rect width="400" height="260" fill="url(#hw-fade)" />
        </mask>
      </defs>
      <g mask="url(#hw-mask)">
        <path d="M0 238C90 236 160 222 215 192C270 160 330 95 400 55V260H0Z" fill="url(#hw-fill)" />
        <path d="M0 238C90 236 160 222 215 192C270 160 330 95 400 55" fill="none" stroke="url(#hw-line)" stroke-width="9" opacity=".6" filter="url(#hw-blur)" />
        <path d="M0 238C90 236 160 222 215 192C270 160 330 95 400 55" fill="none" stroke="url(#hw-line)" stroke-width="1.6" />
        <path d="M0 252C110 250 180 238 235 212C290 184 345 128 400 94" fill="none" stroke="url(#hw-line)" stroke-width="1" opacity=".35" />
      </g>
    </svg>
    <Icon name="logo" :size="120" :stroke="1" class="shield" />
  </div>
</template>

<style scoped>
.hero-wave {
  position: relative;
  height: 260px;
  margin: 0 -42px 8px;
  display: grid;
  place-items: center;
}
/* невысокое окно (компьютер, маленький телефон): под волной должны поместиться текст и кнопки */
@media (max-height: 800px) {
  .hero-wave { height: min(260px, 28vh); }
}
.wave {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
}
.shield {
  position: relative;
  color: #8ff7cb;
  filter: drop-shadow(0 0 3px rgba(52, 232, 158, .9)) drop-shadow(0 0 10px rgba(52, 232, 158, .35));
}
</style>
