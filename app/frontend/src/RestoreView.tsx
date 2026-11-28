import { useEffect, useMemo, useRef, useState } from 'react'
import { api, errorText, onEvent, Problem, RestoreView as RV } from './api'
import { IconAlert, IconCheck, IconClipboard, IconCopy, IconEraser, IconEye, IconEyeOff, IconInfo, IconLock, IconRestore, IconSpinner } from './icons'
import { EditorHandle, HighlightEditor, Kbd, lines, Mark, plural, useDebounced, useToast } from './ui'

type Props = {
  text: string
  setText: (s: string) => void
  ready: boolean
  register: (handlers: { copy?: () => void; paste?: () => void; clear?: () => void }) => void
  onCopied: () => void
}

const reasons: Record<Problem['reason'], { title: string; body: string }> = {
  'not-found': {
    title: 'No mapping',
    body: 'Not in the vault: deleted, removed by retention, or made on another Mac. Left as written.',
  },
  'kind-changed': {
    title: 'Label edited',
    body: 'The id matches a mapping but its kind was changed (e.g. PASSWORD → TOKEN). Not restored — fix the label to restore it.',
  },
  damaged: {
    title: 'Damaged placeholder',
    body: 'Starts like a placeholder but is cut short or altered. Left as written.',
  },
}

export function RestoreView({ text, setText, ready, register, onCopied }: Props) {
  const toast = useToast()
  const editor = useRef<EditorHandle>(null)
  const [view, setView] = useState<RV | null>(null)
  const [viewFor, setViewFor] = useState('')
  const [error, setError] = useState('')
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null)
  const [hot, setHot] = useState<number | null>(null)
  const [clearsAt, setClearsAt] = useState<number | null>(null)
  const [now, setNow] = useState(Date.now())
  const [copied, setCopied] = useState(false)
  const debounced = useDebounced(text, 120)

  useEffect(() => {
    if (!ready) return
    let live = true
    setRevealed(null)
    if (!debounced) { setView(null); setViewFor(''); return }
    api.Restore(debounced)
      .then((v) => { if (live) { setView(v); setViewFor(debounced); setError('') } })
      .catch((e) => { if (live) { setError(errorText(e)); setView(null) } })
    return () => { live = false }
  }, [debounced, ready])

  useEffect(() => setCopied(false), [text])
  useEffect(() => onEvent('clipboard:cleared', () => {
    setClearsAt(null)
    toast({ kind: 'info', title: 'Clipboard cleared', sub: 'The restored text with real secrets is no longer on the clipboard.' })
  }), [toast])
  useEffect(() => {
    if (!clearsAt) return
    const t = setInterval(() => {
      setNow(Date.now())
      if (Date.now() > clearsAt + 1500) setClearsAt(null)
    }, 500)
    return () => clearInterval(t)
  }, [clearsAt])

  const fresh = view && viewFor === text
  const restored = view?.restored ?? []
  const problems = view?.problems ?? []
  const total = restored.reduce((n, r) => n + r.count, 0)

  const marks: Mark[] | null = useMemo(() => {
    if (!view?.segments) return null
    return view.segments.map((s) => {
      if (s.kind === 'text') return { text: s.text }
      if (s.kind === 'problem') return { text: s.text, cls: 'problem', id: 1000 + s.ref }
      return { text: s.source ?? '', cls: 'known', id: s.ref }
    })
  }, [view])

  const paste = async () => {
    const clip = await api.ReadClipboard()
    if (!clip) { toast({ kind: 'warn', title: 'The clipboard is empty.' }); return }
    setText(clip)
    editor.current?.focus()
  }
  const clear = () => { setText(''); editor.current?.focus() }
  const reveal = async () => {
    if (revealed) { setRevealed(null); return }
    try { setRevealed(await api.RevealRestored()) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const copy = async () => {
    if (!text) return
    try {
      const r = await api.CopyRestored(text)
      setCopied(true)
      onCopied()
      if (r.clearSeconds > 0) setClearsAt(Date.now() + r.clearSeconds * 1000)
      toast({
        kind: r.restored ? 'warn' : 'ok',
        title: r.restored ? `Copied with ${plural(r.restored, 'real secret')}` : 'Copied — there was nothing to restore',
        sub: r.restored ? (r.clearSeconds ? `Hidden from clipboard managers. The clipboard clears in ${r.clearSeconds}s.` : 'Hidden from clipboard managers.') : undefined,
      }, 5000)
    } catch (e) {
      toast({ kind: 'error', title: 'Nothing was copied', sub: errorText(e) })
    }
  }

  const handlers = useRef({ copy, paste, clear })
  handlers.current = { copy, paste, clear }
  useEffect(() => {
    register({ copy: () => handlers.current.copy(), paste: () => handlers.current.paste(), clear: () => handlers.current.clear() })
  }, [register])

  const empty = !text
  const left = clearsAt ? Math.max(0, Math.ceil((clearsAt - now) / 1000)) : 0

  return (
    <div className="content">
      <div className="work">
        <div className="panes">
          <section className="pane">
            <div className="pane-head">
              <span className="title">Agent output</span>
              {fresh && total > 0 && <span className="badge safe">{plural(restored.length, 'placeholder')}</span>}
              <span className="meta">{empty ? '' : `${lines(text)} lines`}</span>
              <div className="right">
                {!empty && <button className="btn sm ghost" onClick={clear}><IconEraser size={13} /> Clear</button>}
              </div>
            </div>
            <div className="pane-body">
              <HighlightEditor ref={editor} label="Agent output" value={text} onChange={setText} marks={fresh ? marks : null} hot={hot} autoFocus />
              {empty && (
                <div className="empty">
                  <div className="glyph"><IconRestore size={24} /></div>
                  <h3>Paste the agent's reply</h3>
                  <p>Every Rmask placeholder whose mapping is in your vault is put back. Everything the agent changed around it stays as it is.</p>
                  <button className="btn" onClick={paste}><IconClipboard size={14} /> Paste <span className="kbd">⌘V</span></button>
                </div>
              )}
            </div>
          </section>

          <section className="pane real">
            <div className="pane-head">
              <span className="title">Restored</span>
              {fresh && total > 0 && <span className="badge real"><IconLock size={11} /> Contains real secrets</span>}
              <div className="right">
                {fresh && total > 0 && (
                  <button className="btn sm ghost" onClick={reveal} title={revealed ? 'Hide values' : 'Show the real values'}>
                    {revealed ? <><IconEyeOff size={13} /> Hide values</> : <><IconEye size={13} /> Reveal values</>}
                  </button>
                )}
              </div>
            </div>
            <div className="pane-body">
              {error ? (
                <div className="empty quiet"><div className="glyph"><IconAlert size={22} /></div><p>{error}</p></div>
              ) : fresh && view ? (
                <>
                  {total === 0 && problems.length === 0 && (
                    <div className="banner info float-banner"><IconInfo size={15} /><div className="grow">No Rmask placeholders in this text — nothing to restore.</div></div>
                  )}
                  <pre className="code" style={total === 0 && problems.length === 0 ? { paddingTop: 56 } : undefined}>
                    {(view.segments ?? []).map((s, i) => {
                      if (s.kind === 'text') return <span key={i}>{s.text}</span>
                      if (s.kind === 'problem') {
                        const p = problems[s.ref]
                        return <span key={i} className={'chip problem' + (hot === 1000 + s.ref ? ' hot' : '')} title={reasons[p.reason].title}
                          onMouseEnter={() => setHot(1000 + s.ref)} onMouseLeave={() => setHot(null)}>{s.text}</span>
                      }
                      const r = restored[s.ref]
                      const v = revealed?.[r.placeholder]
                      return (
                        <span key={i} className={'chip real' + (hot === s.ref ? ' hot' : '')} title={`${r.placeholder}${r.field ? ' · ' + r.field : ''}`}
                          onMouseEnter={() => setHot(s.ref)} onMouseLeave={() => setHot(null)}>
                          {v ?? `••• ${r.field || r.kind} •••`}
                        </span>
                      )
                    })}
                  </pre>
                </>
              ) : (
                <div className="empty quiet">
                  {text ? <IconSpinner size={20} /> : <>
                    <div className="glyph"><IconLock size={22} /></div>
                    <p>The restored text appears here. Real values stay hidden until you reveal them, and are only copied on request.</p>
                  </>}
                </div>
              )}
            </div>
          </section>
        </div>

        <div className="actionbar">
          <div className="status">
            {empty ? <><span>Paste the agent's reply to restore it</span><Kbd>⌘V</Kbd></>
              : !fresh ? <><IconSpinner size={14} /><span>Looking up placeholders…</span></>
              : total === 0 && problems.length === 0 ? <><IconInfo size={15} /><span>No placeholders found.</span></>
              : <>
                  {problems.length ? <IconAlert size={15} className="bad" /> : <IconCheck size={15} className="ok" />}
                  <span>
                    <b>{plural(total, 'placeholder')}</b> restored
                    {problems.length > 0 && <> · <span className="bad">{problems.reduce((n, p) => n + p.count, 0)} left as written</span></>}
                    {left > 0 && <> · clipboard clears in {left}s</>}
                  </span>
                </>}
          </div>
          <div className="spacer" />
          <button className={'btn primary real' + (copied ? ' done' : '')} disabled={!ready || empty || !fresh} onClick={copy}>
            {copied ? <IconCheck size={14} /> : <IconCopy size={14} />}
            {copied ? 'Copied' : 'Copy restored'} <kbd>⌘↵</kbd>
          </button>
        </div>
      </div>

      <aside className="inspector">
        <div className="inspector-scroll">
          <div className="summary">
            <div className="stat real"><div className="n">{total}</div><div className="l">restored</div></div>
            <div className="stat"><div className="n">{restored.length}</div><div className="l">distinct</div></div>
            <div className={'stat' + (problems.length ? ' warn' : '')}><div className="n">{problems.reduce((n, p) => n + p.count, 0)}</div><div className="l">not restored</div></div>
          </div>

          {problems.length > 0 && <>
            <div className="section-title">Needs attention <span className="n">{problems.length}</span></div>
            {problems.map((p, i) => (
              <div key={i} className={'item' + (hot === 1000 + i ? ' hot' : '')} onMouseEnter={() => setHot(1000 + i)} onMouseLeave={() => setHot(null)}>
                <IconAlert size={15} className="bad" />
                <div className="item-main">
                  <div className="item-top"><b style={{ fontSize: 12 }}>{reasons[p.reason].title}</b>{p.count > 1 && <span className="item-count">×{p.count}</span>}</div>
                  <div className="item-ph" style={{ color: 'var(--danger)' }}>{p.text}</div>
                  <div className="item-note">{reasons[p.reason].body}</div>
                </div>
              </div>
            ))}
          </>}

          <div className="section-title">Restored <span className="n">{restored.length}</span></div>
          {restored.length === 0 && <div className="item-note" style={{ padding: '0 2px' }}>{empty ? 'Placeholders found in the reply are listed here.' : 'None of the placeholders are in the vault.'}</div>}
          {restored.map((r, i) => (
            <div key={r.placeholder} className={'item' + (hot === i ? ' hot' : '')} onMouseEnter={() => setHot(i)} onMouseLeave={() => setHot(null)}>
              <IconCheck size={15} className="ok" />
              <div className="item-main">
                <div className="item-top">
                  <span className={'kind ' + r.kind}>{r.kind.replace('_', ' ')}</span>
                  <span className="item-field">{r.field || '—'}</span>
                  {r.count > 1 && <span className="item-count">×{r.count}</span>}
                </div>
                <div className="item-ph">{r.placeholder}</div>
                <div className="item-meta"><span>{r.hint}</span></div>
                {r.review && <div className="item-note" style={{ color: 'var(--secret)' }}>The value has quotes, backslashes or spaces — check its quoting if the agent moved it into another format.</div>}
              </div>
            </div>
          ))}

          <div className="section-title">How restore works</div>
          <div className="item-note" style={{ padding: '0 2px' }}>
            Only exact placeholders are restored, in any letter case. Anything else — renamed fields, new lines, reformatted files — is kept exactly as the agent wrote it. Nothing is guessed.
          </div>
        </div>
      </aside>
    </div>
  )
}
