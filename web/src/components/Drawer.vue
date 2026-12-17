<script setup>
import { onMounted, onBeforeUnmount } from 'vue'
import Glyph from './Glyph.vue'

const props = defineProps({
  title: { type: String, default: '' },
  subtitle: { type: String, default: '' },
  width: { type: String, default: '520px' }
})
const emit = defineEmits(['close'])
function onKey (e) { if (e.key === 'Escape') emit('close') }
onMounted(() => window.addEventListener('keydown', onKey))
onBeforeUnmount(() => window.removeEventListener('keydown', onKey))
</script>

<template>
  <teleport to="body">
    <div class="scrim" @click="emit('close')" />
    <aside class="drawer" :style="{ width }" role="dialog" aria-modal="true">
      <header class="drawer-hd">
        <div class="h-main">
          <h2>
            <slot name="title">{{ title }}</slot>
          </h2>
          <div class="sub">
            <slot name="subtitle">{{ subtitle }}</slot>
          </div>
        </div>
        <button class="btn ghost icon close" title="关闭 (Esc)" @click="emit('close')">
          <Glyph name="close" :size="15" />
        </button>
      </header>
      <div class="drawer-bd scroll">
        <slot />
      </div>
      <footer v-if="$slots.footer" class="drawer-ft">
        <slot name="footer" />
      </footer>
    </aside>
  </teleport>
</template>
