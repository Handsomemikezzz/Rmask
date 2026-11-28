import { useEffect, useMemo, useState } from 'react'
import { api, Status, Summary } from './api'
import { useAgo, useI18n } from './i18n'
import { IconCopy, IconLock, IconSearch, IconTrash, IconVault } from './icons'
import { useConfirm, useToast } from './ui'

export function VaultView({ status, changed }: { status: Status; changed: () => void }) {
  const toast = useToast()
  const confirm = useConfirm()
  const { t: tr, err: errorText } = useI18n()
  const t = tr.vault
  const ago = useAgo()
  const [rows, setRows] = useState<Summary[]>([])
  const [q, setQ] = useState('')

  const load = () => api.ListVault().then((r) => setRows(r ?? [])).catch((e) => toast({ kind: 'error', title: errorText(e) }))
  useEffect(() => { load() }, [status.count])

  const groups = useMemo(() => {
    const ql = q.trim().toLowerCase()
    const shown = rows.filter((r) => !ql || r.placeholder.toLowerCase().includes(ql) || r.field.toLowerCase().includes(ql) || r.kind.toLowerCase().includes(ql))
    const by = new Map<string, Summary[]>()
    for (const r of shown) {
      const g = by.get(r.batch) ?? []
      g.push(r)
      by.set(r.batch, g)
    }
    return [...by.entries()].map(([batch, items]) => ({ batch, items, used: items[0].used, latest: items[0].latest }))
      .sort((a, b) => (a.used < b.used ? 1 : -1))
  }, [rows, q])

  const remove = async (ps: string[], what: string) => {
    const ok = await confirm({
      title: t.deleteTitle(what),
      body: t.deleteBody(ps.length === 1 ? <code style={{ fontFamily: 'var(--mono)' }}>{ps[0]}</code> : null),
      action: tr.common.delete, danger: true,
    })
    if (!ok) return
    try {
      const n = await api.DeleteMappings(ps)
      toast({ kind: 'ok', title: t.deleted(n) })
      changed(); load()
    } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const clearAll = async () => {
    const ok = await confirm({
      title: t.clearTitle, body: t.clearBody(rows.length), action: t.clearAction, danger: true,
    })
    if (!ok) return
    try { await api.ClearVault(); toast({ kind: 'ok', title: t.cleared }); changed(); load() }
    catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const copy = async (p: string) => { await api.CopyText(p); toast({ kind: 'ok', title: t.phCopied, sub: p }, 2200) }

  const over = status.count > status.limit

  return (
    <div className="page">
      <div className="page-inner">
        <div className="cards">
          <div className="card">
            <div className="label"><IconVault size={13} /> {t.mappings}</div>
            <div className="value">{status.count}</div>
            <div className="desc">{over ? t.over : t.target(status.limit)}</div>
          </div>
          <div className="card">
            <div className="label"><IconLock size={13} /> {t.encryption}</div>
            <div className="value" style={{ fontSize: 15, marginTop: 9 }}>AES-256-GCM</div>
            <div className="desc">{t.keyIn(tr.common.keyStorage(status.keyStorage))}</div>
          </div>
          <div className="card">
            <div className="label">{t.neverRemoved}</div>
            <div className="value" style={{ fontSize: 15, marginTop: 9 }}>{t.latestMask}</div>
            <div className="desc">{t.latestBody}</div>
          </div>
        </div>

        <div className="toolbar">
          <div className="search"><IconSearch size={14} /><input placeholder={t.filter} value={q} onChange={(e) => setQ(e.target.value)} spellCheck={false} /></div>
          <div style={{ flex: 1 }} />
          <button className="btn danger" disabled={!rows.length} onClick={clearAll}><IconTrash size={14} /> {t.clearButton}</button>
        </div>

        {rows.length === 0 ? (
          <div className="table" style={{ padding: '48px 20px', textAlign: 'center' }}>
            <div className="empty" style={{ position: 'static' }}>
              <div className="glyph"><IconVault size={22} /></div>
              <h3>{t.emptyTitle}</h3>
              <p>{t.emptyBody}</p>
            </div>
          </div>
        ) : (
          <div className="table">
            <div className="vrow head">{t.cols.map((c) => <span key={c}>{c}</span>)}<span /></div>
            {groups.map((g) => (
              <div key={g.batch}>
                <div className="group-head">
                  <b>{t.maskedAt(ago(g.used))}</b>
                  <span>· {t.values(g.items.length)}</span>
                  {g.latest && <span className="badge accent">{t.latest}</span>}
                  <div className="right">
                    <button className="btn sm ghost danger" onClick={() => remove(g.items.map((i) => i.placeholder), t.fromThisMask(g.items.length))}>{t.forget}</button>
                  </div>
                </div>
                {g.items.map((r) => (
                  <div className="vrow" key={r.placeholder}>
                    <span className="ph" title={r.placeholder}>{r.placeholder}</span>
                    <span><span className={'kind ' + r.kind}>{tr.kinds[r.kind] ?? r.kind.replace('_', ' ')}</span></span>
                    <span className="muted mono" title={r.field}>{r.field || '—'}</span>
                    <span className="muted mono">{r.hint}</span>
                    <span className="muted" title={new Date(r.used).toLocaleString(tr.ago.locale)}>{ago(r.used)}</span>
                    <span className="acts">
                      <button className="btn sm icon ghost" title={t.copyPh} onClick={() => copy(r.placeholder)}><IconCopy size={13} /></button>
                      <button className="btn sm icon ghost danger" title={t.deleteMapping} onClick={() => remove([r.placeholder], t.thisMapping)}><IconTrash size={13} /></button>
                    </span>
                  </div>
                ))}
              </div>
            ))}
          </div>
        )}
      </div>
    </div>
  )
}
