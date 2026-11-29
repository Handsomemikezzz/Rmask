import { forwardRef, useImperativeHandle, useRef, useState } from 'react'
import { useT } from './i18n'
import { IconInfo, IconPlus, IconX } from './icons'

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

/** A native select drawn to match the page. */
export function Select({ value, onChange, options, label }: { value: string; onChange: (v: string) => void; options: [string, string][]; label: string }) {
  return (
    <span className="st-select">
      <select value={value} aria-label={label} onChange={(e) => onChange(e.target.value)}>
        {options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}
      </select>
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
