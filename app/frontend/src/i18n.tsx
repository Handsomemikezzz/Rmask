import { createContext, useCallback, useContext, useEffect, useState } from 'react'
import { api, ProxyError } from './api'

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
      proxy: ['Local Proxy', 'Mask what LLM clients send, restore what comes back'],
    } as Record<'mask' | 'restore' | 'vault' | 'settings' | 'proxy', [string, string]>,
    nav: {
      workbench: 'Workbench',
      proxy: 'Local Proxy',
      vault: 'Vault',
      settings: 'Settings',
    },
    proxyPill: {
      on: (port: number) => `Proxy :${port}`,
      off: 'Proxy off',
      error: 'Proxy error',
      busy: 'Starting…',
      toggle: 'Toggle local proxy',
    },
    back: 'Back',
  },

  workbench: {
    inputTitle: 'Input',
    outputTitle: 'Output',
    maskTitle: 'Masked output',
    restoreTitle: 'Restored output',
    unifiedInput: "Paste text to mask, or paste the agent's reply to restore…",
    unifiedOutput: 'The output appears here. Text containing Rmask placeholders switches to Restore automatically.',
    copyBtn: 'Copy',
    modeMaskedBadge: (n: number) => (n ? `Masked · ${n}` : 'Mask'),
    modeRestoredBadge: (n: number) => (n ? `Restored · ${n} real` : 'Restore'),
    pasteBtn: 'Paste',
    copyInputBtn: 'Copy',
    clearBtn: 'Clear',
    maskSelBtn: 'Mask selection',
    maskSelTip: 'Select text on the left or press ⌘M',
    trySample: 'Try sample',
    pasteFromClip: 'Paste from clipboard',
    emptyHint: 'Supports .env, JSON, YAML, code & logs · Saved to vault only on Copy',
    restoreEmptyHint: "Paste the agent's reply on the left to put real values back",
    actionMask: 'Mask',
    actionRestore: 'Restore',
    sendToRestore: 'Test restore',
    sendToRestoreTip: 'Load masked result into input and switch to Restore',
    sendToRestoreNeedCopy: 'Copy the masked result first to save mappings to the vault',
    copyMaskedBtn: 'Copy masked',
    copyRestoredBtn: 'Copy securely',
    revealBtn: 'Show values',
    hideBtn: 'Hide values',
    maskedBadge: (n: number) => `${n} masked`,
    suggestBadge: (n: number) => `${n} suggested`,
    realBadge: (n: number) => `${pl(n, 'real secret')}`,
    problemBadge: (n: number) => `${n} unresolved`,
    resetOverrides: 'Reset',
    chars: (n: number) => `${n.toLocaleString('en-US')} chars`,
    detectedItems: 'Detected items (click to toggle mask / keep)',
    problemItems: 'Unresolved placeholders',
    autoRestoreHint: 'Placeholders detected — click Restore in the center',
    autoMaskHint: 'No placeholders found — click Mask in the center',
    footerCommitNote: 'Saved to vault only when copied',
    switchToMask: 'Switch to Mask',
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

  proxy: {
    title: 'Local proxy',
    enable: 'Run the local proxy',
    enableTip: 'Starts with Rmask while it is on',
    off: 'Off',
    working: 'Working…',
    listening: (a: string) => `Listening on ${a}`,
    port: 'Port',
    portTip: '1024–65535, on 127.0.0.1 only',
    apply: 'Apply',
    baseUrl: 'Base URL',
    env: 'Environment for LLM clients',
    copyEnv: 'Copy',
    explain: "Only requests sent to this address are masked; anything a client sends elsewhere is not. Clients keep using their own API keys, which Rmask passes to the provider unchanged and never stores.",
    counters: 'Since Rmask started',
    requests: 'Requests',
    forwarded: 'Forwarded and restored',
    rejected: 'Refused or failed',
    masked: 'Values masked',
    restored: 'Placeholders restored',
    notFound: 'Placeholders not found',
    stopped: 'The local proxy is off',
    errors: {
      port_in_use: 'The port is used by another program. Choose another port.',
      listen_failed: "Couldn't listen on this port.",
      locked: "Another copy of Rmask is using the proxy's data folder.",
      key_unavailable: "The proxy's key couldn't be read. If macOS asked for Keychain access, allow it and try again.",
      key_material: "The proxy's key material can't be opened with its key. Nothing was changed.",
      key_missing: "The proxy's key material is missing while mappings exist. Nothing was changed.",
      store_unreadable: "The proxy's mapping journal is damaged. Nothing was changed.",
      policy_unavailable: "The detection rules can't be read, so the proxy doesn't run.",
      policy_rejected: "The proxy refuses these rules: a never-mask value looks like a credential.",
      data_dir: "The proxy's data folder couldn't be opened.",
      start_failed: "The proxy couldn't start.",
      stop_failed: "The proxy stopped, but its mapping journal may not have closed cleanly.",
    } as Record<ProxyError, string>,
  },

  settings: {
    policyBroken: 'The detection rules could not be read, so masking is paused.',
    resetRules: 'Reset rules',
    resetTitle: 'Reset the detection rules?',
    resetBody: 'Your word lists and custom rules are replaced by the defaults. Masking resumes.',
    resetAction: 'Reset rules',

    detection: 'Detection',
    restoreDefaults: 'Restore defaults',
    credentials: 'Credentials',
    personal: 'Personal information',
    actions: { mask: 'Mask', suggest: 'Suggest', off: 'Off' },
    credNoOff: "Credentials can't be turned off",
    heuristic: 'Suggest random-looking strings',
    heuristicTip: 'Suggested only, never masked',

    words: 'Word lists',
    alwaysMask: 'Always mask',
    alwaysTip: 'Every occurrence is masked',
    neverMask: 'Never mask',
    neverTip: 'These exact values stay as written',
    count: (n: number) => pl(n, 'entry', 'entries'),
    importClip: 'Import from clipboard',
    copyList: 'Copy',
    show: 'Show',
    hide: 'Hide',
    termsPlaceholder: 'Names, code names, hostnames',
    allowPlaceholder: 'ops@company.com, build-01',
    add: 'Add',
    removeEntry: (s: string) => `Remove ${s}`,
    ignoreCase: 'Ignore case',
    ignoreCaseTip: 'Letters A–Z only',
    wholeWord: 'Whole words only',
    wholeWordTip: '"ab" does not match "table"',
    tooShort: 'Too short (2 bytes at least)',
    tooLong: (n: number) => `Too long (${n} bytes at most)`,
    tooMany: (n: number) => `At most ${n.toLocaleString('en-US')} entries`,
    duplicate: 'Already in the list',
    skipped: (n: number, why: string) => `${n} not added: ${why}`,

    rules: 'Custom rules',
    noRules: 'No rules yet',
    prefix: 'Prefix',
    regex: 'Regex',
    ruleName: 'Name',
    ruleKind: 'Kind',
    ruleMatch: 'Match by',
    prefixPlaceholder: 'sk-corp-',
    regexPlaceholder: 'corp_[a-z0-9]{16}',
    deleteRule: 'Delete rule',
    nameEmpty: 'Give the rule a name',
    nameLong: (n: number) => `The name is at most ${n} characters`,
    patternShort: 'The pattern needs 2 characters at least',
    patternLong: (n: number) => `The pattern is at most ${n} bytes`,
    badRegex: 'Not a valid regular expression',
    emptyRegex: 'The pattern must not match empty text',
    tooManyRules: (n: number) => `At most ${n} rules`,

    tryIt: 'Try it',
    tryPlaceholder: 'Deploy with key sk-proj-… and email ops@company.com',
    tryLabel: 'Sample text',
    summary: (m: number, s: number) => `${m} will be masked · ${s} suggested`,
    outputLabel: 'Masked output',
    expand: 'Expand',
    collapse: 'Collapse',

    clipboard: 'Clipboard & vault',
    clearAfter: 'Clear clipboard after copying',
    clearTip: 'Restored text holds real secrets',
    never: 'Never',
    seconds: (n: number) => `${n}s`,
    retention: 'Vault retention',
    retentionTip: 'Least used go first; latest mask stays',
    used: (n: number) => `${n.toLocaleString('en-US')} used`,
    openVault: 'Open vault',
    lowerTitle: (n: number) => `Lower the retention target to ${n}?`,
    lowerBody: (n: number) => `Up to ${pl(n, 'older mapping')} will be deleted now (your latest mask is kept). Text using them can no longer be restored.`,
    lowerAction: 'Lower target',
    removed: (n: number) => `${pl(n, 'mapping')} removed`,
    unreadable: 'Unreadable old vault files',
    unreadableTip: 'Set aside when a vault or rules file could not be opened. Never deleted automatically.',
    unreadableInfo: (n: number, mb: string) => `${pl(n, 'file')}, ${mb} MB`,
    unreadableDelete: 'Delete…',
    unreadableTitle: 'Delete the unreadable old files?',
    unreadableBody: (n: number) => `${pl(n, 'file')} from vaults or rules that could not be opened will be deleted. Even if the old key turns up, they cannot be recovered, and the placeholders that came from them can never be restored.`,
    unreadableAction: 'Delete files',
    unreadableDone: (n: number) => `${pl(n, 'file')} deleted`,

    general: 'General',
    language: 'Language',
    system: 'System',

    about: 'About',
    version: 'Version',
    dataDir: 'Data folder',
    copyPath: 'Copy path',
    keyStorage: 'Key storage',
    devBuild: ' · development build',
    scope: 'Coverage and security notes',
    coverageTitle: 'What detection covers',
    notesTitle: 'Security',
    notes: [
      ['Processing', 'On this Mac. Rmask has no analytics and makes no network requests of its own; only the local proxy, when you turn it on, sends masked requests on to the AI provider.'],
      ['Local proxy data', 'local/ in the data folder: mappings encrypted, with their own key kept apart from the vault key'],
      ['Vault file', 'vault.bin — AES-256-GCM, owner-only file'],
      ['Word lists and rules', 'Encrypted with the same key as the vault, in policy.bin'],
      ['Never stored', "The text you paste, the agent's reply, and the restored result"],
      ['Logs', 'Errors only, never containing text or values'],
    ] as [string, N][],
    coverage: [
      ['Credential formats', 'OpenAI/Anthropic/DeepSeek sk- keys, GitHub, GitLab, Slack, Stripe, Google, AWS, Alibaba, Tencent, Hugging Face, JWTs, PEM private keys and more.'],
      ['Values named as secrets', 'password, token, secret, api_key… in .env, YAML, JSON, TOML, XML, code, CLI flags, HTTP headers and connection strings.'],
      ['Passwords in URLs', <>{code('scheme://user:password@host')}; and 密码、令牌、密钥 written in prose.</>],
      ['Personal information', 'phone numbers (Chinese mobile, +country, US), e-mail addresses, Chinese ID numbers, US SSNs, passports and bank card numbers; recognised by their shape (check digits, card prefixes) or by a field named mobile, idCard, 手机号, 银行卡号…'],
      ['Repeats', 'a value masked once is masked everywhere else in the text, and in later texts.'],
      ['Suggestions', 'random-looking strings no rule names are offered, not masked by default.'],
    ] as [string, N][],
    limits: "Rules can't recognise every secret: a short password with no name around it, names and addresses, other business data or internal hostnames are not detected. Review the result before you share it, and mask anything else by hand (⌘M).",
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
      proxy: ['本地代理', '为 LLM 客户端发出的请求脱敏，并还原返回的内容'],
    },
    nav: {
      workbench: '工作台',
      proxy: '本地代理',
      vault: '映射库',
      settings: '规则与设置',
    },
    proxyPill: {
      on: (port) => `代理 :${port}`,
      off: '代理关闭',
      error: '代理异常',
      busy: '处理中…',
      toggle: '切换本地代理',
    },
    back: '返回',
  },

  workbench: {
    inputTitle: '输入内容',
    outputTitle: '输出结果',
    maskTitle: '脱敏结果',
    restoreTitle: '还原结果',
    unifiedInput: '粘贴需要脱敏的内容，或粘贴 Agent 的回复以还原…',
    unifiedOutput: '输出结果会显示在这里。粘贴含占位符的文本会自动切换为还原。',
    copyBtn: '复制结果',
    modeMaskedBadge: (n) => (n ? `脱敏 · ${n} 项` : '脱敏'),
    modeRestoredBadge: (n) => (n ? `还原 · 含 ${n} 处真实值` : '还原'),
    pasteBtn: '粘贴',
    copyInputBtn: '复制',
    clearBtn: '清空',
    maskSelBtn: '脱敏选中项',
    maskSelTip: '选中左侧文本后点击或按 ⌘M',
    trySample: '填入示例',
    pasteFromClip: '从剪贴板粘贴',
    emptyHint: '支持 .env、JSON、YAML、代码与日志 · 仅在复制时写入加密映射库',
    restoreEmptyHint: '将 AI 的回复粘贴到左侧，含占位符的内容可一键还原',
    actionMask: '脱敏',
    actionRestore: '还原',
    sendToRestore: '测试还原',
    sendToRestoreTip: '将右侧脱敏结果放到左侧并切换为还原',
    sendToRestoreNeedCopy: '先复制脱敏结果以写入映射库，再一键测试还原',
    copyMaskedBtn: '复制脱敏结果',
    copyRestoredBtn: '安全复制',
    revealBtn: '显示明文',
    hideBtn: '隐藏明文',
    maskedBadge: (n) => `已脱敏 ${n} 项`,
    suggestBadge: (n) => `${n} 条建议`,
    realBadge: (n) => `含 ${n} 处真实值`,
    problemBadge: (n) => `${n} 处未还原`,
    resetOverrides: '重置选择',
    chars: (n) => `${n.toLocaleString('en-US')} 字符`,
    detectedItems: '识别到的敏感项（点击切换脱敏 / 保留）',
    problemItems: '无法还原的占位符',
    autoRestoreHint: '检测到占位符，建议点击中间「还原」',
    autoMaskHint: '未检测到占位符，建议点击中间「脱敏」',
    footerCommitNote: '点击复制时才写入加密映射库',
    switchToMask: '切换为脱敏',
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

  proxy: {
    title: '本地代理',
    enable: '运行本地代理',
    enableTip: '开启后随 Rmask 启动',
    off: '已关闭',
    working: '处理中…',
    listening: (a) => `正在监听 ${a}`,
    port: '端口',
    portTip: '1024–65535，仅监听 127.0.0.1',
    apply: '应用',
    baseUrl: 'Base URL',
    env: 'LLM 客户端的环境变量',
    copyEnv: '复制',
    explain: '只有发到这个地址的请求会被脱敏，客户端发往其他地址的内容不受保护。客户端继续使用自己的 API Key，Rmask 原样转交给服务商，不保存。',
    counters: '自 Rmask 启动以来',
    requests: '请求',
    forwarded: '已转发并还原',
    rejected: '被拒绝或失败',
    masked: '脱敏的值',
    restored: '还原的占位符',
    notFound: '未找到的占位符',
    stopped: '本地代理已关闭',
    errors: {
      port_in_use: '端口已被其他程序占用，请换一个端口。',
      listen_failed: '无法监听这个端口。',
      locked: '另一个 Rmask 正在使用代理的数据目录。',
      key_unavailable: '无法读取代理的密钥。如果 macOS 请求钥匙串访问，请允许后重试。',
      key_material: '代理的密钥材料无法用其密钥打开，未做任何改动。',
      key_missing: '代理的密钥材料缺失，但映射仍在，未做任何改动。',
      store_unreadable: '代理的映射日志已损坏，未做任何改动。',
      policy_unavailable: '检测规则无法读取，代理不会运行。',
      policy_rejected: '代理拒绝这套规则：某个“从不脱敏”的值看起来是凭据。',
      data_dir: '无法打开代理的数据目录。',
      start_failed: '代理无法启动。',
      stop_failed: '代理已停止，但映射日志可能没有正常关闭。',
    },
  },

  settings: {
    policyBroken: '检测规则无法读取，脱敏已暂停。',
    resetRules: '重置规则',
    resetTitle: '重置检测规则？',
    resetBody: '词表和自定义规则将恢复为默认值，脱敏随即恢复。',
    resetAction: '重置规则',

    detection: '检测',
    restoreDefaults: '恢复默认',
    credentials: '凭据',
    personal: '个人信息',
    actions: { mask: '脱敏', suggest: '建议', off: '关闭' },
    credNoOff: '凭据不可关闭',
    heuristic: '高熵字符串建议',
    heuristicTip: '像随机串的值只提示，不会自动脱敏',

    words: '词表',
    alwaysMask: '总是脱敏',
    alwaysTip: '每次出现都会脱敏',
    neverMask: '从不脱敏',
    neverTip: '完全相同的值保持原样',
    count: (n) => `${n} 项`,
    importClip: '从剪贴板导入',
    copyList: '复制',
    show: '显示',
    hide: '隐藏',
    termsPlaceholder: '人名、代号、主机名',
    allowPlaceholder: 'ops@company.com, build-01',
    add: '添加',
    removeEntry: (s) => `删除 ${s}`,
    ignoreCase: '不区分大小写',
    ignoreCaseTip: '仅限英文字母',
    wholeWord: '仅匹配整词',
    wholeWordTip: '“ab” 不匹配 “table”',
    tooShort: '太短（至少 2 字节）',
    tooLong: (n) => `太长（最多 ${n} 字节）`,
    tooMany: (n) => `最多 ${n.toLocaleString('en-US')} 项`,
    duplicate: '已在列表中',
    skipped: (n, why) => `${n} 项未添加：${why}`,

    rules: '自定义规则',
    noRules: '暂无规则',
    prefix: '前缀',
    regex: '正则',
    ruleName: '名称',
    ruleKind: '类型',
    ruleMatch: '匹配方式',
    prefixPlaceholder: 'sk-corp-',
    regexPlaceholder: 'corp_[a-z0-9]{16}',
    deleteRule: '删除规则',
    nameEmpty: '请填写规则名称',
    nameLong: (n) => `名称最多 ${n} 个字符`,
    patternShort: '规则内容至少 2 个字符',
    patternLong: (n) => `规则内容最多 ${n} 字节`,
    badRegex: '正则表达式无效',
    emptyRegex: '规则不能匹配空文本',
    tooManyRules: (n) => `最多 ${n} 条规则`,

    tryIt: '试一试',
    tryPlaceholder: '用密钥 sk-proj-… 部署，发邮件给 ops@company.com',
    tryLabel: '示例文本',
    summary: (m, s) => `将脱敏 ${m} 项 · 建议 ${s} 项`,
    outputLabel: '脱敏后输出',
    expand: '展开',
    collapse: '收起',

    clipboard: '剪贴板与映射库',
    clearAfter: '复制后清除剪贴板',
    clearTip: '还原结果含真实密钥，到时清除',
    never: '从不',
    seconds: (n) => `${n} 秒`,
    retention: '映射库保留',
    retentionTip: '最久未使用的先清理，最近一次保留',
    used: (n) => `已用 ${n.toLocaleString('en-US')} 条`,
    openVault: '打开映射库',
    lowerTitle: (n) => `把保留目标降到 ${n}？`,
    lowerBody: (n) => `将立即删除最多 ${n} 条较早的映射（最近一次脱敏会保留）。使用它们的文本将无法再还原。`,
    lowerAction: '降低目标',
    removed: (n) => `已移除 ${n} 条映射`,
    unreadable: '无法读取的旧映射库文件',
    unreadableTip: '映射库或规则文件无法打开时被移到一旁，不会自动删除',
    unreadableInfo: (n, mb) => `${n} 个，共 ${mb} MB`,
    unreadableDelete: '删除…',
    unreadableTitle: '删除无法读取的旧文件？',
    unreadableBody: (n) => `将删除 ${n} 个来自无法打开的旧映射库或规则的文件。删除后即使找回旧密钥也无法恢复，之前对应的占位符将永远无法还原。`,
    unreadableAction: '删除文件',
    unreadableDone: (n) => `已删除 ${n} 个文件`,

    general: '通用',
    language: '语言',
    system: '跟随系统',

    about: '关于',
    version: '版本',
    dataDir: '数据目录',
    copyPath: '复制路径',
    keyStorage: '密钥存储',
    devBuild: ' · 开发版',
    scope: '检测范围与安全说明',
    coverageTitle: '检测范围',
    notesTitle: '安全',
    notes: [
      ['处理位置', '在这台 Mac 上。Rmask 没有统计，自己不发起网络请求；只有你打开本地代理后，它会把脱敏后的请求转发给 AI 服务商。'],
      ['本地代理数据', '数据目录下的 local/：映射加密保存，密钥与映射库密钥分开存放'],
      ['映射库文件', 'vault.bin，AES-256-GCM 加密，仅所有者可读写'],
      ['词表与规则', '用映射库同一把钥匙加密保存在 policy.bin'],
      ['从不保存', '你粘贴的原文、Agent 的回复和还原结果'],
      ['日志', '只记录错误，从不包含文本或值'],
    ],
    coverage: [
      ['凭据格式', 'OpenAI/Anthropic/DeepSeek 的 sk- 密钥、GitHub、GitLab、Slack、Stripe、Google、AWS、阿里云、腾讯云、Hugging Face、JWT、PEM 私钥等。'],
      ['以敏感名称命名的值', '.env、YAML、JSON、TOML、XML、代码、命令行参数、HTTP 头和连接串中的 password、token、secret、api_key 等。'],
      ['URL 中的密码', <>{code('scheme://user:password@host')}，以及正文中写明的密码、令牌、密钥。</>],
      ['个人信息', '手机号与电话（中国手机号、+国家码、美国号码）、邮箱、身份证号、美国 SSN、护照号、银行卡号；按格式（校验位、卡号前缀）识别，或按 mobile、idCard、手机号、银行卡号等字段名识别。'],
      ['重复出现', '一个值被脱敏后，文本中其他出现处以及之后的文本里都会一并脱敏。'],
      ['建议', '看起来像随机串、但没有规则命中的值只作为建议，默认不脱敏。'],
    ],
    limits: '规则无法识别所有敏感信息：周围没有字段名的短密码、姓名和地址、其他业务数据、内网主机名等都不会被检测。分享前请检查结果，其余内容可按 ⌘M 手动脱敏。',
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
  'the limit must be between 1 and 200000': '保留数量必须在 1 到 200000 之间',
  'the vault is not available': '映射库不可用',
  "couldn't save the mappings, so nothing was copied": '映射保存失败，因此未复制任何内容',
  'nothing to reveal': '没有可显示的值',
  "couldn't delete the mappings": '无法删除映射',
  "couldn't clear the vault": '无法清空映射库',
  'invalid clipboard delay': '无效的剪贴板清除时长',
  'invalid language': '无效的语言',
  'invalid port': '无效的端口',
  "couldn't move the unreadable vault aside": '无法移走无法读取的映射库文件',
  "couldn't write to the clipboard": '无法写入剪贴板',
  'the vault key is not in the Keychain': '钥匙串中没有映射库密钥',
  'the Keychain item for Rmask holds an invalid key': '钥匙串中 Rmask 的条目包含无效密钥',
  'Rmask backend is not connected': '未连接到 Rmask 后端',
  'Something went wrong': '出错了',
  'credential kinds cannot be turned off': '凭据类型不能关闭',
  'unknown detection kind': '未知的检测类型',
  'unknown action': '未知的处理方式',
  'term is too short': '词太短',
  'term is too long': '词太长',
  'too many entries': '条目过多',
  'too many rules': '规则过多',
  'invalid regular expression': '正则表达式无效',
  'pattern matches empty text': '规则不能匹配空文本',
  'unknown kind': '未知的类型',
  'unknown match type': '未知的匹配方式',
  'detection rules could not be read': '无法读取检测规则',
  "couldn't save the detection rules": '检测规则保存失败',
  "couldn't move the unreadable detection rules aside": '无法移走无法读取的检测规则文件',
  'the detection policy is not valid': '检测规则无效',
  'the development key file is invalid': '开发密钥文件无效',
  "couldn't read the development key file": '无法读取开发密钥文件',
  "couldn't write the development key file": '无法写入开发密钥文件',
  "couldn't delete some of the unreadable files": '部分无法读取的旧文件删除失败',
  'read the vault key from the Keychain': '从钥匙串读取映射库密钥',
  'store the vault key in the Keychain': '把映射库密钥存入钥匙串',
  'remove the old vault key from the Keychain': '从钥匙串移除旧的映射库密钥',
  'the local proxy key is not in the Keychain': '钥匙串中没有本地代理的密钥',
  'read the local proxy key from the Keychain': '从钥匙串读取本地代理的密钥',
  'store the local proxy key in the Keychain': '把本地代理的密钥存入钥匙串',
  'remove the old local proxy key from the Keychain': '从钥匙串移除旧的本地代理密钥',
}
const zhErrorPatterns: [RegExp, (m: RegExpMatchArray) => string][] = [
  [/^detector (\S+) failed$/, (m) => `检测器 ${m[1]} 出错`],
  [/^rule (\d+)$/, (m) => `第 ${m[1]} 条规则`],
  [/^the name must be (\d+) to (\d+) characters$/, (m) => `名称必须为 ${m[1]} 到 ${m[2]} 个字符`],
  [/^the pattern must be (\d+) to (\d+) characters$/, (m) => `规则内容必须为 ${m[1]} 到 ${m[2]} 个字符`],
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
