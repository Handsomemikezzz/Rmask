// Small line icons, drawn for Rmask (16px grid, 1.5px stroke).
type P = { size?: number; className?: string }

const S = ({ size = 16, className, children }: P & { children: React.ReactNode }) => (
  <svg width={size} height={size} viewBox="0 0 16 16" fill="none" stroke="currentColor" strokeWidth={1.5}
    strokeLinecap="round" strokeLinejoin="round" className={className} aria-hidden="true">{children}</svg>
)

export const Logo = ({ size = 26 }: { size?: number }) => (
  <svg width={size} height={size} viewBox="0 0 28 28" aria-hidden="true">
    <defs>
      <linearGradient id="rmg" x1="0" y1="0" x2="1" y2="1">
        <stop offset="0" stopColor="#8b7bff" />
        <stop offset="1" stopColor="#5a45f0" />
      </linearGradient>
    </defs>
    <rect width="28" height="28" rx="8" fill="url(#rmg)" />
    <rect x="6" y="8.5" width="16" height="4" rx="2" fill="#fff" />
    <rect x="6" y="15.5" width="7" height="4" rx="2" fill="#fff" opacity="0.55" />
    <rect x="15" y="15.5" width="7" height="4" rx="2" fill="#fff" opacity="0.9" />
  </svg>
)

export const IconMask = (p: P) => <S {...p}><path d="M8 1.75 2.75 3.75v4c0 3.2 2.2 5.6 5.25 6.5 3.05-.9 5.25-3.3 5.25-6.5v-4L8 1.75Z" /><path d="M5.5 7.75h5" /></S>
export const IconRestore = (p: P) => <S {...p}><path d="M3 6.5h7a3.25 3.25 0 0 1 0 6.5H7" /><path d="M5.5 4 3 6.5 5.5 9" /></S>
export const IconVault = (p: P) => <S {...p}><rect x="2.5" y="2.75" width="11" height="10.5" rx="2" /><circle cx="8" cy="8" r="2.25" /><path d="M8 5.75V4.5M8 11.5v-1.25M5.75 8H4.5M11.5 8h-1.25" /></S>
// Gear: 8 teeth on a 16px grid (outer r 6.7, root r 5), hand-generated; hub hole in the middle.
export const IconSettings = (p: P) => <S {...p}><path d="M6.88 3.13L6.95 1.38L9.05 1.38L9.12 3.13A5 5 0 0 1 10.65 3.76L11.94 2.58L13.42 4.06L12.24 5.35A5 5 0 0 1 12.87 6.88L14.62 6.95L14.62 9.05L12.87 9.12A5 5 0 0 1 12.24 10.65L13.42 11.94L11.94 13.42L10.65 12.24A5 5 0 0 1 9.12 12.87L9.05 14.62L6.95 14.62L6.88 12.87A5 5 0 0 1 5.35 12.24L4.06 13.42L2.58 11.94L3.76 10.65A5 5 0 0 1 3.13 9.12L1.38 9.05L1.38 6.95L3.13 6.88A5 5 0 0 1 3.76 5.35L2.58 4.06L4.06 2.58L5.35 3.76A5 5 0 0 1 6.88 3.13Z" /><circle cx="8" cy="8" r="2" /></S>
export const IconCopy = (p: P) => <S {...p}><rect x="5.25" y="5.25" width="8.5" height="8.5" rx="2" /><path d="M10.75 5.25V4a1.75 1.75 0 0 0-1.75-1.75H4A1.75 1.75 0 0 0 2.25 4v5c0 .97.78 1.75 1.75 1.75h1.25" /></S>
export const IconCheck = (p: P) => <S {...p}><path d="m3.25 8.25 3 3 6.5-6.5" /></S>
export const IconClipboard = (p: P) => <S {...p}><rect x="3.25" y="2.75" width="9.5" height="11.5" rx="2" /><path d="M6 2.75h4v1.5H6z" /><path d="M5.75 7.5h4.5M5.75 10h3" /></S>
export const IconTrash = (p: P) => <S {...p}><path d="M2.75 4.25h10.5M6.25 4.25V2.75h3.5v1.5M4 4.25l.6 8.4c.06.9.8 1.6 1.7 1.6h3.4c.9 0 1.64-.7 1.7-1.6l.6-8.4" /></S>
export const IconEye = (p: P) => <S {...p}><path d="M1.75 8S4 3.75 8 3.75 14.25 8 14.25 8 12 12.25 8 12.25 1.75 8 1.75 8Z" /><circle cx="8" cy="8" r="1.9" /></S>
export const IconEyeOff = (p: P) => <S {...p}><path d="M6.3 4C6.84 3.84 7.4 3.75 8 3.75c4 0 6.25 4.25 6.25 4.25a11 11 0 0 1-1.9 2.5M4.1 5.1A10.8 10.8 0 0 0 1.75 8S4 12.25 8 12.25c1.1 0 2.08-.32 2.92-.8" /><path d="m2.5 2.5 11 11" /></S>
export const IconSparkle = (p: P) => <S {...p}><path d="M8 2.25v2.5M8 11.25v2.5M2.25 8h2.5M11.25 8h2.5" /><path d="M8 5.5 9 7l1.5 1L9 9l-1 1.5L7 9 5.5 8 7 7z" /></S>
export const IconAlert = (p: P) => <S {...p}><path d="M8 2 1.75 13h12.5L8 2Z" /><path d="M8 6.5v3M8 11.4v.1" /></S>
export const IconInfo = (p: P) => <S {...p}><circle cx="8" cy="8" r="6.25" /><path d="M8 7.25v4M8 4.9v.1" /></S>
export const IconX = (p: P) => <S {...p}><path d="m4 4 8 8M12 4l-8 8" /></S>
export const IconPlus = (p: P) => <S {...p}><path d="M8 3.25v9.5M3.25 8h9.5" /></S>
export const IconSearch = (p: P) => <S {...p}><circle cx="7" cy="7" r="4.25" /><path d="m10.25 10.25 3.5 3.5" /></S>
export const IconArrowRight = (p: P) => <S {...p}><path d="M3 8h10M9 4l4 4-4 4" /></S>
export const IconLock = (p: P) => <S {...p}><rect x="3" y="7" width="10" height="7" rx="2" /><path d="M5.25 7V5.25a2.75 2.75 0 0 1 5.5 0V7" /></S>
export const IconShieldCheck = (p: P) => <S {...p}><path d="M8 1.75 2.75 3.75v4c0 3.2 2.2 5.6 5.25 6.5 3.05-.9 5.25-3.3 5.25-6.5v-4L8 1.75Z" /><path d="m5.6 8 1.7 1.7 3.1-3.2" /></S>
export const IconSpinner = (p: P) => <S {...p} className={'spin ' + (p.className ?? '')}><path d="M8 2a6 6 0 1 0 6 6" /></S>
export const IconDoc = (p: P) => <S {...p}><path d="M4 1.75h5l3 3v9.5H4z" /><path d="M9 1.75v3h3M6 8h4M6 10.5h4" /></S>
export const IconEraser = (p: P) => <S {...p}><path d="M9.5 2.75 13.25 6.5 7.5 12.25H4.75L2.75 10.25z" /><path d="M6.25 6 10 9.75M7.5 12.25h5.75" /></S>
export const IconCursor = (p: P) => <S {...p}><path d="M3.5 2.75h9M3.5 13.25h9M8 2.75v10.5" /></S>
export const IconArrowLeft = (p: P) => <S {...p}><path d="M13 8H3M7 4L3 8l4 4" /></S>
export const IconSwap = (p: P) => <S {...p}><path d="M2.5 5.5h11M10.5 2.5l3 3-3 3M13.5 10.5h-11M5.5 7.5l-3 3 3 3" /></S>
export const IconProxy = (p: P) => <S {...p}><rect x="5.25" y="4.25" width="5.5" height="7.5" rx="1.5" /><path d="M1.75 8h3.5M10.75 8h3.5M12.25 6l2 2-2 2" /></S>
