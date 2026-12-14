// Vendored from @shadcn/react 0.3.0 (MIT; see LICENSE in site/src/vendor).
// Upstream: https://github.com/shadcn-ui/ui/tree/b1c580c/packages/react/src/message-scroller
// Local deviations must be marked LOCAL CHANGE.

import * as React from "react"

import {
  getElementScrollTop,
  getElementViewportTop,
  getMaxScrollTop,
  getTailSpacerHeight,
} from "./geometry"
import { AUTOSCROLLING_CLEAR_DELAY, SCROLL_POSITION_EPSILON } from "./types"
import type { MessageScrollerScrollOptions } from "./types"
import type { MessageScrollerRefs } from "./use-message-scroller-refs"

// Imperative scroll primitives, split from the controller so the move mechanics
// live apart from the policy that decides when to run them. Each command resolves
// a target scrollTop and returns false when the viewport is not mounted yet.
function useMessageScrollerCommands({
  refs,
  commitScrollState,
  scheduleStateCommit,
  scheduleVisibilitySync,
}: {
  refs: MessageScrollerRefs
  commitScrollState: () => void
  scheduleStateCommit: () => void
  scheduleVisibilitySync: () => void
}) {
  const {
    spacerTargetRef, // LOCAL CHANGE
    autoScrollRef,
    autoscrollingRef,
    autoscrollingTimeoutRef,
    contentRef,
    defaultScrollPositionAppliedRef,
    itemCountRef,
    lastScrollTopRef, // LOCAL CHANGE
    messageElementsRef,
    modeRef,
    pendingScrollToMessageRef,
    prependRestoreRef,
    scrollMarginRef,
    scrollPreviousItemPeekRef,
    spacerGapRef,
    spacerHeightRef,
    spacerRef,
    viewportRef,
    // LOCAL CHANGE
    followSuppressedRef,
    revealedItemRef,
  } = refs

  const setAutoScrolling = React.useCallback(
    (autoscrolling: boolean) => {
      if (autoscrollingTimeoutRef.current !== null) {
        window.clearTimeout(autoscrollingTimeoutRef.current)
        autoscrollingTimeoutRef.current = null
      }

      if (autoscrollingRef.current !== autoscrolling) {
        autoscrollingRef.current = autoscrolling
        commitScrollState()
      }

      if (autoscrolling) {
        autoscrollingTimeoutRef.current = window.setTimeout(() => {
          autoscrollingTimeoutRef.current = null
          autoscrollingRef.current = false
          commitScrollState()
        }, AUTOSCROLLING_CLEAR_DELAY)
      }
    },
    [commitScrollState]
  )

  const setTailSpacerHeight = React.useCallback((height: number) => {
    const spacer = spacerRef.current

    if (!spacer) {
      return
    }

    const nextHeight = Math.max(0, Math.ceil(height))

    if (spacerHeightRef.current === nextHeight) {
      return
    }

    spacerHeightRef.current = nextHeight
    spacer.hidden = nextHeight === 0
    spacer.style.height = `${nextHeight}px`
    spacer.style.marginTop = nextHeight > 0 ? `${-spacerGapRef.current}px` : ""
  }, [])

  const scrollToPosition = React.useCallback(
    (
      scrollTop: number,
      {
        behavior = "auto",
        autoscrolling = false,
      }: {
        behavior?: ScrollBehavior
        autoscrolling?: boolean
      } = {}
    ) => {
      const viewport = viewportRef.current

      if (!viewport) {
        return
      }

      const nextScrollTop = Math.max(0, scrollTop)

      if (
        Math.abs(viewport.scrollTop - nextScrollTop) <= SCROLL_POSITION_EPSILON
      ) {
        viewport.scrollTop = nextScrollTop
        commitScrollState()
        return
      }

      if (autoscrolling) {
        setAutoScrolling(true)
      }

      viewport.scrollTo({
        top: nextScrollTop,
        behavior,
      })
      scheduleStateCommit()
    },
    [commitScrollState, scheduleStateCommit, setAutoScrolling]
  )

  // LOCAL CHANGE
  const clearTailSpacer = React.useCallback(() => {
    spacerTargetRef.current = null
    setTailSpacerHeight(0)
  }, [setTailSpacerHeight])

  const scrollToStart = React.useCallback(
    ({ behavior = "auto" }: MessageScrollerScrollOptions = {}) => {
      if (!viewportRef.current) {
        return false
      }

      followSuppressedRef.current = false // LOCAL CHANGE
      clearTailSpacer() // LOCAL CHANGE
      modeRef.current = "free-scrolling"
      scrollToPosition(0, { behavior })
      scheduleVisibilitySync()

      return true
    },
    [clearTailSpacer, scheduleVisibilitySync, scrollToPosition]
  )

  // LOCAL CHANGE: returns the target's start offset, or null if unavailable.
  // Restores the reading position if a collapse clamped the viewport.
  const resizeTailSpacer = React.useCallback(() => {
    const target = spacerTargetRef.current
    const viewport = viewportRef.current
    const content = contentRef.current
    if (!target || !viewport || !content || !content.contains(target.element)) {
      return null
    }

    const spacer = spacerRef.current
    const scrollTop = getElementScrollTop({
      align: "start",
      ...target,
      spacer,
      viewport,
    })
    const height = getTailSpacerHeight({ content, scrollTop, spacer, viewport })
    // A collapse can clamp the viewport before the spacer grows.
    const clamped =
      height > spacerHeightRef.current &&
      lastScrollTopRef.current > viewport.scrollTop &&
      getMaxScrollTop(viewport) - viewport.scrollTop <= SCROLL_POSITION_EPSILON
    setTailSpacerHeight(height)
    if (clamped) {
      viewport.scrollTop = Math.min(scrollTop, lastScrollTopRef.current)
    }
    return scrollTop
  }, [setTailSpacerHeight])

  const scrollToEnd = React.useCallback(
    ({ behavior = "auto" }: MessageScrollerScrollOptions = {}) => {
      const viewport = viewportRef.current

      if (!viewport) {
        return false
      }

      followSuppressedRef.current = false // LOCAL CHANGE
      // LOCAL CHANGE: the end includes the space below a short reply. Keep
      // the target even at zero height so a collapse can restore that space.
      if (resizeTailSpacer() === null) {
        clearTailSpacer()
      }
      modeRef.current = autoScrollRef.current
        ? "following-bottom"
        : "free-scrolling"
      scrollToPosition(getMaxScrollTop(viewport), {
        autoscrolling: true,
        behavior,
      })
      scheduleVisibilitySync()

      return true
    },
    [clearTailSpacer, resizeTailSpacer, scheduleVisibilitySync, scrollToPosition]
  )

  const scrollToElement = React.useCallback(
    (
      element: HTMLElement,
      {
        align = "start",
        behavior = "auto",
        scrollMargin = scrollMarginRef.current,
      }: MessageScrollerScrollOptions = {},
      {
        keepPreviousPeek = false,
        keepSpacerTarget = false, // LOCAL CHANGE
      }: {
        keepPreviousPeek?: boolean
        keepSpacerTarget?: boolean // LOCAL CHANGE
      } = {}
    ) => {
      const content = contentRef.current
      const viewport = viewportRef.current

      if (!content || !viewport || !content.contains(element)) {
        return false
      }

      revealedItemRef.current = null // LOCAL CHANGE

      // LOCAL CHANGE
      const target = {
        element,
        scrollMargin: keepPreviousPeek
          ? scrollMargin + scrollPreviousItemPeekRef.current
          : scrollMargin,
      }
      const spacer = spacerRef.current
      const scrollTop = getElementScrollTop({ align, ...target, spacer, viewport })

      // LOCAL CHANGE: visiting an earlier row must not shorten the way back.
      // A pending row must yield to the jump so confirmation cannot undo it.
      const current =
        align !== "start" || keepPreviousPeek || keepSpacerTarget
          ? null
          : spacerTargetRef.current
      const jumpingBack =
        current &&
        current.element.dataset.anchorKind !== "pending" &&
        content.contains(current.element) &&
        element.compareDocumentPosition(current.element) &
          Node.DOCUMENT_POSITION_FOLLOWING
      const reservedTop = jumpingBack
        ? getElementScrollTop({ align, ...current, spacer, viewport })
        : null
      // A row inside the previous-item peek can need more space than the pin.
      const keepReservation = reservedTop !== null && reservedTop >= scrollTop
      const nextSpacerHeight = getTailSpacerHeight({
        content,
        scrollTop: keepReservation ? reservedTop : scrollTop,
        spacer,
        viewport,
      })

      setTailSpacerHeight(nextSpacerHeight)
      // Seed the prepend anchor with the jump target so a prepend that lands
      // before this scroll settles still preserves the jumped-to row; once it
      // settles, syncAfterScroll's capturePrependAnchor re-captures it from the
      // first visible row.
      prependRestoreRef.current = {
        element,
        viewportTop: getElementViewportTop(element, viewport),
      }

      modeRef.current = keepPreviousPeek
        ? "anchored-to-message"
        : "settling-jump"
      // LOCAL CHANGE: a start-aligned jump may only need space after a
      // block collapses. A temporary reveal must preserve that destination.
      if (!keepSpacerTarget && !keepReservation) {
        spacerTargetRef.current = align === "start" ? target : null
      }

      scrollToPosition(scrollTop, { behavior })
      scheduleVisibilitySync()

      return true
    },
    [scheduleVisibilitySync, scrollToPosition, setTailSpacerHeight]
  )

  // LOCAL CHANGE: explicit jumps keep their own margin, without the peek
  // reserved for a new turn.
  const reanchorToAnchoredMessage = React.useCallback(() => {
    if (modeRef.current !== "anchored-to-message") {
      return false
    }
    const scrollTop = resizeTailSpacer()
    if (scrollTop === null) {
      return false
    }
    scrollToPosition(scrollTop)
    scheduleVisibilitySync()
    return true
  }, [resizeTailSpacer, scheduleVisibilitySync, scrollToPosition])

  // The target row may not be mounted yet (e.g. an async-loaded transcript).
  // When it is missing the request is queued in pendingScrollToMessageRef and
  // flushed later — on registerMessage for that id, or on the next content
  // change. An explicit jump also marks the mount default as applied, so
  // defaultScrollPosition does not override it.
  const scrollToMessage = React.useCallback(
    (messageId: string, options?: MessageScrollerScrollOptions) => {
      followSuppressedRef.current = false // LOCAL CHANGE
      const element = messageElementsRef.current.get(messageId)

      if (!element) {
        if (itemCountRef.current === 0) {
          pendingScrollToMessageRef.current = {
            messageId,
            options,
          }
          defaultScrollPositionAppliedRef.current = true

          return true
        }

        return false
      }

      defaultScrollPositionAppliedRef.current = true

      if (scrollToElement(element, options)) {
        pendingScrollToMessageRef.current = null
        return true
      }

      pendingScrollToMessageRef.current = {
        messageId,
        options,
      }

      return true
    },
    [scrollToElement]
  )

  const flushPendingScrollToMessage = React.useCallback(() => {
    const pending = pendingScrollToMessageRef.current

    if (!pending) {
      return false
    }

    const element = messageElementsRef.current.get(pending.messageId)

    if (!element) {
      return false
    }

    const handled = scrollToElement(element, pending.options)

    if (!handled) {
      return false
    }

    pendingScrollToMessageRef.current = null
    defaultScrollPositionAppliedRef.current = true

    return true
  }, [scrollToElement])

  return {
    clearTailSpacer, // LOCAL CHANGE
    flushPendingScrollToMessage,
    reanchorToAnchoredMessage,
    resizeTailSpacer, // LOCAL CHANGE
    scrollToElement,
    scrollToEnd,
    scrollToMessage,
    scrollToStart,
  }
}

export { useMessageScrollerCommands }
