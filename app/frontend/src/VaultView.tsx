import { useEffect, useMemo, useState } from 'react'
import { api, errorText, Status, Summary } from './api'
import { IconCopy, IconLock, IconSearch, IconTrash, IconVault } from './icons'
import { ago, plural, useConfirm, useToast } from './ui'

export function VaultView({ status, changed }: { status: Status; changed: () => void }) {
  const toast = useToast()
  const confirm = useConfirm()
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
      title: `Delete ${what}?`,
      body: <>Text that contains {ps.length === 1 ? <code style={{ fontFamily: 'var(--mono)' }}>{ps[0]}</code> : 'these placeholders'} can no longer be restored. This can't be undone.</>,
      action: 'Delete', danger: true,
    })
    if (!ok) return
    try {
      const n = await api.DeleteMappings(ps)
      toast({ kind: 'ok', title: `Deleted ${plural(n, 'mapping')}` })
      changed(); load()
    } catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const clearAll = async () => {
    const ok = await confirm({
      title: 'Clear the whole vault?',
      body: `All ${plural(rows.length, 'mapping')} will be deleted. Any masked text you or your agents still have can no longer be restored. This can't be undone.`,
      action: 'Clear vault', danger: true,
    })
    if (!ok) return
    try { await api.ClearVault(); toast({ kind: 'ok', title: 'Vault cleared' }); changed(); load() }
    catch (e) { toast({ kind: 'error', title: errorText(e) }) }
  }
  const copy = async (p: string) => { await api.CopyText(p); toast({ kind: 'ok', title: 'Placeholder copied', sub: p }, 2200) }

  const over = status.count > status.limit

  return (
    <div className="page">
      <div className="page-inner">
        <div className="cards">
          <div className="card">
            <div className="label"><IconVault size={13} /> Mappings</div>
            <div className="value">{status.count}</div>
            <div className="desc">{over ? 'Above the retention target because your latest mask is kept whole.' : `Retention target ${status.limit} — least recently used go first.`}</div>
          </div>
          <div className="card">
            <div className="label"><IconLock size={13} /> Encryption</div>
            <div className="value" style={{ fontSize: 15, marginTop: 9 }}>AES-256-GCM</div>
            <div className="desc">Key kept in the {status.keyStorage}. Values are never shown here.</div>
          </div>
          <div className="card">
            <div className="label">Never removed automatically</div>
            <div className="value" style={{ fontSize: 15, marginTop: 9 }}>Your latest mask</div>
            <div className="desc">Everything from the most recent copy stays, even past the target, so it always restores.</div>
          </div>
        </div>

        <div className="toolbar">
          <div className="search"><IconSearch size={14} /><input placeholder="Filter by placeholder, field or kind" value={q} onChange={(e) => setQ(e.target.value)} spellCheck={false} /></div>
          <div style={{ flex: 1 }} />
          <button className="btn danger" disabled={!rows.length} onClick={clearAll}><IconTrash size={14} /> Clear vault…</button>
        </div>

        {rows.length === 0 ? (
          <div className="table" style={{ padding: '48px 20px', textAlign: 'center' }}>
            <div className="empty" style={{ position: 'static' }}>
              <div className="glyph"><IconVault size={22} /></div>
              <h3>No mappings yet</h3>
              <p>When you copy masked text, each placeholder and its encrypted value is kept here so the agent's reply can be restored later — even after a restart.</p>
            </div>
          </div>
        ) : (
          <div className="table">
            <div className="vrow head"><span>Placeholder</span><span>Kind</span><span>Field</span><span>Value</span><span>Last used</span><span /></div>
            {groups.map((g) => (
              <div key={g.batch}>
                <div className="group-head">
                  <b>Masked {ago(g.used)}</b>
                  <span>· {plural(g.items.length, 'value')}</span>
                  {g.latest && <span className="badge accent">Latest · protected</span>}
                  <div className="right">
                    <button className="btn sm ghost danger" onClick={() => remove(g.items.map((i) => i.placeholder), plural(g.items.length, 'mapping') + ' from this mask')}>Forget this mask</button>
                  </div>
                </div>
                {g.items.map((r) => (
                  <div className="vrow" key={r.placeholder}>
                    <span className="ph" title={r.placeholder}>{r.placeholder}</span>
                    <span><span className={'kind ' + r.kind}>{r.kind.replace('_', ' ')}</span></span>
                    <span className="muted mono" title={r.field}>{r.field || '—'}</span>
                    <span className="muted mono">{r.hint}</span>
                    <span className="muted" title={new Date(r.used).toLocaleString()}>{ago(r.used)}</span>
                    <span className="acts">
                      <button className="btn sm icon ghost" title="Copy placeholder" onClick={() => copy(r.placeholder)}><IconCopy size={13} /></button>
                      <button className="btn sm icon ghost danger" title="Delete mapping" onClick={() => remove([r.placeholder], 'this mapping')}><IconTrash size={13} /></button>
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
