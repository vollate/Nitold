import { useEffect, useState, type FocusEvent, type PointerEvent, type RefObject } from 'react'

export type DisplayMode = 'normal' | 'web-fullscreen' | 'native-fullscreen'

export function isReaderEdge(clientY: number, rect: Pick<DOMRect, 'top' | 'height'>): boolean {
  const y = clientY - rect.top
  const edge = Math.min(56, rect.height / 4)
  return rect.height > 0 && y >= 0 && y <= rect.height && (y <= edge || rect.height - y <= edge)
}

export function shouldShowBars(
  mode: DisplayMode,
  state: { atEdge: boolean; hovering: boolean; locked: boolean },
): boolean {
  return mode === 'normal' || state.atEdge || state.hovering || state.locked
}

export function useReaderDisplay({
  readerRef,
  locked,
  onError,
}: {
  readerRef: RefObject<HTMLElement | null>
  locked: boolean
  onError: (error: unknown) => void
}) {
  const [web, setWeb] = useState(false)
  const [native, setNative] = useState(false)
  const [nativeSupported, setNativeSupported] = useState(false)
  const [atEdge, setAtEdge] = useState(false)
  const [hovering, setHovering] = useState(false)
  const [focused, setFocused] = useState(false)
  const [lingering, setLingering] = useState(false)
  const [touchEdge, setTouchEdge] = useState(false)
  const mode: DisplayMode = native ? 'native-fullscreen' : web ? 'web-fullscreen' : 'normal'
  const isFullscreen = mode !== 'normal'
  const show = shouldShowBars(mode, {
    atEdge: atEdge || touchEdge,
    hovering,
    locked: locked || focused,
  })

  useEffect(() => {
    if (!touchEdge) return
    if (!isFullscreen) return setTouchEdge(false)
    // A tap has no persistent hover. Allow time to reach the revealed controls.
    const timer = window.setTimeout(() => setTouchEdge(false), 3000)
    return () => window.clearTimeout(timer)
  }, [touchEdge, isFullscreen])

  useEffect(() => {
    if (show) {
      setLingering(isFullscreen)
      return
    }
    if (!lingering) return
    const timer = window.setTimeout(() => setLingering(false), 200)
    return () => window.clearTimeout(timer)
  }, [show, isFullscreen, lingering])

  useEffect(() => {
    const reader = readerRef.current
    if (!reader) return
    setNativeSupported(
      document.fullscreenEnabled !== false &&
        typeof reader.requestFullscreen === 'function' &&
        typeof document.exitFullscreen === 'function',
    )
    function sync() {
      const active = document.fullscreenElement === reader
      setNative(active)
      if (active) setWeb(false)
    }
    sync()
    document.addEventListener('fullscreenchange', sync)
    document.addEventListener('fullscreenerror', sync)
    return () => {
      document.removeEventListener('fullscreenchange', sync)
      document.removeEventListener('fullscreenerror', sync)
    }
  }, [readerRef])

  function revealForTab(reverse: boolean) {
    setLingering(true)
    // Wait for React to remove inert before focusing the first/last control.
    requestAnimationFrame(() => {
      const controls = readerRef.current?.querySelectorAll<HTMLElement>(
        ':is(.reader-head, .reader-foot) :is(a[href], button:enabled, input:enabled)',
      )
      if (controls?.length) controls[reverse ? controls.length - 1 : 0].focus()
    })
  }

  function clearBarFocus() {
    const active = document.activeElement
    if (active instanceof HTMLElement && active.closest('.reader-head, .reader-foot')) active.blur()
    setFocused(false)
  }

  function exitWebFullscreen() {
    setWeb(false)
  }

  async function toggleWebFullscreen() {
    if (mode === 'web-fullscreen') return exitWebFullscreen()
    clearBarFocus()
    // Queue the web view underneath native fullscreen so the exit event never shows normal mode.
    setWeb(true)
    if (readerRef.current && document.fullscreenElement === readerRef.current) {
      try {
        await document.exitFullscreen()
      } catch (error) {
        setWeb(false)
        onError(error)
      }
    }
  }

  async function toggleNativeFullscreen() {
    const reader = readerRef.current
    if (!reader || !nativeSupported) return onError('reader.fullscreenUnsupported')
    try {
      if (document.fullscreenElement === reader) await document.exitFullscreen()
      else {
        clearBarFocus()
        await reader.requestFullscreen()
      }
    } catch {
      // The rejected promise reports the error; fullscreenerror only synchronizes state.
      onError('reader.fullscreenUnsupported')
    }
  }

  function onPointerDownCapture(event: PointerEvent<HTMLElement>) {
    setFocused(false)
    if (
      isFullscreen &&
      event.pointerType === 'touch' &&
      isReaderEdge(event.clientY, event.currentTarget.getBoundingClientRect())
    )
      setTouchEdge(true)
  }

  function onPointerMove(event: PointerEvent<HTMLElement>) {
    if (event.pointerType === 'touch') return
    if (touchEdge) setTouchEdge(false)
    if (isFullscreen) {
      const edge = isReaderEdge(event.clientY, event.currentTarget.getBoundingClientRect())
      setAtEdge(edge)
      if (!edge && focused) setFocused(false)
    } else if (atEdge) setAtEdge(false)
  }

  function onPointerLeave() {
    setAtEdge(false)
    setHovering(false)
  }

  const barHoverHandlers = {
    onPointerEnter: () => setHovering(true),
    onPointerLeave: () => setHovering(false),
    // Mouse focus survives a click or range drag long after the pointer leaves.
    onFocus: (event: FocusEvent<HTMLElement>) => setFocused(event.target.matches(':focus-visible')),
    onBlur: () => setFocused(false),
  }

  return {
    mode,
    isFullscreen,
    nativeSupported,
    barsVisible: show || lingering,
    revealForTab,
    toggleWebFullscreen,
    toggleNativeFullscreen,
    exitWebFullscreen,
    onPointerDownCapture,
    onPointerMove,
    onPointerLeave,
    barHoverHandlers,
  }
}
