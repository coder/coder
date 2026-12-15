// Vendored from @shadcn/react 0.3.0 (MIT; see LICENSE in site/src/vendor).
// Upstream: https://github.com/shadcn-ui/ui/tree/b1c580c/packages/react/src/message-scroller
// Local deviations must be marked LOCAL CHANGE.

import * as React from "react"

import {
  collectNewScrollAnchors, // LOCAL CHANGE
  getContentBlockPadding, // LOCAL CHANGE
  getContentBottom,
  getElementTop,
  getElementViewportTop,
  getFirstVisibleMessageItem,
  getFlexGap,
  getLastScrollAnchor,
  isAtScrollEnd, // LOCAL CHANGE
  getMessageScrollerItems,
  getMessageScrollerScrollable,
  getMessageScrollerVisibilityState,
} from "./geometry"
import {
  DEFAULT_SCROLL_EDGE_THRESHOLD,
  DEFAULT_SCROLL_MARGIN,
  DEFAULT_SCROLL_PREVIOUS_ITEM_PEEK,
  EMPTY_MESSAGE_SCROLLER_VISIBILITY_STATE,
  SCROLL_POSITION_EPSILON,
} from "./types"
import type {
  MessageScrollerContextValue,
  MessageScrollerProviderProps,
  MessageScrollerRegisterMessage,
  MessageScrollerScrollable,
  MessageScrollerUserLayoutIntentOptions, // LOCAL CHANGE
} from "./types"
import { useMessageScrollerCommands } from "./use-message-scroller-commands"
import { useMessageScrollerRefs } from "./use-message-scroller-refs"

// Builds a ref callback that stores the node and runs onMount once it attaches.
function useElementRef(
  elementRef: React.RefObject<HTMLDivElement | null>,
  onMount: () => void
) {
  return React.useCallback(
    (element: HTMLDivElement | null) => {
      elementRef.current = element

      if (element) {
        onMount()
      }
    },
    [elementRef, onMount]
  )
}

// LOCAL CHANGE: stops a smooth scroll in flight and makes the browser pick a
// new scroll anchor. Writing the same scrollTop is not enough: Chromium keeps
// the anchor and Firefox keeps scrolling.
function nudgeScroll(viewport: HTMLElement) {
  const scrollTop = viewport.scrollTop

  viewport.scrollTop = scrollTop >= 1 ? scrollTop - 1 : scrollTop + 1
  viewport.scrollTop = scrollTop

  // Zoomed-out WebKit can round scrollTop down when it reads it, so the write
  // back can land a device pixel up. A write of 1px more lands on the
  // original pixel.
  if (scrollTop - viewport.scrollTop >= SCROLL_POSITION_EPSILON) {
    viewport.scrollTop = scrollTop + 1
  }
}

// LOCAL CHANGE: how long after a reveal's last scroll its row's growth still
// scrolls the row's end back into view.
const REVEAL_GROWTH_WINDOW_MS = 2000

// LOCAL CHANGE
function endsBelowView(rect: DOMRect, viewport: HTMLElement) {
  return (
    rect.bottom - viewport.getBoundingClientRect().bottom >
    SCROLL_POSITION_EPSILON
  )
}

// LOCAL CHANGE: a smooth scroll from script bypasses the reduced-motion
// scroll-behavior rule, and a reveal's growth chase repeats it without a
// gesture.
function getRevealScrollBehavior(): ScrollBehavior {
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches
    ? "auto"
    : "smooth"
}

// Orchestrator hook. Decides when to scroll and delegates the moves to
// useMessageScrollerCommands; state and visibility commits are coalesced on a
// requestAnimationFrame and torn down on cleanup for StrictMode safety.
function useMessageScrollerController({
  autoScroll = false,
  defaultScrollPosition = "end",
  scrollEdgeThreshold = DEFAULT_SCROLL_EDGE_THRESHOLD,
  scrollPreviousItemPeek = DEFAULT_SCROLL_PREVIOUS_ITEM_PEEK,
  scrollMargin = DEFAULT_SCROLL_MARGIN,
}: MessageScrollerProviderProps) {
  const refs = useMessageScrollerRefs({
    autoScroll,
    scrollEdgeThreshold,
    scrollMargin,
    scrollPreviousItemPeek,
  })

  const {
    spacerTargetsRef, // LOCAL CHANGE
    autoScrollRef,
    autoscrollingRef,
    autoscrollingTimeoutRef,
    contentRef,
    defaultScrollPositionAppliedRef,
    firstItemRef,
    itemCountRef,
    lastScrollTopRef,
    messageElementsRef,
    modeRef,
    pendingScrollFrameRef,
    pendingScrollToMessageRef,
    prependRestoreRef,
    preserveScrollOnPrependRef,
    rootRef,
    scrollEdgeThresholdRef,
    scrollMarginRef,
    scrollPreviousItemPeekRef,
    spacerGapRef,
    spacerHeightRef,
    spacerRef,
    stateFrameRef,
    stateStore,
    viewportRef,
    visibilityFrameRef,
    visibilityObserverRef,
    visibilityStore,
    visibleMessageIdsRef,
    handledScrollAnchorsRef,
    // LOCAL CHANGE
    diagonalGestureRef,
    followSuppressedRef,
    revealedItemRef,
  } = refs

  // LOCAL CHANGE: track the pending row separately so its confirmation
  // never overrides a jump the reader made in the meantime.
  const pendingAnchorRef = React.useRef<HTMLElement | null>(null)
  // LOCAL CHANGE: the anchor and the response identifying it may arrive in either order.
  const pinRequestRef = React.useRef<{ key?: string } | null>(null)
  const previousDefaultScrollPositionRef = React.useRef(defaultScrollPosition)
  // LOCAL CHANGE: reanchors before paint after a disclosure toggle.
  const userLayoutIntentObserverRef =
    React.useRef<MutationObserver | null>(null)

  if (previousDefaultScrollPositionRef.current !== defaultScrollPosition) {
    previousDefaultScrollPositionRef.current = defaultScrollPosition
    defaultScrollPositionAppliedRef.current = false
  }

  const writeStateAttributes = React.useCallback(
    (state: MessageScrollerScrollable) => {
      const root = rootRef.current
      const viewport = viewportRef.current
      const scrollable = [state.start && "start", state.end && "end"]
        .filter(Boolean)
        .join(" ")
      const autoScrolling = autoscrollingRef.current

      for (const element of [root, viewport]) {
        if (!element) {
          continue
        }

        if (scrollable) {
          element.setAttribute("data-scrollable", scrollable)
        } else {
          element.removeAttribute("data-scrollable")
        }

        element.toggleAttribute("data-autoscrolling", autoScrolling)
      }
    },
    []
  )

  // LOCAL CHANGE: the last row can stay visible after scrolling up, so
  // with a spacer we also require scrollTop to reach its maximum.
  const isAtEnd = React.useCallback((scrollable: MessageScrollerScrollable) => {
    const viewport = viewportRef.current
    return (
      !scrollable.end &&
      (spacerHeightRef.current === 0 ||
        (viewport !== null && isAtScrollEnd(viewport)))
    )
  }, [])

  // LOCAL CHANGE: returning to the physical end resumes the anchor hold if
  // space remains, otherwise it follows the bottom. Only handleResize can
  // hand an existing hold back to following as the reply grows.
  const reconcileFollowMode = React.useCallback(
    (scrollable: MessageScrollerScrollable) => {
      const scrollTop = viewportRef.current?.scrollTop ?? 0
      // Content growing past the live edge also reads as "not at the end", but
      // only a scrollbar drag moves scrollTop up. Growth must not release
      // follow-output: the resize handler is coalesced onto a frame, so a state
      // commit can observe the grown content before follow catches up.
      const scrolledUp =
        scrollTop < lastScrollTopRef.current - SCROLL_POSITION_EPSILON

      lastScrollTopRef.current = scrollTop

      // LOCAL CHANGE: a reveal only scrolls down, so a scroll up ends it, even
      // one with no gesture, such as a focus move or find in page.
      if (scrolledUp) {
        revealedItemRef.current = null
      }

      if (
        autoScrollRef.current &&
        !followSuppressedRef.current && // LOCAL CHANGE
        isAtEnd(scrollable) && // LOCAL CHANGE
        modeRef.current !== "settling-jump" &&
        modeRef.current !== "anchored-to-message"
      ) {
        const { pin, jump } = spacerTargetsRef.current
        modeRef.current =
          spacerHeightRef.current > 0 && (pin || jump)
            ? "anchored-to-message"
            : "following-bottom"
      } else if (
        modeRef.current === "following-bottom" &&
        scrollable.end &&
        scrolledUp &&
        !autoscrollingRef.current
      ) {
        modeRef.current = "free-scrolling"
      }
    },
    [isAtEnd] // LOCAL CHANGE
  )

  const commitScrollState = React.useCallback(() => {
    const nextState = getMessageScrollerScrollable({
      content: contentRef.current,
      scrollEdgeThreshold: scrollEdgeThresholdRef.current,
      spacer: spacerRef.current,
      viewport: viewportRef.current,
    })

    reconcileFollowMode(nextState)

    // While follow-output is engaged the scroller is already closing any gap a
    // streamed chunk just opened, so publishing it as scrollable toward the
    // end would strobe the scroll button once per chunk. Reconcile runs on the
    // raw geometry first, so a commit that releases follow still publishes the
    // gap it released over.
    const publishedState =
      modeRef.current === "following-bottom"
        ? { ...nextState, end: false }
        : nextState

    writeStateAttributes(publishedState)
    stateStore.setSnapshot(publishedState)
  }, [reconcileFollowMode, stateStore, writeStateAttributes])

  const scheduleStateCommit = React.useCallback(() => {
    if (stateFrameRef.current !== null) {
      return
    }

    stateFrameRef.current = window.requestAnimationFrame(() => {
      stateFrameRef.current = null
      commitScrollState()
    })
  }, [commitScrollState])

  const scheduleVisibilitySync = React.useCallback(() => {
    if (!visibilityStore.hasListeners()) {
      return
    }

    if (visibilityFrameRef.current !== null) {
      return
    }

    visibilityFrameRef.current = window.requestAnimationFrame(() => {
      visibilityFrameRef.current = null

      // A frame can outlive the last unsubscribe. Recomputing here would
      // overwrite the EMPTY snapshot that teardown just wrote, leaving a stale
      // value for the next subscriber to read.
      if (!visibilityStore.hasListeners()) {
        return
      }

      visibilityStore.setSnapshot(
        getMessageScrollerVisibilityState({
          content: contentRef.current,
          scrollMargin: scrollMarginRef.current,
          scrollPreviousItemPeek: scrollPreviousItemPeekRef.current,
          spacer: spacerRef.current,
          viewport: viewportRef.current,
          visibleMessageIds: visibleMessageIdsRef.current,
        })
      )
    })
  }, [visibilityStore])

  const {
    clearTailSpacer, // LOCAL CHANGE
    flushPendingScrollToMessage,
    reanchorToAnchoredMessage,
    resizeTailSpacer, // LOCAL CHANGE
    scrollToElement,
    scrollToEnd,
    scrollToMessage,
    scrollToStart,
  } = useMessageScrollerCommands({
    refs,
    commitScrollState,
    scheduleStateCommit,
    scheduleVisibilitySync,
  })

  const restorePrependedAnchor = React.useCallback(() => {
    const anchor = prependRestoreRef.current
    const viewport = viewportRef.current

    if (!anchor || !viewport || !anchor.element.isConnected) {
      return false
    }

    // Compare the anchor relative to the viewport, not to the content. Native
    // scroll anchoring leaves the viewport-relative position unchanged, so this
    // is a no-op where the browser already handled the prepend and only corrects
    // the scroll where it did not (e.g. Safari) — without trusting a capability
    // flag, which some engines report incorrectly.
    const nextViewportTop = getElementViewportTop(anchor.element, viewport)
    const delta = nextViewportTop - anchor.viewportTop

    if (Math.abs(delta) <= SCROLL_POSITION_EPSILON) {
      return false
    }

    viewport.scrollTop += delta
    anchor.viewportTop = getElementViewportTop(anchor.element, viewport)
    scheduleStateCommit()
    scheduleVisibilitySync()

    return true
  }, [scheduleStateCommit, scheduleVisibilitySync])

  const capturePrependAnchor = React.useCallback(() => {
    const content = contentRef.current
    const viewport = viewportRef.current

    if (!content || !viewport) {
      prependRestoreRef.current = null
      return
    }

    const anchor = getFirstVisibleMessageItem({
      content,
      spacer: spacerRef.current,
      viewport,
    })

    prependRestoreRef.current = anchor
      ? {
          element: anchor,
          viewportTop: getElementViewportTop(anchor, viewport),
        }
      : null
  }, [])

  const schedulePendingScrollToMessageFlush = React.useCallback(() => {
    if (pendingScrollFrameRef.current !== null) {
      return
    }

    pendingScrollFrameRef.current = window.requestAnimationFrame(() => {
      pendingScrollFrameRef.current = null

      if (flushPendingScrollToMessage()) {
        capturePrependAnchor()
      }
    })
  }, [capturePrependAnchor, flushPendingScrollToMessage])

  const applyDefaultScrollPosition = React.useCallback(() => {
    if (
      !defaultScrollPosition ||
      defaultScrollPositionAppliedRef.current ||
      itemCountRef.current === 0
    ) {
      return false
    }

    let handled = false

    if (defaultScrollPosition === "last-anchor") {
      const content = contentRef.current
      const viewport = viewportRef.current
      const anchor =
        content && viewport
          ? getLastScrollAnchor(
              getMessageScrollerItems(content, spacerRef.current)
            )
          : null

      if (!content || !viewport || !anchor) {
        handled = scrollToEnd({ behavior: "auto" })
      } else {
        const anchorTop = getElementTop(anchor, viewport)
        const contentBottom = getContentBottom({
          content,
          spacer: spacerRef.current,
          viewport,
        })
        // A short last turn already fits below the anchor, so opening at the end
        // shows the whole turn without leaving a blank gap beneath it.
        const lastTurnFits = contentBottom - anchorTop <= viewport.clientHeight

        handled = lastTurnFits
          ? scrollToEnd({ behavior: "auto" })
          : scrollToElement(
              anchor,
              { align: "start" },
              { keepPreviousPeek: true }
            )
      }
    } else {
      handled =
        defaultScrollPosition === "end"
          ? scrollToEnd({ behavior: "auto" })
          : scrollToStart({ behavior: "auto" })
    }

    if (!handled) {
      return false
    }

    defaultScrollPositionAppliedRef.current = true

    return true
  }, [defaultScrollPosition, scrollToElement, scrollToEnd, scrollToStart])

  const handleContentChange = React.useCallback(() => {
    const content = contentRef.current

    if (!content) {
      return
    }

    // LOCAL CHANGE: Content's layout effect calls this before the viewport ref
    // attaches. Record no items until syncAfterViewportAttach calls it again.
    if (!viewportRef.current) {
      return
    }

    const items = getMessageScrollerItems(content, spacerRef.current)
    const previousItemCount = itemCountRef.current
    const previousFirstItem = firstItemRef.current

    itemCountRef.current = items.length
    firstItemRef.current = items[0] ?? null

    // LOCAL CHANGE: even if initial positioning or a jump takes priority,
    // these anchors must not trigger an automatic pin on a later update.
    const newAnchors = collectNewScrollAnchors(
      items,
      handledScrollAnchorsRef.current
    )
    const pending = pendingAnchorRef.current
    let replacement: HTMLElement | undefined
    if (pending && !content.contains(pending)) {
      pendingAnchorRef.current = null
      if (newAnchors[0]?.dataset.anchorKind !== "pending") {
        replacement = newAnchors.shift()
      }
    }

    // LOCAL CHANGE: replacing the pinned row can release the hold. Decide
    // whether to follow from the state before that replacement.
    const following =
      autoScrollRef.current &&
      !followSuppressedRef.current &&
      (modeRef.current === "following-bottom" ||
        (modeRef.current === "anchored-to-message" &&
          !stateStore.getSnapshot().end))
    const { pin, jump } = spacerTargetsRef.current
    const lostPin = pin && !content.contains(pin.element)
    const lostJump = jump && !content.contains(jump.element)
    if (lostPin || lostJump) {
      if (lostPin && pin.element === pending && replacement) {
        pin.element = replacement
      } else if (lostPin) {
        spacerTargetsRef.current.pin = undefined
        // LOCAL CHANGE: follow restored history only if the reader was
        // still on the pending turn, not on a previous jump.
        if (
          pin.element === pending &&
          modeRef.current === "anchored-to-message" &&
          autoScrollRef.current &&
          !followSuppressedRef.current
        ) {
          modeRef.current = "following-bottom"
        }
      }
      if (lostJump) {
        spacerTargetsRef.current.jump = undefined
      }
      if (spacerTargetsRef.current.pin || spacerTargetsRef.current.jump) {
        resizeTailSpacer()
      } else {
        clearTailSpacer()
        if (modeRef.current === "anchored-to-message") {
          modeRef.current = "free-scrolling"
        }
      }
    }

    // LOCAL CHANGE: a shorter turn can bring the bottom to the reader.
    // The resulting scroll is not a gesture toward the live end.
    if (
      !following &&
      modeRef.current === "free-scrolling" &&
      isAtScrollEnd(viewportRef.current, scrollEdgeThresholdRef.current)
    ) {
      diagonalGestureRef.current = null
      followSuppressedRef.current = true
    }

    // LOCAL CHANGE: a late response can identify a row already on screen,
    // including one followed by another prompt in the same batch.
    const key = pinRequestRef.current?.key
    const requested = key === undefined
      ? undefined
      : items.findLast((item) =>
          item.dataset.pinKey === key || item.dataset.messageId === key
        )
    const anchors = newAnchors.filter((item) => {
      const kind = item.dataset.anchorKind
      return kind === "follow" ? following : kind !== "replacement"
    })
    const anchor = requested && pin?.element !== requested ? requested : anchors[0]
    if (anchor?.dataset.anchorKind === "pending") {
      pendingAnchorRef.current = anchor
    }
    if (requested || anchor?.dataset.anchorKind === "pending") {
      pinRequestRef.current = null
    }

    // Reconcile the scroll position with the new content. Every path re-captures
    // the prepend anchor afterward, so each branch just returns.
    const reconcileScrollPosition = () => {
      if (flushPendingScrollToMessage()) {
        return
      }

      if (previousItemCount === 0) {
        if (applyDefaultScrollPosition()) {
          return
        }

        if (
          items.length > 0 &&
          autoScrollRef.current &&
          scrollToEnd({ behavior: "auto" })
        ) {
          return
        }

        commitScrollState()
        scheduleVisibilitySync()
        return
      }

      const previousFirstItemIndex = previousFirstItem
        ? items.indexOf(previousFirstItem)
        : -1
      const didPrepend =
        preserveScrollOnPrependRef.current && previousFirstItemIndex > 0

      // LOCAL CHANGE: a new prompt can arrive in the same batch as history.
      if (didPrepend && (!anchor || items.indexOf(anchor) < previousFirstItemIndex)) {
        // Neither native nor manual prepend restoration is a user scroll.
        diagonalGestureRef.current = null
        restorePrependedAnchor()
        return
      }

      if (anchor) { // LOCAL CHANGE
        if (
          autoScrollRef.current &&
          modeRef.current === "following-bottom" &&
          anchors.length > 1 // LOCAL CHANGE
        ) {
          scrollToEnd({ behavior: "auto" })
          return
        }

        followSuppressedRef.current = false // LOCAL CHANGE
        scrollToElement(anchor, { align: "start" }, { keepPreviousPeek: true })
        return
      }

      // Appends with no new anchor (and content-only updates) fall through here:
      // keep following the end if we still are, otherwise just recommit state.
      if (modeRef.current === "following-bottom" && autoScrollRef.current) {
        scrollToEnd({ behavior: "auto" })
      } else {
        commitScrollState()
        scheduleVisibilitySync()
      }
    }

    reconcileScrollPosition()
    capturePrependAnchor()
  }, [
    applyDefaultScrollPosition,
    capturePrependAnchor,
    clearTailSpacer, // LOCAL CHANGE
    commitScrollState,
    flushPendingScrollToMessage,
    restorePrependedAnchor,
    resizeTailSpacer, // LOCAL CHANGE
    scheduleVisibilitySync,
    scrollToElement,
    scrollToEnd,
    stateStore, // LOCAL CHANGE
  ])

  // LOCAL CHANGE: scrollToElement clears revealedItemRef, so the row is
  // recorded after the scroll. Never scrolls up. A row that does not fit in
  // the view with its margins aligns its start, so its toggle stays in view.
  const scrollTowardItemEnd = React.useCallback(
    (item: HTMLElement, rect: DOMRect, viewport: HTMLElement) => {
      const padding = getContentBlockPadding(spacerRef.current)
      const scrollMargin = scrollMarginRef.current
      const startsBelowTop =
        getElementViewportTop(item, viewport) - padding.start - scrollMargin >
        SCROLL_POSITION_EPSILON

      if (!startsBelowTop) {
        return false
      }

      const fitsInView =
        rect.height + padding.start + padding.end + 2 * scrollMargin <=
        viewport.clientHeight

      scrollToElement(
        item,
        {
          align: fitsInView ? "end" : "start",
          behavior: getRevealScrollBehavior(),
        },
        { keepSpacerTarget: true }
      )
      revealedItemRef.current = {
        element: item,
        expiresAt: performance.now() + REVEAL_GROWTH_WINDOW_MS,
        height: rect.height,
        width: rect.width,
      }
      return true
    },
    [scrollToElement]
  )

  const handleResize = React.useCallback(() => {
    if (modeRef.current === "following-bottom" && autoScrollRef.current) {
      scrollToEnd({ behavior: "auto" })
      return
    }

    const viewport = viewportRef.current // LOCAL CHANGE

    // Hold the anchored turn in place as content below it resizes (a reply
    // streaming in, or a transient marker collapsing) — otherwise the shrinking
    // content lets the browser clamp scrollTop and the turn drops.
    const previousSpacerHeight = spacerHeightRef.current

    if (reanchorToAnchoredMessage()) {
      // The reply streaming below the anchor consumes the tail spacer as it
      // grows. Once the last of it is gone the reply has filled the viewport
      // and the reader is genuinely at the live edge, so autoScroll hands off
      // from the anchor hold to following the bottom. Requiring the >0 → 0
      // transition keeps a turn taller than the viewport (placed with no
      // spacer) held instead of yanked to the end.
      // LOCAL CHANGE: and only if the end is in the handoff band,
      // max(threshold, margin + peek), so a code block or log box that lands
      // at once keeps the turn held. followSuppressedRef covers toggles.
      if (
        autoScrollRef.current &&
        !followSuppressedRef.current &&
        previousSpacerHeight > 0 &&
        spacerHeightRef.current === 0 &&
        viewport !== null &&
        isAtScrollEnd(
          viewport,
          Math.max(
            scrollEdgeThresholdRef.current,
            scrollMarginRef.current + scrollPreviousItemPeekRef.current
          )
        )
      ) {
        scrollToEnd({ behavior: "auto" })
      }

      return
    }

    resizeTailSpacer() // LOCAL CHANGE

    // LOCAL CHANGE: a revealed row that grows its end out of view scrolls it
    // back into view, until the reader scrolls or toggles a row, another scroll
    // command runs, the window ends, or the row changes width.
    const revealed = revealedItemRef.current

    if (revealed !== null && performance.now() > revealed.expiresAt) {
      revealedItemRef.current = null
    } else if (
      modeRef.current === "settling-jump" &&
      revealed !== null &&
      viewport !== null
    ) {
      const rect = revealed.element.getBoundingClientRect()

      if (Math.abs(rect.width - revealed.width) > SCROLL_POSITION_EPSILON) {
        revealedItemRef.current = null
      } else if (
        rect.height - revealed.height > SCROLL_POSITION_EPSILON &&
        endsBelowView(rect, viewport)
      ) {
        scrollTowardItemEnd(revealed.element, rect, viewport)
      }
    }

    scheduleStateCommit()
    scheduleVisibilitySync()
  }, [
    reanchorToAnchoredMessage,
    resizeTailSpacer, // LOCAL CHANGE
    scheduleStateCommit,
    scheduleVisibilitySync,
    scrollToEnd,
    scrollTowardItemEnd,
  ])

  const observeVisibility = React.useCallback(() => {
    const viewport = viewportRef.current

    if (!viewport || !visibilityStore.hasListeners()) {
      return
    }

    if (typeof IntersectionObserver === "undefined") {
      scheduleVisibilitySync()
      return
    }

    if (!visibilityObserverRef.current) {
      visibilityObserverRef.current = new IntersectionObserver(
        (entries) => {
          for (const entry of entries) {
            const messageId = (entry.target as HTMLElement).dataset.messageId

            if (!messageId) {
              continue
            }

            if (entry.isIntersecting) {
              visibleMessageIdsRef.current.add(messageId)
            } else {
              visibleMessageIdsRef.current.delete(messageId)
            }
          }

          scheduleVisibilitySync()
        },
        {
          root: viewport,
          // Shrink the root's top edge to the anchoring line so a previous turn
          // peeking in the scrollMargin + peek band is not reported as visible,
          // keeping visibleMessageIds consistent with currentAnchorId. Captured
          // at observe time; a prop change rebuilds the observer on resubscribe.
          rootMargin: `${-(
            scrollMarginRef.current + scrollPreviousItemPeekRef.current
          )}px 0px 0px 0px`,
          threshold: [0, 0.01, 0.5, 1],
        }
      )
    }

    messageElementsRef.current.forEach((element) => {
      visibilityObserverRef.current?.observe(element)
    })
    scheduleVisibilitySync()
  }, [scheduleVisibilitySync, visibilityStore])

  const unobserveVisibility = React.useCallback(() => {
    if (visibilityFrameRef.current !== null) {
      window.cancelAnimationFrame(visibilityFrameRef.current)
      visibilityFrameRef.current = null
    }

    visibilityObserverRef.current?.disconnect()
    visibilityObserverRef.current = null
    visibleMessageIdsRef.current.clear()
    visibilityStore.setSnapshot(EMPTY_MESSAGE_SCROLLER_VISIBILITY_STATE)
  }, [visibilityStore])

  const registerMessage = React.useCallback<MessageScrollerRegisterMessage>(
    (messageId, element, removedElement) => {
      if (element) {
        messageElementsRef.current.set(messageId, element)
        visibilityObserverRef.current?.observe(element)
        scheduleVisibilitySync()

        if (pendingScrollToMessageRef.current?.messageId === messageId) {
          schedulePendingScrollToMessageFlush()
        }

        return
      }

      if (
        removedElement &&
        messageElementsRef.current.get(messageId) === removedElement
      ) {
        messageElementsRef.current.delete(messageId)
        visibleMessageIdsRef.current.delete(messageId)
        visibilityObserverRef.current?.unobserve(removedElement)
        scheduleVisibilitySync()
      }
    },
    [schedulePendingScrollToMessageFlush, scheduleVisibilitySync]
  )

  // LOCAL CHANGE
  const cancelPendingPin = React.useCallback(() => {
    pinRequestRef.current = null
  }, [])

  // LOCAL CHANGE: release the hold, not the reserved space. A gesture toward
  // the end fires no scroll event there, so the caller may need to sync.
  const userScrollIntent = React.useCallback(() => {
    diagonalGestureRef.current = null
    cancelPendingPin()
    followSuppressedRef.current = false
    modeRef.current = "free-scrolling"
    return isAtEnd(stateStore.getSnapshot())
  }, [cancelPendingPin, isAtEnd, stateStore])

  // LOCAL CHANGE: after a collapse clamps scrollTop at the bottom, Chromium
  // keeps its scroll anchor and scrolls back down as output grows. A scroll
  // makes it pick a new one. A clamp is exact, so allow only rounding here.
  const resetBrowserScrollAnchor = React.useCallback(() => {
    const viewport = viewportRef.current

    if (
      followSuppressedRef.current &&
      modeRef.current === "free-scrolling" &&
      viewport !== null &&
      isAtScrollEnd(viewport, DEFAULT_SCROLL_EDGE_THRESHOLD)
    ) {
      nudgeScroll(viewport)
    }
  }, [])

  // LOCAL CHANGE
  const preparePin = React.useCallback(() => {
    diagonalGestureRef.current = null
    const request: { key?: string } = {}
    pinRequestRef.current = request
    return (key: string | undefined) => {
      if (pinRequestRef.current !== request) {
        return
      }
      if (key === undefined) {
        cancelPendingPin()
        return
      }
      request.key = key
      handleContentChange()
    }
  }, [cancelPendingPin, handleContentChange])

  // LOCAL CHANGE: returns whether it scrolled.
  const revealItemEnd = React.useCallback(
    (target: Element) => {
      const content = contentRef.current
      const viewport = viewportRef.current

      if (!content || !viewport) {
        return false
      }

      const items = getMessageScrollerItems(content, spacerRef.current)
      const item = items.find((element) => element.contains(target))

      if (!item) {
        return false
      }

      const rect = item.getBoundingClientRect()
      const endsBelow = endsBelowView(rect, viewport)

      // The anchor hold hands off to following when the reply uses up the
      // tail spacer, so leave it in place only while some spacer is left.
      // A toggle above the turn ends the hold, so a held row is in the turn.
      if (
        !endsBelow &&
        modeRef.current === "anchored-to-message" &&
        spacerHeightRef.current > 0
      ) {
        followSuppressedRef.current = false
        return false
      }

      if (item === items[items.length - 1]) {
        // Following pins the end with instant scrolls, which would cut a
        // smooth one short.
        scrollToEnd({ behavior: "auto" })
        return true
      }

      if (!endsBelow) {
        return false
      }

      if (!scrollTowardItemEnd(item, rect, viewport)) {
        return false
      }

      followSuppressedRef.current = false
      return true
    },
    [scrollToEnd, scrollTowardItemEnd]
  )

  // LOCAL CHANGE
  const userLayoutIntent = React.useCallback(
    (target: Element, options: MessageScrollerUserLayoutIntentOptions) => {
      diagonalGestureRef.current = null
      cancelPendingPin()
      followSuppressedRef.current = true

      // Holding a row steady while a block above it expands or collapses
      // would scroll the block's toggle away.
      const { pin, jump } = spacerTargetsRef.current
      const anchor = (pin ?? jump)?.element

      if (
        modeRef.current === "anchored-to-message" &&
        anchor !== undefined &&
        target.compareDocumentPosition(anchor) &
          Node.DOCUMENT_POSITION_FOLLOWING
      ) {
        modeRef.current = "free-scrolling"
      }

      if (
        modeRef.current === "following-bottom" ||
        modeRef.current === "settling-jump"
      ) {
        modeRef.current = "free-scrolling"

        // A scroll command may still be moving the view smoothly.
        if (viewportRef.current) {
          nudgeScroll(viewportRef.current)
        }
      }

      const content = contentRef.current

      if (content !== null && typeof MutationObserver !== "undefined") {
        userLayoutIntentObserverRef.current?.disconnect()
        userLayoutIntentObserverRef.current = new MutationObserver(
          (records, observer) => {
            // Only the toggle's commit. Later commits wait for the resize
            // observers, as they do with no toggle.
            observer.disconnect()

            // A removed node can clamp scrollTop. Reset now: output that lands
            // before the resize observers run would scroll the view back down.
            if (records.some((record) => record.removedNodes.length > 0)) {
              resetBrowserScrollAnchor()
            }

            // A reveal that scrolls places the row and the tail spacer
            // itself, so handleResize would only force another layout.
            const scrolled = options.revealEnd && revealItemEnd(target)

            if (!scrolled) {
              handleResize()
            }
          }
        )
        userLayoutIntentObserverRef.current.observe(content, {
          childList: true,
          subtree: true,
        })
      }

      scheduleStateCommit()
    },
    [
      cancelPendingPin,
      handleResize,
      resetBrowserScrollAnchor,
      revealItemEnd,
      scheduleStateCommit,
    ]
  )

  const mirrorStateAttributes = React.useCallback(
    () => writeStateAttributes(stateStore.getSnapshot()),
    [stateStore, writeStateAttributes]
  )

  const setRootElement = useElementRef(rootRef, mirrorStateAttributes)
  // LOCAL CHANGE: rerun handleContentChange, which returned without recording
  // items while the viewport was missing.
  const syncAfterViewportAttach = React.useCallback(() => {
    mirrorStateAttributes()
    handleContentChange()
  }, [handleContentChange, mirrorStateAttributes])
  const setViewportElement = useElementRef(
    viewportRef,
    syncAfterViewportAttach
  )

  const setContentElement = React.useCallback(
    (element: HTMLDivElement | null) => {
      contentRef.current = element
    },
    []
  )

  const setSpacerElement = React.useCallback(
    (element: HTMLDivElement | null) => {
      spacerRef.current = element
      spacerGapRef.current = getFlexGap(element?.parentElement ?? null)
      // LOCAL CHANGE: mirror the attached node. A remounted Content's new
      // spacer mounts hidden, while StrictMode reattaches the same node.
      spacerHeightRef.current =
        element && !element.hidden
          ? Number.parseFloat(element.style.height) || 0
          : 0
    },
    []
  )

  const syncAfterScroll = React.useCallback(() => {
    commitScrollState()
    scheduleVisibilitySync()
    capturePrependAnchor()
  }, [capturePrependAnchor, commitScrollState, scheduleVisibilitySync])

  // LOCAL CHANGE: output can land below the view while a scrollbar press at
  // the end is held, and a release that moved nothing fires no scroll event.
  // Unless the press moved the view up, catch up as following would have.
  const syncAfterScrollbarPress = React.useCallback(
    (pressScrollTop: number) => {
      syncAfterScroll()

      const viewport = viewportRef.current

      if (
        autoScrollRef.current &&
        !followSuppressedRef.current &&
        modeRef.current === "free-scrolling" &&
        viewport !== null &&
        viewport.scrollTop >= pressScrollTop - SCROLL_POSITION_EPSILON
      ) {
        scrollToEnd({ behavior: "auto" })
      }
    },
    [scrollToEnd, syncAfterScroll]
  )

  const context = React.useMemo<MessageScrollerContextValue>(
    () => ({
      // LOCAL CHANGE: delivery must not scroll a newly focused control away,
      // even when the reader was following at the live end.
      onContentFocus: () => {
        if (pinRequestRef.current) {
          userScrollIntent()
          followSuppressedRef.current = true
        }
      },
      diagonalGestureRef, // LOCAL CHANGE
      handleContentChange,
      handleResize,
      observeVisibility,
      preparePin, // LOCAL CHANGE
      preserveScrollOnPrependRef,
      resetBrowserScrollAnchor, // LOCAL CHANGE
      // LOCAL CHANGE: explicit navigation supersedes a deferred pin.
      scrollToEnd: (options) => {
        cancelPendingPin()
        return scrollToEnd(options)
      },
      scrollToMessage: (messageId, options) => {
        cancelPendingPin()
        return scrollToMessage(messageId, options)
      },
      scrollToStart: (options) => {
        cancelPendingPin()
        return scrollToStart(options)
      },
      setContentElement,
      setRootElement,
      setSpacerElement,
      setViewportElement,
      stateStore,
      syncAfterScroll,
      syncAfterScrollbarPress, // LOCAL CHANGE
      unobserveVisibility,
      // LOCAL CHANGE
      userLayoutIntent,
      userScrollIntent,
      viewportRef,
      visibilityStore,
    }),
    [
      cancelPendingPin, // LOCAL CHANGE
      diagonalGestureRef, // LOCAL CHANGE
      handleContentChange,
      handleResize,
      observeVisibility,
      preparePin, // LOCAL CHANGE
      resetBrowserScrollAnchor, // LOCAL CHANGE
      scrollToEnd,
      scrollToMessage,
      scrollToStart,
      setContentElement,
      setRootElement,
      setSpacerElement,
      setViewportElement,
      stateStore,
      syncAfterScroll,
      syncAfterScrollbarPress, // LOCAL CHANGE
      unobserveVisibility,
      // LOCAL CHANGE
      userLayoutIntent,
      userScrollIntent,
      visibilityStore,
    ]
  )

  React.useLayoutEffect(() => {
    applyDefaultScrollPosition()
  }, [applyDefaultScrollPosition])

  React.useEffect(() => {
    return () => {
      // Reset every ref after cancelling. StrictMode replays effects on the same
      // refs (unmount then remount), so a frame id left non-null here makes the
      // scheduler on remount think a frame is still pending and never reschedule.
      if (stateFrameRef.current !== null) {
        window.cancelAnimationFrame(stateFrameRef.current)
        stateFrameRef.current = null
      }

      if (visibilityFrameRef.current !== null) {
        window.cancelAnimationFrame(visibilityFrameRef.current)
        visibilityFrameRef.current = null
      }

      if (autoscrollingTimeoutRef.current !== null) {
        window.clearTimeout(autoscrollingTimeoutRef.current)
        autoscrollingTimeoutRef.current = null
      }

      if (pendingScrollFrameRef.current !== null) {
        window.cancelAnimationFrame(pendingScrollFrameRef.current)
        pendingScrollFrameRef.current = null
      }

      visibilityObserverRef.current?.disconnect()
      visibilityObserverRef.current = null

      // LOCAL CHANGE
      userLayoutIntentObserverRef.current?.disconnect()
      userLayoutIntentObserverRef.current = null
    }
  }, [])

  React.useLayoutEffect(() => {
    if (
      autoScroll &&
      modeRef.current === "following-bottom" &&
      itemCountRef.current > 0
    ) {
      scrollToEnd({ behavior: "auto" })
      return
    }

    commitScrollState()
  }, [autoScroll, commitScrollState, scrollToEnd])

  return {
    context,
    registerMessage,
  }
}

export { useMessageScrollerController }
