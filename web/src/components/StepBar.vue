<script setup>
// One file's processing time as a thin bar split by step, each step in its
// colour; the step names and times are listed next to it by the caller.
import { computed } from 'vue'
import { formatDuration, inStepOrder, stepColor, stepLabel } from '../processingSteps.js'

const props = defineProps({
  steps: { type: Array, required: true }, // [{ name, ms }]
})

const total = computed(() => props.steps.reduce((sum, s) => sum + s.ms, 0))
const parts = computed(() => inStepOrder(props.steps.filter((s) => s.ms > 0)))
</script>

<template>
  <span class="step-bar" aria-hidden="true">
    <span
      v-for="s in parts"
      :key="s.name"
      class="seg"
      :style="{ flexGrow: s.ms, background: stepColor(s.name) }"
      :title="`${stepLabel(s.name)}: ${formatDuration(s.ms)} (${Math.round((s.ms / total) * 100)} %)`"
    />
  </span>
</template>

<style scoped>
.step-bar {
  display: inline-flex;
  gap: 2px;
  width: 120px;
  height: 8px;
  flex: none;
}

.seg {
  flex-basis: 0;
  min-width: 2px;
}

.seg:first-child {
  border-radius: 4px 0 0 4px;
}

.seg:last-child {
  border-radius: 0 4px 4px 0;
}

.seg:only-child {
  border-radius: 4px;
}
</style>
