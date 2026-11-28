import { useEffect, useMemo, useRef, useState } from 'react'
import { api, Analysis, Item } from './api'
import { useI18n } from './i18n'
import { IconAlert, IconCheck, IconCopy, IconSpinner, IconSwap } from './icons'
import { EditorHandle, HighlightEditor, Mark, useDebounced, useToast } from './ui'

export type MaskState = {
  text: string
  ignore: string[]
  include: string[]
}

type Props = {
  tabs: React.ReactNode
  state: MaskState
  setState: (s: MaskState) => void
  ready: boolean
  goRestore: (text: string) => void
  register: (handlers: { copy?: () => void; paste?: () => void; clear?: () => void; maskSelection?: () => void }) => void
  vaultChanged: () => void
}

// Mask: the original on the left, the masked text on the right. A click on a
// highlight in the result keeps that value as written (or masks it again);
// ⌘M masks the selected text. Nothing is stored until Copy.
export function MaskView({ tabs, state, setState, ready, goRestore, register, vaultChanged }: Props) {
  const { text, ignore, include } = state
  const toast = useToast()
  const { t: tr, err: errorText } = useI18n()
  const t = tr.mask
  const editor = useRef<EditorHandle>(null)
  const [analysis, setAnalysis] = useState<Analysis | null>(null)
  const [analyzed, setAnalyzed] = useState('') // the text `analysis` is for
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const [copied, setCopied] = useState(false)
  const [hot, setHot] = useState<number | null>(null)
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
  }, [debounced, ignore, include, ready, errorText])

  useEffect(() => setCopied(false), [text, ignore, include])

  const items = analysis?.items ?? []
  const fresh = !!analysis && analyzed === text
  const selected = items.filter((i) => i.selected)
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
    if (it.selected) set({ ignore: [...ignore, it.value], include: include.filter((v) => v !== it.value) })
    else set({ ignore: ignore.filter((v) => v !== it.value), include: [...include, it.value] })
  }
  const addManual = (v: string) => {
    v = v.replace(/^\s+|\s+$/g, '')
    if (v.length < 2) { toast({ kind: 'warn', title: t.selectMore }); return }
    if (!text.includes(v)) { toast({ kind: 'warn', title: t.notInText }); return }
    set({ include: include.includes(v) ? include : [...include, v], ignore: ignore.filter((x) => x !== v) })
  }

  const paste = async () => {
    const clip = await api.ReadClipboard()
    if (!clip) { toast({ kind: 'warn', title: tr.common.clipboardEmpty }); return }
    setState({ text: clip, ignore: [], include: [] })
    editor.current?.focus()
  }
  const clear = () => {
    setState({ text: '', ignore: [], include: [] })
    api.Discard()
    editor.current?.focus()
  }
  const copy = async () => {
    if (!text || busy || error) return
    setBusy(true)
    try {
      const r = await api.CopyMasked(text, ignore, include)
      setAnalysis(r.analysis); setAnalyzed(text); setError('')
      setCopied(true)
      vaultChanged()
      const ev = r.evicted?.length ?? 0
      toast({
        kind: 'ok',
        title: t.copiedTitle(r.masked),
        sub: (r.added ? t.copiedAdded(r.added) : '') + (ev ? t.copiedEvicted(ev) : t.copiedNext),
      }, ev ? 6500 : 4200)
    } catch (e) {
      setError(errorText(e))
      toast({ kind: 'error', title: tr.common.nothingCopied, sub: errorText(e) }, 6000)
    } finally {
      setBusy(false)
    }
  }
  const maskSelection = () => {
    const s = editor.current?.selection()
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

  const chipTitle = (it: Item) => {
    if (it.selected) return t.chipMasked([tr.kinds[it.kind] ?? it.kind, it.field].filter(Boolean).join(' · '))
    return ignore.includes(it.value) ? t.chipKept : t.chipSuggest
  }

  return (
    <div className="workspace">
      <div className="col">
        {tabs}
        <section className="card">
          <HighlightEditor
            ref={editor}
            label={tr.shell.titles.mask[0]}
            placeholder={t.input}
            value={text}
            onChange={(v) => setState({ text: v, ignore: v ? ignore : [], include: v ? include : [] })}
            marks={fresh ? inputMarks : null}
            hot={hot}
            autoFocus
          />
        </section>
      </div>

      <div className="gutter" aria-hidden="true"><IconSwap size={16} /></div>

      <div className="col">
        <div className="tabs-space" />
        <section className="card out">
          <button className={'copy' + (copied ? ' done' : '')} disabled={!ready || !text || !!error || busy} onClick={copy} title="⌘↵">
            {busy ? <IconSpinner size={13} /> : copied ? <IconCheck size={13} /> : <IconCopy size={13} />}
            {copied ? tr.common.copied : t.copy}
          </button>

          {error ? (
            <div className="out-note bad"><IconAlert size={16} /><div><b>{t.failed}</b><br />{error}</div></div>
          ) : !text ? (
            <div className="out-note">{t.output}</div>
          ) : !fresh || !analysis ? (
            <div className="out-note"><IconSpinner size={16} /></div>
          ) : (
            <pre className="code">
              <span className="copy-space" />
              {(analysis.masked ?? []).map((s, i) => {
                if (s.item < 0) return <span key={i}>{s.text}</span>
                const it = analysis.items![s.item]
                const kind = it.selected ? 'ph' : ignore.includes(it.value) ? 'kept' : 'suggest'
                return (
                  <span key={i} className={`chip ${kind} click` + (hot === s.item ? ' hot' : '')} title={chipTitle(it)}
                    onClick={() => toggle(it)} onMouseEnter={() => setHot(s.item)} onMouseLeave={() => setHot(null)}>
                    {s.text}
                  </span>
                )
              })}
            </pre>
          )}

          {fresh && !error && (
            <div className="out-foot">
              {existing.length > 0
                ? <>{t.hasPlaceholders(existing.length)} <button className="link" onClick={() => goRestore(text)}>{t.restoreInstead}</button></>
                : selected.length ? t.footer(selected.length) : t.footerNone}
            </div>
          )}
        </section>
      </div>
    </div>
  )
}
