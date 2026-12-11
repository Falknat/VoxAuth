<script setup>
// Иконка проекта: своя из набора Lucide (имя в привязке), иначе обычная.
import { computed } from 'vue'
import { icons } from 'lucide-vue-next'

const props = defineProps({
  name: { type: String, default: '' },
  size: { type: [Number, String], default: 24 },
  stroke: { type: [Number, String], default: 1.8 },
})
const comp = computed(() => icons[props.name] || icons.Layers)
</script>

<template>
  <component :is="comp" :size="size" :stroke-width="stroke" aria-hidden="true" />
</template>
