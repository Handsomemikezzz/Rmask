// Typed access to the Go side (app.go). Wails exposes bound methods on
// window.go.main.App; in `wails dev` the same calls work from a browser.

export type Item = {
  value: string
  kind: string
  placeholder: string
  field: string
  rule: string
  detector: string
  confidence: 'high' | 'medium' | 'low'
  selected: boolean
  new: boolean
  count: number
  hint: string
}
export type Segment = { text: string; item: number }
export type Analysis = {
  output: string
  items: Item[] | null
  input: Segment[] | null
  masked: Segment[] | null
  existing: string[] | null
  warnings: string[] | null
}
export type Summary = {
  placeholder: string
  kind: string
  field: string
  hint: string
  batch: string
  created: string
  used: string
  latest: boolean
}
export type CopyMaskedResult = {
  analysis: Analysis
  masked: number
  added: number
  reused: number
  evicted: Summary[] | null
  count: number
}
export type RestoreSegment = { text: string; kind: 'text' | 'restored' | 'problem'; ref: number; source?: string }
export type RestoredInfo = { placeholder: string; kind: string; count: number; review: boolean; field: string; hint: string }
export type Problem = { text: string; reason: 'not-found' | 'kind-changed' | 'damaged'; count: number }
export type RestoreView = {
  segments: RestoreSegment[] | null
  restored: RestoredInfo[] | null
  problems: Problem[] | null
  length: number
}
export type Status = {
  ready: boolean
  error: string
  errorKind: '' | 'keychain' | 'undecryptable'
  count: number
  limit: number
  dataDir: string
  keyStorage: string
  version: string
  devMode: boolean
  language: 'en' | 'zh'
  policyError: string // not empty when the detection rules can't be read; masking then fails closed
}
export type Action = 'mask' | 'suggest' | 'off'
export type CustomRule = { name: string; kind: string; match: 'prefix' | 'regex'; pattern: string }
export type Policy = {
  kinds: Record<string, Action> // a kind not listed is masked
  heuristic: boolean
  terms: string[]
  termsIgnoreCase: boolean
  termsWholeWord: boolean
  allow: string[]
  rules: CustomRule[]
}
export type UnreadableFile = { name: string; size: number; modTime: string } // an old file set aside; name only, never a path
// proxyEnabled and proxyPort are changed only with StartProxy, StopProxy and SetProxyPort
export type Settings = { clipboardClearSeconds: number; language: '' | 'en' | 'zh'; proxyEnabled: boolean; proxyPort: number }

// The local proxy (proxy.go). Stable error codes; i18n.tsx has a text for each.
export type ProxyError =
  | 'port_in_use' | 'listen_failed' | 'locked' | 'key_unavailable' | 'key_material' | 'key_missing'
  | 'store_unreadable' | 'policy_unavailable' | 'policy_rejected' | 'data_dir' | 'start_failed' | 'stop_failed'
export type ProxyStats = {
  requests: number
  forwarded: number
  rejected: Record<string, number> | null // by stable code
  masked: Record<string, number> | null // by kind
  restored: number
  notFound: number
}
export type StatsWindow = 'today' | '7d' | '30d' | 'all'
export type DailyPoint = {
  day: string
  requests: number
  forwarded: number
  rejected: number
  masked: number
  restored: number
  notFound: number
}
export type ProxyStatsHistory = {
  window: StatsWindow
  available: boolean
  totals: ProxyStats
  daily: DailyPoint[] | null
}
export type ProxyStatus = {
  enabled: boolean // the saved choice: run while the app runs
  running: boolean
  busy: boolean // starting, stopping or restarting
  address: string // host:port while running, else ''
  port: number // the configured port
  error: '' | ProxyError
  stats: ProxyStats // since the app started; counts only, never values
}

type Go = {
  Status(): Promise<Status>
  RetryOpen(): Promise<Status>
  ResetVault(): Promise<Status>
  Analyze(text: string, ignore: string[], include: string[]): Promise<Analysis>
  CopyMasked(text: string, ignore: string[], include: string[]): Promise<CopyMaskedResult>
  Discard(): Promise<void>
  Restore(text: string): Promise<RestoreView>
  RevealRestored(): Promise<Record<string, string>>
  CopyRestored(text: string): Promise<{ restored: number; clearSeconds: number }>
  ListVault(): Promise<Summary[] | null>
  DeleteMappings(placeholders: string[]): Promise<number>
  ClearVault(): Promise<void>
  SetLimit(n: number): Promise<Summary[] | null>
  ListUnreadable(): Promise<UnreadableFile[] | null>
  DeleteUnreadable(): Promise<number> // deletes exactly what ListUnreadable shows; takes no names
  GetSettings(): Promise<Settings>
  SetSettings(s: Settings): Promise<Settings>
  SetLanguage(lang: string): Promise<string>
  GetPolicy(): Promise<Policy>
  SetPolicy(p: Policy): Promise<Policy> // the backend normalises it; on error nothing changed
  ResetPolicy(): Promise<Policy>
  Preview(text: string): Promise<Analysis> // like Analyze, with no side effects
  ProxyStatus(): Promise<ProxyStatus>
  ProxyStatsHistory(window: StatsWindow): Promise<ProxyStatsHistory>
  ResetProxyStats(): Promise<void>
  StartProxy(): Promise<ProxyStatus> // a failure is in .error
  StopProxy(): Promise<ProxyStatus>
  SetProxyPort(port: number): Promise<ProxyStatus> // rejects 'invalid port'; a running proxy moves
  ProxyEnv(): Promise<string> // two export lines, no secrets
  ReadClipboard(): Promise<string>
  CopyText(s: string): Promise<void>
}

declare global {
  interface Window {
    go?: { main?: { App?: Go } }
    runtime?: {
      EventsOn(name: string, cb: (...args: any[]) => void): () => void
    }
  }
}

function go(): Go {
  const app = window.go?.main?.App
  if (!app) throw new Error('Rmask backend is not connected')
  return app
}

export const api = new Proxy({} as Go, {
  get: (_t, name: string) => (...args: unknown[]) => (go() as any)[name](...args),
})

export function onEvent(name: string, cb: (...args: any[]) => void): () => void {
  return window.runtime?.EventsOn(name, cb) ?? (() => {})
}

export function errorText(e: unknown): string {
  if (typeof e === 'string') return e
  if (e instanceof Error) return e.message
  return 'Something went wrong'
}

export const isApp = () => !!(window as any).webkit?.messageHandlers?.external
