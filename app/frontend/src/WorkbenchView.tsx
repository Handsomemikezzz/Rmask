import { useEffect, useMemo, useRef, useState } from 'react'
import { api, Analysis, Item, onEvent, RestoreView as RV } from './api'
import { useI18n } from './i18n'
import {
  IconAlert,
  IconArrowRight,
  IconCheck,
  IconCopy,
  IconEye,
  IconEyeOff,
  IconSparkle,
  IconSpinner,
  IconTrash,
} from './icons'
import { EditorHandle, HighlightEditor, Mark, useDebounced, useToast } from './ui'

export const PLACEHOLDER_RE = /rmask_[a-z_]+_[0-9a-z]{8}/i

export type WorkbenchHandlers = {
  copy?: () => void
  paste?: () => void
  clear?: () => void
  maskSelection?: () => void
}

type Props = {
  mode: 'mask' | 'restore'
  onModeChange: (m: 'mask' | 'restore') => void
  text: string
  setText: (s: string) => void
  ignore: string[]
  setIgnore: (xs: string[]) => void
  include: string[]
  setInclude: (xs: string[]) => void
  ready: boolean
  register: (h: WorkbenchHandlers) => void
  vaultChanged: () => void
}

/**
 * Clean 2-pane transformer workbench separated by a slim directional gutter:
 *   Left:  input editor with header actions (Paste / Mask selection / Clear) and auto-mode detection
 *   Right: live output pane with header actions, interactive inspector strip, and compact ⌘1/⌘2 footer hints
 */
export function WorkbenchView({
  mode,
  onModeChange,
  text,
  setText,
  ignore,
  setIgnore,
  include,
  setInclude,
  ready,
  register,
  vaultChanged,
}: Props) {
  const { t: tr, err: errorText } = useI18n()
  const wb = tr.workbench
  const mt = tr.mask
  const rt = tr.restore
  const toast = useToast()
  const editor = useRef<EditorHandle>(null)

  const [selection, setSelection] = useState('')
  const [hot, setHot] = useState<number | null>(null)
  const [busy, setBusy] = useState(false)
  const [copiedInput, setCopiedInput] = useState(false)
  const [copiedMask, setCopiedMask] = useState(false)
  const [copiedRestore, setCopiedRestore] = useState(false)
  const inputCopyTimer = useRef<number | null>(null)

  // Mask state
  const [analysis, setAnalysis] = useState<Analysis | null>(null)
  const [analyzedFor, setAnalyzedFor] = useState('')
  const [maskError, setMaskError] = useState('')

  // Restore state
  const [view, setView] = useState<RV | null>(null)
  const [viewFor, setViewFor] = useState('')
  const [restoreError, setRestoreError] = useState('')
  const [revealed, setRevealed] = useState<Record<string, string> | null>(null)
  const [clearsAt, setClearsAt] = useState<number | null>(null)
  const [now, setNow] = useState(Date.now())

  const debounced = useDebounced(text, 130)

  // Clear stale highlights and copied states when inputs/mode change
  useEffect(() => { setHot(null) }, [mode])
  useEffect(() => {
    setCopiedInput(false)
    if (inputCopyTimer.current !== null) {
      window.clearTimeout(inputCopyTimer.current)
      inputCopyTimer.current = null
    }
  }, [text])
  useEffect(() => () => {
    if (inputCopyTimer.current !== null) window.clearTimeout(inputCopyTimer.current)
  }, [])
  useEffect(() => { setCopiedMask(false) }, [text, ignore, include])
  useEffect(() => { setCopiedRestore(false) }, [text])

  // Analyze in Mask mode (nothing is stored until Copy)
  useEffect(() => {
    if (!ready || mode !== 'mask') return
    let live = true
    if (!debounced) {
      setAnalysis(null)
      setAnalyzedFor('')
      setMaskError('')
      return
    }
    api.Analyze(debounced, ignore, include)
      .then((a) => { if (live) { setAnalysis(a); setAnalyzedFor(debounced); setMaskError('') } })
      .catch((e) => { if (live) { setAnalysis(null); setAnalyzedFor(debounced); setMaskError(errorText(e)) } })
    return () => { live = false }
  }, [debounced, ignore, include, ready, mode, errorText])

  // Restore preview in Restore mode (real values stay on the Go side until revealed)
  useEffect(() => {
    if (!ready || mode !== 'restore') return
    let live = true
    setRevealed(null)
    if (!debounced) {
      setView(null)
      setViewFor('')
      setRestoreError('')
      return
    }
    api.Restore(debounced)
      .then((v) => { if (live) { setView(v); setViewFor(debounced); setRestoreError('') } })
      .catch((e) => { if (live) { setView(null); setViewFor(debounced); setRestoreError(errorText(e)) } })
    return () => { live = false }
  }, [debounced, ready, mode, errorText])

  // Clipboard auto-clear event & countdown
  useEffect(() => onEvent('clipboard:cleared', () => {
    setClearsAt(null)
    toast({ kind: 'info', title: rt.clipboardCleared, sub: rt.clipboardClearedSub })
  }), [toast, rt])
  useEffect(() => {
    if (!clearsAt) return
    const id = setInterval(() => {
      setNow(Date.now())
      if (Date.now() > clearsAt + 1500) setClearsAt(null)
    }, 500)
    return () => clearInterval(id)
  }, [clearsAt])

  const freshMask = mode === 'mask' && !!analysis && analyzedFor === text
  const freshRestore = mode === 'restore' && !!view && viewFor === text

  const items = analysis?.items ?? []
  const selected = useMemo(() => items.filter((i) => i.selected), [items])
  const suggestions = useMemo(() => items.filter((i) => !i.selected && !ignore.includes(i.value)), [items, ignore])
  const existing = analysis?.existing ?? []

  const restored = view?.restored ?? []
  const problems = view?.problems ?? []
  const totalRestored = restored.reduce((n, r) => n + r.count, 0)
  const totalProblems = problems.reduce((n, p) => n + p.count, 0)

  const inputMarks: Mark[] | null = useMemo(() => {
    if (mode === 'mask') {
      if (!freshMask || !analysis?.input) return null
      return analysis.input.map((s) => {
        if (s.item < 0) return { text: s.text }
        const it = analysis.items![s.item]
        const cls = it.selected ? 'secret' : ignore.includes(it.value) ? 'ignored' : 'suggest'
        return { text: s.text, cls, id: s.item }
      })
    }
    if (!freshRestore || !view?.segments) return null
    return view.segments.map((s) => {
      if (s.kind === 'text') return { text: s.text }
      if (s.kind === 'problem') return { text: s.text, cls: 'problem', id: 1000 + s.ref }
      return { text: s.source ?? '', cls: 'known', id: s.ref }
    })
  }, [mode, freshMask, analysis, ignore, freshRestore, view])

  const lineCount = text ? text.split('\n').length : 0
  const hasPlaceholdersInText = PLACEHOLDER_RE.test(text)
  const hasOverrides = ignore.length > 0 || include.length > 0
  const secs = clearsAt ? Math.max(0, Math.ceil((clearsAt - now) / 1000)) : 0
  const canManualMask = mode === 'mask' && selection.trim().length >= 2

  const toggleItem = (it: Item) => {
    if (it.selected) {
      setIgnore([...ignore, it.value])
      setInclude(include.filter((v) => v !== it.value))
    } else {
      setIgnore(ignore.filter((v) => v !== it.value))
      setInclude(include.includes(it.value) ? include : [...include, it.value])
    }
  }

  const resetOverrides = () => {
    setIgnore([])
    setInclude([])
  }

  const addManual = (raw: string) => {
    const v = raw.replace(/^\s+|\s+$/g, '')
    if (v.length < 2) { toast({ kind: 'warn', title: mt.selectMore }); return }
    if (!text.includes(v)) { toast({ kind: 'warn', title: mt.notInText }); return }
    if (!include.includes(v)) setInclude([...include, v])
    setIgnore(ignore.filter((x) => x !== v))
    if (mode !== 'mask') onModeChange('mask')
  }

  const paste = async () => {
    const clip = await api.ReadClipboard()
    if (!clip) { toast({ kind: 'warn', title: tr.common.clipboardEmpty }); return }
    setText(clip)
    setIgnore([])
    setInclude([])
    onModeChange(PLACEHOLDER_RE.test(clip) ? 'restore' : 'mask')
    editor.current?.focus()
  }

  const copyInput = async () => {
    if (!text) return
    try {
      await api.CopyText(text)
      setCopiedInput(true)
      if (inputCopyTimer.current !== null) window.clearTimeout(inputCopyTimer.current)
      inputCopyTimer.current = window.setTimeout(() => {
        setCopiedInput(false)
        inputCopyTimer.current = null
      }, 1500)
    } catch (e) {
      toast({ kind: 'error', title: tr.common.nothingCopied, sub: errorText(e) })
    }
  }

  const clear = () => {
    setText('')
    setIgnore([])
    setInclude([])
    setSelection('')
    setRevealed(null)
    api.Discard().catch(() => {})
    editor.current?.focus()
  }

  const copyMask = async () => {
    if (!text || busy || maskError) return
    setBusy(true)
    try {
      const r = await api.CopyMasked(text, ignore, include)
      setAnalysis(r.analysis)
      setAnalyzedFor(text)
      setMaskError('')
      setCopiedMask(true)
      vaultChanged()
      const ev = r.evicted?.length ?? 0
      toast({
        kind: 'ok',
        title: mt.copiedTitle(r.masked),
        sub: (r.added ? mt.copiedAdded(r.added) : '') + (ev ? mt.copiedEvicted(ev) : mt.copiedNext),
      }, ev ? 6500 : 4200)
    } catch (e) {
      setMaskError(errorText(e))
      toast({ kind: 'error', title: tr.common.nothingCopied, sub: errorText(e) }, 6000)
    } finally {
      setBusy(false)
    }
  }

  const copyRestore = async () => {
    if (!text || !freshRestore || busy || restoreError) return
    setBusy(true)
    try {
      const r = await api.CopyRestored(text)
      setCopiedRestore(true)
      if (r.clearSeconds > 0) setClearsAt(Date.now() + r.clearSeconds * 1000)
      toast({
        kind: r.restored ? 'warn' : 'ok',
        title: r.restored ? rt.copiedSecrets(r.restored) : rt.copiedNothing,
        sub: r.restored ? (r.clearSeconds ? rt.hiddenClears(r.clearSeconds) : rt.hidden) : undefined,
      }, 5000)
    } catch (e) {
      toast({ kind: 'error', title: tr.common.nothingCopied, sub: errorText(e) })
    } finally {
      setBusy(false)
    }
  }

  const reveal = async () => {
    if (revealed) { setRevealed(null); return }
    try { setRevealed(await api.RevealRestored()) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }

  const maskSelection = () => {
    const s = editor.current?.selection() || selection
    if (s) addManual(s)
  }

  const handlersRef = useRef({ copyMask, copyRestore, paste, clear, maskSelection, mode })
  handlersRef.current = { copyMask, copyRestore, paste, clear, maskSelection, mode }
  useEffect(() => {
    register({
      copy: () => (handlersRef.current.mode === 'mask' ? handlersRef.current.copyMask() : handlersRef.current.copyRestore()),
      paste: () => handlersRef.current.paste(),
      clear: () => handlersRef.current.clear(),
      maskSelection: () => handlersRef.current.maskSelection(),
    })
  }, [register])

  const chipTitle = (it: Item) => {
    if (it.selected) return mt.chipMasked([tr.kinds[it.kind] ?? it.kind, it.field].filter(Boolean).join(' · '))
    return ignore.includes(it.value) ? mt.chipKept : mt.chipSuggest
  }

  const isMask = mode === 'mask'
  const showMaskInspector = isMask && freshMask && !maskError && items.length > 0
  const showRestoreProblems = !isMask && freshRestore && !restoreError && problems.length > 0

  return (
    <div className="wb">
      {/* Left: Shared Input Pane */}
      <section className="pane" aria-label={wb.inputTitle}>
        <header className="pane-head">
          <div className="pane-title-wrap">
            <span className="pane-title">{wb.inputTitle}</span>
            {text && (
              <span className="pane-meta">
                {tr.common.lines(lineCount)} · {wb.chars(text.length)}
              </span>
            )}
          </div>
          <div className="pane-tools">
            {canManualMask && (
              <button
                type="button"
                className="btn sm soft-accent"
                onClick={maskSelection}
                title="⌘M"
              >
                <IconSparkle size={13} />
                <span>{wb.maskSelBtn}</span>
              </button>
            )}
            <button
              type="button"
              className="btn sm ghost"
              disabled={!text}
              onClick={copyInput}
              title={wb.copyInputBtn}
            >
              {copiedInput ? <IconCheck size={13} /> : <IconCopy size={13} />}
              <span>{copiedInput ? tr.common.copied : wb.copyInputBtn}</span>
            </button>
            <button
              type="button"
              className="btn sm ghost"
              disabled={!text}
              onClick={clear}
              title={`${wb.clearBtn} (⌘K)`}
            >
              <IconTrash size={13} />
              <span>{wb.clearBtn}</span>
            </button>
          </div>
        </header>

        <div className="pane-body">
          <HighlightEditor
            ref={editor}
            label={wb.inputTitle}
            placeholder={wb.unifiedInput}
            value={text}
            onChange={(v) => {
              const wasEmpty = !text
              setText(v)
              if (!v) {
                setIgnore([])
                setInclude([])
                setSelection('')
              } else if (wasEmpty) {
                onModeChange(PLACEHOLDER_RE.test(v) ? 'restore' : 'mask')
              }
            }}
            onSelect={setSelection}
            marks={inputMarks}
            hot={hot}
            autoFocus
          />
        </div>

        <footer className="pane-foot">
          {isMask && existing.length > 0 ? (
            <span className="foot-hint">
              {mt.hasPlaceholders(existing.length)}
              <button type="button" className="link" onClick={() => onModeChange('restore')}>
                {mt.restoreInstead}
              </button>
            </span>
          ) : !isMask && freshRestore && text && totalRestored === 0 && totalProblems === 0 ? (
            <span className="foot-hint">
              {wb.autoMaskHint}
              <button type="button" className="link" onClick={() => onModeChange('mask')}>
                {wb.switchToMask}
              </button>
            </span>
          ) : hasPlaceholdersInText && isMask ? (
            <span className="foot-hint">{wb.autoRestoreHint}</span>
          ) : (
            <span className="foot-hint">
              {isMask
                ? (freshMask && selected.length > 0 ? wb.maskSelTip : mt.footerNone)
                : rt.footerNone}
            </span>
          )}

          <div className="kbd-switch" role="group" aria-label="Mode shortcuts">
            <button
              type="button"
              className={'kbd-opt mask' + (isMask ? ' on' : '')}
              aria-pressed={isMask}
              onClick={() => onModeChange('mask')}
              title={`${wb.actionMask} (⌘1)`}
            >
              <kbd>⌘1</kbd>
              <span>{wb.actionMask}</span>
            </button>
            <span className="kbd-sep" aria-hidden="true">·</span>
            <button
              type="button"
              className={'kbd-opt restore' + (!isMask ? ' on' : '')}
              aria-pressed={!isMask}
              onClick={() => onModeChange('restore')}
              title={`${wb.actionRestore} (⌘2)`}
            >
              <kbd>⌘2</kbd>
              <span>{wb.actionRestore}</span>
            </button>
          </div>
        </footer>
      </section>

      {/* Slim Directional Gutter */}
      <div className="wb-gutter" aria-hidden="true">
        <IconArrowRight size={15} />
      </div>

      {/* Right: Output Pane + Inspector Strip */}
      <section className={'pane pane-out' + (!isMask && totalRestored > 0 ? ' has-real' : '')} aria-label={wb.outputTitle}>
        <header className="pane-head">
          <div className="pane-title-wrap">
            <span className="pane-title">{wb.outputTitle}</span>
            {text && isMask && freshMask && !maskError && (
              <>
                <span className={'badge ' + (selected.length > 0 ? 'safe' : 'neutral')}>
                  {wb.modeMaskedBadge(selected.length)}
                </span>
                {suggestions.length > 0 && <span className="badge suggest">{wb.suggestBadge(suggestions.length)}</span>}
              </>
            )}
            {text && !isMask && freshRestore && !restoreError && (
              <>
                <span className={'badge ' + (totalRestored > 0 ? 'real' : 'neutral')}>
                  {wb.modeRestoredBadge(totalRestored)}
                </span>
                {totalProblems > 0 && <span className="badge danger">{wb.problemBadge(totalProblems)}</span>}
              </>
            )}
          </div>
          <div className="pane-tools">
            {!isMask && freshRestore && totalRestored > 0 && (
              <button
                type="button"
                className="btn sm ghost"
                onClick={reveal}
                title={revealed ? rt.hide : rt.reveal}
              >
                {revealed ? <IconEyeOff size={13} /> : <IconEye size={13} />}
                <span>{revealed ? wb.hideBtn : wb.revealBtn}</span>
              </button>
            )}
            {!text ? (
              <button
                type="button"
                className="btn sm cta-mask"
                disabled
                title="⌘↵"
              >
                <IconCopy size={13} />
                <span>{wb.copyBtn}</span>
              </button>
            ) : isMask ? (
              <button
                type="button"
                className={'btn sm cta-mask' + (copiedMask ? ' done' : '')}
                disabled={!ready || !text || !freshMask || !!maskError || busy}
                onClick={copyMask}
                title="⌘↵"
              >
                {busy ? <IconSpinner size={13} /> : copiedMask ? <IconCheck size={13} /> : <IconCopy size={13} />}
                <span>{copiedMask ? tr.common.copied : wb.copyMaskedBtn}</span>
              </button>
            ) : (
              <button
                type="button"
                className={'btn sm ' + (totalRestored > 0 ? 'cta-real' : 'cta-mask') + (copiedRestore ? ' done' : '')}
                disabled={!ready || !text || !freshRestore || !!restoreError || busy}
                onClick={copyRestore}
                title="⌘↵"
              >
                {busy ? <IconSpinner size={13} /> : copiedRestore ? <IconCheck size={13} /> : <IconCopy size={13} />}
                <span>{copiedRestore ? tr.common.copied : wb.copyRestoredBtn}</span>
              </button>
            )}
          </div>
        </header>

        <div className="pane-body">
          {isMask ? (
            maskError ? (
              <div className="out-note bad"><IconAlert size={16} /><div><b>{mt.failed}</b><br />{maskError}</div></div>
            ) : !text ? (
              <div className="out-empty">{wb.unifiedOutput}</div>
            ) : !freshMask || !analysis ? (
              <div className="out-note"><IconSpinner size={16} /></div>
            ) : (
              <pre className="code plain">
                {(analysis.masked ?? []).map((s, i) => {
                  if (s.item < 0) return <span key={i}>{s.text}</span>
                  const it = analysis.items![s.item]
                  const kind = it.selected ? 'ph' : ignore.includes(it.value) ? 'kept' : 'suggest'
                  return (
                    <span
                      key={i}
                      className={`chip ${kind} click` + (hot === s.item ? ' hot' : '')}
                      title={chipTitle(it)}
                      onClick={() => toggleItem(it)}
                      onMouseEnter={() => setHot(s.item)}
                      onMouseLeave={() => setHot(null)}
                    >
                      {s.text}
                    </span>
                  )
                })}
              </pre>
            )
          ) : (
            restoreError ? (
              <div className="out-note bad"><IconAlert size={16} /><div>{restoreError}</div></div>
            ) : !text ? (
              <div className="out-empty">{wb.unifiedOutput}</div>
            ) : !freshRestore || !view ? (
              <div className="out-note"><IconSpinner size={16} /></div>
            ) : (
              <pre className="code plain">
                {(view.segments ?? []).map((s, i) => {
                  if (s.kind === 'text') return <span key={i}>{s.text}</span>
                  if (s.kind === 'problem') {
                    const p = problems[s.ref]
                    const why = rt.reasons[p.reason]
                    return (
                      <span
                        key={i}
                        className={'chip problem' + (hot === 1000 + s.ref ? ' hot' : '')}
                        title={why ? `${why.title}: ${why.body}` : p.reason}
                        onMouseEnter={() => setHot(1000 + s.ref)}
                        onMouseLeave={() => setHot(null)}
                      >
                        {s.text}
                      </span>
                    )
                  }
                  const r = restored[s.ref]
                  const v = revealed?.[r.placeholder]
                  const title = [r.placeholder, r.field, r.review ? rt.review : ''].filter(Boolean).join(' · ')
                  return (
                    <span
                      key={i}
                      className={'chip real' + (hot === s.ref ? ' hot' : '')}
                      title={title}
                      onMouseEnter={() => setHot(s.ref)}
                      onMouseLeave={() => setHot(null)}
                    >
                      {v ?? `••• ${r.field || tr.kinds[r.kind] || r.kind} •••`}
                    </span>
                  )
                })}
              </pre>
            )
          )}
        </div>

        {/* Interactive Inspector Strip */}
        {showMaskInspector && (
          <div className="wb-inspector">
            <div className="wb-insp-head">
              <span>{wb.detectedItems}</span>
              {hasOverrides && (
                <button type="button" className="st-link" onClick={resetOverrides}>
                  {wb.resetOverrides}
                </button>
              )}
            </div>
            <div className="wb-insp-list">
              {items.map((it, idx) => {
                const state = it.selected ? 'masked' : ignore.includes(it.value) ? 'kept' : 'suggest'
                const glyph = state === 'masked' ? '✓' : state === 'kept' ? '–' : '+'
                const label = tr.kinds[it.kind] ?? it.kind
                const meta = it.hint || it.field
                return (
                  <button
                    key={`${it.value}-${state}-${idx}`}
                    type="button"
                    className={`det-pill ${state}` + (hot === idx ? ' hot' : '')}
                    title={chipTitle(it)}
                    onClick={() => toggleItem(it)}
                    onMouseEnter={() => setHot(idx)}
                    onMouseLeave={() => setHot(null)}
                  >
                    <span className={'st-dot ' + it.kind} aria-hidden="true" />
                    <span className="det-kind">{label}</span>
                    {meta && <span className="det-meta mono">{meta}</span>}
                    {it.count > 1 && <span className="det-count">×{it.count}</span>}
                    <span className="det-state" aria-hidden="true">{glyph}</span>
                  </button>
                )
              })}
            </div>
          </div>
        )}

        {showRestoreProblems && (
          <div className="wb-problems">
            <div className="wb-insp-head bad">
              <IconAlert size={12} />
              <span>{wb.problemItems}</span>
            </div>
            <div className="wb-prob-list">
              {problems.map((p, idx) => {
                const why = rt.reasons[p.reason]
                return (
                  <div
                    key={`${p.text}-${idx}`}
                    className={'prob-row' + (hot === 1000 + idx ? ' hot' : '')}
                    onMouseEnter={() => setHot(1000 + idx)}
                    onMouseLeave={() => setHot(null)}
                  >
                    <code className="prob-tok">{p.text}</code>
                    {p.count > 1 && <span className="det-count">×{p.count}</span>}
                    <span className="prob-why">
                      <b>{why?.title ?? p.reason}</b>
                      {why?.body ? ` — ${why.body}` : ''}
                    </span>
                  </div>
                )
              })}
            </div>
          </div>
        )}

        <footer className={'pane-foot' + (!isMask && totalProblems > 0 ? ' bad' : '')}>
          {isMask ? (
            <span className="foot-hint">
              {freshMask && !maskError
                ? (selected.length ? `${mt.footer(selected.length)} · ${wb.footerCommitNote}` : wb.footerCommitNote)
                : wb.footerCommitNote}
            </span>
          ) : (
            <span className="foot-hint">
              {freshRestore && !restoreError
                ? [
                    totalRestored > 0 ? rt.footer(totalRestored) : '',
                    totalProblems > 0 ? rt.footerProblems(totalProblems) : '',
                    totalRestored === 0 && totalProblems === 0 ? rt.footerNone : '',
                  ].filter(Boolean).join(' · ')
                : ''}
            </span>
          )}
          {!isMask && secs > 0 && (
            <span className="foot-countdown">{rt.clears(secs)}</span>
          )}
        </footer>
      </section>
    </div>
  )
}
