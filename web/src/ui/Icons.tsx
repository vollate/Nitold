import type { ReactNode } from 'react'

type IconProps = { size?: number; className?: string }

function Svg({ size = 18, className, children }: IconProps & { children: ReactNode }) {
  return (
    <svg
      viewBox="0 0 24 24"
      width={size}
      height={size}
      className={className}
      stroke="currentColor"
      strokeWidth={1.75}
      strokeLinecap="round"
      strokeLinejoin="round"
      fill="none"
      aria-hidden="true"
      focusable="false"
    >
      {children}
    </svg>
  )
}

function icon(children: ReactNode) {
  return function Icon(props: IconProps) {
    return <Svg {...props}>{children}</Svg>
  }
}

export const Help = icon(
  <>
    <circle cx="12" cy="12" r="9" />
    <path d="M9 9a3 3 0 1 1 4.5 2.6Q12 12.5 12 14m0 3h.01" />
  </>,
)
export const Sparkle = icon(<path d="M12 2q1 9 10 10-9 1-10 10Q11 13 2 12q9-1 10-10Z" />)
export const Search = icon(
  <>
    <circle cx="10.5" cy="10.5" r="6.5" />
    <path d="m16 16 5 5" />
  </>,
)
export const Globe = icon(
  <>
    <circle cx="12" cy="12" r="9" />
    <ellipse cx="12" cy="12" rx="4" ry="9" />
    <path d="M3 12h18" />
  </>,
)
export const Contrast = icon(
  <>
    <circle cx="12" cy="12" r="9" />
    <path d="M12 3a9 9 0 0 1 0 18Z" fill="currentColor" />
  </>,
)
export const List = icon(<path d="M3 6h18M3 12h18M3 18h18" />)
export const ListCompact = icon(<path d="M3 4h5v5H3zM11 6.5h10M3 15h5v5H3zM11 17.5h10" />)
export const ListExtended = icon(<path d="M3 4h8v16H3zM14 6h7M14 12h7M14 18h5" />)
export const ArrowLeft = icon(<path d="M20 12H4m7-7-7 7 7 7" />)
export const ArrowUp = icon(<path d="M12 20V4m-7 7 7-7 7 7" />)
export const ArrowDown = icon(<path d="M12 4v16m-7-7 7 7 7-7" />)
export const ChevronLeft = icon(<path d="m15 6-6 6 6 6" />)
export const ChevronRight = icon(<path d="m9 6 6 6-6 6" />)
export const ChevronDown = icon(<path d="m6 9 6 6 6-6" />)
export const ChevronsLeft = icon(<path d="m18 6-6 6 6 6M11 6l-6 6 6 6" />)
export const ChevronsRight = icon(<path d="m6 6 6 6-6 6m7-12 6 6-6 6" />)
export const ChevronsLeftToLine = icon(<path d="M3 6v12M14 6l-6 6 6 6m7-12-6 6 6 6" />)
export const ChevronsRightToLine = icon(<path d="M21 6v12M10 6l6 6-6 6M3 6l6 6-6 6" />)
export const BookNext = icon(
  <path d="M14 7V3H6a2 2 0 0 0-2 2v14a2 2 0 0 1 2-2h8v4H6a2 2 0 0 1-2-2m6-7h11m-4-4 4 4-4 4" />,
)
export const BookOpen = icon(<path d="M12 6Q8 3 2 4v14q6-1 10 2 4-3 10-2V4q-6-1-10 2v14" />)
export const Grid = icon(<path d="M3 3h7v7H3zM14 3h7v7h-7zM3 14h7v7H3zM14 14h7v7h-7z" />)
export const Info = icon(
  <>
    <circle cx="12" cy="12" r="9" />
    <path d="M12 8h.01M11 12h1v4h1" />
  </>,
)
export const Settings = icon(
  <>
    <path d="m10 2-.6 2.5-2 .9L5 4.2 2.8 8l2 1.7v4.6l-2 1.7L5 19.8l2.4-1.2 2 .9L10 22h4l.6-2.5 2-.9 2.4 1.2 2.2-3.8-2-1.7V9.7l2-1.7L19 4.2l-2.4 1.2-2-.9L14 2z" />
    <circle cx="12" cy="12" r="3" />
  </>,
)

const frame = <rect x="2" y="4" width="20" height="16" rx="2" />
export const WebFullscreen = icon(
  <>
    {frame}
    <path d="M6 11V8h3m-3 0 4 4m8 1v3h-3m3 0-4-4" />
  </>,
)
export const ExitWebFullscreen = icon(
  <>
    {frame}
    <path d="M10 8v4H6m0-4 4 4m4 4v-4h4m0 4-4-4" />
  </>,
)
export const NativeFullscreen = icon(<path d="M3 9V3h6m6 0h6v6m0 6v6h-6m-6 0H3v-6" />)
export const ExitNativeFullscreen = icon(<path d="M9 3v6H3m12-6v6h6M9 21v-6H3m12 6v-6h6" />)
export function Heart({ filled = false, ...props }: IconProps & { filled?: boolean }) {
  return (
    <Svg {...props}>
      <path fill={filled ? 'currentColor' : 'none'} d="M12 21 4 13C-2 7 6 0 12 6c6-6 14 1 8 7z" />
    </Svg>
  )
}
export const Puzzle = icon(
  <path d="M4 5h6a2.5 2.5 0 1 1 5 0h4v5a2.5 2.5 0 1 1 0 5v5h-5a2.5 2.5 0 1 0-5 0H4v-5a2.5 2.5 0 1 0 0-5z" />,
)
export const FolderPlus = icon(
  <path d="M2 6a2 2 0 0 1 2-2h5l3 3h8a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2zM9 13h6m-3-3v6" />,
)
export const Plus = icon(<path d="M5 12h14M12 5v14" />)
export const Pencil = icon(<path d="m3 21 1-5L16.5 3.5a2.83 2.83 0 0 1 4 4L8 20zM14 6l4 4" />)
export const GripVertical = icon(
  <>
    <circle cx="9" cy="5" r="0.8" />
    <circle cx="15" cy="5" r="0.8" />
    <circle cx="9" cy="12" r="0.8" />
    <circle cx="15" cy="12" r="0.8" />
    <circle cx="9" cy="19" r="0.8" />
    <circle cx="15" cy="19" r="0.8" />
  </>,
)
export const Trash2 = icon(<path d="M3 6h18M9 6V3h6v3M5 6l1 15h12l1-15M10 10v7m4-7v7" />)
export const Download = icon(<path d="M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4" />)
export const X = icon(<path d="M5 5l14 14M19 5 5 19" />)
export const Refresh = icon(
  <path d="M21 4v6h-6M3 20v-6h6M21 10a9 9 0 0 0-17-2m-1 6a9 9 0 0 0 17 2" />,
)
export const Copy = icon(
  <>
    <rect x="8" y="8" width="13" height="13" rx="2" />
    <path d="M16 5a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v9a2 2 0 0 0 2 2" />
  </>,
)
export const Zap = icon(<path d="M14 2 3 14h8l-1 8 11-12h-8z" />)
export const Check = icon(<path d="m4 12 5 5L20 6" />)
