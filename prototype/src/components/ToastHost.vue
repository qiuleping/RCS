<script setup>
import { app, dismissToast } from '../store'
import Glyph from './Glyph.vue'
</script>

<template>
  <div class="toasts">
    <transition-group name="toast">
      <div v-for="t in app.toasts" :key="t.id" class="toast" :class="t.kind">
        <div class="t">
          <Glyph :name="t.kind === 'err' ? 'alarm' : t.kind === 'ok' ? 'check' : 'info'" :size="13" />
          <span>{{ t.title }}</span>
          <button class="btn ghost icon right" style="width:18px;height:18px" @click="dismissToast(t.id)">
            <Glyph name="close" :size="11" />
          </button>
        </div>
        <div v-if="t.message" class="m">{{ t.message }}</div>
        <div v-if="t.meta" class="mono">{{ t.meta }}</div>
      </div>
    </transition-group>
  </div>
</template>

<style scoped>
.toast-enter-active, .toast-leave-active { transition: all .2s ease; }
.toast-enter-from, .toast-leave-to { opacity: 0; transform: translateY(6px); }
</style>
