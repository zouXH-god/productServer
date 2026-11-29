import { createApp } from 'vue'
import App from './App.vue'
import { router } from './router'
import './style.css'
import './login.css'
import './workflow.css'
import './resource-cards.css'
createApp(App).use(router).mount('#app')
