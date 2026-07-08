import {useEffect, useRef, useState} from 'react';

// useMeasure reports the live pixel width/height of a mounted element via a
// ResizeObserver, so SVG charts can lay out in real pixels (crisp strokes)
// instead of stretching a fixed viewBox.
export function useMeasure() {
    const ref = useRef(null);
    const [size, setSize] = useState({width: 0, height: 0});
    useEffect(() => {
        const el = ref.current;
        if (!el) return;
        const ro = new ResizeObserver(entries => {
            const r = entries[0].contentRect;
            setSize({width: r.width, height: r.height});
        });
        ro.observe(el);
        return () => ro.disconnect();
    }, []);
    return [ref, size];
}

// useCountUp eases a displayed number toward `value` whenever it changes, so
// KPI figures animate instead of snapping. Returns the current animated value.
export function useCountUp(value, duration = 600) {
    const [display, setDisplay] = useState(value);
    const fromRef = useRef(value);
    const startRef = useRef(0);
    const rafRef = useRef(0);
    useEffect(() => {
        const from = fromRef.current;
        const to = value;
        if (from === to) return;
        // First real value (initial data load): snap instead of sweeping up
        // from zero — only steady-state deltas should animate.
        if (from === 0 && to !== 0) {
            fromRef.current = to;
            setDisplay(to);
            return;
        }
        startRef.current = 0;
        const step = (ts) => {
            if (!startRef.current) startRef.current = ts;
            const t = Math.min(1, (ts - startRef.current) / duration);
            const eased = 1 - Math.pow(1 - t, 3); // easeOutCubic
            const cur = from + (to - from) * eased;
            setDisplay(cur);
            fromRef.current = cur;
            if (t < 1) rafRef.current = requestAnimationFrame(step);
            else fromRef.current = to;
        };
        rafRef.current = requestAnimationFrame(step);
        return () => cancelAnimationFrame(rafRef.current);
    }, [value, duration]);
    return display;
}

// useHistory keeps a rolling window of the last `cap` values pushed to it.
// Used to build the live system-memory time series from streamed events.
export function useHistory(cap = 60) {
    const [series, setSeries] = useState([]);
    const push = (v) => setSeries(prev => {
        const next = prev.length >= cap ? prev.slice(prev.length - cap + 1) : prev.slice();
        next.push(v);
        return next;
    });
    return [series, push];
}
