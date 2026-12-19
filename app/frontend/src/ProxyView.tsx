import { useCallback, useEffect, useState } from 'react'
import { api, ProxyStatus } from './api'
import { useI18n } from './i18n'
import { IconAlert, IconCopy } from './icons'
import { Group, Row } from './SettingsView'
import { Switch } from './settings-ui'
import { useToast } from './ui'

const POLL_MS = 3000
const PORT = { min: 1024, max: 65535 } // the same range as proxy.go

const total = (m: Record<string, number> | null) => Object.values(m ?? {}).reduce((n, x) => n + x, 0)

type Props = {
  onStatusChange?: (s: ProxyStatus) => void
}

/**
 * The local proxy dashboard: hero status toggle, port & client environment setup,
 * and a 2×3 KPI counters grid. The status is polled while the page is open; it
 * holds counts only, never values.
 */
export function ProxyView({ onStatusChange }: Props) {
  const { t: tr, err } = useI18n()
  const t = tr.proxy
  const toast = useToast()
  const [st, setSt] = useState<ProxyStatus | null>(null)
  const [draft, setDraft] = useState<string | null>(null) // the port being typed; null shows the saved one
  const [acting, setActing] = useState(false)

  const sync = useCallback((next: ProxyStatus) => {
    setSt(next)
    onStatusChange?.(next)
  }, [onStatusChange])

  const load = useCallback(() => {
    api.ProxyStatus().then(sync).catch(() => {})
  }, [sync])

  useEffect(() => {
    load()
    const id = window.setInterval(load, POLL_MS)
    return () => window.clearInterval(id)
  }, [load])

  const fail = (e: unknown) => toast({ kind: 'error', title: err(e) })
  const run = async (f: () => Promise<ProxyStatus>) => {
    if (acting) return
    setActing(true)
    try { sync(await f()) } catch (e) { fail(e) }
    setActing(false)
  }

  if (!st) return <div className="page" />

  const busy = acting || st.busy
  const portText = draft ?? String(st.port)
  const portNum = Number(portText)
  const portOK = /^\d+$/.test(portText) && portNum >= PORT.min && portNum <= PORT.max
  const address = st.address || `127.0.0.1:${st.port}`
  const env = `export ANTHROPIC_BASE_URL=http://${address}\nexport OPENAI_BASE_URL=http://${address}/v1`
  const state = busy ? t.working : st.running ? t.listening(st.address) : t.off
  const stateClass = st.error ? 'err' : st.running ? 'on' : 'off'
  const s = st.stats
  const breakdown = (m: Record<string, number> | null, label: (k: string) => string) =>
    Object.entries(m ?? {}).sort((a, b) => b[1] - a[1]).slice(0, 3)

  const applyPort = () => {
    if (!portOK || portNum === st.port) return
    run(async () => { const next = await api.SetProxyPort(portNum); setDraft(null); return next })
  }
  const copyEnv = () => api.ProxyEnv().then((lines) => api.CopyText(lines)).then(() => toast({ kind: 'ok', title: tr.common.copied })).catch(fail)

  const rejectedTop = breakdown(s.rejected, (k) => k)
  const maskedTop = breakdown(s.masked, (k) => tr.kinds[k] ?? k)

  return (
    <div className="page">
      <div className="st-page px-page">
        {st.error && (
          <div className="banner error st-banner" role="alert">
            <IconAlert size={15} />
            <div className="grow">{t.errors[st.error] ?? st.error}</div>
          </div>
        )}

        <section className={`px-hero ${stateClass}`}>
          <div className="px-hero-info">
            <div className="px-hero-badge">
              <span className={`px-dot ${stateClass}`} aria-hidden="true" />
              <span>{state}</span>
            </div>
            <h2>{t.enable}</h2>
            <p>{t.enableTip}</p>
          </div>
          <Switch
            label={t.enable}
            on={st.running}
            disabled={busy}
            onChange={(on) => run(on ? api.StartProxy : api.StopProxy)}
          />
        </section>

        <section className="px-metrics-wrap">
          <div className="st-head"><h2>{t.counters}</h2></div>
          <div className="px-metrics">
            <div className="px-metric">
              <span className="px-m-label">{t.requests}</span>
              <span className="px-m-value">{s.requests.toLocaleString('en-US')}</span>
            </div>
            <div className="px-metric">
              <span className="px-m-label">{t.forwarded}</span>
              <span className="px-m-value safe">{s.forwarded.toLocaleString('en-US')}</span>
            </div>
            <div className="px-metric">
              <span className="px-m-label">{t.rejected}</span>
              <span className={'px-m-value' + (total(s.rejected) > 0 ? ' danger' : '')}>
                {total(s.rejected).toLocaleString('en-US')}
              </span>
              {rejectedTop.length > 0 && (
                <div className="px-m-tags">
                  {rejectedTop.map(([k, n]) => <span key={k} className="px-tag">{k} {n}</span>)}
                </div>
              )}
            </div>
            <div className="px-metric">
              <span className="px-m-label">{t.masked}</span>
              <span className="px-m-value accent">{total(s.masked).toLocaleString('en-US')}</span>
              {maskedTop.length > 0 && (
                <div className="px-m-tags">
                  {maskedTop.map(([k, n]) => <span key={k} className="px-tag">{tr.kinds[k] ?? k} {n}</span>)}
                </div>
              )}
            </div>
            <div className="px-metric">
              <span className="px-m-label">{t.restored}</span>
              <span className="px-m-value">{s.restored.toLocaleString('en-US')}</span>
            </div>
            <div className="px-metric">
              <span className="px-m-label">{t.notFound}</span>
              <span className={'px-m-value' + (s.notFound > 0 ? ' warn' : '')}>
                {s.notFound.toLocaleString('en-US')}
              </span>
            </div>
          </div>
        </section>

        <Group title={t.title}>
          <Row label={t.port} tip={t.portTip}>
            <input
              className="st-input mono px-port"
              value={portText}
              inputMode="numeric"
              aria-label={t.port}
              aria-invalid={!portOK}
              spellCheck={false}
              autoComplete="off"
              maxLength={5}
              disabled={busy}
              onChange={(e) => setDraft(e.target.value.trim())}
              onKeyDown={(e) => {
                if (e.key === 'Enter') { e.preventDefault(); applyPort() }
                if (e.key === 'Escape' && draft !== null) { e.preventDefault(); e.stopPropagation(); setDraft(null) }
              }}
            />
            <button type="button" className="btn sm" disabled={busy || !portOK || portNum === st.port} onClick={applyPort}>
              {t.apply}
            </button>
          </Row>
          <Row label={t.baseUrl}><span className="st-value mono">http://{address}</span></Row>
          <div className="st-block">
            <div className="st-bhead">
              <div className="st-label"><span>{t.env}</span></div>
              <div className="st-ctrl">
                <button type="button" className="st-link" onClick={copyEnv}><IconCopy size={12} /> {t.copyEnv}</button>
              </div>
            </div>
            <pre className="px-env">{env}</pre>
          </div>
          <p className="px-explain">{t.explain}</p>
        </Group>
      </div>
    </div>
  )
}
