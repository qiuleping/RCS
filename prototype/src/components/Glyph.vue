<script setup>
import { computed } from 'vue'

const props = defineProps({
  name: { type: String, required: true },
  size: { type: [Number, String], default: 16 },
  weight: { type: [Number, String], default: 1.5 }
})

const icons = {
  monitor: [
    { t: 'rect', x: 2.5, y: 4, w: 19, h: 12, rx: 1 },
    { t: 'path', d: 'M2.5 12h4.5l2-3.2 3 6.4 2-3.2h7.5' }
  ],
  tasks: [
    { t: 'rect', x: 3, y: 4, w: 4, h: 4 },
    { t: 'rect', x: 3, y: 10, w: 4, h: 4 },
    { t: 'rect', x: 3, y: 16, w: 4, h: 4 },
    { t: 'path', d: 'M10 6h10M10 12h10M10 18h7' }
  ],
  map: [
    { t: 'path', d: 'M3 6.5l6-3 6 3 6-3v14l-6 3-6-3-6 3z' },
    { t: 'path', d: 'M9 3.5v14M15 6.5v14' }
  ],
  alarm: [
    { t: 'path', d: 'M12 3.5L22 20H2z' },
    { t: 'path', d: 'M12 9v5M12 17v.5' }
  ],
  bell: [
    { t: 'path', d: 'M6 9a6 6 0 0112 0c0 4.5 2 5.5 2 5.5H4S6 13.5 6 9z' },
    { t: 'path', d: 'M9.8 18.5a2.3 2.3 0 004.4 0' }
  ],
  vehicle: [
    { t: 'rect', x: 2.5, y: 8, w: 12, h: 7.5, rx: 1 },
    { t: 'path', d: 'M14.5 10.5H18l3 3.2V15h-6.5z' },
    { t: 'circle', cx: 6.8, cy: 18, r: 2 },
    { t: 'circle', cx: 17, cy: 18, r: 2 }
  ],
  resource: [
    { t: 'path', d: 'M12 2.8l8.2 4.6v9.2L12 21.2 3.8 16.6V7.4z' },
    { t: 'path', d: 'M3.8 7.4L12 12l8.2-4.6M12 12v9.2' }
  ],
  settings: [
    { t: 'circle', cx: 12, cy: 12, r: 3 },
    { t: 'path', d: 'M12 2.8v2.4M12 18.8v2.4M2.8 12h2.4M18.8 12h2.4M5.5 5.5l1.7 1.7M16.8 16.8l1.7 1.7M18.5 5.5l-1.7 1.7M7.2 16.8l-1.7 1.7' }
  ],
  search: [
    { t: 'circle', cx: 10.5, cy: 10.5, r: 6.5 },
    { t: 'path', d: 'M15.5 15.5L21 21' }
  ],
  close: [{ t: 'path', d: 'M5 5l14 14M19 5L5 19' }],
  plus: [{ t: 'path', d: 'M12 4v16M4 12h16' }],
  minus: [{ t: 'path', d: 'M4 12h16' }],
  undo: [
    { t: 'path', d: 'M8 5L3.5 9.5 8 14' },
    { t: 'path', d: 'M3.5 9.5H14a6.5 6.5 0 010 13h-4' }
  ],
  redo: [
    { t: 'path', d: 'M16 5l4.5 4.5L16 14' },
    { t: 'path', d: 'M20.5 9.5H10a6.5 6.5 0 000 13h4' }
  ],
  trash: [
    { t: 'path', d: 'M4 6.5h16M9 6.5V4h6v2.5M6 6.5l1 14h10l1-14' },
    { t: 'path', d: 'M10 10.5v6M14 10.5v6' }
  ],
  layers: [
    { t: 'path', d: 'M12 3l9 4.6-9 4.6-9-4.6z' },
    { t: 'path', d: 'M3 12.2l9 4.6 9-4.6M3 16.8l9 4.6 9-4.6' }
  ],
  target: [
    { t: 'circle', cx: 12, cy: 12, r: 7.5 },
    { t: 'path', d: 'M12 1.5v5M12 17.5v5M1.5 12h5M17.5 12h5' },
    { t: 'circle', cx: 12, cy: 12, r: 1.4 }
  ],
  refresh: [
    { t: 'path', d: 'M20.5 12a8.5 8.5 0 10-2.8 6.3' },
    { t: 'path', d: 'M20.8 4.5v5h-5' }
  ],
  download: [
    { t: 'path', d: 'M12 3v12M7.5 10.5L12 15l4.5-4.5' },
    { t: 'path', d: 'M4 19.5h16' }
  ],
  upload: [
    { t: 'path', d: 'M12 15V3M7.5 7.5L12 3l4.5 4.5' },
    { t: 'path', d: 'M4 19.5h16' }
  ],
  play: [{ t: 'path', d: 'M7 4.5l12 7.5-12 7.5z' }],
  pause: [{ t: 'path', d: 'M8 4.5v15M16 4.5v15' }],
  info: [
    { t: 'circle', cx: 12, cy: 12, r: 9 },
    { t: 'path', d: 'M12 10.8v6M12 7.4v.6' }
  ],
  check: [{ t: 'path', d: 'M4.5 12.5l5 5 10-11' }],
  chevron: [{ t: 'path', d: 'M9 5l7 7-7 7' }],
  eyedown: [
    { t: 'path', d: 'M2.5 12S6 5.5 12 5.5 21.5 12 21.5 12 18 18.5 12 18.5 2.5 12 2.5 12z' },
    { t: 'circle', cx: 12, cy: 12, r: 3 }
  ],
  lock: [
    { t: 'rect', x: 4.5, y: 10, w: 15, h: 10, rx: 1 },
    { t: 'path', d: 'M8 10V7.5a4 4 0 018 0V10' }
  ],
  maximize: [{ t: 'path', d: 'M3.5 9V3.5H9M15 3.5h5.5V9M20.5 15v5.5H15M9 20.5H3.5V15' }],
  ruler: [
    { t: 'path', d: 'M3 16.5L16.5 3 21 7.5 7.5 21z' },
    { t: 'path', d: 'M7.5 12.5l2 2M10.5 9.5l2 2M13.5 6.5l2 2' }
  ],
  wifi: [
    { t: 'path', d: 'M2.5 8.5a14 14 0 0119 0M6 12.5a9 9 0 0112 0M9.5 16.3a4.2 4.2 0 015 0' },
    { t: 'path', d: 'M12 20v.2' }
  ],
  bolt: [{ t: 'path', d: 'M13 2.5L5 14h6l-1 7.5L18 10h-6z' }],
  filter: [{ t: 'path', d: 'M3 5h18l-7 8.5V20l-4-2v-4.5z' }],
  arrowleft: [{ t: 'path', d: 'M20 12H4M10 6l-6 6 6 6' }],
  route: [
    { t: 'circle', cx: 5.5, cy: 6, r: 2.5 },
    { t: 'circle', cx: 18.5, cy: 18, r: 2.5 },
    { t: 'path', d: 'M5.5 8.5v5a4 4 0 004 4h6' }
  ],
  door: [
    { t: 'path', d: 'M4 21V4.5h16V21M9.5 21V7.5h5V21' },
    { t: 'path', d: 'M15 14h.01' }
  ],
  charge: [
    { t: 'rect', x: 5, y: 3.5, w: 12, h: 17, rx: 1.5 },
    { t: 'path', d: 'M9 9h4l-1 4h3l-3 5' }
  ],
  gear: [
    { t: 'circle', cx: 12, cy: 12, r: 3.2 },
    { t: 'path', d: 'M12 2.5v2.2M12 19.3v2.2M2.5 12h2.2M19.3 12h2.2M5.2 5.2l1.6 1.6M17.2 17.2l1.6 1.6M18.8 5.2l-1.6 1.6M6.8 17.2l-1.6 1.6' }
  ]
}

const shapes = computed(() => icons[props.name] || icons.info)
</script>

<template>
  <svg
    :width="size" :height="size" viewBox="0 0 24 24" fill="none"
    stroke="currentColor" :stroke-width="weight" stroke-linecap="round" stroke-linejoin="round"
    aria-hidden="true" style="flex: 0 0 auto"
  >
    <template v-for="(s, i) in shapes" :key="i">
      <path v-if="s.t === 'path'" :d="s.d" />
      <circle v-else-if="s.t === 'circle'" :cx="s.cx" :cy="s.cy" :r="s.r" />
      <rect v-else-if="s.t === 'rect'" :x="s.x" :y="s.y" :width="s.w" :height="s.h" :rx="s.rx || 0" />
    </template>
  </svg>
</template>
