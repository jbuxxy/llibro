<!-- Every popup: a dimmed backdrop and a panel that is a bottom sheet on
     phones (swipe it down to close) and a centred card on wider screens.
     It slides or fades in and out (lib/motion.ts), closes on Escape (only the
     topmost one) and on a tap outside, and takes focus while it's open. -->
<script lang="ts" module>
  // Open sheets, newest last: Escape closes only the one on top.
  const stack: symbol[] = []
</script>

<script lang="ts">
  import { onMount, type Snippet } from 'svelte'
  import { backdrop, drag, reduced, sheet } from './motion'

  let {
    onClose,
    label,
    labelledby,
    alert = false,
    z = 'z-20',
    class: cls = 'max-w-3xl',
    handle = true,
    children,
  }: {
    onClose: () => void
    label?: string
    labelledby?: string
    alert?: boolean // a confirm box (role alertdialog), not dismissed by a swipe
    z?: string
    class?: string // the panel's width and layout
    handle?: boolean
    children: Snippet
  } = $props()

  const me = Symbol()
  let panel: HTMLElement | undefined = $state()
  let dy = $state(0) // how far the sheet is being dragged down
  let dragging = $state(false)

  onMount(() => {
    stack.push(me)
    const before = document.activeElement as HTMLElement | null
    if (!panel?.contains(document.activeElement)) panel?.focus({ preventScroll: true })
    drag.offset = 0
    return () => {
      stack.splice(stack.indexOf(me), 1)
      before?.focus?.({ preventScroll: true })
    }
  })

  function onKey(e: KeyboardEvent) {
    if (e.key === 'Escape' && stack.at(-1) === me) {
      e.stopPropagation()
      onClose()
    }
  }

  // Swipe down to close (phones). Starts only when the sheet is scrolled to
  // its top and the finger moves down, so it never fights scrolling.
  let startY = 0
  let scroller: HTMLElement | null = null // what the finger would scroll
  let lastY = 0
  let lastT = 0
  let speed = 0
  $effect(() => {
    const el = panel
    if (!el || alert) return
    const down = (e: TouchEvent) => {
      if (innerWidth >= 640 || e.touches.length !== 1) return
      startY = lastY = e.touches[0].clientY
      lastT = e.timeStamp
      scroller = el
      for (let n = e.target as HTMLElement | null; n && n !== el; n = n.parentElement) {
        const oy = getComputedStyle(n).overflowY
        if ((oy === 'auto' || oy === 'scroll') && n.scrollHeight > n.clientHeight) {
          scroller = n
          break
        }
      }
      speed = 0
      dragging = false
    }
    const move = (e: TouchEvent) => {
      if (innerWidth >= 640 || e.touches.length !== 1) return
      const y = e.touches[0].clientY
      const d = y - startY
      if (!dragging && (d <= 4 || el.scrollTop > 0 || (scroller?.scrollTop ?? 0) > 0)) return
      dragging = true
      e.preventDefault()
      dy = Math.max(0, d)
      speed = (y - lastY) / Math.max(1, e.timeStamp - lastT)
      lastY = y
      lastT = e.timeStamp
    }
    const up = () => {
      if (!dragging) return
      dragging = false
      if (dy > 110 || speed > 0.6) {
        drag.offset = dy
        onClose()
      } else {
        dy = 0 // springs back (the transition below)
      }
    }
    el.addEventListener('touchstart', down, { passive: true })
    el.addEventListener('touchmove', move, { passive: false })
    el.addEventListener('touchend', up)
    el.addEventListener('touchcancel', up)
    return () => {
      el.removeEventListener('touchstart', down)
      el.removeEventListener('touchmove', move)
      el.removeEventListener('touchend', up)
      el.removeEventListener('touchcancel', up)
    }
  })
  const fade = $derived(dy ? Math.max(0.35, 1 - dy / 500) : 1)
</script>

<svelte:window onkeydown={onKey} />

<div class="fixed inset-0 {z} flex items-end justify-center {alert ? 'p-4' : 'sm:p-6'} sm:items-center" role="presentation">
  <div class="absolute inset-0 bg-black/60" style:opacity={fade} transition:backdrop|global onclick={onClose} role="presentation"></div>
  <div
    bind:this={panel}
    class="card relative w-full {alert ? '' : 'rounded-b-none sm:rounded-b-lg'} outline-none {cls}"
    style:transform={dy ? `translateY(${dy}px)` : undefined}
    style:transition={dragging || reduced() ? 'none' : 'transform 320ms var(--ease-spring)'}
    role={alert ? 'alertdialog' : 'dialog'}
    aria-modal="true"
    aria-label={label}
    aria-labelledby={labelledby}
    tabindex="-1"
    transition:sheet|global
  >
    {#if handle && !alert}
      <div class="pointer-events-none sticky top-0 z-10 -mb-3 flex h-3 justify-center pt-1.5 sm:hidden" aria-hidden="true">
        <span class="h-1 w-10 rounded-full bg-ink-3/40"></span>
      </div>
    {/if}
    {@render children()}
  </div>
</div>
