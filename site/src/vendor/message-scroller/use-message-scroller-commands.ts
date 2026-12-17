// Vendored from @shadcn/react 0.3.0 (MIT; see LICENSE in site/src/vendor).
// Upstream: https://github.com/shadcn-ui/ui/tree/b1c580c/packages/react/src/message-scroller
// Local deviations must be marked LOCAL CHANGE.

import * as React from "react"

import {
  getElementScrollTop,
  getElementViewportTop,
  getMaxScrollTop,
  getTailSpacerHeight,
  isAtScrollEnd, // LOCAL CHANGE
} from "./geometry"
import { AUTOSCROLLING_CLEAR_DELAY, SCROLL_POSITION_EPSILON } from "./types"
import type { MessageScrollerScrollOptions } from "./types"
// LOCAL CHANGE
import type { MessageScrollerRefs, SpacerTarget } from "./use-message-scroller-refs"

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
    spacerTargetsRef, // LOCAL CHANGE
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
    diagonalGestureRef,
    followIntentRef,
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

      // LOCAL CHANGE: a jump must not be mistaken for a pending pan.
      diagonalGestureRef.current = null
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
    spacerTargetsRef.current = {}
    setTailSpacerHeight(0)
  }, [setTailSpacerHeight])

  const scrollToStart = React.useCallback(
    ({ behavior = "auto" }: MessageScrollerScrollOptions = {}) => {
      if (!viewportRef.current) {
        return false
      }

      followIntentRef.current = "reading" // LOCAL CHANGE
      clearTailSpacer() // LOCAL CHANGE
      modeRef.current = "free-scrolling"
      scrollToPosition(0, { behavior })
      scheduleVisibilitySync()

      return true
    },
    [clearTailSpacer, scheduleVisibilitySync, scrollToPosition]
  )

  // LOCAL CHANGE: reserve and return the largest offset for the pin, jump or
  // explicit destination. Return null without resizing if none exist or a row
  // detached. Restore a clamped scrollTop only when no destination is given.
  const resizeTailSpacer = React.useCallback(
    (destination?: { target: SpacerTarget; scrollTop: number }) => {
      const viewport = viewportRef.current
      const content = contentRef.current
      if (!viewport || !content) {
        return null
      }

      const spacer = spacerRef.current
      let requiredScrollTop = destination?.scrollTop ?? null
      const { pin, jump } = spacerTargetsRef.current
      for (const target of [pin, jump]) {
        if (!target || target === destination?.target) {
          continue
        }
        // Sizing for the jump alone could shrink the spacer and clamp scrollTop
        // before handleContentChange transfers the pin to the confirmed row.
        if (!content.contains(target.element)) {
          return null
        }
        const targetTop = getElementScrollTop({
          align: "start",
          ...target,
          spacer,
          viewport,
        })
        if (requiredScrollTop === null || targetTop > requiredScrollTop) {
          requiredScrollTop = targetTop
        }
      }
      if (requiredScrollTop === null) {
        return null
      }

      const height = getTailSpacerHeight({
        content,
        scrollTop: requiredScrollTop,
        spacer,
        viewport,
      })
      // A collapse can clamp the viewport before the spacer grows.
      const clamped =
        !destination &&
        height > spacerHeightRef.current &&
        lastScrollTopRef.current > viewport.scrollTop &&
        isAtScrollEnd(viewport)
      setTailSpacerHeight(height)
      if (clamped) {
        viewport.scrollTop = Math.min(requiredScrollTop, lastScrollTopRef.current)
      }
      return requiredScrollTop
    },
    [setTailSpacerHeight]
  )

  const scrollToEnd = React.useCallback(
    ({ behavior = "auto" }: MessageScrollerScrollOptions = {}) => {
      const viewport = viewportRef.current

      if (!viewport) {
        return false
      }

      followIntentRef.current = "live" // LOCAL CHANGE
      // LOCAL CHANGE: a collapse can restore space below a short reply
      // even after the reply has filled the viewport.
      const { pin, jump } = spacerTargetsRef.current
      if (pin || jump) {
        resizeTailSpacer()
      } else {
        setTailSpacerHeight(0)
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
    [resizeTailSpacer, scheduleVisibilitySync, scrollToPosition, setTailSpacerHeight]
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
      const scrollTop = getElementScrollTop({
        align,
        ...target,
        spacer: spacerRef.current,
        viewport,
      })

      // LOCAL CHANGE: returning to a pending prompt resumes the hold so
      // confirmation stays in place and a failed edit follows restored history.
      const hold =
        keepPreviousPeek ||
        (align === "start" && element.dataset.anchorKind === "pending")
      if (!keepSpacerTarget) {
        followIntentRef.current = hold ? "live" : "reading" // LOCAL CHANGE
        const { pin } = spacerTargetsRef.current
        if (align !== "start") {
          spacerTargetsRef.current = {}
        } else if (hold || pin?.element === element) {
          spacerTargetsRef.current = { pin: target }
        } else if (
          pin &&
          content.contains(pin.element) &&
          element.compareDocumentPosition(pin.element) &
            Node.DOCUMENT_POSITION_FOLLOWING
        ) {
          spacerTargetsRef.current = { pin, jump: target }
        } else {
          spacerTargetsRef.current = { jump: target }
        }
      }
      resizeTailSpacer({ target, scrollTop })

      // Seed the prepend anchor with the jump target so a prepend that lands
      // before this scroll settles still preserves the jumped-to row; once it
      // settles, syncAfterScroll's capturePrependAnchor re-captures it from the
      // first visible row.
      prependRestoreRef.current = {
        element,
        viewportTop: getElementViewportTop(element, viewport),
      }

      // LOCAL CHANGE
      modeRef.current = hold ? "anchored-to-message" : "settling-jump"

      scrollToPosition(scrollTop, { behavior })
      scheduleVisibilitySync()

      return true
    },
    [resizeTailSpacer, scheduleVisibilitySync, scrollToPosition] // LOCAL CHANGE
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
      const element = messageElementsRef.current.get(messageId)?.element // LOCAL CHANGE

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

    const element = messageElementsRef.current.get(pending.messageId)?.element // LOCAL CHANGE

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
