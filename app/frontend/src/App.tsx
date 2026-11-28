import { useCallback, useEffect, useRef, useState } from 'react'
import { api, errorText, isApp, onEvent, Status } from './api'
import { IconAlert, IconLock, IconMask, IconRestore, IconSettings, IconVault, Logo } from './icons'
import { MaskState, MaskView } from './MaskView'
import { RestoreView } from './RestoreView'
import { SettingsView } from './SettingsView'
import { ConfirmProvider, Kbd, ToastProvider, useConfirm, useToast } from './ui'
import { VaultView } from './VaultView'

type Tab = 'mask' | 'restore' | 'vault' | 'settings'
type Handlers = { copy?: () => void; paste?: () => void; clear?: () => void; maskSelection?: () => void }

const titles: Record<Tab, [string, string]> = {
  mask: ['Mask', 'Replace secrets with placeholders before you share'],
  restore: ['Restore', "Put the real values back into the agent's reply"],
  vault: ['Vault', 'Placeholders and their encrypted values on this Mac'],
  settings: ['Settings', 'Behaviour, security and detection boundaries'],
}

export default function App() {
  return (
    <ToastProvider>
      <ConfirmProvider>
        <Shell />
      </ConfirmProvider>
    </ToastProvider>
  )
}

function Shell() {
  const toast = useToast()
  const [status, setStatus] = useState<Status | null>(null)
  const [tab, setTab] = useState<Tab>('mask')
  const [mask, setMask] = useState<MaskState>({ text: '', ignore: [], include: [] })
  const [restore, setRestore] = useState('')
  const [flow, setFlow] = useState({ maskCopied: false, restoreCopied: false })
  const handlers = useRef<Record<Tab, Handlers>>({ mask: {}, restore: {}, vault: {}, settings: {} })

  const refresh = useCallback(() => { api.Status().then(setStatus).catch(() => {}) }, [])
  useEffect(refresh, [refresh])

  const go = useCallback((t: Tab) => setTab(t), [])
  const registerMask = useCallback((h: Handlers) => { handlers.current.mask = h }, [])
  const registerRestore = useCallback((h: Handlers) => { handlers.current.restore = h }, [])

  // one action at most per 150 ms, whether it came from the menu or the keyboard
  const last = useRef({ name: '', at: 0 })
  const act = useCallback((name: string) => {
    const now = Date.now()
    if (last.current.name === name && now - last.current.at < 150) return
    last.current = { name, at: now }
    const h = handlers.current[tabRef.current]
    switch (name) {
      case 'mask': case 'restore': case 'vault': case 'settings': setTab(name); break
      case 'copy': h.copy?.(); break
      case 'paste': h.paste?.(); break
      case 'clear': h.clear?.(); break
      case 'mask-selection': h.maskSelection?.(); break
    }
  }, [])
  const tabRef = useRef(tab)
  tabRef.current = tab

  useEffect(() => onEvent('menu', act), [act])
  useEffect(() => {
    const keys: Record<string, string> = { '1': 'mask', '2': 'restore', '3': 'vault', ',': 'settings', Enter: 'copy', k: 'clear', m: 'mask-selection' }
    const onKey = (e: KeyboardEvent) => {
      if (!(e.metaKey || e.ctrlKey) || e.altKey) return
      if (e.shiftKey && e.key.toLowerCase() === 'v') { e.preventDefault(); act('paste'); return }
      if (e.shiftKey) return
      const name = keys[e.key]
      if (name) { e.preventDefault(); act(name) }
    }
    // a paste outside a text field goes where it belongs: an agent's reply
    // (it has placeholders) to Restore, anything else to Mask
    const onPaste = (e: ClipboardEvent) => {
      const t = e.target as HTMLElement
      if (t && (t.tagName === 'TEXTAREA' || t.tagName === 'INPUT')) return
      const text = e.clipboardData?.getData('text/plain')
      if (!text) return
      e.preventDefault()
      if (/rmask_[a-z_]+_[0-9a-z]{8}/i.test(text)) { setRestore(text); setTab('restore') }
      else { setMask({ text, ignore: [], include: [] }); setTab('mask') }
    }
    window.addEventListener('keydown', onKey)
    window.addEventListener('paste', onPaste)
    return () => { window.removeEventListener('keydown', onKey); window.removeEventListener('paste', onPaste) }
  }, [act])

  useEffect(() => { if (!mask.text) setFlow((f) => ({ ...f, maskCopied: false })) }, [mask.text])
  useEffect(() => { setFlow((f) => ({ ...f, restoreCopied: false })) }, [restore])

  if (!status) return <div className={'app' + (isApp() ? '' : ' browser')}><div className="main" /></div>
  const [title, sub] = titles[tab]

  // workflow position: 0 paste, 1 review, 2 send to agent, 3 restore, 4 done
  const step = flow.restoreCopied ? 4 : restore ? 3 : flow.maskCopied ? 2 : mask.text ? 1 : 0

  return (
    <div className={'app' + (isApp() ? '' : ' browser')}>
      <aside className="sidebar">
        <div className="brand">
          <Logo />
          <div>
            <div className="brand-name">Rmask {status.devMode && <span className="dev-flag">DEV</span>}</div>
            <div className="brand-tag">Secrets stay on this Mac</div>
          </div>
        </div>
        <nav className="nav">
          <NavItem icon={<IconMask />} label="Mask" kbd="⌘1" active={tab === 'mask'} onClick={() => go('mask')} />
          <NavItem icon={<IconRestore />} label="Restore" kbd="⌘2" active={tab === 'restore'} onClick={() => go('restore')} />
          <NavItem icon={<IconVault />} label="Vault" count={status.ready ? status.count : undefined} active={tab === 'vault'} onClick={() => go('vault')} />
          <NavItem icon={<IconSettings />} label="Settings" active={tab === 'settings'} onClick={() => go('settings')} />
        </nav>

        <div className="nav-section">Workflow</div>
        <div className="flow">
          {['Paste content', 'Review & copy masked', 'Ask your agent', "Paste agent's reply", 'Copy restored'].map((label, i) => (
            <div key={label}>
              {i > 0 && <div className="flow-line" />}
              <div className={'flow-step' + (i < step ? ' done' : i === step ? ' now' : '')}>
                <span className="dot">{i < step ? '✓' : i + 1}</span>{label}
              </div>
            </div>
          ))}
        </div>

        <div className="sidebar-foot">
          {status.ready && (
            <div className="vault-meter" title="Mappings in the vault / retention target">
              <div className="row"><IconLock size={13} /> Encrypted vault <span className="num">{status.count}/{status.limit}</span></div>
              <div className={'meter' + (status.count > status.limit ? ' over' : '')}><div style={{ width: `${Math.min(100, (status.count / status.limit) * 100)}%` }} /></div>
            </div>
          )}
          <div className="local-badge"><span className="live" /> Local only · no network</div>
        </div>
      </aside>

      <main className="main">
        <header className="header">
          <h1>{title}</h1>
          <span className="sub">{sub}</span>
          <div className="spacer" />
          {(tab === 'mask' || tab === 'restore') && (
            <div className="tools">
              <button className="btn sm ghost" onClick={() => act('paste')} title="Replace the input with the clipboard">Paste from clipboard <Kbd>⇧⌘V</Kbd></button>
            </div>
          )}
        </header>

        {!status.ready ? <VaultProblem status={status} setStatus={setStatus} /> : <>
          <div style={{ display: tab === 'mask' ? 'contents' : 'none' }}>
            <MaskView state={mask} setState={setMask} ready={status.ready}
              onCopied={() => setFlow((f) => ({ ...f, maskCopied: true }))}
              goRestore={(t) => { if (t) setRestore(t); setTab('restore') }}
              register={registerMask} vaultChanged={refresh} />
          </div>
          <div style={{ display: tab === 'restore' ? 'contents' : 'none' }}>
            <RestoreView text={restore} setText={setRestore} ready={status.ready} register={registerRestore}
              onCopied={() => setFlow((f) => ({ ...f, restoreCopied: true }))} />
          </div>
          {tab === 'vault' && <VaultView status={status} changed={refresh} />}
          {tab === 'settings' && <SettingsView status={status} changed={refresh} />}
        </>}
      </main>
    </div>
  )

  function NavItem({ icon, label, kbd, count, active, onClick }: {
    icon: React.ReactNode; label: string; kbd?: string; count?: number; active: boolean; onClick: () => void
  }) {
    return (
      <button className={'nav-item' + (active ? ' active' : '')} onClick={onClick}>
        {icon}<span className="label">{label}</span>
        {count !== undefined && <span className="count">{count}</span>}
        {kbd && count === undefined && <span className="kbd" style={{ color: 'var(--text-3)' }}>{kbd}</span>}
      </button>
    )
  }

  function VaultProblem({ status, setStatus }: { status: Status; setStatus: (s: Status) => void }) {
    const confirm = useConfirm()
    const retry = async () => setStatus(await api.RetryOpen())
    const reset = async () => {
      const ok = await confirm({
        title: 'Start a new vault?',
        body: 'The unreadable vault file is kept, renamed, next to the new one. Placeholders made before can no longer be restored unless the old key comes back.',
        action: 'Start new vault', danger: true,
      })
      if (!ok) return
      try { setStatus(await api.ResetVault()) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
    }
    return (
      <div className="fatal">
        <div className="box">
          <div className="empty" style={{ position: 'static' }}>
            <div className="glyph" style={{ background: 'var(--danger-soft)', color: 'var(--danger)' }}><IconAlert size={24} /></div>
          </div>
          {status.errorKind === 'undecryptable' ? <>
            <h2>The vault can't be opened</h2>
            <p>Its key is missing from the Keychain or no longer matches the file. Rmask won't guess or overwrite it. If you restored the Keychain, try again; otherwise start a new vault.</p>
          </> : <>
            <h2>Rmask needs Keychain access</h2>
            <p>The vault's encryption key is kept in your macOS Keychain. Allow access when macOS asks, then try again. Masking is disabled until the vault is available.</p>
          </>}
          <code>{status.error}</code>
          <div className="row" style={{ display: 'flex', gap: 8 }}>
            <button className="btn primary" onClick={retry}>Try again</button>
            {status.errorKind === 'undecryptable' && <button className="btn danger" onClick={reset}>Start a new vault…</button>}
          </div>
        </div>
      </div>
    )
  }
}
