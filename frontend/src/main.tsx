import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import 'bootstrap-icons/font/bootstrap-icons.css'
import 'highlight.js/styles/github-dark-dimmed.min.css'
import './tokens.css'
import './base.css'
import './shared.css'
import './App.css'
import './print.css'
import './components/RightPanelState.css'
import App from './App'
import { warmDirectSessionRoute } from './pages/loadSessionDetail'
import { installRemoteLogHandlers, remoteLog } from './lib/remoteLog'
import { hydrateDrafts } from './lib/newConversationDrafts'
import { installAuthIntegration, useAuthStore } from './lib/authStore'
import { registerServiceWorker } from './lib/registerServiceWorker'
import { installDesktopShell } from './lib/desktopShell'
import { installExternalLinks } from './lib/externalLinks'
import { installPreloadRecovery } from './lib/preloadRecovery'

// Inside the Wails desktop window, tag <body> with `wails-app` so CSS can
// apply platform-specific styles (traffic-light clearance, drag region,
// etc.) without any build-time branching.
if (typeof window !== 'undefined') installDesktopShell()

// Optional iOS rewrite of external links to Chrome (Settings → Behaviour).
installExternalLinks()

installPreloadRecovery(__OCMAN_BUILD_HASH__)

// Install global error -> /api/debug/log handlers before the app boots, so
// any render-time crash is captured on the server log too.
installRemoteLogHandlers()

// Wire the auth store to the api layer so a 401 from any fetch flips
// the client into the lockscreen. Must run before the first request.
installAuthIntegration()
// Start /api/auth/me in parallel with IndexedDB draft hydration so AuthGate
// doesn't sit behind a sequential waterfall on cold boot.
void useAuthStore.getState().bootstrap()

// Register the PWA service worker (production builds only). Enables
// the browser's install affordance + our in-app Install button.
// No-op in dev mode and on browsers without SW support.
registerServiceWorker()

// Let direct conversation code download while drafts hydrate and auth resolves.
warmDirectSessionRoute(window.location.pathname)

// Composers read drafts synchronously, so load them from IndexedDB first: an
// edit typed before that would otherwise overwrite stored text. A failed or
// blocked database still starts the app; drafts then live in memory only and
// session starts fail closed.
void hydrateDrafts().catch((error) => remoteLog.warn('Could not load saved drafts', error)).then(() => {
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
})
