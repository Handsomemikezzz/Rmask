import { useEffect, useMemo, useRef, useState } from 'react'
import { api, Analysis, errorText, Item } from './api'
import {
  IconAlert, IconArrowRight, IconCheck, IconClipboard, IconCopy, IconDoc, IconEraser, IconInfo, IconMask, IconPlus,
  IconShieldCheck, IconSparkle, IconSpinner,
} from './icons'
import { EditorHandle, HighlightEditor, Kbd, lines, Mark, plural, useDebounced, useToast } from './ui'

export const SAMPLE = `# .env — payments service
DATABASE_URL=postgres://payments:Pg-s3cret-2026@db.internal:5432/payments
STRIPE_SECRET_KEY=sk_live_EXAMPLE_NOT_A_REAL_KEY
OPENAI_API_KEY=sk-proj-Qm7vT2xLk9RbW4nZpE6sJc8YhD3fGa5uKiN1oVr0
JWT_SECRET="k8#Vq!2zLw9@pX4m"
PORT=8080
LOG_LEVEL=debug

# config.yaml
redis:
  host: cache.internal
  password: R3dis-Pa55!
github:
  token: ghp_0123456789abcdefghijABCDEFGHIJ0123

# last night's error log
2026-11-27 23:14:02 ERROR redis auth failed with R3dis-Pa55! (host cache.internal)
`

export type MaskState = {
  text: string
  ignore: string[]
  include: string[]
}

type Props = {
  state: MaskState
  setState: (s: MaskState) => void
  ready: boolean
  onCopied: (count: number) => void
  goRestore: (text?: string) => void
  register: (handlers: { copy?: () => void; paste?: () => void; clear?: () => void; maskSelection?: () => void }) => void
  vaultChanged: () => void
}

export function MaskView({ state, setState, ready, onCopied, goRestore, register, vaultChanged }: Props) {
  const { text, ignore, include } = state
  const toast = useToast()
  const editor = useRef<EditorHandle>(null)
  const [analysis, setAnalysis] = useState<Analysis | null>(null)
  const [analyzed, setAnalyzed] = useState('') // the text `analysis` is for
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  const [hot, setHot] = useState<number | null>(null)
  const [selection, setSelection] = useState('')
  const [manual, setManual] = useState('')
  const debounced = useDebounced(text, 140)

  // analyse on every change (debounced); nothing is stored until Copy
  useEffect(() => {
    if (!ready) return
    let live = true
    if (!debounced) {
      setAnalysis(null); setAnalyzed(''); setError('')
      return
    }
    api.Analyze(debounced, ignore, include)
      .then((a) => { if (live) { setAnalysis(a); setAnalyzed(debounced); setError('') } })
      .catch((e) => { if (live) { setAnalysis(null); setAnalyzed(debounced); setError(errorText(e)) } })
    return () => { live = false }
  }, [debounced, ignore, include, ready])

  useEffect(() => setCopied(false), [text, ignore, include])

  const items = analysis?.items ?? []
  const fresh = analysis && analyzed === text
  const selected = items.filter((i) => i.selected)
  const suggestions = items.filter((i) => !i.selected && i.confidence === 'low' && !ignore.includes(i.value))
  const ignored = items.filter((i) => !i.selected && ignore.includes(i.value))
  const newCount = selected.filter((i) => i.new).length
  const existing = analysis?.existing ?? []

  const inputMarks: Mark[] | null = useMemo(() => {
    if (!analysis?.input) return null
    return analysis.input.map((s) => {
      if (s.item < 0) return { text: s.text }
      const it = analysis.items![s.item]
      const cls = it.selected ? 'secret' : ignore.includes(it.value) ? 'ignored' : 'suggest'
      return { text: s.text, cls, id: s.item }
    })
  }, [analysis, ignore])

  const set = (patch: Partial<MaskState>) => setState({ ...state, ...patch })
  const toggle = (it: Item) => {
    if (it.selected) {
      set({ ignore: [...ignore, it.value], include: include.filter((v) => v !== it.value) })
    } else {
      set({ ignore: ignore.filter((v) => v !== it.value), include: [...include, it.value] })
    }
  }
  const addManual = (v: string) => {
    v = v.trim() === v ? v : v.replace(/^\s+|\s+$/g, '')
    if (v.length < 2) { toast({ kind: 'warn', title: 'Select at least 2 characters to mask.' }); return }
    if (!text.includes(v)) { toast({ kind: 'warn', title: 'That value is not in the text.' }); return }
    set({ include: include.includes(v) ? include : [...include, v], ignore: ignore.filter((x) => x !== v) })
    setManual('')
  }

  const paste = async () => {
    const clip = await api.ReadClipboard()
    if (!clip) { toast({ kind: 'warn', title: 'The clipboard is empty.' }); return }
    setState({ text: clip, ignore: [], include: [] })
    editor.current?.focus()
  }
  const clear = () => {
    setState({ text: '', ignore: [], include: [] })
    api.Discard()
    editor.current?.focus()
  }
  const copy = async () => {
    if (!text || busy) return
    setBusy(true)
    try {
      const r = await api.CopyMasked(text, ignore, include)
      setAnalysis(r.analysis); setAnalyzed(text); setError('')
      setCopied(true)
      onCopied(r.masked)
      vaultChanged()
      const ev = r.evicted?.length ?? 0
      toast({
        kind: 'ok',
        title: r.masked ? `Masked text copied — ${plural(r.masked, 'value')} replaced` : 'Copied — no secrets were detected, the text is unchanged',
        sub: (r.added ? `${plural(r.added, 'new mapping')} saved to the vault. ` : '') +
          (ev ? `${plural(ev, 'older mapping')} removed to stay near the retention target.` : 'Paste it into your agent, then bring the reply to Restore (⌘2).'),
      }, ev ? 6500 : 4200)
    } catch (e) {
      setError(errorText(e))
      toast({ kind: 'error', title: 'Nothing was copied', sub: errorText(e) }, 6000)
    } finally {
      setBusy(false)
    }
  }
  const maskSelection = () => {
    const s = editor.current?.selection() ?? selection
    if (s) addManual(s)
  }

  const handlers = useRef({ copy, paste, clear, maskSelection })
  handlers.current = { copy, paste, clear, maskSelection }
  useEffect(() => {
    register({
      copy: () => handlers.current.copy(),
      paste: () => handlers.current.paste(),
      clear: () => handlers.current.clear(),
      maskSelection: () => handlers.current.maskSelection(),
    })
  }, [register])

  const empty = !text
  const pending = !!text && (!fresh && !error)

  return (
    <div className="content">
      <div className="work">
        <div className="panes">
          <section className="pane">
            <div className="pane-head">
              <span className="title">Original</span>
              {!empty && selected.length > 0 && <span className="badge secret">Contains secrets</span>}
              <span className="meta">{empty ? '' : `${lines(text)} lines`}</span>
              <div className="right">
                {selection.trim().length >= 2 && (
                  <button className="btn sm" onClick={maskSelection} title="Mask the selected text everywhere (⌘M)">
                    <IconPlus size={13} /> Mask selection <span className="kbd">⌘M</span>
                  </button>
                )}
                {!empty && <button className="btn sm ghost" onClick={clear} title="Clear (⌘K)"><IconEraser size={13} /> Clear</button>}
              </div>
            </div>
            <div className="pane-body">
              <HighlightEditor
                ref={editor}
                label="Original text"
                value={text}
                onChange={(v) => setState({ text: v, ignore: v ? ignore : [], include: v ? include : [] })}
                marks={fresh ? inputMarks : null}
                hot={hot}
                onSelect={setSelection}
                autoFocus
              />
              {empty && (
                <div className="empty">
                  <div className="glyph"><IconMask size={24} /></div>
                  <h3>Paste anything with secrets</h3>
                  <p>Config files, code, logs. Rmask finds passwords, tokens and keys, and swaps them for placeholders. Nothing leaves this Mac.</p>
                  <div className="row">
                    <button className="btn" onClick={paste}><IconClipboard size={14} /> Paste <span className="kbd">⌘V</span></button>
                    <button className="btn ghost" onClick={() => setState({ text: SAMPLE, ignore: [], include: [] })}><IconDoc size={14} /> Try a sample</button>
                  </div>
                </div>
              )}
            </div>
          </section>

          <section className="pane">
            <div className="pane-head">
              <span className="title">Masked</span>
              {fresh && !error && <span className="badge safe"><IconShieldCheck size={12} /> Safe to share</span>}
              {fresh && !error && selected.length > 0 && <span className="meta">{plural(selected.length, 'placeholder')}</span>}
            </div>
            <div className="pane-body">
              {error ? (
                <div className="empty quiet">
                  <div className="glyph" style={{ background: 'var(--danger-soft)', color: 'var(--danger)' }}><IconAlert size={22} /></div>
                  <h3>Masking failed — nothing to copy</h3>
                  <p>{error}</p>
                </div>
              ) : fresh && analysis ? (
                <>
                  {existing.length > 0 && (
                    <div className="banner info float-banner">
                      <IconInfo size={15} />
                      <div className="grow">This text already has <b>{plural(existing.length, 'Rmask placeholder')}</b>. Is it an agent's reply?</div>
                      <button className="btn sm" onClick={() => goRestore(text)}>Restore instead <IconArrowRight size={12} /></button>
                    </div>
                  )}
                  <pre className="code" style={existing.length ? { paddingTop: 60 } : undefined}>
                    {(analysis.masked ?? []).map((s, i) => {
                      if (s.item < 0) return <span key={i}>{s.text}</span>
                      const it = analysis.items![s.item]
                      return (
                        <span key={i}
                          className={(it.selected ? 'chip ph' : 'chip suggest') + (hot === s.item ? ' hot' : '')}
                          onMouseEnter={() => setHot(s.item)} onMouseLeave={() => setHot(null)}
                          title={it.selected ? `${it.kind}${it.field ? ' · ' + it.field : ''}` : 'Suggestion — not masked'}>
                          {s.text}
                        </span>
                      )
                    })}
                  </pre>
                </>
              ) : (
                <div className="empty quiet">
                  {pending ? <IconSpinner size={20} /> : (
                    <>
                      <div className="glyph"><IconShieldCheck size={22} /></div>
                      <p>The masked version appears here, with each secret replaced by a placeholder like <code style={{ fontFamily: 'var(--mono)', color: 'var(--safe)' }}>RMASK_PASSWORD_7k2m9qxa</code>.</p>
                    </>
                  )}
                </div>
              )}
            </div>
          </section>
        </div>

        <div className="actionbar">
          <div className="status">
            {!ready ? <span>The vault is not available.</span>
              : empty ? <><span>Paste text to begin</span><Kbd>⌘V</Kbd></>
              : error ? <><IconAlert size={15} className="bad" /><span className="bad">Safety check failed. Nothing will be copied.</span></>
              : !fresh ? <><IconSpinner size={14} /><span>Scanning…</span></>
              : selected.length === 0 ? <><IconInfo size={15} /><span>No secrets detected. Select text and press ⌘M to mask something by hand.</span></>
              : <>
                  <IconCheck size={15} className="ok" />
                  <span><b>{plural(selected.length, 'value')}</b> → placeholders{newCount > 0 && <> · {plural(newCount, 'new mapping')} on copy</>} · round-trip verified</span>
                </>}
          </div>
          <div className="spacer" />
          <button className={'btn primary' + (copied ? ' done' : '')} disabled={!ready || empty || !!error || busy} onClick={copy}>
            {busy ? <IconSpinner size={14} /> : copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
            {copied ? 'Copied' : 'Copy masked'} <kbd>⌘↵</kbd>
          </button>
        </div>
      </div>

      <aside className="inspector">
        <div className="inspector-scroll">
          <div className="summary">
            <div className="stat secret"><div className="n">{selected.length}</div><div className="l">to mask</div></div>
            <div className="stat"><div className="n">{suggestions.length}</div><div className="l">suggestions</div></div>
            <div className="stat safe"><div className="n">{selected.length - newCount}</div><div className="l">in vault</div></div>
          </div>

          <div className="section-title">Detected <span className="n">{selected.length}</span></div>
          {selected.length === 0 && <div className="item-note" style={{ padding: '0 2px 6px' }}>{empty ? 'Findings will be listed here.' : 'Nothing found by the rules.'}</div>}
          {selected.map((it) => <ItemCard key={'s' + it.value} it={it} index={items.indexOf(it)} hot={hot} setHot={setHot} onToggle={toggle} />)}

          {suggestions.length > 0 && <>
            <div className="section-title"><IconSparkle size={12} /> Suggestions <span className="n">{suggestions.length}</span></div>
            <div className="item-note" style={{ padding: '0 2px 8px' }}>Random-looking strings no rule names. Tick to mask them.</div>
            {suggestions.map((it) => <ItemCard key={'g' + it.value} it={it} index={items.indexOf(it)} hot={hot} setHot={setHot} onToggle={toggle} />)}
          </>}

          {ignored.length > 0 && <>
            <div className="section-title">Kept as written <span className="n">{ignored.length}</span></div>
            {ignored.map((it) => <ItemCard key={'i' + it.value} it={it} index={items.indexOf(it)} hot={hot} setHot={setHot} onToggle={toggle} />)}
          </>}

          <div className="section-title">Mask by hand</div>
          <div className="item-note" style={{ padding: '0 2px' }}>Select text in the original and press <Kbd>⌘M</Kbd>, or type a value. Every occurrence is masked.</div>
          <form className="add-row" onSubmit={(e) => { e.preventDefault(); addManual(manual) }}>
            <input value={manual} onChange={(e) => setManual(e.target.value)} placeholder="a value in the text" spellCheck={false} disabled={empty} />
            <button className="btn" disabled={!manual}>Mask</button>
          </form>
        </div>
      </aside>
    </div>
  )
}

function ItemCard({ it, index, hot, setHot, onToggle }: {
  it: Item; index: number; hot: number | null; setHot: (n: number | null) => void; onToggle: (it: Item) => void
}) {
  const how = it.detector === 'manual' ? 'added by hand'
    : it.detector === 'known' ? 'masked before (vault)'
    : it.detector === 'heuristic' ? 'looks random'
    : it.rule === 'field' || it.rule === 'cjk-field' ? 'by field name'
    : it.rule === 'merged' ? 'overlapping values'
    : it.rule
  return (
    <div className={'item' + (it.selected ? '' : ' off') + (hot === index ? ' hot' : '')}
      onMouseEnter={() => setHot(index)} onMouseLeave={() => setHot(null)}>
      <button className={'check' + (it.selected ? ' on' : '')} onClick={() => onToggle(it)}
        aria-label={it.selected ? 'Keep as written' : 'Mask this value'} title={it.selected ? 'Keep as written' : 'Mask this value'}>
        {it.selected && <IconCheck size={11} />}
      </button>
      <div className="item-main">
        <div className="item-top">
          <span className={'kind ' + it.kind}>{it.kind.replace('_', ' ')}</span>
          <span className="item-field">{it.field || <span style={{ color: 'var(--text-3)' }}>—</span>}</span>
          {it.count > 1 && <span className="item-count">×{it.count}</span>}
        </div>
        <div className="item-value" title={it.value.length > 400 ? undefined : it.value}>{preview(it.value)}</div>
        {it.selected
          ? <div className="item-ph">→ {it.placeholder}</div>
          : <div className="item-ph none">kept as written</div>}
        <div className="item-meta"><span>{how}</span><span>·</span><span>{it.confidence}</span>{it.selected && !it.new && <><span>·</span><span>reused</span></>}</div>
      </div>
    </div>
  )
}

function preview(v: string) {
  const one = v.replace(/\s+/g, ' ')
  return one.length > 46 ? one.slice(0, 44) + '…' : one
}
