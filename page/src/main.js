// Only used by vite to build; MOS loads ./Plugin.vue itself.
import { createApp } from 'vue';
import Plugin from './Plugin.vue';

createApp(Plugin).mount('#app');
