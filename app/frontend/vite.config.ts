import { defineConfig, Plugin } from 'vite'
import react from '@vitejs/plugin-react'

// The packaged app loads only its own bundled files: a strict Content
// Security Policy (no remote scripts, styles, fonts or connections) is added
// to the built index.html. The dev server needs inline scripts for hot reload,
// so it is left without one.
const csp: Plugin = {
  name: 'rmask-csp',
  apply: 'build',
  transformIndexHtml: (html) =>
    html.replace('<head>', `<head>\n    <meta http-equiv="Content-Security-Policy" content="default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'">`),
}

export default defineConfig({
  plugins: [react(), csp],
  build: { sourcemap: false },
})
