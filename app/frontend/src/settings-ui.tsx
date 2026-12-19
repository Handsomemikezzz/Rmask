import { forwardRef, useEffect, useImperativeHandle, useRef, useState } from 'react'
import { useT } from './i18n'
import { IconCheck, IconInfo, IconPlus, IconX } from './icons'

// Small controls for the Settings page. They use the page's tokens only, so
// they follow light and dark mode without any colour of their own.

/** A short hint behind a small ⓘ; shown on hover and on keyboard focus. */
export function InfoTip({ text }: { text: string }) {
  return (
    <span className="st-tip" tabIndex={0} role="note" aria-label={text} data-tip={text}>
      <IconInfo size={13} />
    </span>
  )
}

export function Switch({ on, onChange, label, disabled }: { on: boolean; onChange: (v: boolean) => void; label: string; disabled?: boolean }) {
  return (
    <button type="button" role="switch" aria-checked={on} aria-label={label} disabled={disabled}
      className={'st-switch' + (on ? ' on' : '')} onClick={() => onChange(!on)}>
      <span />
    </button>
  )
}

export type SegOption<T> = { value: T; label: string; disabled?: boolean; title?: string }

/** The segmented control. A disabled option stays focusable so its title can be read. */
export function Seg<T extends string | number>({ options, value, onChange, label, equal }: {
  options: SegOption<T>[]
  value: T | undefined
  onChange: (v: T) => void
  label: string
  equal?: boolean // equal-width segments, so stacked controls line up
}) {
  return (
    <div className={'seg' + (equal ? ' eq' : '')} role="radiogroup" aria-label={label}>
      {options.map((o) => (
        <button key={String(o.value)} type="button" role="radio" aria-checked={value === o.value}
          aria-disabled={o.disabled || undefined} title={o.title} data-label={o.label}
          className={(value === o.value ? 'on' : '') + (o.disabled ? ' off' : '')}
          onClick={() => { if (!o.disabled && value !== o.value) onChange(o.value) }}>
          {o.label}
        </button>
      ))}
    </div>
  )
}

/** A polished macOS-style custom dropdown with keyboard navigation and optional option icons. */
export function Select({ value, onChange, options, label, renderIcon }: {
  value: string
  onChange: (v: string) => void
  options: [string, string][]
  label: string
  renderIcon?: (value: string) => React.ReactNode
}) {
  const [open, setOpen] = useState(false)
  const [openUp, setOpenUp] = useState(false)
  const [active, setActive] = useState(0)
  const rootRef = useRef<HTMLSpanElement>(null)
  const btnRef = useRef<HTMLButtonElement>(null)
  const optRefs = useRef<(HTMLButtonElement | null)[]>([])

  const selectedIndex = Math.max(0, options.findIndex(([v]) => v === value))
  const currentLabel = options[selectedIndex]?.[1] ?? value

  const toggleOpen = () => {
    if (!open && btnRef.current) {
      const rect = btnRef.current.getBoundingClientRect()
      setOpenUp(rect.bottom + 240 > window.innerHeight && rect.top > 240)
      setActive(selectedIndex)
    }
    setOpen((v) => !v)
  }

  useEffect(() => {
    if (!open) return
    const onDocDown = (e: MouseEvent) => {
      if (rootRef.current && !rootRef.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', onDocDown)
    return () => document.removeEventListener('mousedown', onDocDown)
  }, [open])

  useEffect(() => {
    if (open) optRefs.current[active]?.focus()
  }, [open, active])

  const choose = (v: string) => {
    onChange(v)
    setOpen(false)
    btnRef.current?.focus()
  }

  const onMenuKey = (e: React.KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault()
      e.stopPropagation()
      setOpen(false)
      btnRef.current?.focus()
    } else if (e.key === 'ArrowDown') {
      e.preventDefault()
      setActive((i) => (i + 1) % options.length)
    } else if (e.key === 'ArrowUp') {
      e.preventDefault()
      setActive((i) => (i - 1 + options.length) % options.length)
    } else if (e.key === 'Home') {
      e.preventDefault()
      setActive(0)
    } else if (e.key === 'End') {
      e.preventDefault()
      setActive(options.length - 1)
    }
  }

  return (
    <span className="st-select" ref={rootRef}>
      <button
        ref={btnRef}
        type="button"
        className={'st-select-btn' + (open ? ' open' : '')}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-label={label}
        onClick={toggleOpen}
        onKeyDown={(e) => {
          if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
            e.preventDefault()
            if (!open) toggleOpen()
          } else if (e.key === 'Escape' && open) {
            e.preventDefault()
            e.stopPropagation()
            setOpen(false)
          }
        }}
      >
        {renderIcon?.(value)}
        <span className="st-select-text">{currentLabel}</span>
        <svg className={'st-select-chev' + (open ? ' open' : '')} width="12" height="12" viewBox="0 0 12 12" fill="none" stroke="currentColor" strokeWidth="1.5" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
          <path d="m3 4.5 3 3 3-3" />
        </svg>
      </button>
      {open && (
        <ul className={'st-menu' + (openUp ? ' up' : '')} role="listbox" aria-label={label} onKeyDown={onMenuKey}>
          {options.map(([v, l], i) => {
            const isSel = v === value
            return (
              <li key={v} role="presentation">
                <button
                  ref={(el) => { optRefs.current[i] = el }}
                  type="button"
                  role="option"
                  aria-selected={isSel}
                  className={'st-opt' + (isSel ? ' on' : '')}
                  onMouseEnter={() => setActive(i)}
                  onClick={() => choose(v)}
                >
                  {renderIcon?.(v)}
                  <span className="st-opt-text">{l}</span>
                  {isSel && <IconCheck size={12} className="st-opt-check" />}
                </button>
              </li>
            )
          })}
        </ul>
      )}
    </span>
  )
}

export const KindDot = ({ kind }: { kind: string }) => <span className={'st-dot ' + kind} aria-hidden="true" />

// ---- chips ----------------------------------------------------------------

export const byteLen = (s: string) => new TextEncoder().encode(s).length

/** `alice` → `al•••`: the first two characters, then a fixed number of dots. */
export function maskTerm(v: string) {
  const cs = Array.from(v)
  return cs.slice(0, cs.length <= 3 ? 1 : 2).join('') + '•••'
}

/** Text from a paste or the clipboard → separate entries. */
export const splitEntries = (s: string) => s.split(/[\n\r,，]/).map((x) => x.trim()).filter(Boolean)

export type ChipHandle = { addText(text: string): void }

type ChipProps = {
  values: string[]
  onChange: (next: string[]) => Promise<boolean> | void
  placeholder: string
  label: string
  masked?: boolean
  min: number // bytes
  max: number // bytes
  limit: number // entries
}

/**
 * Entries as chips with an input under them. Enter or the button adds; a paste
 * or a clipboard import with several lines or commas adds them all. A problem
 * shows under the input, never in a toast.
 */
export const ChipInput = forwardRef<ChipHandle, ChipProps>(function ChipInput(
  { values, onChange, placeholder, label, masked, min, max, limit }, ref) {
  const t = useT().settings
  const [text, setText] = useState('')
  const [error, setError] = useState('')
  const input = useRef<HTMLInputElement>(null)
  const latest = useRef(values)
  latest.current = values

  const add = (raw: string): boolean => {
    const parts = [...new Set(splitEntries(raw))]
    if (!parts.length) { setError(''); return false }
    const have = new Set(latest.current)
    const good: string[] = []
    const bad: string[] = []
    let first = ''
    let dup = 0
    for (const p of parts) {
      const n = byteLen(p)
      if (have.has(p)) { dup++; continue }
      if (n < min) { bad.push(p); first ||= t.tooShort; continue }
      if (n > max) { bad.push(p); first ||= t.tooLong(max); continue }
      good.push(p)
    }
    if (latest.current.length + good.length > limit) { setError(t.tooMany(limit)); return false }
    if (!good.length && !bad.length) { setError(t.duplicate); return false }
    if (good.length) {
      latest.current = [...latest.current, ...good]
      onChange(latest.current)
    }
    // what could not be added stays in the input so it can be fixed
    setText(bad.join(', '))
    setError(bad.length ? (parts.length > 1 ? t.skipped(bad.length, first) : first) : '')
    return good.length > 0
  }

  useImperativeHandle(ref, () => ({ addText: (s: string) => { add(s) } }))

  const remove = (v: string) => {
    latest.current = latest.current.filter((x) => x !== v)
    onChange(latest.current)
    input.current?.focus()
  }

  return (
    <div className="st-chipbox">
      {values.length > 0 && (
        <ul className="st-chips" aria-label={label}>
          {values.map((v) => {
            const shown = masked ? maskTerm(v) : v
            return (
              <li key={v} className="st-chip" title={masked ? undefined : v}>
                <span>{shown}</span>
                <button type="button" aria-label={t.removeEntry(shown)} onClick={() => remove(v)}><IconX size={10} /></button>
              </li>
            )
          })}
        </ul>
      )}
      <div className="st-add">
        <input ref={input} className="st-input" value={text} placeholder={placeholder} aria-label={label}
          aria-invalid={!!error} spellCheck={false} autoCorrect="off" autoCapitalize="off" autoComplete="off"
          onChange={(e) => { setText(e.target.value); setError('') }}
          onKeyDown={(e) => {
            if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); add(text) }
            if (e.key === 'Escape' && text) { e.preventDefault(); e.stopPropagation(); setText(''); setError('') }
          }}
          onPaste={(e) => {
            const s = e.clipboardData.getData('text/plain')
            if (/[\n\r,，]/.test(s)) { e.preventDefault(); add(s) }
          }} />
        <button type="button" className="btn sm" disabled={!text.trim()} onClick={() => add(text)}><IconPlus size={12} /> {t.add}</button>
      </div>
      {error && <div className="st-error" role="alert">{error}</div>}
    </div>
  )
})
