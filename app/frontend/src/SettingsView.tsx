import { useEffect, useState } from 'react'
import { api, errorText, Settings, Status } from './api'
import { plural, useConfirm, useToast } from './ui'

const CLEAR = [0, 30, 60, 120]
const LIMITS = [10, 30, 50, 100, 200]

export function SettingsView({ status, changed }: { status: Status; changed: () => void }) {
  const toast = useToast()
  const confirm = useConfirm()
  const [s, setS] = useState<Settings | null>(null)
  useEffect(() => { api.GetSettings().then(setS) }, [])

  const setClear = async (n: number) => {
    try { setS(await api.SetSettings({ ...(s as Settings), clipboardClearSeconds: n })) } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const setLimit = async (n: number) => {
    if (n < status.count) {
      const ok = await confirm({
        title: `Lower the retention target to ${n}?`,
        body: `Up to ${plural(status.count - n, 'older mapping')} will be deleted now (your latest mask is kept). Text using them can no longer be restored.`,
        action: 'Lower target', danger: true,
      })
      if (!ok) return
    }
    try {
      const ev = await api.SetLimit(n)
      if (ev?.length) toast({ kind: 'warn', title: `${plural(ev.length, 'mapping')} removed` })
      changed()
    } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }

  return (
    <div className="page">
      <div className="settings">
        <div>
          <div className="card-title">Behaviour</div>
          <div className="card flush">
            <div className="setting">
              <div className="text">
                <div className="name">Clear restored text from the clipboard</div>
                <div className="desc">Restored text contains real secrets. It is marked so clipboard managers skip it, and cleared after this delay unless you copied something else.</div>
              </div>
              <div className="seg">{CLEAR.map((n) => <button key={n} className={s?.clipboardClearSeconds === n ? 'on' : ''} onClick={() => setClear(n)}>{n ? `${n}s` : 'Never'}</button>)}</div>
            </div>
            <div className="setting">
              <div className="text">
                <div className="name">Retention target</div>
                <div className="desc">How many mappings to keep. The least recently used go first; the values from your latest mask are never removed, so they always restore.</div>
              </div>
              <div className="seg">{LIMITS.map((n) => <button key={n} className={status.limit === n ? 'on' : ''} onClick={() => setLimit(n)}>{n}</button>)}</div>
            </div>
          </div>
        </div>

        <div>
          <div className="card-title">Security</div>
          <div className="card flush">
            <dl className="facts">
              <dt>Processing</dt><dd>On this Mac only. Rmask makes no network requests and has no analytics.</dd>
              <dt>Vault</dt><dd>{status.dataDir}/vault.bin — AES-256-GCM, owner-only file</dd>
              <dt>Vault key</dt><dd>{status.keyStorage}</dd>
              <dt>Never stored</dt><dd>The text you paste, the agent's reply, and the restored result</dd>
              <dt>Logs</dt><dd>Errors only, never containing text or values</dd>
            </dl>
          </div>
        </div>

        <div>
          <div className="card-title">What detection covers</div>
          <div className="card flush">
            <ul className="list">
              <li><b>Credential formats</b> — OpenAI/Anthropic/DeepSeek sk- keys, GitHub, GitLab, Slack, Stripe, Google, AWS, Alibaba, Tencent, Hugging Face, JWTs, PEM private keys and more.</li>
              <li><b>Values named as secrets</b> — password, token, secret, api_key… in .env, YAML, JSON, TOML, XML, code, CLI flags, HTTP headers and connection strings.</li>
              <li><b>Passwords in URLs</b> — <code>scheme://user:password@host</code>; and 密码、令牌、密钥 written in prose.</li>
              <li><b>Repeats</b> — a value masked once is masked everywhere else in the text, and in later texts.</li>
              <li><b>Suggestions</b> — random-looking strings no rule names are offered, not masked by default.</li>
            </ul>
            <div style={{ padding: '0 16px 14px', fontSize: 12, color: 'var(--text-2)', lineHeight: 1.6 }}>
              Rules can't recognise every secret: a short password with no name around it, business data, personal information or internal hostnames are not detected. Review the result before you share it, and mask anything else by hand (⌘M).
            </div>
          </div>
        </div>

        <div style={{ fontSize: 12, color: 'var(--text-3)', textAlign: 'center', padding: 8 }}>Rmask {status.version}{status.devMode ? ' · development build' : ''} · Protect your secrets before sharing with AI.</div>
      </div>
    </div>
  )
}
