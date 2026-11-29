import { useEffect, useMemo, useState } from 'react'
import { Analysis, api } from './api'
import { useI18n } from './i18n'
import { HighlightEditor, Mark, useDebounced } from './ui'

/**
 * "Try it": type a sample and see what the current rules would do to it. The
 * text lives only in this component's state; Preview has no side effects on
 * the Go side either.
 */
export function Playground({ version, active }: { version: number; active: boolean }) {
  const { t: tr, err } = useI18n()
  const t = tr.settings
  const [text, setText] = useState('')
  const [res, setRes] = useState<{ text: string; a: Analysis } | null>(null)
  const [error, setError] = useState('')
  const [open, setOpen] = useState(false)
  const debounced = useDebounced(text, 250)

  // runs again when the text changes or when the backend's rules did
  useEffect(() => {
    if (!active) return
    if (!debounced) { setRes(null); setError(''); return }
    let live = true
    api.Preview(debounced)
      .then((a) => { if (live) { setRes({ text: debounced, a }); setError('') } })
      .catch((e) => { if (live) { setRes(null); setError(err(e)) } })
    return () => { live = false }
  }, [debounced, version, active, err])

  const fresh = res && res.text === text ? res.a : null
  const items = fresh?.items ?? []
  const masked = items.filter((i) => i.selected).length
  const marks: Mark[] | null = useMemo(() => {
    if (!fresh?.input) return null
    return fresh.input.map((s) => s.item < 0 ? { text: s.text } : { text: s.text, cls: fresh.items![s.item].selected ? 'secret' : 'suggest', id: s.item })
  }, [fresh])

  const long = !!fresh && (fresh.output.length > 110 || fresh.output.includes('\n'))

  return (
    <div className="st-pg">
      <div className="st-pg-edit">
        <HighlightEditor label={t.tryLabel} placeholder={t.tryPlaceholder} value={text} onChange={setText} marks={marks} />
      </div>
      {(fresh || error) && (
        <div className={'st-pg-sum' + (error ? ' bad' : '')} role="status">
          {error || t.summary(masked, items.length - masked)}
        </div>
      )}
      {fresh && fresh.output && (
        <div className="st-pg-outwrap">
          <div className={'st-pg-out' + (long && !open ? ' clamp' : '')} aria-label={t.outputLabel}>
            {(fresh.masked ?? []).length
              ? fresh.masked!.map((s, i) => s.item < 0
                ? <span key={i}>{s.text}</span>
                : <span key={i} className={'chip ' + (fresh.items![s.item].selected ? 'ph' : 'suggest')}>{s.text}</span>)
              : fresh.output}
          </div>
          {long && <button type="button" className="st-link" onClick={() => setOpen(!open)}>{open ? t.collapse : t.expand}</button>}
        </div>
      )}
    </div>
  )
}
