<script setup>
import { computed } from 'vue'
import { cn } from '../store'

const props = defineProps({
  value: { type: String, default: '' },
  group: { type: String, default: 'taskStatus' },
  dot: { type: Boolean, default: true },
  label: { type: String, default: '' }
})
const text = computed(() => props.label || cn(props.group, props.value))
</script>

<template>
  <span class="pill" :class="value">
    <i v-if="dot" class="dot" />
    {{ text }}
  </span>
</template>
