import { createApp } from 'vue'
import App from './App.vue'
import { alertError } from './api'
import './style.css'
const app = createApp(App)
app.config.errorHandler = (err) => {
  console.error(err)
  alertError(err)
}
window.addEventListener('unhandledrejection', (e) => alertError(e.reason))
app.mount('#app')
