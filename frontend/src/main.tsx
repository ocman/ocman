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
import { installAuthIntegration, startAuthBootstrap } from './lib/authStore'
import { registerServiceWorker } from './lib/registerServiceWorker'
import { installDesktopShell } from './lib/desktopShell'
import { installExternalLinks, isIOS } from './lib/externalLinks'
import { installPreloadRecovery } from './lib/preloadRecovery'
import { trackDraftHydration } from './lib/draftHydration'
import { settleWithin } from './lib/settleWithin'

const DRAFT_HYDRATION_TIMEOUT_MS = 2_000

// Inside the Wails desktop window, tag <body> with `wails-app` so CSS can
// apply platform-specific styles (traffic-light clearance, drag region,
// etc.) without any build-time branching.
if (typeof window !== 'undefined') installDesktopShell()

// Optional iOS rewrite of external links to Chrome (Settings → Behaviour).
installExternalLinks()

// Undo the page offset iPadOS can leave behind after the keyboard or an app switch.
// Loaded separately: other devices never need it.
if (isIOS()) void import('./lib/viewportRepair').then((m) => m.installViewportRepair()).catch(() => { /* Best effort. */ })

installPreloadRecovery(__OCMAN_BUILD_HASH__)

// Install global error -> /api/debug/log handlers before the app boots, so
// any render-time crash is captured on the server log too.
installRemoteLogHandlers()

// Wire the auth store to the api layer so a 401 from any fetch flips
// the client into the lockscreen. Must run before the first request.
installAuthIntegration()
// Start /api/auth/me in parallel with IndexedDB draft hydration so AuthGate
// doesn't sit behind a sequential waterfall on cold boot.
void startAuthBootstrap()

// Register the PWA service worker (production builds only). Enables
// the browser's install affordance + our in-app Install button.
// No-op in dev mode and on browsers without SW support.
registerServiceWorker()

// Let direct conversation code download while drafts hydrate and auth resolves.
warmDirectSessionRoute(window.location.pathname)

// Composers read drafts synchronously, so load them from IndexedDB first: an
// edit typed before that would otherwise overwrite stored text. A failed or
// blocked database still starts the app; drafts then live in memory only and
// session starts fail closed. WebKit can also leave the transaction pending for
// minutes after an app switch (bug 315804), so show the app without them:
// DraftHydrationGate keeps draft editors closed until hydration settles.
const hydration = trackDraftHydration(hydrateDrafts().catch((error) => remoteLog.warn('Could not load saved drafts', error)))
void settleWithin(hydration, DRAFT_HYDRATION_TIMEOUT_MS).then((settled) => {
  if (!settled) remoteLog.warn('Starting before saved drafts loaded')
  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <App />
    </StrictMode>,
  )
})
