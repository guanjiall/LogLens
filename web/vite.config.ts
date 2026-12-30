import fs from 'node:fs';
import path from 'node:path';
import { defineConfig, type Plugin } from 'vite';
import react from '@vitejs/plugin-react';

function keepDistGitkeep(): Plugin {
  return {
    name: 'keep-dist-gitkeep',
    closeBundle() {
      const distDir = path.resolve(__dirname, 'dist');
      fs.mkdirSync(distDir, { recursive: true });
      fs.writeFileSync(path.join(distDir, '.gitkeep'), '');
    },
  };
}

export default defineConfig({
  plugins: [react(), keepDistGitkeep()],
  server: {
    port: 5173,
    proxy: {
      '/healthz': 'http://localhost:8080',
      '/api': 'http://localhost:8080',
    },
  },
  build: {
    outDir: 'dist',
    emptyOutDir: true,
  },
});
