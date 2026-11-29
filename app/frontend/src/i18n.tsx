import { createContext, useCallback, useContext, useEffect, useState } from 'react'
import { api } from './api'

// The UI in English and Chinese. Strings live here as one typed object per
// language; a key missing from one language is a type error.

export type Lang = 'en' | 'zh'
export type LangPref = Lang | '' // '' follows the system

type N = React.ReactNode
const code = (s: string) => <code>{s}</code>
const pl = (n: number, one: string, many = one + 's') => `${n} ${n === 1 ? one : many}`

const en = {
  common: {
    cancel: 'Cancel',
    delete: 'Delete',
    clear: 'Clear',
    paste: 'Paste',
    copied: 'Copied',
    lines: (n: number) => pl(n, 'line'),
    clipboardEmpty: 'The clipboard is empty.',
    nothingCopied: 'Nothing was copied',
    wentWrong: 'Something went wrong',
    none: '—',
    keyStorage: (s: string) => s,
  },
  kinds: { PASSWORD: 'PASSWORD', API_KEY: 'API KEY', TOKEN: 'TOKEN', SECRET: 'SECRET', PRIVATE_KEY: 'PRIVATE KEY', PHONE: 'PHONE', EMAIL: 'EMAIL', ID_NUMBER: 'ID NUMBER', BANK_CARD: 'BANK CARD' } as Record<string, string>,
  ago: { now: 'just now', min: (n: number) => `${n} min ago`, hour: (n: number) => `${n} h ago`, locale: 'en-US' },

  shell: {
    titles: {
      mask: ['Mask', 'Replace secrets with placeholders before you share'],
      restore: ['Restore', "Put the real values back into the agent's reply"],
      vault: ['Vault', 'Placeholders and their encrypted values on this Mac'],
      settings: ['Settings', 'Behaviour, security and detection boundaries'],
    } as Record<'mask' | 'restore' | 'vault' | 'settings', [string, string]>,
    back: 'Back',
  },

  problem: {
    newVaultTitle: 'Start a new vault?',
    newVaultBody: 'The unreadable vault file is kept, renamed, next to the new one. Placeholders made before can no longer be restored unless the old key comes back.',
    newVaultAction: 'Start new vault',
    undecryptableTitle: "The vault can't be opened",
    undecryptableBody: "Its key is missing from the Keychain or no longer matches the file. Rmask won't guess or overwrite it. If you restored the Keychain, try again; otherwise start a new vault.",
    keychainTitle: 'Rmask needs Keychain access',
    keychainBody: "The vault's encryption key is kept in your macOS Keychain. Allow access when macOS asks, then try again. Masking is disabled until the vault is available.",
    retry: 'Try again',
    newVault: 'Start a new vault…',
  },

  mask: {
    input: 'Paste config, code or logs that contain secrets…',
    output: 'The masked text appears here.',
    copy: 'Copy',
    failed: 'Masking failed — nothing to copy',
    chipMasked: (what: string) => `${what} — click to keep as written`,
    chipSuggest: 'Looks random — click to mask',
    chipKept: 'Kept as written — click to mask',
    footer: (n: number) => `${pl(n, 'value')} masked · click a highlight to keep it`,
    footerNone: 'No secrets found · select text and press ⌘M to mask it',
    hasPlaceholders: (n: number) => `Contains ${pl(n, 'Rmask placeholder')} —`,
    restoreInstead: 'restore instead',
    selectMore: 'Select at least 2 characters to mask.',
    notInText: 'That value is not in the text.',
    copiedTitle: (n: number) => n ? `Masked text copied — ${pl(n, 'value')} replaced` : 'Copied — no secrets were detected, the text is unchanged',
    copiedAdded: (n: number) => `${pl(n, 'new mapping')} saved to the vault. `,
    copiedEvicted: (n: number) => `${pl(n, 'older mapping')} removed to stay near the retention target.`,
    copiedNext: 'Paste it into your agent, then bring the reply to Restore.',
  },

  restore: {
    reasons: {
      'not-found': { title: 'No mapping', body: 'Not in the vault: deleted, removed by retention, or made on another Mac. Left as written.' },
      'kind-changed': { title: 'Label edited', body: 'The id matches a mapping but its kind was changed (e.g. PASSWORD → TOKEN). Fix the label to restore it.' },
      damaged: { title: 'Damaged placeholder', body: 'Starts like a placeholder but is cut short or altered. Left as written.' },
    } as Record<string, { title: string; body: string }>,
    input: "Paste the agent's reply…",
    output: 'The restored text appears here. Real values stay hidden until you show them.',
    copy: 'Copy',
    reveal: 'Show real values',
    hide: 'Hide real values',
    review: 'Has quotes, backslashes or spaces — check its quoting if the agent moved it into another format.',
    footer: (n: number) => `${pl(n, 'placeholder')} restored`,
    footerProblems: (n: number) => `${n} left as written — hover the red marks to see why`,
    footerNone: 'No Rmask placeholders — nothing to restore',
    clears: (s: number) => `clipboard clears in ${s}s`,
    clipboardCleared: 'Clipboard cleared',
    clipboardClearedSub: 'The restored text with real secrets is no longer on the clipboard.',
    copiedSecrets: (n: number) => `Copied with ${pl(n, 'real secret')}`,
    copiedNothing: 'Copied — there was nothing to restore',
    hiddenClears: (s: number) => `Hidden from clipboard managers. The clipboard clears in ${s}s.`,
    hidden: 'Hidden from clipboard managers.',
  },

  vault: {
    deleteTitle: (what: string) => `Delete ${what}?`,
    deleteBody: (one: N | null): N => <>Text that contains {one ?? 'these placeholders'} can no longer be restored. This can't be undone.</>,
    deleted: (n: number) => `Deleted ${pl(n, 'mapping')}`,
    clearTitle: 'Clear the whole vault?',
    clearBody: (n: number) => `All ${pl(n, 'mapping')} will be deleted. Any masked text you or your agents still have can no longer be restored. This can't be undone.`,
    clearAction: 'Clear vault',
    cleared: 'Vault cleared',
    phCopied: 'Placeholder copied',
    mappings: 'Mappings',
    over: 'Above the retention target because your latest mask is kept whole.',
    target: (n: number) => `Retention target ${n} — least recently used go first.`,
    encryption: 'Encryption',
    keyIn: (where: string) => `Key kept in the ${where}. Values are never shown here.`,
    neverRemoved: 'Never removed automatically',
    latestMask: 'Your latest mask',
    latestBody: 'Everything from the most recent copy stays, even past the target, so it always restores.',
    filter: 'Filter by placeholder, field or kind',
    clearButton: 'Clear vault…',
    emptyTitle: 'No mappings yet',
    emptyBody: "When you copy masked text, each placeholder and its encrypted value is kept here so the agent's reply can be restored later — even after a restart.",
    cols: ['Placeholder', 'Kind', 'Field', 'Value', 'Last used'],
    maskedAt: (when: string) => `Masked ${when}`,
    values: (n: number) => pl(n, 'value'),
    latest: 'Latest · protected',
    forget: 'Forget this mask',
    fromThisMask: (n: number) => `${pl(n, 'mapping')} from this mask`,
    thisMapping: 'this mapping',
    copyPh: 'Copy placeholder',
    deleteMapping: 'Delete mapping',
  },

  settings: {
    behaviour: 'Behaviour',
    language: 'Language',
    languageDesc: 'The language of the window and menus. Placeholders are always written the same way.',
    system: 'System',
    clipTitle: 'Clear restored text from the clipboard',
    clipDesc: 'Restored text contains real secrets. It is marked so clipboard managers skip it, and cleared after this delay unless you copied something else.',
    never: 'Never',
    seconds: (n: number) => `${n}s`,
    retention: 'Retention target',
    retentionDesc: 'How many mappings to keep. The least recently used go first; the values from your latest mask are never removed, so they always restore.',
    lowerTitle: (n: number) => `Lower the retention target to ${n}?`,
    lowerBody: (n: number) => `Up to ${pl(n, 'older mapping')} will be deleted now (your latest mask is kept). Text using them can no longer be restored.`,
    lowerAction: 'Lower target',
    removed: (n: number) => `${pl(n, 'mapping')} removed`,
    security: 'Security',
    facts: (dir: string, key: string): [string, N][] => [
      ['Processing', 'On this Mac only. Rmask makes no network requests and has no analytics.'],
      ['Vault', `${dir}/vault.bin — AES-256-GCM, owner-only file`],
      ['Vault key', key],
      ['Never stored', "The text you paste, the agent's reply, and the restored result"],
      ['Logs', 'Errors only, never containing text or values'],
    ],
    covers: 'What detection covers',
    coverage: [
      ['Credential formats', 'OpenAI/Anthropic/DeepSeek sk- keys, GitHub, GitLab, Slack, Stripe, Google, AWS, Alibaba, Tencent, Hugging Face, JWTs, PEM private keys and more.'],
      ['Values named as secrets', 'password, token, secret, api_key… in .env, YAML, JSON, TOML, XML, code, CLI flags, HTTP headers and connection strings.'],
      ['Passwords in URLs', <>{code('scheme://user:password@host')}; and 密码、令牌、密钥 written in prose.</>],
      ['Personal information', 'phone numbers (Chinese mobile, +country, US), e-mail addresses, Chinese ID numbers, US SSNs, passports and bank card numbers; recognised by their shape (check digits, card prefixes) or by a field named mobile, idCard, 手机号, 银行卡号…'],
      ['Repeats', 'a value masked once is masked everywhere else in the text, and in later texts.'],
      ['Suggestions', 'random-looking strings no rule names are offered, not masked by default.'],
    ] as [string, N][],
    limits: "Rules can't recognise every secret: a short password with no name around it, names and addresses, other business data or internal hostnames are not detected. Review the result before you share it, and mask anything else by hand (⌘M).",
    devBuild: ' · development build',
    footer: 'Protect your secrets before sharing with AI.',
  },
}

export type Messages = typeof en

const zh: Messages = {
  common: {
    cancel: '取消',
    delete: '删除',
    clear: '清空',
    paste: '粘贴',
    copied: '已复制',
    lines: (n) => `${n} 行`,
    clipboardEmpty: '剪贴板是空的。',
    nothingCopied: '未复制任何内容',
    wentWrong: '出错了',
    none: '—',
    keyStorage: (s) => ({ 'macOS Keychain': 'macOS 钥匙串', 'memory (development build)': '内存（开发版）' } as Record<string, string>)[s] ?? s,
  },
  kinds: { PASSWORD: '密码', API_KEY: 'API 密钥', TOKEN: '令牌', SECRET: '机密', PRIVATE_KEY: '私钥', PHONE: '电话', EMAIL: '邮箱', ID_NUMBER: '证件号', BANK_CARD: '银行卡' },
  ago: { now: '刚刚', min: (n) => `${n} 分钟前`, hour: (n) => `${n} 小时前`, locale: 'zh-CN' },

  shell: {
    titles: {
      mask: ['脱敏', '分享之前，把敏感值替换成占位符'],
      restore: ['还原', '把真实值放回 Agent 的回复中'],
      vault: ['映射库', '本机保存的占位符及其加密值'],
      settings: ['设置', '行为、安全与检测范围'],
    },
    back: '返回',
  },

  problem: {
    newVaultTitle: '新建映射库？',
    newVaultBody: '无法读取的旧库文件会改名后保留在旁边。除非旧密钥恢复，之前生成的占位符将无法还原。',
    newVaultAction: '新建映射库',
    undecryptableTitle: '无法打开映射库',
    undecryptableBody: '钥匙串中缺少它的密钥，或密钥与文件不匹配。Rmask 不会猜测，也不会覆盖它。如果你已恢复钥匙串，请重试；否则请新建映射库。',
    keychainTitle: 'Rmask 需要访问钥匙串',
    keychainBody: '映射库的加密密钥保存在 macOS 钥匙串中。请在 macOS 询问时允许访问，然后重试。映射库可用之前无法脱敏。',
    retry: '重试',
    newVault: '新建映射库…',
  },

  mask: {
    input: '粘贴含有密码、Token、密钥的配置、代码或日志…',
    output: '脱敏结果会显示在这里。',
    copy: '复制',
    failed: '脱敏失败，没有可复制的内容',
    chipMasked: (what) => `${what}，点击保留原文`,
    chipSuggest: '疑似随机串，点击脱敏',
    chipKept: '已保留原文，点击脱敏',
    footer: (n) => `已脱敏 ${n} 个值 · 点击高亮可保留原文`,
    footerNone: '未发现敏感信息 · 选中文本按 ⌘M 手动脱敏',
    hasPlaceholders: (n) => `已含 ${n} 个 Rmask 占位符，`,
    restoreInstead: '改为还原',
    selectMore: '请至少选择 2 个字符再脱敏。',
    notInText: '文本中没有这个值。',
    copiedTitle: (n) => n ? `已复制脱敏结果，替换了 ${n} 个值` : '已复制。未检测到敏感信息，文本未改动',
    copiedAdded: (n) => `${n} 条新映射已存入映射库。`,
    copiedEvicted: (n) => `为接近保留目标，已移除 ${n} 条较早的映射。`,
    copiedNext: '粘贴给 Agent，再把回复带回「还原」。',
  },

  restore: {
    reasons: {
      'not-found': { title: '没有映射', body: '映射库中没有：已删除、被保留策略清理，或来自另一台 Mac。保持原样。' },
      'kind-changed': { title: '类型标签被改动', body: 'id 与某条映射一致，但类型被改了（例如 PASSWORD → TOKEN）。把标签改回原样即可还原。' },
      damaged: { title: '占位符已损坏', body: '以占位符开头，但被截断或改动过。保持原样。' },
    },
    input: '粘贴 Agent 的回复…',
    output: '还原结果会显示在这里。真实值默认隐藏，点击显示后才可见。',
    copy: '复制',
    reveal: '显示真实值',
    hide: '隐藏真实值',
    review: '含引号、反斜杠或空格。如果 Agent 把它移到了另一种格式中，请检查转义。',
    footer: (n) => `已还原 ${n} 个占位符`,
    footerProblems: (n) => `${n} 处保持原样，悬停红色标记查看原因`,
    footerNone: '没有 Rmask 占位符，无需还原',
    clears: (s) => `剪贴板 ${s} 秒后清除`,
    clipboardCleared: '剪贴板已清除',
    clipboardClearedSub: '含有真实密钥的还原结果已不在剪贴板中。',
    copiedSecrets: (n) => `已复制，包含 ${n} 个真实密钥`,
    copiedNothing: '已复制，没有需要还原的内容',
    hiddenClears: (s) => `已对剪贴板管理器隐藏，剪贴板将在 ${s} 秒后清除。`,
    hidden: '已对剪贴板管理器隐藏。',
  },

  vault: {
    deleteTitle: (what) => `删除${what}？`,
    deleteBody: (one) => <>包含{one ?? '这些占位符'}的文本将无法再还原。此操作无法撤销。</>,
    deleted: (n) => `已删除 ${n} 条映射`,
    clearTitle: '清空整个映射库？',
    clearBody: (n) => `全部 ${n} 条映射都将被删除。你或 Agent 手中仍在使用的脱敏文本将无法再还原。此操作无法撤销。`,
    clearAction: '清空映射库',
    cleared: '映射库已清空',
    phCopied: '占位符已复制',
    mappings: '映射',
    over: '超过了保留目标，因为最近一次脱敏会被完整保留。',
    target: (n) => `保留目标 ${n} 条，最久未使用的先被清理。`,
    encryption: '加密',
    keyIn: (where) => `密钥保存在 ${where} 中。这里从不显示原值。`,
    neverRemoved: '永不自动删除',
    latestMask: '最近一次脱敏',
    latestBody: '最近一次复制涉及的映射全部保留，即使超过目标数量，确保它始终可以还原。',
    filter: '按占位符、字段或类型筛选',
    clearButton: '清空映射库…',
    emptyTitle: '还没有映射',
    emptyBody: '复制脱敏结果时，每个占位符及其加密值都会保存在这里，之后即使重启也能还原 Agent 的回复。',
    cols: ['占位符', '类型', '字段', '值', '最近使用'],
    maskedAt: (when) => `脱敏于 ${when}`,
    values: (n) => `${n} 个值`,
    latest: '最近 · 受保护',
    forget: '删除这次脱敏',
    fromThisMask: (n) => `这次脱敏的 ${n} 条映射`,
    thisMapping: '这条映射',
    copyPh: '复制占位符',
    deleteMapping: '删除映射',
  },

  settings: {
    behaviour: '行为',
    language: '语言',
    languageDesc: '窗口和菜单的显示语言。占位符的写法不受影响。',
    system: '跟随系统',
    clipTitle: '自动清除剪贴板中的还原结果',
    clipDesc: '还原结果包含真实密钥。它会被标记为剪贴板管理器应跳过的内容，并在此时长后清除（若期间你没有复制其他内容）。',
    never: '从不',
    seconds: (n) => `${n} 秒`,
    retention: '保留目标',
    retentionDesc: '映射库保留的映射数量。最久未使用的先被清理；最近一次脱敏的值永不清理，确保始终可以还原。',
    lowerTitle: (n) => `把保留目标降到 ${n}？`,
    lowerBody: (n) => `将立即删除最多 ${n} 条较早的映射（最近一次脱敏会保留）。使用它们的文本将无法再还原。`,
    lowerAction: '降低目标',
    removed: (n) => `已移除 ${n} 条映射`,
    security: '安全',
    facts: (dir, key) => [
      ['处理位置', '仅在这台 Mac 上。Rmask 不发起任何网络请求，没有统计。'],
      ['映射库', `${dir}/vault.bin，AES-256-GCM 加密，仅所有者可读写`],
      ['库密钥', key],
      ['从不保存', '你粘贴的原文、Agent 的回复和还原结果'],
      ['日志', '只记录错误，从不包含文本或值'],
    ],
    covers: '检测范围',
    coverage: [
      ['凭据格式', 'OpenAI/Anthropic/DeepSeek 的 sk- 密钥、GitHub、GitLab、Slack、Stripe、Google、AWS、阿里云、腾讯云、Hugging Face、JWT、PEM 私钥等。'],
      ['以敏感名称命名的值', '.env、YAML、JSON、TOML、XML、代码、命令行参数、HTTP 头和连接串中的 password、token、secret、api_key 等。'],
      ['URL 中的密码', <>{code('scheme://user:password@host')}，以及正文中写明的密码、令牌、密钥。</>],
      ['个人信息', '手机号与电话（中国手机号、+国家码、美国号码）、邮箱、身份证号、美国 SSN、护照号、银行卡号；按格式（校验位、卡号前缀）识别，或按 mobile、idCard、手机号、银行卡号等字段名识别。'],
      ['重复出现', '一个值被脱敏后，文本中其他出现处以及之后的文本里都会一并脱敏。'],
      ['建议', '看起来像随机串、但没有规则命中的值只作为建议，默认不脱敏。'],
    ],
    limits: '规则无法识别所有敏感信息：周围没有字段名的短密码、姓名和地址、其他业务数据、内网主机名等都不会被检测。分享前请检查结果，其余内容可按 ⌘M 手动脱敏。',
    devBuild: ' · 开发版',
    footer: '分享给 AI 之前，先保护好你的密钥。',
  },
}

const messages: Record<Lang, Messages> = { en, zh }

// ---- errors from the Go side ---------------------------------------------

// Go error messages are English and never contain user text or values; in
// Chinese they are translated part by part ("vault: no key: …").
const zhErrors: Record<string, string> = {
  'the text is larger than 4 MB': '文本超过 4 MB',
  'masking failed its safety check; no output was produced': '脱敏未通过安全自检，未生成任何输出',
  'the text is not valid UTF-8': '文本不是有效的 UTF-8',
  'could not make a unique placeholder': '无法生成唯一的占位符',
  'the mapping file cannot be decrypted with the current key': '当前密钥无法解密映射文件',
  'the key must be 32 bytes': '密钥必须为 32 字节',
  'no key': '没有密钥',
  'the limit must be between 1 and 10000': '保留数量必须在 1 到 10000 之间',
  'the vault is not available': '映射库不可用',
  "couldn't save the mappings, so nothing was copied": '映射保存失败，因此未复制任何内容',
  'nothing to reveal': '没有可显示的值',
  "couldn't delete the mappings": '无法删除映射',
  "couldn't clear the vault": '无法清空映射库',
  'invalid clipboard delay': '无效的剪贴板清除时长',
  'invalid language': '无效的语言',
  "couldn't move the unreadable vault aside": '无法移走无法读取的映射库文件',
  "couldn't write to the clipboard": '无法写入剪贴板',
  'the vault key is not in the Keychain': '钥匙串中没有映射库密钥',
  'the Keychain item for Rmask holds an invalid key': '钥匙串中 Rmask 的条目包含无效密钥',
  'Rmask backend is not connected': '未连接到 Rmask 后端',
  'Something went wrong': '出错了',
  'read the vault key from the Keychain': '从钥匙串读取映射库密钥',
  'store the vault key in the Keychain': '把映射库密钥存入钥匙串',
  'remove the old vault key from the Keychain': '从钥匙串移除旧的映射库密钥',
}
const zhErrorPatterns: [RegExp, (m: RegExpMatchArray) => string][] = [
  [/^detector (\S+) failed$/, (m) => `检测器 ${m[1]} 出错`],
  [/^no randomness for a placeholder id$/, () => '无法获取生成占位符所需的随机数'],
  [/^a value already has placeholder (\S+)$/, (m) => `该值已有占位符 ${m[1]}`],
  [/^placeholder (\S+) is already in use$/, (m) => `占位符 ${m[1]} 已被占用`],
  [/^couldn't (.+?): (.*) \(OSStatus (-?\d+)\)$/, (m) => `无法${zhErrors[m[1]] ?? m[1]}：${m[2]}（OSStatus ${m[3]}）`],
]

function translateError(msg: string): string {
  const whole = zhPart(msg)
  if (whole !== null) return whole
  const i = msg.indexOf(': ')
  if (i < 0) return msg
  const head = msg.slice(0, i), rest = translateError(msg.slice(i + 2))
  if (head === 'rmask' || head === 'vault') return rest
  return `${zhPart(head) ?? head}：${rest}`
}
function zhPart(p: string): string | null {
  if (zhErrors[p]) return zhErrors[p]
  for (const [re, f] of zhErrorPatterns) {
    const m = p.match(re)
    if (m) return f(m)
  }
  return null
}

// ---- context --------------------------------------------------------------

type Ctx = {
  lang: Lang
  pref: LangPref
  t: Messages
  setPref: (p: LangPref) => Promise<void>
  adopt: (lang?: Lang, pref?: LangPref) => void // what the Go side reports
  err: (e: unknown) => string
}

const guess = (): Lang => (navigator.language?.toLowerCase().startsWith('zh') ? 'zh' : 'en')
const I18nCtx = createContext<Ctx>({
  lang: 'en', pref: '', t: en, setPref: async () => {}, adopt: () => {}, err: (e) => String(e),
})

export function I18nProvider({ children }: { children: React.ReactNode }) {
  const [lang, setLang] = useState<Lang>(guess)
  const [pref, setPrefState] = useState<LangPref>('')

  useEffect(() => { document.documentElement.lang = lang === 'zh' ? 'zh-CN' : 'en' }, [lang])

  const adopt = useCallback((l?: Lang, p?: LangPref) => {
    if (l === 'en' || l === 'zh') setLang(l)
    if (p !== undefined) setPrefState(p)
  }, [])
  const setPref = useCallback(async (p: LangPref) => {
    const use = await api.SetLanguage(p)
    setPrefState(p)
    if (use === 'en' || use === 'zh') setLang(use)
  }, [])
  const err = useCallback((e: unknown) => {
    const msg = typeof e === 'string' ? e : e instanceof Error ? e.message : 'Something went wrong'
    return lang === 'zh' ? translateError(msg) : msg.replace(/^(?:rmask|vault): /, '')
  }, [lang])

  return <I18nCtx.Provider value={{ lang, pref, t: messages[lang], setPref, adopt, err }}>{children}</I18nCtx.Provider>
}

export const useI18n = () => useContext(I18nCtx)
export const useT = () => useContext(I18nCtx).t

/** A short "how long ago" in the current language. */
export function useAgo() {
  const t = useT()
  return (iso: string) => {
    const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000)
    if (s < 45) return t.ago.now
    if (s < 3600) return t.ago.min(Math.round(s / 60))
    if (s < 86400) return t.ago.hour(Math.round(s / 3600))
    return new Date(iso).toLocaleDateString(t.ago.locale, { month: 'short', day: 'numeric' })
  }
}
