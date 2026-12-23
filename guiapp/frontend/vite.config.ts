import {existsSync, readFileSync, writeFileSync} from 'node:fs'
import {resolve} from 'node:path'
import {defineConfig, type Plugin} from 'vite'
import react from '@vitejs/plugin-react'
import {installPdfjsStatic, pdfjsPackageDir, pdfjsStaticMiddleware} from './pdfjsStatic'
import {rewriteWebviewFirstPaintHtml} from './webview-first-paint'
import {buildBootThemePalette, renderBootThemeScript} from './src/components/ai/themeBootPalette'

const BOOT_THEME_PLACEHOLDER = '<!-- @maclaw-boot-theme -->'

function bootThemePlugin(): Plugin {
  return {
    name: 'maclaw-boot-theme',
    transformIndexHtml: {
      order: 'pre',
      handler(html) {
        if (!html.includes(BOOT_THEME_PLACEHOLDER)) return html
        const script = renderBootThemeScript(buildBootThemePalette())
        return html.replace(BOOT_THEME_PLACEHOLDER, `<script>\n      ${script}\n    </script>`)
      },
    },
  }
}

function webviewFirstPaintPlugin(): Plugin {
  const rewriteIndex = () => {
    const indexPath = resolve(__dirname, 'dist/index.html')
    if (!existsSync(indexPath)) return
    const current = readFileSync(indexPath, 'utf8')
    const next = rewriteWebviewFirstPaintHtml(current)
    if (next !== current) writeFileSync(indexPath, next)
  }

  return {
    name: 'webview-first-paint',
    enforce: 'post',
    transformIndexHtml: {
      order: 'post',
      handler(html) {
        return rewriteWebviewFirstPaintHtml(html)
      },
    },
    closeBundle: rewriteIndex,
  }
}

// Serve pdf.js from the package. Middleware is registered before Vite's
// script transform, so the module worker is the original file. writeBundle
// runs after prepareOutDir empties dist, which is when the copy must land.
function pdfjsStaticPlugin(): Plugin {
  const pkg = pdfjsPackageDir()
  const serve = pdfjsStaticMiddleware(pkg)
  return {
    name: 'pdfjs-static',
    configureServer(server) {
      server.middlewares.use(serve)
    },
    configurePreviewServer(server) {
      server.middlewares.use(serve)
    },
    writeBundle(options) {
      if (!options.dir) return
      installPdfjsStatic(resolve(options.dir), pkg)
    },
  }
}

function manualChunks(id: string): string | undefined {
  const normalized = id.replace(/\\/g, '/')

  if (
    normalized.includes('/node_modules/react/') ||
    normalized.includes('/node_modules/react-dom/') ||
    normalized.includes('/node_modules/scheduler/')
  ) {
    return 'react-vendor'
  }
  if (normalized.includes('/node_modules/katex/')) return 'katex'
  if (normalized.includes('/node_modules/cytoscape/')) return 'cytoscape'
  if (normalized.includes('/node_modules/mermaid/')) return 'mermaid'
  if (normalized.includes('/node_modules/docx-preview/')) return 'docx-preview'
  if (normalized.includes('/node_modules/xlsx/')) return 'xlsx'
  if (
    normalized.includes('/node_modules/react-markdown/') ||
    normalized.includes('/node_modules/unified/') ||
    normalized.includes('/node_modules/remark-') ||
    normalized.includes('/node_modules/rehype-') ||
    normalized.includes('/node_modules/micromark') ||
    normalized.includes('/node_modules/mdast-') ||
    normalized.includes('/node_modules/hast-') ||
    normalized.includes('/node_modules/unist-') ||
    normalized.includes('/node_modules/vfile')
  ) {
    return 'markdown-vendor'
  }

  if (normalized.includes('/wailsjs/')) return 'wails'
  if (normalized.includes('/src/components/ai/WorkbenchIcons.tsx')) return 'ui-icons'

  return undefined
}

// https://vitejs.dev/config/
export default defineConfig({
  base: './',
  plugins: [
    react(),
    pdfjsStaticPlugin(),
    bootThemePlugin(),
    webviewFirstPaintPlugin(),
  ],
  optimizeDeps: {
    // pdf.mjs is one bundle with no imports. Prebundling rewrites it and can
    // drift from the worker file served next to that same package.
    exclude: ['pdfjs-dist'],
  },
  build: {
    // The single-page shell intentionally ships one main chunk (~1.9MB
    // minified: react + editor + chart stack). 2.5MB keeps that advisory
    // visible for real regressions without warning on every build.
    chunkSizeWarningLimit: 2500,
    modulePreload: false,
    rollupOptions: {
      output: {
        manualChunks,
      },
    },
  },
})
