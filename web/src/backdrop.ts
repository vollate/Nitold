import type { MouseEvent } from 'react'

export function backdropClick({
  target,
  currentTarget,
  clientX,
  clientY,
  detail,
}: MouseEvent<HTMLDialogElement>) {
  if (target !== currentTarget || !detail || (!clientX && !clientY)) return false
  const { left, right, top, bottom } = currentTarget.getBoundingClientRect()
  return clientX < left || clientX >= right || clientY < top || clientY >= bottom
}
