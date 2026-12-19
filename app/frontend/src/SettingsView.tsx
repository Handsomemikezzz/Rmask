import { useEffect, useRef, useState } from 'react'
import { Action, api, CustomRule, Policy, Settings, Status, UnreadableFile } from './api'
import { LangPref, useI18n } from './i18n'
import { IconAlert, IconArrowRight, IconCopy, IconEye, IconEyeOff, IconPlus, IconTrash } from './icons'
import { Playground } from './Playground'
import { byteLen, ChipHandle, ChipInput, InfoTip, KindDot, Select, Seg, Switch } from './settings-ui'
import { useConfirm, useToast } from './ui'
import { usePolicy } from './usePolicy'

const CLEAR = [0, 30, 60, 120]
const LIMITS = [200, 2000, 200000] // the vault accepts 1 to 200000; new vaults start at 2000
const CREDENTIALS = ['PASSWORD', 'API_KEY', 'TOKEN', 'SECRET', 'PRIVATE_KEY']
const PERSONAL = ['PHONE', 'EMAIL', 'ID_NUMBER', 'BANK_CARD']
const KINDS = [...CREDENTIALS, ...PERSONAL]
const ACTIONS: Action[] = ['mask', 'suggest', 'off']

// the same limits as core/policy; the backend has the last word
const ENTRY = { min: 2, max: 256, count: 1000 }
const RULE = { name: 64, pattern: 512, count: 100 }

// shown (dimmed) while the policy is unreadable; same as core/policy Default so it does not mislead
const EMPTY: Policy = { kinds: {}, heuristic: true, terms: [], termsIgnoreCase: false, termsWholeWord: true, allow: [], rules: [] }

type Props = { status: Status; changed: () => void; onOpenVault: () => void }

export function SettingsView({ status, changed, onOpenVault }: Props) {
  const toast = useToast()
  const confirm = useConfirm()
  const { t: tr, err: errorText, pref, setPref } = useI18n()
  const t = tr.settings
  const langs: [LangPref, string][] = [['', t.system], ['zh', '中文'], ['en', 'English']]

  const [s, setS] = useState<Settings | null>(null)
  useEffect(() => { api.GetSettings().then(setS).catch(() => {}) }, [])
  const [old, setOld] = useState<UnreadableFile[]>([])
  useEffect(() => { api.ListUnreadable().then((l) => setOld(l ?? [])).catch(() => {}) }, [status.ready])
  const { policy, version, update, reset } = usePolicy((e) => toast({ kind: 'error', title: errorText(e) }))
  const p = policy ?? EMPTY
  const broken = !!status.policyError
  const locked = broken || !policy

  const [reveal, setReveal] = useState(false) // always-mask words, shown in full
  const terms = useRef<ChipHandle>(null)

  const fail = (e: unknown) => toast({ kind: 'error', title: errorText(e) })
  const copied = () => toast({ kind: 'ok', title: tr.common.copied })

  const resetRules = async () => {
    const ok = await confirm({ title: t.resetTitle, body: t.resetBody, action: t.resetAction, danger: true })
    if (!ok) return
    try { await reset(); changed() } catch (e) { fail(e) }
  }

  const action = (k: string): Action => p.kinds[k] ?? 'mask'
  const setAction = (k: string, a: Action) => update((q) => ({ ...q, kinds: { ...q.kinds, [k]: a } }))
  const isDefault = KINDS.every((k) => action(k) === 'mask') && p.heuristic
  const restoreDefaults = () => update((q) => ({ ...q, kinds: Object.fromEntries(KINDS.map((k) => [k, 'mask' as Action])), heuristic: true }))

  const importTerms = async () => {
    try {
      const text = await api.ReadClipboard()
      if (!text.trim()) { toast({ kind: 'warn', title: tr.common.clipboardEmpty }); return }
      terms.current?.addText(text)
    } catch (e) { fail(e) }
  }
  const copyTerms = () => api.CopyText(p.terms.join('\n')).then(copied).catch(fail)

  const setClear = async (n: number) => {
    try { setS(await api.SetSettings({ ...(s as Settings), clipboardClearSeconds: n })) } catch (e) { fail(e) }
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
    } catch (e) { fail(e) }
  }

  const oldMB = (old.reduce((n, f) => n + f.size, 0) / 1048576).toFixed(1)
  const deleteOld = async () => {
    const ok = await confirm({ title: t.unreadableTitle, body: t.unreadableBody(old.length), action: t.unreadableAction, danger: true })
    if (!ok) return
    try {
      const n = await api.DeleteUnreadable()
      toast({ kind: 'ok', title: t.unreadableDone(n) })
    } catch (e) { fail(e) }
    api.ListUnreadable().then((l) => setOld(l ?? [])).catch(() => {}) // show what is left, also after a partial failure
  }

  const actionOptions = (k: string) => ACTIONS.map((a) => {
    const no = a === 'off' && CREDENTIALS.includes(k)
    return { value: a, label: t.actions[a], disabled: no, title: no ? t.credNoOff : undefined }
  })
  const kindRow = (k: string) => (
    <div className="st-row" key={k}>
      <div className="st-label"><KindDot kind={k} /><span>{tr.kinds[k] ?? k}</span></div>
      <div className="st-ctrl">
        <Seg equal label={tr.kinds[k] ?? k} value={action(k)} options={actionOptions(k)} onChange={(a) => setAction(k, a)} />
      </div>
    </div>
  )

  return (
    <div className="page">
      <div className="st-page">
        {broken && (
          <div className="banner error st-banner" role="alert" title={errorText(status.policyError)}>
            <IconAlert size={15} />
            <div className="grow">{t.policyBroken}</div>
            <button className="btn sm danger" onClick={resetRules}>{t.resetRules}</button>
          </div>
        )}

        <Group title={t.detection} disabled={locked}
          action={<button className="st-link" disabled={isDefault} onClick={restoreDefaults}>{t.restoreDefaults}</button>}>
          <div className="st-sub">{t.credentials}</div>
          {CREDENTIALS.map(kindRow)}
          <div className="st-sub">{t.personal}</div>
          {PERSONAL.map(kindRow)}
          <Row label={t.heuristic} tip={t.heuristicTip}>
            <Switch label={t.heuristic} on={p.heuristic} onChange={(v) => update((q) => ({ ...q, heuristic: v }))} />
          </Row>
        </Group>

        <Group title={t.words} disabled={locked}>
          <div className="st-block">
            <div className="st-bhead">
              <div className="st-label"><span>{t.alwaysMask}</span><InfoTip text={t.alwaysTip} /><span className="st-note">{t.count(p.terms.length)}</span></div>
              <div className="st-ctrl">
                <button className="st-link" onClick={importTerms}>{t.importClip}</button>
                <button className="st-link" disabled={!p.terms.length} onClick={copyTerms}><IconCopy size={12} /> {t.copyList}</button>
                <button className="st-link" disabled={!p.terms.length} aria-pressed={reveal} onClick={() => setReveal(!reveal)}>
                  {reveal ? <IconEyeOff size={12} /> : <IconEye size={12} />} {reveal ? t.hide : t.show}
                </button>
              </div>
            </div>
            <ChipInput ref={terms} label={t.alwaysMask} placeholder={t.termsPlaceholder} masked={!reveal} values={p.terms}
              min={ENTRY.min} max={ENTRY.max} limit={ENTRY.count} onChange={(next) => update((q) => ({ ...q, terms: next }))} />
          </div>
          <Row label={t.ignoreCase} tip={t.ignoreCaseTip}>
            <Switch label={t.ignoreCase} on={p.termsIgnoreCase} onChange={(v) => update((q) => ({ ...q, termsIgnoreCase: v }))} />
          </Row>
          <Row label={t.wholeWord} tip={t.wholeWordTip}>
            <Switch label={t.wholeWord} on={p.termsWholeWord} onChange={(v) => update((q) => ({ ...q, termsWholeWord: v }))} />
          </Row>
          <div className="st-block">
            <div className="st-bhead">
              <div className="st-label"><span>{t.neverMask}</span><InfoTip text={t.neverTip} /><span className="st-note">{t.count(p.allow.length)}</span></div>
            </div>
            <ChipInput label={t.neverMask} placeholder={t.allowPlaceholder} values={p.allow}
              min={ENTRY.min} max={ENTRY.max} limit={ENTRY.count} onChange={(next) => update((q) => ({ ...q, allow: next }))} />
          </div>
        </Group>

        <Group title={t.rules} disabled={locked}>
          {p.rules.length === 0 ? <div className="st-empty">{t.noRules}</div> : p.rules.map((r, i) => (
            <div className="st-row st-rule" key={i}>
              <span className="name" title={r.name}>{r.name}</span>
              <span className={'kind ' + r.kind}>{tr.kinds[r.kind] ?? r.kind}</span>
              <span className="st-tag">{r.match === 'regex' ? t.regex : t.prefix}</span>
              <span className="pat" title={r.pattern}>{r.pattern}</span>
              <button className="btn sm icon ghost" aria-label={t.deleteRule} title={t.deleteRule}
                onClick={() => update((q) => { const at = q.rules.findIndex((y) => same(y, r)); return { ...q, rules: q.rules.filter((_, j) => j !== at) } })}>
                <IconTrash size={13} />
              </button>
            </div>
          ))}
          <RuleForm count={p.rules.length} onAdd={(r) => update((q) => ({ ...q, rules: [...q.rules, r] }))} />
        </Group>

        <Group title={t.tryIt} disabled={locked}>
          <Playground version={version} active={!locked} />
        </Group>

        <Group title={t.clipboard}>
          <Row label={t.clearAfter} tip={t.clearTip}>
            <Seg label={t.clearAfter} value={s?.clipboardClearSeconds} onChange={setClear}
              options={CLEAR.map((n) => ({ value: n, label: n ? t.seconds(n) : t.never }))} />
          </Row>
          <Row label={t.retention} tip={t.retentionTip} note={t.used(status.count)}>
            <Seg label={t.retention} value={status.limit} onChange={setLimit}
              options={LIMITS.map((n) => ({ value: n, label: n.toLocaleString('en-US') }))} />
          </Row>
          <button className="st-row st-nav" onClick={onOpenVault}>
            <span className="st-label">{t.openVault}</span>
            <IconArrowRight size={13} />
          </button>
          {old.length > 0 && (
            <Row label={t.unreadable} tip={t.unreadableTip} note={t.unreadableInfo(old.length, oldMB)}>
              <button className="btn sm danger" onClick={deleteOld}>{t.unreadableDelete}</button>
            </Row>
          )}
        </Group>

        <Group title={t.general}>
          <Row label={t.language}>
            <Seg label={t.language} value={pref} options={langs.map(([value, label]) => ({ value, label }))}
              onChange={(v) => setPref(v as LangPref).catch(fail)} />
          </Row>
        </Group>

        <Group title={t.about}>
          <Row label={t.version}><span className="st-value">Rmask {status.version}{status.devMode ? t.devBuild : ''}</span></Row>
          <Row label={t.dataDir}>
            <span className="st-value mono" title={status.dataDir}>{status.dataDir.replace(/^\/Users\/[^/]+/, '~')}</span>
            <button className="btn sm icon ghost" aria-label={t.copyPath} title={t.copyPath}
              onClick={() => api.CopyText(status.dataDir).then(copied).catch(fail)}><IconCopy size={13} /></button>
          </Row>
          <Row label={t.keyStorage}><span className="st-value">{tr.common.keyStorage(status.keyStorage)}</span></Row>
          <details className="st-details">
            <summary>{t.scope}</summary>
            <div className="st-notes">
              <h3>{t.coverageTitle}</h3>
              <ul>{t.coverage.map(([k, v]) => <li key={k}><b>{k}</b> — {v}</li>)}</ul>
              <p>{t.limits}</p>
              <h3>{t.notesTitle}</h3>
              <ul>{t.notes.map(([k, v]) => <li key={k}><b>{k}</b> — {v}</li>)}</ul>
            </div>
          </details>
        </Group>
      </div>
    </div>
  )
}

const same = (a: CustomRule, b: CustomRule) => a.name === b.name && a.kind === b.kind && a.match === b.match && a.pattern === b.pattern

// ---- layout ---------------------------------------------------------------

/** A titled card. A disabled group is a disabled fieldset, which disables every control inside. */
export function Group({ title, action, disabled, children }: { title: string; action?: React.ReactNode; disabled?: boolean; children: React.ReactNode }) {
  return (
    <fieldset className="st-group" disabled={disabled}>
      <div className="st-head"><h2>{title}</h2>{action}</div>
      <div className="st-card">{children}</div>
    </fieldset>
  )
}

export function Row({ label, tip, note, children }: { label: string; tip?: string; note?: string; children: React.ReactNode }) {
  return (
    <div className="st-row">
      <div className="st-label"><span>{label}</span>{tip && <InfoTip text={tip} />}</div>
      <div className="st-ctrl">{note && <span className="st-note">{note}</span>}{children}</div>
    </div>
  )
}

// ---- custom rules ---------------------------------------------------------

// Go's regexp has syntax JavaScript lacks ((?i), \A, [[:alpha:]]…); a pattern
// that uses it is left to the backend instead of being refused here.
const goOnly = /\(\?|\\[AzZpPQE]|\[\[:/
function regexProblem(pattern: string): 'bad' | 'empty' | '' {
  try {
    return new RegExp(pattern).test('') ? 'empty' : ''
  } catch {
    return goOnly.test(pattern) ? '' : 'bad'
  }
}

function RuleForm({ count, onAdd }: { count: number; onAdd: (r: CustomRule) => Promise<boolean> }) {
  const { t: tr } = useI18n()
  const t = tr.settings
  const [name, setName] = useState('')
  const [kind, setKind] = useState('SECRET')
  const [match, setMatch] = useState<'prefix' | 'regex'>('prefix')
  const [pattern, setPattern] = useState('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const check = (): string => {
    const n = name.trim(), pat = pattern.trim()
    if (!n) return t.nameEmpty
    if (Array.from(n).length > RULE.name) return t.nameLong(RULE.name)
    if (Array.from(pat).length < 2) return t.patternShort
    if (byteLen(pat) > RULE.pattern) return t.patternLong(RULE.pattern)
    if (match === 'regex') {
      const r = regexProblem(pat)
      if (r === 'bad') return t.badRegex
      if (r === 'empty') return t.emptyRegex
    }
    if (count >= RULE.count) return t.tooManyRules(RULE.count)
    return ''
  }
  const submit = async () => {
    if (busy) return
    const e = check()
    setError(e)
    if (e) return
    setBusy(true)
    const ok = await onAdd({ name: name.trim(), kind, match, pattern: pattern.trim() })
    setBusy(false)
    if (ok) { setName(''); setPattern('') }
  }
  const enter = (e: React.KeyboardEvent) => {
    if (e.key === 'Enter' && !e.nativeEvent.isComposing) { e.preventDefault(); submit() }
  }

  return (
    <div className="st-block st-newrule">
      <div className="st-add">
        <input className="st-input name" value={name} placeholder={t.ruleName} aria-label={t.ruleName} maxLength={RULE.name * 2}
          spellCheck={false} autoComplete="off" onChange={(e) => { setName(e.target.value); setError('') }} onKeyDown={enter} />
        <Select label={t.ruleKind} value={kind} onChange={setKind} renderIcon={(k) => <KindDot kind={k} />} options={KINDS.map((k) => [k, tr.kinds[k] ?? k])} />
        <Seg label={t.ruleMatch} value={match} onChange={(v) => { setMatch(v); setError('') }}
          options={[{ value: 'prefix', label: t.prefix }, { value: 'regex', label: t.regex }]} />
        <input className="st-input mono pat" value={pattern} aria-label={match === 'regex' ? t.regex : t.prefix}
          placeholder={match === 'regex' ? t.regexPlaceholder : t.prefixPlaceholder}
          spellCheck={false} autoCorrect="off" autoCapitalize="off" autoComplete="off"
          aria-invalid={!!error} onChange={(e) => { setPattern(e.target.value); setError('') }} onKeyDown={enter} />
        <button className="btn sm" disabled={busy || !name.trim() || !pattern.trim()} onClick={submit}><IconPlus size={12} /> {t.add}</button>
      </div>
      {error && <div className="st-error" role="alert">{error}</div>}
    </div>
  )
}
