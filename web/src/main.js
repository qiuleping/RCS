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
import { bootstrap, loadMapData } from './live/data'
import { MAPS, SCENES } from './live/maps'

async function start () {
  try {
    await bootstrap()
  } catch (err) {
    console.error('[rcs] 初始化失败：请确认 rcs-api / PostgreSQL / Redis 已启动', err)
  }
  // 默认落到 500 车演示地图 WH-MAIN（存在时），否则取第一张地图。
  const preferred = MAPS.find(m => m.code === 'WH-MAIN') || MAPS[0]
  if (!app.mapId && preferred) app.mapId = preferred.id
  if (!app.sceneId && SCENES[0]) app.sceneId = preferred?.sceneIds?.[0] || SCENES[0].id
  app.floorId = (preferred?.floors || 1) >= 2 ? 2 : 1
  if (preferred) {
    try { await loadMapData(preferred.id) } catch (err) { console.warn('[rcs] 初始地图数据加载失败', err) }
  }
  createApp(App).use(router).mount('#app')
}

void start()
