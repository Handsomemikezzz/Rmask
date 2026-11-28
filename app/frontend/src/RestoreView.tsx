import { useEffect, useMemo, useRef, useState } from 'react'
import { api, onEvent, RestoreView as RV } from './api'
import { useI18n } from './i18n'
import { IconAlert, IconCheck, IconCopy, IconEye, IconEyeOff, IconSpinner, IconSwap } from './icons'
import { EditorHandle, HighlightEditor, Mark, useDebounced, useToast } from './ui'

type Props = {
  tabs: React.ReactNode
  text: string
  setText: (s: string) => void
  ready: boolean
  register: (handlers: { copy?: () => void; paste?: () => void; clear?: () => void }) => void
}

// Restore: the agent's reply on the left, the text with real values on the
// right. Real values stay hidden until shown; placeholders that can't be
// restored are marked in red and left as written.
export function RestoreView({ tabs, text, setText, ready, register }: Props) {
  const toast = useToast()
  const { t: tr, err: errorText } = useI18n()
  const t = tr.restore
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
  }, [debounced, ready, errorText])

  useEffect(() => setCopied(false), [text])
  useEffect(() => onEvent('clipboard:cleared', () => {
    setClearsAt(null)
    toast({ kind: 'info', title: t.clipboardCleared, sub: t.clipboardClearedSub })
  }), [toast, t])
  useEffect(() => {
    if (!clearsAt) return
    const id = setInterval(() => {
      setNow(Date.now())
      if (Date.now() > clearsAt + 1500) setClearsAt(null)
    }, 500)
    return () => clearInterval(id)
  }, [clearsAt])

  const fresh = !!view && viewFor === text
  const restored = view?.restored ?? []
  const problems = view?.problems ?? []
  const total = restored.reduce((n, r) => n + r.count, 0)
  const left = problems.reduce((n, p) => n + p.count, 0)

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
    if (!clip) { toast({ kind: 'warn', title: tr.common.clipboardEmpty }); return }
    setText(clip)
    editor.current?.focus()
  }
  const clear = () => { setText(''); editor.current?.focus() }
  const reveal = async () => {
    if (revealed) { setRevealed(null); return }
    try { setRevealed(await api.RevealRestored()) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const copy = async () => {
    if (!text || !fresh) return
    try {
      const r = await api.CopyRestored(text)
      setCopied(true)
      if (r.clearSeconds > 0) setClearsAt(Date.now() + r.clearSeconds * 1000)
      toast({
        kind: r.restored ? 'warn' : 'ok',
        title: r.restored ? t.copiedSecrets(r.restored) : t.copiedNothing,
        sub: r.restored ? (r.clearSeconds ? t.hiddenClears(r.clearSeconds) : t.hidden) : undefined,
      }, 5000)
    } catch (e) {
      toast({ kind: 'error', title: tr.common.nothingCopied, sub: errorText(e) })
    }
  }

  const handlers = useRef({ copy, paste, clear })
  handlers.current = { copy, paste, clear }
  useEffect(() => {
    register({ copy: () => handlers.current.copy(), paste: () => handlers.current.paste(), clear: () => handlers.current.clear() })
  }, [register])

  const secs = clearsAt ? Math.max(0, Math.ceil((clearsAt - now) / 1000)) : 0

  return (
    <div className="workspace">
      <div className="col">
        {tabs}
        <section className="card">
          <HighlightEditor ref={editor} label={tr.shell.titles.restore[0]} placeholder={t.input}
            value={text} onChange={setText} marks={fresh ? marks : null} hot={hot} autoFocus />
        </section>
      </div>

      <div className="gutter" aria-hidden="true"><IconSwap size={16} /></div>

      <div className="col">
        <div className="tabs-space" />
        <section className={'card out real' + (total > 0 ? ' has-real' : '')}>
          <div className="out-actions">
            {fresh && total > 0 && (
              <button className="icon-btn" onClick={reveal} title={revealed ? t.hide : t.reveal} aria-label={revealed ? t.hide : t.reveal}>
                {revealed ? <IconEyeOff size={14} /> : <IconEye size={14} />}
              </button>
            )}
            <button className={'copy real' + (copied ? ' done' : '')} disabled={!ready || !text || !fresh} onClick={copy} title="⌘↵">
              {copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
              {copied ? tr.common.copied : t.copy}
            </button>
          </div>

          {error ? (
            <div className="out-note bad"><IconAlert size={16} /><div>{error}</div></div>
          ) : !text ? (
            <div className="out-note">{t.output}</div>
          ) : !fresh || !view ? (
            <div className="out-note"><IconSpinner size={16} /></div>
          ) : (
            <pre className="code">
              <span className={'copy-space' + (total > 0 ? ' wide' : '')} />
              {(view.segments ?? []).map((s, i) => {
                if (s.kind === 'text') return <span key={i}>{s.text}</span>
                if (s.kind === 'problem') {
                  const p = problems[s.ref]
                  const why = t.reasons[p.reason]
                  return <span key={i} className={'chip problem' + (hot === 1000 + s.ref ? ' hot' : '')}
                    title={why ? `${why.title}: ${why.body}` : p.reason}
                    onMouseEnter={() => setHot(1000 + s.ref)} onMouseLeave={() => setHot(null)}>{s.text}</span>
                }
                const r = restored[s.ref]
                const v = revealed?.[r.placeholder]
                const title = [r.placeholder, r.field, r.review ? t.review : ''].filter(Boolean).join(' · ')
                return (
                  <span key={i} className={'chip real' + (hot === s.ref ? ' hot' : '')} title={title}
                    onMouseEnter={() => setHot(s.ref)} onMouseLeave={() => setHot(null)}>
                    {v ?? `••• ${r.field || tr.kinds[r.kind] || r.kind} •••`}
                  </span>
                )
              })}
            </pre>
          )}

          {fresh && !error && (
            <div className={'out-foot' + (left ? ' bad' : '')}>
              {left > 0 && <IconAlert size={12} />}
              {[
                total > 0 ? t.footer(total) : '',
                left > 0 ? t.footerProblems(left) : '',
                total === 0 && left === 0 ? t.footerNone : '',
                secs > 0 ? t.clears(secs) : '',
              ].filter(Boolean).join(' · ')}
            </div>
          )}
        </section>
      </div>
    </div>
  )
}
