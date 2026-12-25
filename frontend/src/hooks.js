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

// useCountUp eases a number toward `value` whenever it changes, so KPI figures
// animate instead of snapping. Returns the current value run through `format`
// (which must be a stable function). State holds the formatted text, not the
// raw number, so frames that wouldn't change what's on screen don't re-render,
// and a change too small to be visible doesn't animate at all.
export function useCountUp(value, format, duration = 600) {
    const [display, setDisplay] = useState(() => format(value));
    const fromRef = useRef(value);
    useEffect(() => {
        const from = fromRef.current;
        const to = value;
        if (from === to) return;
        // First real value (initial data load): snap instead of sweeping up
        // from zero — only steady-state deltas should animate.
        if (from === 0 || format(from) === format(to)) {
            fromRef.current = to;
            setDisplay(format(to));
            return;
        }
        let start = 0;
        let raf = 0;
        const step = (ts) => {
            if (!start) start = ts;
            const t = Math.min(1, (ts - start) / duration);
            const eased = 1 - Math.pow(1 - t, 3); // easeOutCubic
            const cur = t < 1 ? from + (to - from) * eased : to;
            setDisplay(format(cur));
            fromRef.current = cur;
            if (t < 1) raf = requestAnimationFrame(step);
        };
        raf = requestAnimationFrame(step);
        return () => cancelAnimationFrame(raf);
    }, [value, format, duration]);
    return display;
}

// useArcSweep drives a dashed SVG arc's visible fraction: it sweeps in from
// empty on mount, then lets the CSS transition move it between values, rather
// than emptying and refilling the whole arc on every update.
export function useArcSweep(length, frac) {
    const ref = useRef(null);
    const mounted = useRef(false);
    useEffect(() => {
        const el = ref.current;
        if (!el) return;
        el.style.strokeDasharray = `${length}`;
        const target = `${length * (1 - frac)}`;
        if (mounted.current) {
            el.style.strokeDashoffset = target;
            return;
        }
        el.style.strokeDashoffset = `${length}`;
        // next frame -> transition to target
        const id = requestAnimationFrame(() => {
            mounted.current = true;
            el.style.strokeDashoffset = target;
        });
        return () => cancelAnimationFrame(id);
    }, [length, frac]);
    return ref;
}
