<script setup>
// Ответ ушёл: круг с рисующейся галочкой (или крестиком у «запретить») и расходящейся волной,
// под ним — нажатая кнопка. Длится 1,5 с, следующий вопрос — после.
defineProps({ button: Object })
</script>

<template>
  <div class="answered" :class="button.style === 'danger' ? 'deny' : 'ok'">
    <div class="ring" />
    <div class="ring late" />
    <div class="disc">
      <svg viewBox="0 0 52 52" width="64" height="64" aria-hidden="true">
        <path v-if="button.style === 'danger'" class="mark" d="M17 17l18 18M35 17L17 35" />
        <path v-else class="mark" d="M14 27.5l8 8 16-17" />
      </svg>
    </div>
    <div class="label">{{ button.label }}</div>
  </div>
</template>

<style scoped>
.answered {
  --c: var(--accent);
  --c-glow: rgba(52, 232, 158, .45);
  position: absolute;
  inset: 0;
  z-index: 20;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  gap: 26px;
  animation: fade 1.5s ease forwards;
  pointer-events: none;
}
.answered.deny { --c: var(--danger); --c-glow: rgba(248, 113, 113, .45); }
.disc {
  position: relative;
  width: 124px;
  height: 124px;
  border-radius: 50%;
  display: grid;
  place-items: center;
  background: radial-gradient(circle at 50% 35%, color-mix(in srgb, var(--c) 30%, transparent), color-mix(in srgb, var(--c) 8%, transparent));
  border: 2px solid var(--c);
  box-shadow: 0 0 40px var(--c-glow), inset 0 0 24px color-mix(in srgb, var(--c) 25%, transparent);
  color: var(--c);
  animation: pop .55s cubic-bezier(.2, 1.4, .4, 1) both;
}
.mark {
  fill: none;
  stroke: currentColor;
  stroke-width: 4.5;
  stroke-linecap: round;
  stroke-linejoin: round;
  stroke-dasharray: 60;
  stroke-dashoffset: 60;
  filter: drop-shadow(0 0 6px var(--c-glow));
  animation: draw .45s .3s ease-out forwards;
}
.ring {
  position: absolute;
  top: 50%;
  left: 50%;
  width: 124px;
  height: 124px;
  margin: -62px 0 0 -62px;
  translate: 0 -27px;
  border-radius: 50%;
  border: 2px solid var(--c);
  opacity: 0;
  animation: wave 1.1s .25s ease-out;
}
.ring.late { animation-delay: .5s; }
.label {
  font-size: 22px;
  font-weight: 700;
  color: var(--text);
  animation: rise .5s .45s ease-out both;
}
@keyframes pop { from { transform: scale(.3); opacity: 0; } to { transform: scale(1); opacity: 1; } }
@keyframes draw { to { stroke-dashoffset: 0; } }
@keyframes wave { from { transform: scale(1); opacity: .7; } to { transform: scale(2.4); opacity: 0; } }
@keyframes rise { from { transform: translateY(10px); opacity: 0; } to { transform: none; opacity: 1; } }
@keyframes fade { 0%, 82% { opacity: 1; } 100% { opacity: 0; } }
</style>
