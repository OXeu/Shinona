import { createPinia } from 'pinia'
import { createApp } from 'vue'

import { initializeLocale } from '../shared/i18n'
import App from './App.vue'
import { router } from './router'
import './style.less'

async function start() {
  try {
    await initializeLocale()
  } finally {
    createApp(App).use(createPinia()).use(router).mount('#app')
  }
}

void start()
