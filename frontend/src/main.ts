import { createApp } from 'vue'
import { alertError } from './api'
import { browserMode, session, user, restricted, remote, type User } from './web'
import './style.css'

async function start() {
  let login = false
  if (browserMode) {
    try {
      const identity = await session<{ user: User; restricted: boolean; remote: boolean }>('')
      user.value = identity.user
      restricted.value = identity.restricted
      remote.value = identity.remote
    } catch {
      login = true
    }
  }
  // Load account-scoped preferences and stores only after identity is known.
  const app = createApp(login ? (await import('./Login.vue')).default : (await import('./App.vue')).default)
  const { label, setupLanguage } = await import('./language')
  await setupLanguage()
  app.config.globalProperties.$label = label
  app.config.errorHandler = (err) => {
    console.error(err)
    alertError(err)
  }
  window.addEventListener('unhandledrejection', (e) => alertError(e.reason))
  app.mount('#app')
}
void start()
