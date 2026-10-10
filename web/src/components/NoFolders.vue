<script setup>
import { RouterLink } from 'vue-router'

defineProps({
  // What is still missing, in a sentence; shown under the headline.
  detail: { type: String, default: '' },
})
</script>

<template>
  <div class="card no-folders" role="status">
    <h2>No folders have been configured</h2>
    <p v-if="detail">{{ detail }}</p>
    <RouterLink to="/settings" class="btn btn-primary">Open Settings</RouterLink>
  </div>
</template>

<style scoped>
.no-folders {
  padding: 2rem 2.2rem;
  text-align: center;
}

.no-folders h2 {
  margin: 0 0 0.5rem;
  font-size: 1.1rem;
}

.no-folders p {
  margin: 0 auto 1.2rem;
  max-width: 55ch;
  color: var(--text-muted);
  font-size: 0.92rem;
}

.no-folders .btn {
  text-decoration: none;
}
</style>
