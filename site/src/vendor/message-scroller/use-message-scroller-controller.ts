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
    followIntentRef,
    revealedItemRef,
  } = refs

  // LOCAL CHANGE: an interrupted jump can fire scrollend before the wheel's
  // first scroll. Only end a return at a position observed during that return.
  const returnScrollTopRef = React.useRef<number | null>(null)
  // LOCAL CHANGE: a pending row borrows the pin. Edits can unmount the
  // original row, so rollback needs its stable ID rather than its element.
  const pendingAnchorRef = React.useRef<{
    element: HTMLElement
    previousPin?: { messageId: string; scrollMargin: number }
  } | null>(null)
  // LOCAL CHANGE: a response can arrive after we have already pinned its
  // prompt and moved on to a later turn.
  const pinRequestRef = React.useRef<{
    messageId?: string
    latest?: { order: number; pinned: boolean }
  } | null>(null)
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

  // LOCAL CHANGE: a layout change can restore an existing hold but cannot
  // opt a free-scrolling reader back into following.
  const reconcileFollowMode = React.useCallback(
    (scrollable: MessageScrollerScrollable, towardEnd: boolean) => {
      const scrollTop = viewportRef.current?.scrollTop ?? 0
      const returning = followIntentRef.current === "returning" && towardEnd
      if (returning) {
        returnScrollTopRef.current = scrollTop
      }

      // A state commit can observe grown content before follow catches up.
      // Growth without scrolling up must not release follow-output.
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
        (modeRef.current === "following-bottom" || returning) &&
        isAtEnd(scrollable)
      ) {
        followIntentRef.current = "live"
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
        followIntentRef.current = "reading" // LOCAL CHANGE
        modeRef.current = "free-scrolling"
      }
    },
    [isAtEnd] // LOCAL CHANGE
  )

  const commitScrollState = React.useCallback((towardEnd = false) => { // LOCAL CHANGE
    const nextState = getMessageScrollerScrollable({
      content: contentRef.current,
      scrollEdgeThreshold: scrollEdgeThresholdRef.current,
      spacer: spacerRef.current,
      viewport: viewportRef.current,
    })

    reconcileFollowMode(nextState, towardEnd) // LOCAL CHANGE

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

  const applyDefaultScrollPosition = React.useCallback((items?: HTMLElement[]) => { // LOCAL CHANGE
    if (
      !defaultScrollPosition ||
      defaultScrollPositionAppliedRef.current ||
      itemCountRef.current === 0
    ) {
      return false
    }

    let handled = false

    // LOCAL CHANGE: opening a transcript uses the last anchor, regardless of
    // whether that row would trigger an automatic pin on append.
    const content = contentRef.current
    const viewport = viewportRef.current
    const anchor =
      content && viewport
        ? getLastScrollAnchor(items ?? getMessageScrollerItems(content, spacerRef.current))
        : null

    if (defaultScrollPosition === "last-anchor") {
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
    } else if (defaultScrollPosition === "end") {
      // LOCAL CHANGE: reserve only the space left below a saved turn.
      // A pending first send in an empty chat starts in bottom-follow mode.
      if (anchor && anchor.dataset.anchorKind !== "pending" && autoScrollRef.current) {
        spacerTargetsRef.current.pin = {
          element: anchor,
          scrollMargin: scrollMarginRef.current + scrollPreviousItemPeekRef.current,
        }
      }
      handled = scrollToEnd({ behavior: "auto" })
    } else {
      handled = scrollToStart({ behavior: "auto" })
    }

    if (!handled) {
      return false
    }

    defaultScrollPositionAppliedRef.current = true

    return true
  }, [defaultScrollPosition, scrollToElement, scrollToEnd, scrollToStart])

  // LOCAL CHANGE: a held short turn is still live. Use the last snapshot,
  // before new rows add height or replacing a prompt releases the hold.
  const isFollowing = React.useCallback(
    () =>
      autoScrollRef.current &&
      followIntentRef.current === "live" &&
      (modeRef.current === "following-bottom" ||
        (modeRef.current === "anchored-to-message" && !stateStore.getSnapshot().end)),
    [stateStore]
  )

  // LOCAL CHANGE: removing a focused control or switching to a pointer
  // inside the transcript need not fire a blur on the transcript boundary.
  const resumeAfterFocus = React.useCallback(() => {
    if (followIntentRef.current !== "focus") {
      return
    }
    const active = document.activeElement
    if (viewportRef.current?.contains(active) && active?.matches(":focus-visible")) {
      return
    }
    followIntentRef.current = "live"
    if (autoScrollRef.current) {
      modeRef.current = "following-bottom"
    }
  }, [])

  // LOCAL CHANGE: even if initial positioning or a jump takes priority,
  // these anchors must not trigger an automatic pin on a later update.
  const reconcileAnchors = React.useCallback((content: HTMLElement) => {
    const items = getMessageScrollerItems(content, spacerRef.current)
    const following = isFollowing()
    const newAnchors = collectNewScrollAnchors(
      items,
      handledScrollAnchorsRef.current
    )
    const pending = pendingAnchorRef.current
    let replacement: HTMLElement | undefined
    if (pending && !content.contains(pending.element)) {
      pendingAnchorRef.current = null
      if (newAnchors[0]?.dataset.anchorKind !== "pending") {
        replacement = newAnchors.shift()
      }
    }

    const { pin, jump } = spacerTargetsRef.current
    const lostPin = pin && !content.contains(pin.element)
    const lostJump = jump && !content.contains(jump.element)
    if (lostPin || lostJump) {
      const lostPending = lostPin && pin.element === pending?.element
      if (lostPending && replacement) {
        pin.element = replacement
      } else if (lostPin) {
        const previous = lostPending ? pending.previousPin : undefined
        const element = previous && messageElementsRef.current.get(previous.messageId)?.element
        spacerTargetsRef.current.pin =
          element ? { element, scrollMargin: previous.scrollMargin } : undefined
        if (
          lostPending &&
          modeRef.current === "anchored-to-message" &&
          autoScrollRef.current &&
          followIntentRef.current === "live"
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
          // Stay live through a removal, but don't skip a tall replacement.
          const viewport = viewportRef.current
          modeRef.current =
            following && viewport && isAtScrollEnd(viewport, scrollEdgeThresholdRef.current)
              ? "following-bottom"
              : "free-scrolling"
        }
      }
    }

    const anchors = newAnchors.filter((item) => {
      const kind = item.dataset.anchorKind
      return kind === "follow" ? following : kind !== "replacement"
    })
    // While following, a completed turn supersedes older requests but can
    // still be pinned once if the response identifies it as the local prompt.
    const request = pinRequestRef.current
    const latest = newAnchors.at(-1)
    if (request && following && latest?.dataset.messageId) {
      const order = messageElementsRef.current.get(latest.dataset.messageId)?.pinOrder
      if (order !== undefined && (!request.latest || order > request.latest.order)) {
        request.latest = { order, pinned: latest === anchors[0] }
      }
    }
    const requested =
      request?.messageId === undefined
        ? undefined
        : messageElementsRef.current.get(request.messageId)
    const superseded =
      request?.latest &&
      requested?.pinOrder !== undefined &&
      (requested.pinOrder < request.latest.order ||
        (requested.pinOrder === request.latest.order && request.latest.pinned))
    const anchor = anchors[0] ?? (superseded ? undefined : requested?.element)
    // A completed turn appended after a live pin ends that hold. An edit
    // that removed the pin instead keeps the position chosen above.
    if (following && !anchor && !lostPin && latest?.dataset.anchorKind === "replacement") {
      clearTailSpacer()
      modeRef.current = "following-bottom"
    }
    const isPending = anchor?.dataset.anchorKind === "pending"
    if (isPending) {
      const messageId = pin?.element.dataset.messageId
      pendingAnchorRef.current = {
        element: anchor,
        previousPin: pin && messageId && pin.element !== pending?.element
          ? { messageId, scrollMargin: pin.scrollMargin }
          : pending?.previousPin,
      }
    }
    if (requested || isPending) {
      pinRequestRef.current = null
    }
    return { items, anchor, multipleAnchors: anchors.length > 1 }
  }, [clearTailSpacer, isFollowing, resizeTailSpacer])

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

    resumeAfterFocus() // LOCAL CHANGE
    const { items, anchor, multipleAnchors } = reconcileAnchors(content)
    const previousItemCount = itemCountRef.current
    const previousFirstItem = firstItemRef.current

    itemCountRef.current = items.length
    firstItemRef.current = items[0] ?? null

    // Reconcile the scroll position with the new content. Every path re-captures
    // the prepend anchor afterward, so each branch just returns.
    const reconcileScrollPosition = () => {
      if (flushPendingScrollToMessage()) {
        return
      }

      if (previousItemCount === 0) {
        if (applyDefaultScrollPosition(items)) { // LOCAL CHANGE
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
          multipleAnchors // LOCAL CHANGE
        ) {
          scrollToEnd({ behavior: "auto" })
          return
        }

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
    commitScrollState,
    flushPendingScrollToMessage,
    reconcileAnchors, // LOCAL CHANGE
    resumeAfterFocus, // LOCAL CHANGE
    restorePrependedAnchor,
    scheduleVisibilitySync,
    scrollToElement,
    scrollToEnd,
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
    resumeAfterFocus() // LOCAL CHANGE
    if (modeRef.current === "following-bottom" && autoScrollRef.current) {
      scrollToEnd({ behavior: "auto" })
      return
    }

    const viewport = viewportRef.current // LOCAL CHANGE

    // Hold the anchored turn in place as content below it resizes (a reply
    // streaming in, or a transient marker collapsing) — otherwise the shrinking
    // content lets the browser clamp scrollTop and the turn drops.
    const previousSpacerHeight = spacerHeightRef.current

    if (followIntentRef.current !== "focus" && reanchorToAnchoredMessage()) {
      // The reply streaming below the anchor consumes the tail spacer as it
      // grows. Once the last of it is gone the reply has filled the viewport
      // and the reader is genuinely at the live edge, so autoScroll hands off
      // from the anchor hold to following the bottom. Requiring the >0 → 0
      // transition keeps a turn taller than the viewport (placed with no
      // spacer) held instead of yanked to the end.
      // LOCAL CHANGE: and only if the end is in the handoff band,
      // max(threshold, margin + peek), so a code block or log box that lands
      // at once keeps the turn held. followIntentRef covers toggles.
      if (
        autoScrollRef.current &&
        followIntentRef.current === "live" &&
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
    resumeAfterFocus, // LOCAL CHANGE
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

    messageElementsRef.current.forEach(({ element }) => { // LOCAL CHANGE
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
    (messageId, element, removedElement, pinOrder) => { // LOCAL CHANGE
      if (element) {
        messageElementsRef.current.set(messageId, { element, pinOrder }) // LOCAL CHANGE
        visibilityObserverRef.current?.observe(element)
        scheduleVisibilitySync()

        if (pendingScrollToMessageRef.current?.messageId === messageId) {
          schedulePendingScrollToMessageFlush()
        }

        return
      }

      if (
        removedElement &&
        messageElementsRef.current.get(messageId)?.element === removedElement // LOCAL CHANGE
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
  const cancelPinRequest = React.useCallback(() => {
    pinRequestRef.current = null
  }, [])

  // LOCAL CHANGE: release the hold, not the reserved space. A gesture toward
  // the end fires no scroll event there, so the caller may need to sync.
  const userScrollIntent = React.useCallback<MessageScrollerContextValue["userScrollIntent"]>(
    (intent) => {
      const resume = intent === "scrollbar"
        ? isFollowing()
        : intent === "down" && isAtEnd(stateStore.getSnapshot())
      diagonalGestureRef.current = null
      cancelPinRequest()
      returnScrollTopRef.current = null
      followIntentRef.current = intent === "up" ? "reading" : "returning"
      modeRef.current = "free-scrolling"
      return resume
    },
    [cancelPinRequest, isAtEnd, isFollowing, stateStore]
  )

  // LOCAL CHANGE: after a collapse clamps scrollTop at the bottom, Chromium
  // keeps its scroll anchor and scrolls back down as output grows. A scroll
  // makes it pick a new one. A clamp is exact, so allow only rounding here.
  const resetBrowserScrollAnchor = React.useCallback(() => {
    const viewport = viewportRef.current

    if (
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
    const request = {}
    pinRequestRef.current = request
    return (messageId: string | undefined) => {
      if (pinRequestRef.current !== request) {
        return
      }
      if (messageId === undefined) {
        cancelPinRequest()
        return
      }
      pinRequestRef.current.messageId = messageId
      if (messageElementsRef.current.has(messageId)) {
        handleContentChange()
      }
    }
  }, [cancelPinRequest, handleContentChange])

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
        followIntentRef.current = "live"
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

      return scrollTowardItemEnd(item, rect, viewport)
    },
    [scrollToEnd, scrollTowardItemEnd]
  )

  // LOCAL CHANGE
  const userLayoutIntent = React.useCallback(
    (target: Element, options: MessageScrollerUserLayoutIntentOptions) => {
      diagonalGestureRef.current = null
      cancelPinRequest()
      followIntentRef.current = "reading"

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
      cancelPinRequest,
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

  const syncAfterScroll = React.useCallback((towardEnd: boolean) => {
    // LOCAL CHANGE: a programmatic jump may have committed its position
    // before the browser dispatched the corresponding scroll event.
    commitScrollState(towardEnd || (viewportRef.current?.scrollTop ?? 0) > lastScrollTopRef.current)
    scheduleVisibilitySync()
    capturePrependAnchor()
  }, [capturePrependAnchor, commitScrollState, scheduleVisibilitySync])

  // LOCAL CHANGE: output can land below the view while a scrollbar press at
  // the end is held, and a release that moved nothing fires no scroll event.
  // Unless the press moved the view up, catch up as following would have.
  const syncAfterScrollbarPress = React.useCallback(
    (pressScrollTop: number) => {
      syncAfterScroll(true)

      const viewport = viewportRef.current

      if (
        autoScrollRef.current &&
        followIntentRef.current === "returning" &&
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
      // LOCAL CHANGE: keep keyboard focus in view. A pointer click on Copy
      // can leave the button focused for the rest of the turn.
      onViewportFocus: (focusVisible) => {
        cancelPinRequest()
        if (!focusVisible || followIntentRef.current === "focus") {
          return
        }
        if (isFollowing()) {
          followIntentRef.current = "focus"
          if (modeRef.current === "following-bottom") {
            modeRef.current = "free-scrolling"
          }
        } else if (modeRef.current !== "settling-jump") {
          // Revealing a focused control can scroll to the end without the
          // reader opting back into following.
          followIntentRef.current = "reading"
          modeRef.current = "free-scrolling"
        }
      },
      onViewportBlur: () => {
        if (followIntentRef.current === "focus") {
          handleResize()
        }
      },
      onViewportScrollEnd: () => { // LOCAL CHANGE
        if (
          followIntentRef.current === "returning" &&
          returnScrollTopRef.current === viewportRef.current?.scrollTop
        ) {
          followIntentRef.current = "reading"
        }
      },
      anchorOffset: scrollMargin + scrollPreviousItemPeek, // LOCAL CHANGE
      diagonalGestureRef, // LOCAL CHANGE
      handleContentChange,
      handleResize,
      observeVisibility,
      preparePin, // LOCAL CHANGE
      preserveScrollOnPrependRef,
      resetBrowserScrollAnchor, // LOCAL CHANGE
      // LOCAL CHANGE: explicit navigation supersedes a pin request.
      scrollToEnd: (options) => {
        cancelPinRequest()
        return scrollToEnd(options)
      },
      scrollToMessage: (messageId, options) => {
        cancelPinRequest()
        return scrollToMessage(messageId, options)
      },
      scrollToStart: (options) => {
        cancelPinRequest()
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
      cancelPinRequest, // LOCAL CHANGE
      diagonalGestureRef, // LOCAL CHANGE
      handleContentChange,
      handleResize,
      isFollowing, // LOCAL CHANGE
      observeVisibility,
      preparePin, // LOCAL CHANGE
      resetBrowserScrollAnchor, // LOCAL CHANGE
      scrollMargin, // LOCAL CHANGE
      scrollPreviousItemPeek, // LOCAL CHANGE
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
