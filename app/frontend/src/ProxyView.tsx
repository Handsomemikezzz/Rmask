import { useCallback, useEffect, useState } from 'react'
import { api, DailyPoint, ProxyStats, ProxyStatsHistory, ProxyStatus, StatsWindow } from './api'
import { useI18n } from './i18n'
import { IconAlert, IconCopy, IconInfo } from './icons'
import { Group, Row } from './SettingsView'
import { Seg, Switch } from './settings-ui'
import { useConfirm, useToast } from './ui'

const POLL_MS = 3000
const PORT = { min: 1024, max: 65535 } // the same range as proxy.go
const WINDOWS: StatsWindow[] = ['today', '7d', '30d', 'all']
const EMPTY_STATS: ProxyStats = { requests: 0, forwarded: 0, rejected: null, masked: null, restored: 0, notFound: 0 }

const total = (m: Record<string, number> | null) => Object.values(m ?? {}).reduce((n, x) => n + x, 0)

type Props = {
  onStatusChange?: (s: ProxyStatus) => void
}

/**
 * The local proxy dashboard: hero status toggle, SQLite-backed range KPIs
 * (today / 7d / 30d / all), pure-SVG daily trend chart, and port/client setup.
 * Holds counts only, never values.
 */
export function ProxyView({ onStatusChange }: Props) {
  const { t: tr, err } = useI18n()
  const t = tr.proxy
  const toast = useToast()
  const confirm = useConfirm()
  const [st, setSt] = useState<ProxyStatus | null>(null)
  const [win, setWin] = useState<StatsWindow>('today')
  const [history, setHistory] = useState<ProxyStatsHistory | null>(null)
  const [draft, setDraft] = useState<string | null>(null) // the port being typed; null shows the saved one
  const [acting, setActing] = useState(false)

  const sync = useCallback((next: ProxyStatus) => {
    setSt(next)
    onStatusChange?.(next)
  }, [onStatusChange])

  const loadHistory = useCallback((w: StatsWindow) => {
    api.ProxyStatsHistory(w).then(setHistory).catch(() => {})
  }, [])

  const load = useCallback(() => {
    api.ProxyStatus().then(sync).catch(() => {})
    loadHistory(win)
  }, [sync, win, loadHistory])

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

  const resetHistory = async () => {
    const ok = await confirm({
      title: t.resetTitle,
      body: t.resetBody,
      action: t.resetAction,
      danger: true,
    })
    if (!ok) return
    try {
      await api.ResetProxyStats()
      toast({ kind: 'ok', title: t.resetDone })
      loadHistory(win)
    } catch (e) {
      fail(e)
    }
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

  const current = history?.window === win ? history : null
  const available = !!current?.available
  const s = available ? current.totals : EMPTY_STATS
  const daily = available ? (current.daily ?? []) : []
  const showChart = available && (win === '7d' || win === '30d' || (win === 'all' && daily.length >= 2))

  const breakdown = (m: Record<string, number> | null) =>
    Object.entries(m ?? {}).sort((a, b) => b[1] - a[1]).slice(0, 3)

  const applyPort = () => {
    if (!portOK || portNum === st.port) return
    run(async () => { const next = await api.SetProxyPort(portNum); setDraft(null); return next })
  }
  const copyEnv = () => api.ProxyEnv().then((lines) => api.CopyText(lines)).then(() => toast({ kind: 'ok', title: tr.common.copied })).catch(fail)

  const rejectedTop = breakdown(s.rejected)
  const maskedTop = breakdown(s.masked)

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
          <div className="st-head px-counters-head">
            <h2>{t.counters}</h2>
            <div className="px-counters-ctrl">
              {available && s.requests > 0 && (
                <button type="button" className="st-link" onClick={resetHistory}>
                  {t.resetStats}
                </button>
              )}
              <Seg
                label={t.counters}
                value={win}
                onChange={setWin}
                options={WINDOWS.map((w) => ({ value: w, label: t.windows[w] }))}
              />
            </div>
          </div>

          {current && !current.available && (
            <div className="banner info st-banner">
              <IconInfo size={14} />
              <div className="grow">{t.statsUnavailable}</div>
            </div>
          )}

          {showChart && (
            <DailyChart
              points={daily}
              title={t.trend}
              reqLabel={t.trendRequests}
              maskLabel={t.trendMasked}
            />
          )}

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

function DailyChart({ points, title, reqLabel, maskLabel }: {
  points: DailyPoint[]
  title: string
  reqLabel: string
  maskLabel: string
}) {
  if (!points.length) return null
  const maxVal = Math.max(1, ...points.map((p) => Math.max(p.requests, p.masked)))
  const width = 660
  const height = 84
  const padX = 4
  const padY = 6
  const plotH = height - padY * 2
  const slot = (width - padX * 2) / points.length
  const barW = Math.max(3, Math.min(18, slot * 0.34))
  const gap = Math.max(1, Math.min(3, slot * 0.08))
  const shortDay = (d: string) => d.slice(5) // MM-DD

  return (
    <div className="px-chart">
      <div className="px-chart-head">
        <span className="px-chart-title">{title}</span>
        <div className="px-chart-legend">
          <span><i className="leg-dot req" />{reqLabel}</span>
          <span><i className="leg-dot mask" />{maskLabel}</span>
        </div>
      </div>
      <svg className="px-chart-svg" viewBox={`0 0 ${width} ${height}`} role="img" aria-label={title} preserveAspectRatio="none">
        <line x1={padX} y1={height - padY} x2={width - padX} y2={height - padY} className="px-chart-axis" />
        {points.map((p, i) => {
          const cx = padX + i * slot + slot / 2
          const reqH = p.requests > 0 ? Math.max(2, (p.requests / maxVal) * plotH) : 1.5
          const maskH = p.masked > 0 ? Math.max(2, (p.masked / maxVal) * plotH) : 1.5
          const tip = `${p.day} · ${reqLabel}: ${p.requests} · ${maskLabel}: ${p.masked}`
          return (
            <g key={p.day}>
              <title>{tip}</title>
              <rect
                x={cx - barW - gap / 2}
                y={height - padY - reqH}
                width={barW}
                height={reqH}
                rx={1.5}
                className={'px-bar req' + (p.requests === 0 ? ' zero' : '')}
              />
              <rect
                x={cx + gap / 2}
                y={height - padY - maskH}
                width={barW}
                height={maskH}
                rx={1.5}
                className={'px-bar mask' + (p.masked === 0 ? ' zero' : '')}
              />
            </g>
          )
        })}
      </svg>
      <div className="px-chart-dates">
        <span>{shortDay(points[0].day)}</span>
        {points.length > 2 && <span>{shortDay(points[Math.floor(points.length / 2)].day)}</span>}
        <span>{shortDay(points[points.length - 1].day)}</span>
      </div>
    </div>
  )
}
