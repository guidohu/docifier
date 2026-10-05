<script setup>
import { computed } from 'vue'

const props = defineProps({
  confidence: { type: Number, required: true },
})

const pct = computed(() => Math.round((props.confidence ?? 0) * 100))

const tier = computed(() => {
  if (pct.value >= 80) return 'badge-high'
  if (pct.value >= 50) return 'badge-mid'
  return 'badge-low'
})
</script>

<template>
  <span class="badge" :class="tier">{{ pct }}% confidence</span>
</template>
