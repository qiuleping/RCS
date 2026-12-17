<script setup>
import Glyph from './Glyph.vue'

defineProps({
  open: { type: Boolean, default: false },
  title: { type: String, default: '确认操作' },
  kind: { type: String, default: 'warn' }, // warn | danger | normal
  confirmText: { type: String, default: '确认' },
  cancelText: { type: String, default: '取消' },
  busy: { type: Boolean, default: false },
  width: { type: String, default: '' }
})
const emit = defineEmits(['confirm', 'close'])
</script>

<template>
  <teleport to="body">
    <div v-if="open" class="modal-scrim" @click.self="!busy && emit('close')">
      <div class="modal" :class="width" role="alertdialog" aria-modal="true">
        <header class="modal-hd">
          <span class="kind" :style="kind === 'danger' ? 'color:#f0a49a;border-color:rgba(224,90,78,.5);background:rgba(224,90,78,.1)' : ''">
            {{ kind === 'danger' ? 'DANGER' : kind === 'warn' ? 'CONFIRM' : 'INFO' }}
          </span>
          <h3>{{ title }}</h3>
          <button class="btn ghost icon right" :disabled="busy" @click="emit('close')"><Glyph name="close" :size="14" /></button>
        </header>
        <div class="modal-bd">
          <slot />
        </div>
        <footer class="modal-ft">
          <button class="btn" :disabled="busy" @click="emit('close')">{{ cancelText }}</button>
          <button class="btn" :class="kind === 'danger' ? 'danger' : 'primary'" :disabled="busy" @click="emit('confirm')">
            <span v-if="busy" class="spin" />
            {{ confirmText }}
          </button>
        </footer>
      </div>
    </div>
  </teleport>
</template>
