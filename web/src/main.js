import { createApp } from 'vue'
import '@fontsource/ibm-plex-sans/400.css'
import '@fontsource/ibm-plex-sans/500.css'
import '@fontsource/ibm-plex-sans/600.css'
import '@fontsource/ibm-plex-mono/400.css'
import '@fontsource/ibm-plex-mono/500.css'
import '@fontsource/ibm-plex-mono/600.css'
import './styles/base.css'
import App from './App.vue'
import router from './router'
import { app } from './store'
import { bootstrap } from './live/data'
import { MAPS, SCENES } from './live/maps'

async function start () {
  try {
    await bootstrap()
  } catch (err) {
    console.error('[rcs] 初始化失败：请确认 rcs-api / PostgreSQL / Redis 已启动', err)
  }
  if (!app.mapId && MAPS[0]) app.mapId = MAPS[0].id
  if (!app.sceneId && SCENES[0]) app.sceneId = SCENES[0].id
  app.floorId = (MAPS[0]?.floors || 1) >= 2 ? 2 : 1
  createApp(App).use(router).mount('#app')
}

void start()
