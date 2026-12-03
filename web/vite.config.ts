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
              !dep.includes('app-dashboard')
          )
        }
        return deps
      },
    },
    rolldownOptions: {
      output: {
        // Keep bundle count low so cold page loads (marketing and Dashboard) only
        // fetch ~3-4 JS files instead of fanning out into dozens of tiny chunks.
        // - Keep `clsx`, `@base-ui/utils`, `@base-ui/react/separator` (Footer),
        //   `@base-ui/react/accordion` (LandingPage FAQ), `planZones.ts` (354 B),
        //   and `seo.ts` (2.5 KB) in `vendor-react` so neither `vendor-ui` nor
        //   `vendor-charts` is ever pulled into the initial shell or marketing pages,
        //   and marketing pages don't fan out into tiny shared utility chunks.
        // - Keep `includeDependenciesRecursively: false` on `app-dashboard` so it
        //   does not swallow `src/apiCore.ts` or `src/utils/features.tsx` (which
        //   would force `index.js` to statically import `app-dashboard`).
        // - When adding new components/utils shared across authenticated pages
        //   (Dashboard, Forecast, History, Settings), add them to `app-dashboard`
        //   below (unless they depend on Recharts/charts, which must stay out of
        //   `app-dashboard` so `vendor-charts` remains lazy-loaded).
        // Verify emitted chunks and imports with `cd web && npm run build`.
        codeSplitting: {
          groups: [
            {
              name: 'vendor-react',
              test: /(?:node_modules[\\/](?:react|react-dom|scheduler|use-sync-external-store|clsx|@base-ui[\\/]utils|@base-ui[\\/]react[\\/](?:esm[\\/])?(?:separator|accordion))[\\/]|src[\\/]utils[\\/](?:planZones|seo)\.ts$)/,
              priority: 40,
            },
            {
              name: 'vendor-charts',
              test: /node_modules[\\/](recharts|react-redux|d3-[^\\/]+|victory-vendor|@reduxjs[\\/]toolkit|redux|reselect|immer|decimal\.js-light|es-toolkit|eventemitter3|tiny-invariant)[\\/]/,
              priority: 30,
            },
            {
              name: 'vendor-ui',
              test: /node_modules[\\/](@base-ui|@floating-ui)[\\/]/,
              priority: 20,
            },
            {
              name: 'app-dashboard',
              test: /src[\\/](api\.ts|pages[\\/]Dashboard\.tsx|components[\\/](CurrentStatus|SavingsHero|ActionTimeline|DateSelector|HelpButton|HeaderSiteSelect|FeedbackWidget)\.tsx|utils[\\/]dashboardUtils\.ts)$/,
              includeDependenciesRecursively: false,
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
