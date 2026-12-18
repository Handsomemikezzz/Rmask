import { useCallback, useEffect, useRef, useState } from 'react'
import { api, isApp, onEvent, ProxyError, Status } from './api'
import { I18nProvider, useI18n } from './i18n'
import { IconAlert, IconArrowLeft, IconProxy, IconSettings, IconVault } from './icons'
import { MaskState, MaskView } from './MaskView'
import { ProxyView } from './ProxyView'
import { RestoreView } from './RestoreView'
import { SettingsView } from './SettingsView'
import { ConfirmProvider, ToastProvider, useConfirm, useToast } from './ui'
import { VaultView } from './VaultView'

type Mode = 'mask' | 'restore'
type Page = 'vault' | 'proxy' | 'settings' | null
type Handlers = { copy?: () => void; paste?: () => void; clear?: () => void; maskSelection?: () => void }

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

// The window is two panes: input on the left under the Mask / Restore tabs,
// the result on the right with its Copy button. Vault, Local Proxy and
// Settings are pages opened from the menu (⌘3, ⌘4, ⌘,).
function Shell() {
  const { t, adopt } = useI18n()
  const toast = useToast()
  const [status, setStatus] = useState<Status | null>(null)
  const [mode, setMode] = useState<Mode>('mask')
  const [page, setPage] = useState<Page>(null)
  const [mask, setMask] = useState<MaskState>({ text: '', ignore: [], include: [] })
  const [restore, setRestore] = useState('')
  const handlers = useRef<Record<Mode, Handlers>>({ mask: {}, restore: {} })

  const refresh = useCallback(() => {
    api.Status().then((s) => { setStatus(s); adopt(s.language) }).catch(() => {})
  }, [adopt])
  useEffect(refresh, [refresh])
  useEffect(() => { api.GetSettings().then((s) => adopt(undefined, s.language ?? '')).catch(() => {}) }, [adopt])

  const registerMask = useCallback((h: Handlers) => { handlers.current.mask = h }, [])
  const registerRestore = useCallback((h: Handlers) => { handlers.current.restore = h }, [])
  const show = useCallback((m: Mode) => { setMode(m); setPage(null) }, [])

  const where = useRef({ mode, page })
  where.current = { mode, page }

  // one action at most per 150 ms, whether it came from the menu or the keyboard
  const last = useRef({ name: '', at: 0 })
  const act = useCallback((name: string) => {
    const now = Date.now()
    if (last.current.name === name && now - last.current.at < 150) return
    last.current = { name, at: now }
    const { mode, page } = where.current
    if (name === 'mask' || name === 'restore') { show(name); return }
    if (name === 'vault' || name === 'proxy' || name === 'settings') { setPage(name); return }
    if (page) return // the editing commands belong to the two panes
    const h = handlers.current[mode]
    switch (name) {
      case 'copy': h.copy?.(); break
      case 'paste': h.paste?.(); break
      case 'clear': h.clear?.(); break
      case 'mask-selection': h.maskSelection?.(); break
    }
  }, [show])

  useEffect(() => onEvent('menu', act), [act])
  useEffect(() => onEvent('language', (use, pref) => adopt(use, pref)), [adopt])
  // the proxy stopped or could not start without the user asking (at launch,
  // or when changed rules restarted it)
  const tRef = useRef(t)
  tRef.current = t
  useEffect(() => onEvent('proxy:error', (code: ProxyError | '') => {
    if (!code) return
    const p = tRef.current.proxy
    toast({ kind: 'error', title: p.stopped, sub: p.errors[code] ?? code }, 8000)
  }), [toast])
  useEffect(() => {
    const keys: Record<string, string> = { '1': 'mask', '2': 'restore', '3': 'vault', '4': 'proxy', ',': 'settings', Enter: 'copy', k: 'clear', m: 'mask-selection' }
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape' && where.current.page && !document.querySelector('.modal')) { setPage(null); return }
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return
      if (e.shiftKey && e.key.toLowerCase() === 'v') { e.preventDefault(); act('paste'); return }
      if (e.shiftKey) return
      const name = keys[e.key]
      if (name) { e.preventDefault(); act(name) }
    }
    // a paste outside a text field goes where it belongs: an agent's reply
    // (it has placeholders) to Restore, anything else to Mask
    const onPaste = (e: ClipboardEvent) => {
      const el = e.target as HTMLElement
      if (where.current.page || (el && (el.tagName === 'TEXTAREA' || el.tagName === 'INPUT'))) return
      const text = e.clipboardData?.getData('text/plain')
      if (!text) return
      e.preventDefault()
      if (/rmask_[a-z_]+_[0-9a-z]{8}/i.test(text)) { setRestore(text); show('restore') }
      else { setMask({ text, ignore: [], include: [] }); show('mask') }
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('paste', onPaste)
    return () => { window.removeEventListener('keydown', onKey); window.removeEventListener('paste', onPaste) }
  }, [act, show])

  const cls = 'app' + (isApp() ? '' : ' browser')
  if (!status) return <div className={cls} />

  const tabs = (
    <div className="tabs" role="tablist">
      {(['mask', 'restore'] as Mode[]).map((m) => (
        <button key={m} role="tab" aria-selected={mode === m} className={'tab' + (mode === m ? ' on' : '')} onClick={() => show(m)}>
          {t.shell.titles[m][0]}
        </button>
      ))}
    </div>
  )

  return (
    <div className={cls}>
      <div className="titlebar">
        {status.ready && (['vault', 'proxy', 'settings'] as const).map((p) => {
          const name = t.shell.titles[p][0]
          const tip = `${name} ${{ vault: '⌘3', proxy: '⌘4', settings: '⌘,' }[p]}`
          const Icon = { vault: IconVault, proxy: IconProxy, settings: IconSettings }[p]
          return (
            <button key={p} type="button" className={'tb-btn' + (page === p ? ' on' : '')} aria-label={name} aria-pressed={page === p}
              data-tip={tip} onClick={() => setPage(page === p ? null : p)}>
              <Icon size={16} />
            </button>
          )
        })}
        {status.devMode && <span className="dev-flag">DEV</span>}
      </div>

      {!status.ready ? <VaultProblem status={status} setStatus={setStatus} /> : <>
        <div className="stage" style={page ? { display: 'none' } : undefined}>
          <div style={{ display: mode === 'mask' ? 'contents' : 'none' }}>
            <MaskView tabs={tabs} state={mask} setState={setMask} ready={status.ready}
              goRestore={(text) => { setRestore(text); show('restore') }}
              register={registerMask} vaultChanged={refresh} />
          </div>
          <div style={{ display: mode === 'restore' ? 'contents' : 'none' }}>
            <RestoreView tabs={tabs} text={restore} setText={setRestore} ready={status.ready} register={registerRestore} />
          </div>
        </div>

        {page && (
          <div className="sheet">
            <header className="sheet-head">
              <button className="btn sm ghost" onClick={() => setPage(null)}><IconArrowLeft size={13} /> {t.shell.back}</button>
              <h1>{t.shell.titles[page][0]}</h1>
            </header>
            {page === 'vault' ? <VaultView status={status} changed={refresh} />
              : page === 'proxy' ? <ProxyView />
              : <SettingsView status={status} changed={refresh} onOpenVault={() => setPage('vault')} />}
          </div>
        )}
      </>}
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
