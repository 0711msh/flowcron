<script setup lang="ts">
import { Bot } from 'lucide-vue-next'
defineProps<{ type?: string }>()
</script>

<template>
  <span class="task-type-icon" :class="(type || 'BUILTIN').toLowerCase()" :title="type || 'BUILTIN'">
    <Bot v-if="type === 'AGENT'" :size="17" />
    <template v-else>{{ type === 'HTTP' ? '↗' : 'ƒ' }}</template>
  </span>
</template>
