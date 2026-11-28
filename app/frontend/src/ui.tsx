import { createContext, forwardRef, useCallback, useContext, useEffect, useImperativeHandle, useRef, useState } from 'react'
import { IconAlert, IconCheck, IconInfo } from './icons'

// ---- highlight editor -----------------------------------------------------

export type Mark = { text: string; cls?: string; id?: number }

type EditorProps = {
  value: string
  onChange: (v: string) => void
  marks: Mark[] | null // shown only while they spell out value exactly
  hot?: number | null
  onSelect?: (selected: string) => void
  onPaste?: () => void
  label: string
  autoFocus?: boolean
}

export type EditorHandle = { focus(): void; selection(): string }

/** A textarea with highlights drawn behind it, kept in the same metrics. */
export const HighlightEditor = forwardRef<EditorHandle, EditorProps>(function HighlightEditor(
  { value, onChange, marks, hot, onSelect, onPaste, label, autoFocus }, ref) {
  const ta = useRef<HTMLTextAreaElement>(null)
  const back = useRef<HTMLDivElement>(null)

  useImperativeHandle(ref, () => ({
    focus: () => ta.current?.focus(),
    selection: () => {
      const t = ta.current
      return t ? t.value.slice(t.selectionStart, t.selectionEnd) : ''
    },
  }))

  const sync = () => {
    if (ta.current && back.current) {
      back.current.scrollTop = ta.current.scrollTop
      back.current.scrollLeft = ta.current.scrollLeft
    }
  }
  useEffect(sync, [value, marks])

  const valid = marks && marks.map((m) => m.text).join('') === value
  const report = () => {
    const t = ta.current
    if (t && onSelect) onSelect(t.value.slice(t.selectionStart, t.selectionEnd))
  }

  return (
    <div className="editor">
      <div className="backdrop" ref={back} aria-hidden="true">
        {valid
          ? marks!.map((m, i) =>
              m.cls ? <mark key={i} className={m.cls + (hot != null && m.id === hot ? ' hot' : '')}>{m.text}</mark> : <span key={i}>{m.text}</span>)
          : value}
        {'​'}
      </div>
      <textarea
        ref={ta}
        aria-label={label}
        value={value}
        autoFocus={autoFocus}
        spellCheck={false}
        autoCorrect="off"
        autoCapitalize="off"
        autoComplete="off"
        onChange={(e) => onChange(e.target.value)}
        onScroll={sync}
        onSelect={report}
        onKeyUp={report}
        onMouseUp={report}
        onPaste={onPaste}
      />
    </div>
  )
})

// ---- toasts ---------------------------------------------------------------

type Toast = { id: number; kind: 'ok' | 'error' | 'warn' | 'info'; title: string; sub?: string }
const ToastCtx = createContext<(t: Omit<Toast, 'id'>, ms?: number) => void>(() => {})
export const useToast = () => useContext(ToastCtx)

export function ToastProvider({ children }: { children: React.ReactNode }) {
  const [toasts, setToasts] = useState<Toast[]>([])
  const seq = useRef(0)
  const push = useCallback((t: Omit<Toast, 'id'>, ms = 3800) => {
    const id = ++seq.current
    setToasts((xs) => [...xs.slice(-2), { ...t, id }])
    setTimeout(() => setToasts((xs) => xs.filter((x) => x.id !== id)), ms)
  }, [])
  return (
    <ToastCtx.Provider value={push}>
      {children}
      <div className="toasts" role="status" aria-live="polite">
        {toasts.map((t) => (
          <div key={t.id} className={'toast ' + t.kind}>
            {t.kind === 'ok' ? <IconCheck /> : t.kind === 'info' ? <IconInfo /> : <IconAlert />}
            <div>
              <div>{t.title}</div>
              {t.sub && <div className="sub">{t.sub}</div>}
            </div>
          </div>
        ))}
      </div>
    </ToastCtx.Provider>
  )
}

// ---- confirm dialog -------------------------------------------------------

type Confirm = { title: string; body: React.ReactNode; action: string; danger?: boolean }
const ConfirmCtx = createContext<(c: Confirm) => Promise<boolean>>(async () => false)
export const useConfirm = () => useContext(ConfirmCtx)

export function ConfirmProvider({ children }: { children: React.ReactNode }) {
  const [c, setC] = useState<(Confirm & { resolve: (b: boolean) => void }) | null>(null)
  const ask = useCallback((x: Confirm) => new Promise<boolean>((resolve) => setC({ ...x, resolve })), [])
  const close = (b: boolean) => {
    c?.resolve(b)
    setC(null)
  }
  useEffect(() => {
    if (!c) return
    const k = (e: KeyboardEvent) => {
      if (e.key === 'Escape') { e.preventDefault(); close(false) }
      if (e.key === 'Enter') { e.preventDefault(); close(true) }
    }
    window.addEventListener('keydown', k, true)
    return () => window.removeEventListener('keydown', k, true)
  })
  return (
    <ConfirmCtx.Provider value={ask}>
      {children}
      {c && (
        <div className="modal-back" onMouseDown={() => close(false)}>
          <div className="modal" role="alertdialog" aria-modal="true" onMouseDown={(e) => e.stopPropagation()}>
            <div className="icon-wrap"><IconAlert size={18} /></div>
            <h2>{c.title}</h2>
            <p>{c.body}</p>
            <div className="buttons">
              <button className="btn" onClick={() => close(false)}>Cancel</button>
              <button className={'btn ' + (c.danger ? 'solid-danger' : 'primary')} autoFocus onClick={() => close(true)}>{c.action}</button>
            </div>
          </div>
        </div>
      )}
    </ConfirmCtx.Provider>
  )
}

// ---- bits -----------------------------------------------------------------

export const Kbd = ({ children }: { children: React.ReactNode }) => <span className="kbd-box">{children}</span>

export function plural(n: number, one: string, many = one + 's') {
  return `${n} ${n === 1 ? one : many}`
}

export function ago(iso: string): string {
  const t = new Date(iso).getTime()
  const s = Math.max(0, (Date.now() - t) / 1000)
  if (s < 45) return 'just now'
  if (s < 3600) return `${Math.round(s / 60)} min ago`
  if (s < 86400) return `${Math.round(s / 3600)} h ago`
  const d = new Date(iso)
  return d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' })
}

export function useDebounced<T>(value: T, ms: number): T {
  const [v, setV] = useState(value)
  useEffect(() => {
    const t = setTimeout(() => setV(value), ms)
    return () => clearTimeout(t)
  }, [value, ms])
  return v
}

export function lines(s: string) {
  return s ? s.split('\n').length : 0
}
