import { Fragment, useEffect, useState } from 'react'
import { api, Settings, Status } from './api'
import { LangPref, useI18n } from './i18n'
import { useConfirm, useToast } from './ui'

const CLEAR = [0, 30, 60, 120]
const LIMITS = [10, 30, 50, 100, 200]

export function SettingsView({ status, changed }: { status: Status; changed: () => void }) {
  const toast = useToast()
  const confirm = useConfirm()
  const { t: tr, err: errorText, pref, setPref } = useI18n()
  const t = tr.settings
  const langs: [LangPref, string][] = [['', t.system], ['zh', '中文'], ['en', 'English']]
  const [s, setS] = useState<Settings | null>(null)
  useEffect(() => { api.GetSettings().then(setS) }, [])

  const setClear = async (n: number) => {
    try { setS(await api.SetSettings({ ...(s as Settings), clipboardClearSeconds: n })) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const setLimit = async (n: number) => {
    if (n < status.count) {
      const ok = await confirm({
        title: t.lowerTitle(n), body: t.lowerBody(status.count - n), action: t.lowerAction, danger: true,
      })
      if (!ok) return
    }
    try {
      const ev = await api.SetLimit(n)
      if (ev?.length) toast({ kind: 'warn', title: t.removed(ev.length) })
      changed()
    } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }

  return (
    <div className="page">
      <div className="settings">
        <div>
          <div className="card-title">{t.behaviour}</div>
          <div className="card flush">
            <div className="setting">
              <div className="text">
                <div className="name">{t.language}</div>
                <div className="desc">{t.languageDesc}</div>
              </div>
              <div className="seg">{langs.map(([v, label]) => (
                <button key={v || 'system'} className={pref === v ? 'on' : ''}
                  onClick={() => setPref(v).catch((e) => toast({ kind: 'error', title: errorText(e) }))}>{label}</button>
              ))}</div>
            </div>
            <div className="setting">
              <div className="text">
                <div className="name">{t.clipTitle}</div>
                <div className="desc">{t.clipDesc}</div>
              </div>
              <div className="seg">{CLEAR.map((n) => <button key={n} className={s?.clipboardClearSeconds === n ? 'on' : ''} onClick={() => setClear(n)}>{n ? t.seconds(n) : t.never}</button>)}</div>
            </div>
            <div className="setting">
              <div className="text">
                <div className="name">{t.retention}</div>
                <div className="desc">{t.retentionDesc}</div>
              </div>
              <div className="seg">{LIMITS.map((n) => <button key={n} className={status.limit === n ? 'on' : ''} onClick={() => setLimit(n)}>{n}</button>)}</div>
            </div>
          </div>
        </div>

        <div>
          <div className="card-title">{t.security}</div>
          <div className="card flush">
            <dl className="facts">
              {t.facts(status.dataDir, tr.common.keyStorage(status.keyStorage)).map(([k, v]) => <Fragment key={k}><dt>{k}</dt><dd>{v}</dd></Fragment>)}
            </dl>
          </div>
        </div>

        <div>
          <div className="card-title">{t.covers}</div>
          <div className="card flush">
            <ul className="list">
              {t.coverage.map(([k, v]) => <li key={k}><b>{k}</b> — {v}</li>)}
            </ul>
            <div style={{ padding: '0 16px 14px', fontSize: 12, color: 'var(--text-2)', lineHeight: 1.6 }}>
              {t.limits}
            </div>
          </div>
        </div>

        <div style={{ fontSize: 12, color: 'var(--text-3)', textAlign: 'center', padding: 8 }}>Rmask {status.version}{status.devMode ? t.devBuild : ''} · {t.footer}</div>
      </div>
    </div>
  )
}
