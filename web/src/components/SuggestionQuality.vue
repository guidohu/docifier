<script setup>
// Settings → Statistics → Suggestion quality: how often the user filed a
// document exactly where and as Docifier suggested — folder, filename, or
// both — overall and month by month, so it shows whether suggestions get
// better as corrections pile up. Counted from the decisions recorded on
// Accept; Undo takes a decision out again.
import { computed } from 'vue'
import { formatDateTime } from '../time.js'

const props = defineProps({
  // { decisions, folderKept, filenameKept, bothKept, since, months: [{ month, ...counts }] }
  quality: { type: Object, required: true },
})

function pct(n, of) {
  return of ? Math.round((n / of) * 100) : 0
}

const tiles = computed(() => {
  const q = props.quality
  return [
    { key: 'both', label: 'Filed as suggested', hint: 'Folder and filename both unchanged', n: q.bothKept },
    { key: 'folder', label: 'Folder kept', hint: 'Filed in the suggested folder', n: q.folderKept },
    { key: 'filename', label: 'Filename kept', hint: 'Filed under the suggested filename (including its date)', n: q.filenameKept },
  ].map((t) => ({ ...t, pct: pct(t.n, q.decisions) }))
})

const monthFormat = new Intl.DateTimeFormat(undefined, { month: 'short', year: 'numeric', timeZone: 'UTC' })
function monthLabel(m) {
  const [y, mo] = m.split('-').map(Number)
  return monthFormat.format(new Date(Date.UTC(y, mo - 1, 1)))
}

const months = computed(() =>
  (props.quality.months ?? []).map((m) => ({
    key: m.month,
    label: monthLabel(m.month),
    decisions: m.decisions,
    cells: [
      { key: 'both', n: m.bothKept },
      { key: 'folder', n: m.folderKept },
      { key: 'filename', n: m.filenameKept },
    ].map((c) => ({ ...c, pct: pct(c.n, m.decisions) })),
  })),
)
</script>

<template>
  <section class="card panel">
    <div>
      <h2>Suggestion quality</h2>
      <p class="intro">
        How often you filed a document exactly where and as Docifier suggested. Every change you make is remembered
        and used for the next similar document, so these numbers should rise over time.
      </p>
    </div>

    <template v-if="quality.decisions">
      <div class="tiles">
        <div v-for="t in tiles" :key="t.key" class="tile" :title="t.hint">
          <span class="tile-label">{{ t.label }}</span>
          <strong class="tile-value">{{ t.pct }}%</strong>
          <span class="tile-note">{{ t.n.toLocaleString() }} of {{ quality.decisions.toLocaleString() }}</span>
        </div>
      </div>

      <table class="months">
        <caption class="sr-only">Suggestion quality by month</caption>
        <thead>
          <tr>
            <th scope="col">Month</th>
            <th scope="col" class="num">Filed</th>
            <th scope="col">As suggested</th>
            <th scope="col">Folder kept</th>
            <th scope="col">Filename kept</th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="m in months" :key="m.key">
            <th scope="row">{{ m.label }}</th>
            <td class="num">{{ m.decisions.toLocaleString() }}</td>
            <td v-for="c in m.cells" :key="c.key" :title="`${c.n} of ${m.decisions}`">
              <span class="meter" aria-hidden="true"><span :style="{ width: c.pct + '%' }" /></span>
              <span class="num-inline">{{ c.pct }}%</span>
            </td>
          </tr>
        </tbody>
      </table>

      <p class="foot">
        Since {{ formatDateTime(quality.since) }}. Months with only a few documents swing a lot.
        Undoing a filing takes it out of these numbers.
      </p>
    </template>
    <p v-else class="empty">Nothing yet. Every document you accept in the Inbox counts here.</p>
  </section>
</template>

<style scoped>
.panel {
  padding: 1.3rem 1.6rem 1.5rem;
  display: flex;
  flex-direction: column;
  gap: 1rem;
}

h2 {
  margin: 0 0 0.3rem;
  font-size: 1rem;
}

.intro {
  margin: 0;
  color: var(--text-muted);
  font-size: 0.88rem;
  max-width: 65ch;
}

.tiles {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(150px, 1fr));
  gap: 0.75rem;
}

.tile {
  display: flex;
  flex-direction: column;
  gap: 0.15rem;
  padding: 0.8rem 1rem;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  background: var(--surface-muted);
}

.tile-label {
  color: var(--text-muted);
  font-size: 0.8rem;
}

.tile-value {
  font-size: 1.6rem;
  line-height: 1.2;
  font-variant-numeric: tabular-nums;
}

.tile-note {
  color: var(--text-faint);
  font-size: 0.78rem;
}

.months {
  border-collapse: collapse;
  font-size: 0.85rem;
  width: 100%;
}

.months th,
.months td {
  padding: 0.35rem 0.5rem;
  text-align: left;
  font-weight: normal;
  border-bottom: 1px solid var(--border);
  white-space: nowrap;
}

.months thead th {
  color: var(--text-muted);
  font-size: 0.75rem;
}

.months tbody tr:hover {
  background: var(--surface-muted);
}

.num {
  text-align: right !important;
  font-variant-numeric: tabular-nums;
}

.num-inline {
  display: inline-block;
  min-width: 2.6rem;
  text-align: right;
  font-variant-numeric: tabular-nums;
}

.meter {
  display: inline-block;
  vertical-align: middle;
  width: 56px;
  height: 6px;
  border-radius: 3px;
  background: var(--surface-sunken);
  overflow: hidden;
}

.meter > span {
  display: block;
  height: 100%;
  border-radius: 3px;
  background: var(--accent);
}

.foot {
  margin: 0;
  color: var(--text-muted);
  font-size: 0.8rem;
}

.empty {
  margin: 0;
  color: var(--text-faint);
  font-size: 0.88rem;
}

.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  overflow: hidden;
  clip: rect(0 0 0 0);
  white-space: nowrap;
}

@media (max-width: 560px) {
  .panel {
    padding: 1.1rem 1rem 1.2rem;
  }

  .meter {
    display: none;
  }
}
</style>
