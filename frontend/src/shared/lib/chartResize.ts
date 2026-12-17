// Charts re-render on every width change of their container. While the
// sidebar animates, that is once per frame, and redrawing a chart that often
// is what made the animation stutter on chart pages. Throttled, a chart
// catches up in a few steps instead.
export const CHART_RESIZE_THROTTLE_MS = 120
