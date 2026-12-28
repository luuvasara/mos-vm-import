// MOS loads a plugin page as a federated module: remoteEntry.js exposing ./Plugin.
import fs from 'node:fs';
import federation from '@originjs/vite-plugin-federation';
import vue from '@vitejs/plugin-vue';
import { defineConfig } from 'vite';
import config from './plugin.config.js';

const manifest = () => ({
  name: 'mos-manifest',
  closeBundle() {
    fs.writeFileSync(`dist/${config.name}/manifest.json`, `${JSON.stringify(config, null, 2)}\n`);
  },
});

export default defineConfig({
  plugins: [
    vue(),
    federation({ name: config.name, filename: 'remoteEntry.js', exposes: { './Plugin': './src/Plugin.vue' }, shared: ['vue'] }),
    manifest(),
  ],
  build: {
    target: 'esnext',
    minify: false,
    cssCodeSplit: false,
    outDir: `dist/${config.name}`,
    assetsDir: '',
  },
});
