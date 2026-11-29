<script setup>
// Where processing time goes: a donut of the time spent in each step, next
// to a table of the same numbers (time, share, average per file). Pointing
// at a slice or a row highlights both and shows that step in the middle.
import { computed, ref } from 'vue'
import { formatDuration, inStepOrder, longestFirst, stepColor, stepHint, stepLabel } from '../processingSteps.js'

const props = defineProps({
  steps: { type: Array, required: true }, // [{ name, ms }]
  files: { type: Number, default: 0 },
  label: { type: String, default: '' }, // what the chart shows, for screen readers
})

const size = 180
const radius = 72
const thickness = 26
const gap = 2 // surface between slices
const circumference = 2 * Math.PI * radius

const active = ref('')

const total = computed(() => props.steps.reduce((sum, s) => sum + s.ms, 0))

const slices = computed(() => {
  const list = inStepOrder(props.steps.filter((s) => s.ms > 0))
  const single = list.length === 1
  let offset = 0
  return list.map((s) => {
    const len = (s.ms / total.value) * circumference
    const slice = {
      name: s.name,
      dash: `${single ? circumference : Math.max(len - gap, 0.01)} ${circumference}`,
      offset: -offset,
    }
    offset += len
    return slice
  })
})

const rows = computed(() => longestFirst(props.steps))

function share(ms) {
  if (!total.value) return '0 %'
  const p = (ms / total.value) * 100
  return p > 0 && p < 1 ? '<1 %' : `${Math.round(p)} %`
}

const center = computed(() => {
  const s = active.value && props.steps.find((x) => x.name === active.value)
  if (s) return { title: stepLabel(s.name), value: formatDuration(s.ms), note: share(s.ms) }
  return { title: 'In all', value: formatDuration(total.value), note: props.files === 1 ? '1 file' : `${props.files.toLocaleString()} files` }
})

function toggle(name) {
  active.value = active.value === name ? '' : name
}
</script>

<template>
  <div class="step-donut" :class="{ dimmed: !!active }">
    <div class="chart" role="img" :aria-label="label">
      <svg :width="size" :height="size" :viewBox="`0 0 ${size} ${size}`" aria-hidden="true">
        <g :transform="`rotate(-90 ${size / 2} ${size / 2})`">
          <circle
            v-for="s in slices"
            :key="s.name"
            class="slice"
            :class="{ on: active === s.name }"
            :cx="size / 2"
            :cy="size / 2"
            :r="radius"
            fill="none"
            :stroke="stepColor(s.name)"
            :stroke-width="thickness"
            :stroke-dasharray="s.dash"
            :stroke-dashoffset="s.offset"
            @mouseenter="active = s.name"
            @mouseleave="active = ''"
            @click="toggle(s.name)"
          />
        </g>
      </svg>
      <div class="center" aria-hidden="true">
        <span class="c-title">{{ center.title }}</span>
        <strong class="c-value">{{ center.value }}</strong>
        <span class="c-note">{{ center.note }}</span>
      </div>
    </div>

    <table class="steps">
      <thead>
        <tr>
          <th scope="col">Step</th>
          <th scope="col" class="num">Time</th>
          <th scope="col" class="num">Share</th>
          <th scope="col" class="num">Per file</th>
        </tr>
      </thead>
      <tbody>
        <tr
          v-for="s in rows"
          :key="s.name"
          :class="{ on: active === s.name }"
          tabindex="0"
          :title="stepHint(s.name)"
          @mouseenter="active = s.name"
          @mouseleave="active = ''"
          @focus="active = s.name"
          @blur="active = ''"
        >
          <th scope="row">
            <span class="swatch" :style="{ background: stepColor(s.name) }" />{{ stepLabel(s.name) }}
          </th>
          <td class="num">{{ formatDuration(s.ms) }}</td>
          <td class="num">{{ share(s.ms) }}</td>
          <td class="num">{{ files ? formatDuration(s.ms / files) : '' }}</td>
        </tr>
      </tbody>
    </table>
  </div>
</template>

<style scoped>
.step-donut {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 1.2rem 2rem;
}

.chart {
  position: relative;
  flex: none;
  width: 180px;
  height: 180px;
}

.slice {
  cursor: pointer;
  pointer-events: stroke;
  transition: opacity 0.15s;
}

.dimmed .slice:not(.on) {
  opacity: 0.3;
}

.center {
  position: absolute;
  inset: 0;
  display: flex;
  flex-direction: column;
  align-items: center;
  justify-content: center;
  text-align: center;
  padding: 0 44px;
  pointer-events: none;
  line-height: 1.25;
}

.c-title {
  font-size: 0.72rem;
  color: var(--text-muted);
}

.c-value {
  font-size: 1.05rem;
  color: var(--text);
}

.c-note {
  font-size: 0.72rem;
  color: var(--text-muted);
}

.steps {
  flex: 1 1 280px;
  border-collapse: collapse;
  font-size: 0.85rem;
}

.steps th,
.steps td {
  padding: 0.35rem 0.5rem;
  text-align: left;
  font-weight: normal;
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}

.steps tbody th {
  white-space: normal;
}

.steps thead th {
  color: var(--text-muted);
  font-size: 0.75rem;
}

.steps tbody tr {
  cursor: default;
  outline: none;
}

.steps tbody tr:hover,
.steps tbody tr:focus-visible,
.steps tbody tr.on {
  background: var(--surface-muted);
}

.steps .num {
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.swatch {
  display: inline-block;
  width: 10px;
  height: 10px;
  border-radius: 3px;
  margin-right: 0.5rem;
  vertical-align: -0.05em;
}
</style>
