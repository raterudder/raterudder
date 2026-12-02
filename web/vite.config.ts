import { defineConfig } from 'vitest/config'
import type { Plugin } from 'vite'
import react from '@vitejs/plugin-react'
import { analyzer } from 'vite-bundle-analyzer'
import { buildSync } from 'esbuild'
import path from 'path'
import process from 'process'
import { fileURLToPath } from 'url'
import { PUBLIC_PAGES_SEO, renderSubpageHtml } from './src/utils/seo.ts'

const __filename = fileURLToPath(import.meta.url)
const __dirname = path.dirname(__filename)

function serviceWorkerPlugin(): Plugin {
  const getCompiledSW = () => {
    const result = buildSync({
      entryPoints: [path.resolve(__dirname, 'src/sw/index.ts')],
      bundle: true,
      format: 'iife',
      target: 'es2020',
      write: false,
    })
    return result.outputFiles[0].text
  }

  return {
    name: 'service-worker-plugin',
    configureServer(server) {
      server.middlewares.use((req, res, next) => {
        const pathname = req.url ? req.url.split('?')[0] : ''
        if (pathname === '/sw.js') {
          res.setHeader('Content-Type', 'application/javascript; charset=utf-8')
          res.end(getCompiledSW())
          return
        }
        next()
      })
    },
    generateBundle() {
      this.emitFile({
        type: 'asset',
        fileName: 'sw.js',
        source: getCompiledSW(),
      })
    },
  }
}

function seoSubpagesPlugin(): Plugin {
  return {
    name: 'seo-subpages-plugin',
    enforce: 'post',
    generateBundle(_, bundle) {
      const indexAsset = bundle['index.html']
      if (!indexAsset || indexAsset.type !== 'asset' || typeof indexAsset.source !== 'string') {
        return
      }
      for (const [slug, seo] of Object.entries(PUBLIC_PAGES_SEO)) {
        if (slug === 'index') continue
        this.emitFile({
          type: 'asset',
          fileName: `${slug}.html`,
          source: renderSubpageHtml(indexAsset.source, seo),
        })
      }
    },
  }
}

// https://vite.dev/config/
export default defineConfig({
  tsconfig: process.env.VITEST ? './tsconfig.test.json' : './tsconfig.app.json',
  plugins: [
    react(),
    ...(process.env.ANALYZE === 'true'
      ? [
          analyzer({
            analyzerMode: 'static',
            openAnalyzer: false,
          }),
        ]
      : []),
    serviceWorkerPlugin(),
    seoSubpagesPlugin(),
  ],
  build: {
    // Emit a single CSS file for the app so route transitions don't fan out
    // into many tiny per-component CSS requests.
    cssCodeSplit: false,
    modulePreload: {
      resolveDependencies: (_filename, deps, context) => {
        if (context.hostType === 'html') {
          return deps.filter(
            (dep) =>
              !dep.includes('vendor-charts') &&
              !dep.includes('vendor-ui') &&
              !dep.includes('vendor-accordion') &&
              !dep.includes('app-dashboard')
          )
        }
        return deps
      },
    },
    rolldownOptions: {
      output: {
        // Keep bundle count low so cold page loads (especially Dashboard) don't
        // trigger dozens of tiny JS requests or trip edge rate limits.
        // When adding new components/utils shared across authenticated pages
        // (Dashboard, Forecast, History, Settings), add them to `app-dashboard`
        // below (unless they depend on Recharts/charts, which must stay out of
        // `app-dashboard` so `vendor-charts` remains lazy-loaded).
        // Verify emitted chunks with `cd web && npm run build`.
        codeSplitting: {
          groups: [
            {
              name: 'vendor-react',
              test: /node_modules[\\/](react|react-dom|scheduler|use-sync-external-store|@base-ui|@floating-ui)[\\/]/,
              tags: ['$initial'],
              priority: 40,
            },
            {
              name: 'vendor-charts',
              test: /node_modules[\\/](recharts|react-redux|d3-[^\\/]+|victory-vendor|@reduxjs[\\/]toolkit|redux|reselect|immer|decimal\.js-light|es-toolkit|eventemitter3|tiny-invariant|clsx)[\\/]/,
              priority: 30,
            },
            {
              name: 'vendor-accordion',
              test: /node_modules[\\/]@base-ui[\\/]react[\\/]accordion[\\/]/,
              priority: 25,
            },
            {
              name: 'vendor-ui',
              test: /node_modules[\\/](@base-ui|@floating-ui)[\\/]/,
              priority: 20,
            },
            {
              name: 'app-dashboard',
              test: /src[\\/](pages[\\/]Dashboard\.tsx|components[\\/](CurrentStatus|SavingsHero|ActionTimeline|DateSelector|HelpButton|HeaderSiteSelect|FeedbackWidget)\.tsx|utils[\\/]dashboardUtils\.ts)$/,
              priority: 15,
            },
          ],
        },
      },
    },
  },
  test: {
    globals: true,
    environment: 'jsdom',
    setupFiles: './src/setupTests.tsx',
    maxWorkers: 2,
    testTimeout: 10000,
    hookTimeout: 10000,
    teardownTimeout: 10000,
  },
})
