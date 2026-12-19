import { useCallback, useEffect, useRef, useState } from 'react'
import { api, isApp, onEvent, ProxyError, ProxyStatus, Status } from './api'
import { I18nProvider, useI18n } from './i18n'
import { IconAlert, IconProxy, IconSettings, IconShieldCheck, IconVault, Logo } from './icons'
import { ProxyView } from './ProxyView'
import { SettingsView } from './SettingsView'
import { Switch } from './settings-ui'
import { ConfirmProvider, ToastProvider, useConfirm, useToast } from './ui'
import { VaultView } from './VaultView'
import { PLACEHOLDER_RE, WorkbenchHandlers, WorkbenchView } from './WorkbenchView'

type Mode = 'mask' | 'restore'
type Page = 'vault' | 'proxy' | 'settings' | null

export default function App() {
  return (
    <I18nProvider>
      <ToastProvider>
        <ConfirmProvider>
          <Shell />
        </ConfirmProvider>
      </ToastProvider>
    </I18nProvider>
  )
}

const PROXY_POLL_MS = 4000

// Unified desktop shell:
//   Top bar: Brand + DEV badge | 4 labeled nav tabs | Quick passive-proxy status pill + toggle
//   Stage:   3-column Workbench (default, kept mounted to preserve drafts) or full Proxy / Vault / Settings page
function Shell() {
  const { t, err: errorText, adopt } = useI18n()
  const toast = useToast()
  const [status, setStatus] = useState<Status | null>(null)
  const [proxy, setProxy] = useState<ProxyStatus | null>(null)
  const [proxyActing, setProxyActing] = useState(false)
  const [mode, setMode] = useState<Mode>('mask')
  const [page, setPage] = useState<Page>(null)

  // Unified workbench draft state
  const [wbText, setWbText] = useState('')
  const [wbIgnore, setWbIgnore] = useState<string[]>([])
  const [wbInclude, setWbInclude] = useState<string[]>([])
  const wbHandlers = useRef<WorkbenchHandlers>({})

  const refresh = useCallback(() => {
    api.Status().then((s) => { setStatus(s); adopt(s.language) }).catch(() => {})
  }, [adopt])

  const refreshProxy = useCallback(() => {
    api.ProxyStatus().then(setProxy).catch(() => {})
  }, [])

  useEffect(refresh, [refresh])
  useEffect(() => { api.GetSettings().then((s) => adopt(undefined, s.language ?? '')).catch(() => {}) }, [adopt])
  useEffect(() => {
    refreshProxy()
    const id = window.setInterval(refreshProxy, PROXY_POLL_MS)
    return () => window.clearInterval(id)
  }, [refreshProxy])

  const registerWb = useCallback((h: WorkbenchHandlers) => { wbHandlers.current = h }, [])
  const showMode = useCallback((m: Mode) => { setMode(m); setPage(null) }, [])

  const where = useRef({ mode, page })
  where.current = { mode, page }

  // At most one action per 150 ms, whether from menu or keyboard
  const last = useRef({ name: '', at: 0 })
  const act = useCallback((name: string) => {
    const now = Date.now()
    if (last.current.name === name && now - last.current.at < 150) return
    last.current = { name, at: now }
    if (name === 'mask' || name === 'restore') { showMode(name); return }
    if (name === 'vault' || name === 'proxy' || name === 'settings') { setPage(name); return }
    if (where.current.page) return
    const h = wbHandlers.current
    switch (name) {
      case 'copy': h.copy?.(); break
      case 'paste': h.paste?.(); break
      case 'clear': h.clear?.(); break
      case 'mask-selection': h.maskSelection?.(); break
    }
  }, [showMode])

  useEffect(() => onEvent('menu', act), [act])
  useEffect(() => onEvent('language', (use, pref) => adopt(use, pref)), [adopt])

  const tRef = useRef(t)
  tRef.current = t
  useEffect(() => onEvent('proxy:error', (code: ProxyError | '') => {
    refreshProxy()
    if (!code) return
    const p = tRef.current.proxy
    toast({ kind: 'error', title: p.stopped, sub: p.errors[code] ?? code }, 8000)
  }), [toast, refreshProxy])

  useEffect(() => {
    const keys: Record<string, string> = {
      '1': 'mask',
      '2': 'restore',
      '3': 'vault',
      '4': 'proxy',
      ',': 'settings',
      Enter: 'copy',
      k: 'clear',
      m: 'mask-selection',
    }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && where.current.page && !document.querySelector('.modal, .st-menu')) {
        setPage(null)
        return
      }
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return
      if (e.shiftKey && e.key.toLowerCase() === 'v') { e.preventDefault(); act('paste'); return }
      if (e.shiftKey) return
      const name = keys[e.key]
      if (name) { e.preventDefault(); act(name) }
    }
    // Global paste outside a text field lands on the Workbench with auto-selected mode
    const onPaste = (e: ClipboardEvent) => {
      const el = e.target as HTMLElement
      if (where.current.page || (el && (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT'))) return
      const text = e.clipboardData?.getData('text/plain')
      if (!text) return
      e.preventDefault()
      setWbText(text)
      setWbIgnore([])
      setWbInclude([])
      showMode(PLACEHOLDER_RE.test(text) ? 'restore' : 'mask')
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('paste', onPaste)
    return () => {
      window.removeEventListener('keydown', onKey)
      window.removeEventListener('paste', onPaste)
    }
  }, [act, showMode])

  const toggleProxyQuick = async (on: boolean) => {
    if (proxyActing || !status?.ready) return
    setProxyActing(true)
    try {
      const next = await (on ? api.StartProxy() : api.StopProxy())
      setProxy(next)
      if (next.error) {
        toast({ kind: 'error', title: t.proxy.stopped, sub: t.proxy.errors[next.error] ?? next.error }, 7000)
      }
    } catch (e) {
      toast({ kind: 'error', title: errorText(e) })
    } finally {
      setProxyActing(false)
    }
  }

  const cls = 'app' + (isApp() ? '' : ' browser')
  if (!status) return <div className={cls} />

  const proxyBusy = proxyActing || !!proxy?.busy
  const proxyState = proxy?.error
    ? 'err'
    : proxy?.running
      ? 'on'
      : 'off'
  const proxyLabel = proxyBusy
    ? t.shell.proxyPill.busy
    : proxy?.error
      ? t.shell.proxyPill.error
      : proxy?.running
        ? t.shell.proxyPill.on(proxy.port)
        : t.shell.proxyPill.off

  const navItems: { key: Page; label: string; tip: string; Icon: React.ComponentType<{ size?: number }> }[] = [
    { key: null, label: t.shell.nav.workbench, tip: '⌘1 / ⌘2', Icon: IconShieldCheck },
    { key: 'proxy', label: t.shell.nav.proxy, tip: '⌘4', Icon: IconProxy },
    { key: 'vault', label: t.shell.nav.vault, tip: '⌘3', Icon: IconVault },
    { key: 'settings', label: t.shell.nav.settings, tip: '⌘,', Icon: IconSettings },
  ]

  return (
    <div className={cls}>
      <header className="topbar">
        <div className="tb-brand">
          <Logo size={22} />
          <span className="tb-name">Rmask</span>
          {status.devMode && <span className="dev-flag">DEV</span>}
        </div>

        {status.ready && (
          <nav className="tb-nav" role="tablist" aria-label="Primary navigation">
            {navItems.map(({ key, label, tip, Icon }) => {
              const active = page === key
              return (
                <button
                  key={key ?? 'workbench'}
                  type="button"
                  role="tab"
                  aria-selected={active}
                  title={tip}
                  className={'tb-tab' + (active ? ' on' : '')}
                  onClick={() => setPage(key)}
                >
                  <Icon size={14} />
                  <span>{label}</span>
                  {key === 'proxy' && proxy && (
                    <span className={`px-dot ${proxyState}`} aria-hidden="true" />
                  )}
                  {key === 'vault' && status.count > 0 && (
                    <span className="nav-count">{status.count > 9999 ? '9999+' : status.count}</span>
                  )}
                  {key === 'settings' && status.policyError && (
                    <span className="px-dot err" aria-hidden="true" />
                  )}
                </button>
              )
            })}
          </nav>
        )}

        <div className="tb-right">
          {status.ready && proxy && (
            <div className={`px-pill ${proxyState}`} title={proxyLabel}>
              <button
                type="button"
                className="px-pill-link"
                title={t.shell.nav.proxy}
                onClick={() => setPage('proxy')}
              >
                <span className={`px-dot ${proxyState}`} aria-hidden="true" />
                <span className="px-pill-text">{proxyLabel}</span>
              </button>
              <Switch
                label={t.shell.proxyPill.toggle}
                on={proxy.running}
                disabled={proxyBusy}
                onChange={toggleProxyQuick}
              />
            </div>
          )}
        </div>
      </header>

      {!status.ready ? (
        <VaultProblem status={status} setStatus={setStatus} />
      ) : (
        <>
          <main className="stage" style={page ? { display: 'none' } : undefined}>
            <WorkbenchView
              mode={mode}
              onModeChange={setMode}
              text={wbText}
              setText={setWbText}
              ignore={wbIgnore}
              setIgnore={setWbIgnore}
              include={wbInclude}
              setInclude={setWbInclude}
              ready={status.ready}
              register={registerWb}
              vaultChanged={refresh}
            />
          </main>

          {page && (
            <main className="main-page">
              <div className={'page-head ' + page}>
                <h1>{t.shell.titles[page][0]}</h1>
                <p>{t.shell.titles[page][1]}</p>
              </div>
              {page === 'vault' ? (
                <VaultView status={status} changed={refresh} />
              ) : page === 'proxy' ? (
                <ProxyView onStatusChange={setProxy} />
              ) : (
                <SettingsView status={status} changed={refresh} onOpenVault={() => setPage('vault')} />
              )}
            </main>
          )}
        </>
      )}
    </div>
  )
}

function VaultProblem({ status, setStatus }: { status: Status; setStatus: (s: Status) => void }) {
  const { t, err } = useI18n()
  const confirm = useConfirm()
  const toast = useToast()
  const p = t.problem
  const retry = async () => setStatus(await api.RetryOpen())
  const reset = async () => {
    const ok = await confirm({ title: p.newVaultTitle, body: p.newVaultBody, action: p.newVaultAction, danger: true })
    if (!ok) return
    try { setStatus(await api.ResetVault()) } catch (e) { toast({ kind: 'error', title: err(e) }) }
  }
  return (
    <div className="fatal">
      <div className="box">
        <div className="glyph-danger"><IconAlert size={24} /></div>
        {status.errorKind === 'undecryptable'
          ? <><h2>{p.undecryptableTitle}</h2><p>{p.undecryptableBody}</p></>
          : <><h2>{p.keychainTitle}</h2><p>{p.keychainBody}</p></>}
        <code>{status.error && err(status.error)}</code>
        <div style={{ display: 'flex', gap: 8 }}>
          <button className="btn primary" onClick={retry}>{p.retry}</button>
          {status.errorKind === 'undecryptable' && <button className="btn danger" onClick={reset}>{p.newVault}</button>}
        </div>
      </div>
    </div>
  )
}
