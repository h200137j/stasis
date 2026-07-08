import {useEffect, useRef} from 'react';
import {useMeasure} from '../hooks';

const TAU = Math.PI * 2;

function polar(cx, cy, r, angle) {
    return [cx + r * Math.cos(angle), cy + r * Math.sin(angle)];
}

// describeArc builds an SVG arc path from startAngle to endAngle (radians).
function describeArc(cx, cy, r, startAngle, endAngle) {
    const [sx, sy] = polar(cx, cy, r, startAngle);
    const [ex, ey] = polar(cx, cy, r, endAngle);
    const large = endAngle - startAngle > Math.PI ? 1 : 0;
    return `M ${sx} ${sy} A ${r} ${r} 0 ${large} 1 ${ex} ${ey}`;
}

// Gauge is a 270° radial meter (opening at the bottom). The value arc fills
// clockwise with a gradient stroke; an optional ceiling tick marks a limit.
// Colour shifts from healthy → warn → danger as the fill approaches full.
export function Gauge({value, max, ceiling = 0, size = 190, stroke = 14, unit, sub}) {
    const cx = size / 2;
    const cy = size / 2;
    const r = (size - stroke) / 2 - 2;
    const START = Math.PI * 0.75;   // 135°
    const SWEEP = Math.PI * 1.5;    // 270°
    const frac = max > 0 ? Math.min(1, value / max) : 0;
    const track = describeArc(cx, cy, r, START, START + SWEEP);
    const fillPath = describeArc(cx, cy, r, START, START + SWEEP);

    const arcLen = SWEEP * r;
    const dashRef = useRef(null);
    useEffect(() => {
        // Animate the visible fraction via strokeDasharray for a sweep-in.
        const el = dashRef.current;
        if (!el) return;
        el.style.strokeDasharray = `${arcLen}`;
        el.style.strokeDashoffset = `${arcLen}`;
        // next frame -> transition to target
        const id = requestAnimationFrame(() => {
            el.style.strokeDashoffset = `${arcLen * (1 - frac)}`;
        });
        return () => cancelAnimationFrame(id);
    }, [frac, arcLen]);

    const tone = frac >= 0.9 ? 'danger' : frac >= 0.75 ? 'warn' : 'ok';
    const gradId = `gauge-${tone}`;

    let tick = null;
    if (ceiling > 0 && max > 0) {
        const cfrac = Math.min(1, ceiling / max);
        const a = START + SWEEP * cfrac;
        const [x1, y1] = polar(cx, cy, r - stroke / 2 - 3, a);
        const [x2, y2] = polar(cx, cy, r + stroke / 2 + 3, a);
        tick = <line x1={x1} y1={y1} x2={x2} y2={y2} className="gauge-tick"/>;
    }

    return (
        <div className="gauge" style={{width: size, height: size}}>
            <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
                <defs>
                    <linearGradient id="gauge-ok" x1="0" y1="0" x2="1" y2="1">
                        <stop offset="0%" stopColor="#22d3ee"/>
                        <stop offset="100%" stopColor="#6366f1"/>
                    </linearGradient>
                    <linearGradient id="gauge-warn" x1="0" y1="0" x2="1" y2="1">
                        <stop offset="0%" stopColor="#fbbf24"/>
                        <stop offset="100%" stopColor="#f97316"/>
                    </linearGradient>
                    <linearGradient id="gauge-danger" x1="0" y1="0" x2="1" y2="1">
                        <stop offset="0%" stopColor="#fb7185"/>
                        <stop offset="100%" stopColor="#ef4444"/>
                    </linearGradient>
                </defs>
                <path d={track} className="gauge-track" strokeWidth={stroke} fill="none"/>
                <path
                    ref={dashRef}
                    d={fillPath}
                    stroke={`url(#${gradId})`}
                    strokeWidth={stroke}
                    strokeLinecap="round"
                    fill="none"
                    className={`gauge-fill tone-${tone}`}
                />
                {tick}
            </svg>
            <div className="gauge-center">
                <div className={`gauge-value tone-${tone}`}>
                    {(frac * 100).toFixed(0)}<span className="gauge-pct">%</span>
                </div>
                {unit && <div className="gauge-unit">{unit}</div>}
                {sub && <div className="gauge-sub">{sub}</div>}
            </div>
        </div>
    );
}

// Donut is a full-circle ring showing one fraction (value/max) with a
// gradient stroke, glow, and a big centred percentage. Used for the
// "monitored share of in-use memory" readout.
export function Donut({value, max, size = 148, stroke = 14, center, sub}) {
    const cx = size / 2;
    const cy = size / 2;
    const r = (size - stroke) / 2 - 1;
    const circ = TAU * r;
    const frac = max > 0 ? Math.min(1, value / max) : 0;
    const dashRef = useRef(null);
    useEffect(() => {
        const el = dashRef.current;
        if (!el) return;
        el.style.strokeDasharray = `${circ}`;
        el.style.strokeDashoffset = `${circ}`;
        const id = requestAnimationFrame(() => {
            el.style.strokeDashoffset = `${circ * (1 - frac)}`;
        });
        return () => cancelAnimationFrame(id);
    }, [frac, circ]);

    return (
        <div className="donut" style={{width: size, height: size}}>
            <svg width={size} height={size} viewBox={`0 0 ${size} ${size}`}>
                <defs>
                    <linearGradient id="donut-grad" x1="0" y1="0" x2="1" y2="1">
                        <stop offset="0%" stopColor="#22d3ee"/>
                        <stop offset="100%" stopColor="#6366f1"/>
                    </linearGradient>
                </defs>
                <circle cx={cx} cy={cy} r={r} className="donut-track" strokeWidth={stroke} fill="none"/>
                <circle
                    ref={dashRef}
                    cx={cx} cy={cy} r={r}
                    className="donut-fill"
                    stroke="url(#donut-grad)"
                    strokeWidth={stroke}
                    strokeLinecap="round"
                    fill="none"
                    transform={`rotate(-90 ${cx} ${cy})`}
                />
            </svg>
            <div className="donut-center">
                <div className="donut-value">{(frac * 100).toFixed(0)}<span className="donut-pct">%</span></div>
                {center && <div className="donut-label">{center}</div>}
                {sub && <div className="donut-sub">{sub}</div>}
            </div>
        </div>
    );
}

// smooth builds a Catmull-Rom → cubic-Bézier path through the points for a
// flowing line instead of hard angular segments.
function smooth(pts) {
    if (pts.length < 2) return '';
    let d = `M ${pts[0][0]} ${pts[0][1]}`;
    for (let i = 0; i < pts.length - 1; i++) {
        const p0 = pts[i - 1] || pts[i];
        const p1 = pts[i];
        const p2 = pts[i + 1];
        const p3 = pts[i + 2] || p2;
        const c1x = p1[0] + (p2[0] - p0[0]) / 6;
        const c1y = p1[1] + (p2[1] - p0[1]) / 6;
        const c2x = p2[0] - (p3[0] - p1[0]) / 6;
        const c2y = p2[1] - (p3[1] - p1[1]) / 6;
        d += ` C ${c1x} ${c1y}, ${c2x} ${c2y}, ${p2[0]} ${p2[1]}`;
    }
    return d;
}

// AreaChart renders a live time series as a smooth gradient-filled area with
// a glowing top line and a pulsing head dot at the latest sample.
export function AreaChart({data, ceiling = 0, max = 0, height = 150, color = '#22d3ee'}) {
    const [ref, {width}] = useMeasure();
    const pad = {t: 12, r: 4, b: 6, l: 4};
    const w = Math.max(0, width - pad.l - pad.r);
    const h = height - pad.t - pad.b;

    const values = data.length ? data : [0];
    const peak = Math.max(max, ceiling, ...values, 1);
    const n = values.length;
    const x = (i) => pad.l + (n <= 1 ? w : (i / (n - 1)) * w);
    const y = (v) => pad.t + h - (v / peak) * h;
    const pts = values.map((v, i) => [x(i), y(v)]);
    const line = smooth(pts);
    const area = pts.length > 1
        ? `${line} L ${pts[n - 1][0]} ${pad.t + h} L ${pts[0][0]} ${pad.t + h} Z`
        : '';
    const head = pts[n - 1];
    const ceilY = ceiling > 0 ? y(ceiling) : null;

    const uid = useRef(`ac-${Math.round(color.length * 97 + height)}`).current;

    return (
        <div className="areachart" ref={ref} style={{height}}>
            {width > 0 && (
                <svg width={width} height={height}>
                    <defs>
                        <linearGradient id={`${uid}-fill`} x1="0" y1="0" x2="0" y2="1">
                            <stop offset="0%" stopColor={color} stopOpacity="0.45"/>
                            <stop offset="100%" stopColor={color} stopOpacity="0"/>
                        </linearGradient>
                        <filter id={`${uid}-glow`} x="-20%" y="-40%" width="140%" height="180%">
                            <feGaussianBlur stdDeviation="3" result="b"/>
                            <feMerge>
                                <feMergeNode in="b"/>
                                <feMergeNode in="SourceGraphic"/>
                            </feMerge>
                        </filter>
                    </defs>
                    {[0.25, 0.5, 0.75].map(g => (
                        <line key={g} x1={pad.l} x2={pad.l + w} y1={pad.t + h * g} y2={pad.t + h * g}
                              className="chart-grid"/>
                    ))}
                    {ceilY !== null && (
                        <line x1={pad.l} x2={pad.l + w} y1={ceilY} y2={ceilY} className="chart-ceiling"/>
                    )}
                    {area && <path d={area} fill={`url(#${uid}-fill)`}/>}
                    {line && <path d={line} className="chart-line" stroke={color} fill="none"
                                   filter={`url(#${uid}-glow)`}/>}
                    {head && (
                        <>
                            <circle cx={head[0]} cy={head[1]} r="7" fill={color} className="chart-head-halo"/>
                            <circle cx={head[0]} cy={head[1]} r="3.2" fill="#fff" className="chart-head"/>
                        </>
                    )}
                </svg>
            )}
        </div>
    );
}

// Sparkline is a compact line chart (no fill, no axes) for per-row history.
export function Sparkline({data, width = 90, height = 30, color = '#6366f1', ceiling = 0}) {
    const values = data.length ? data : [0, 0];
    const peak = Math.max(ceiling, ...values, 1);
    const n = values.length;
    const x = (i) => (n <= 1 ? 0 : (i / (n - 1)) * width);
    const y = (v) => height - 2 - (v / peak) * (height - 4);
    const pts = values.map((v, i) => [x(i), y(v)]);
    const line = smooth(pts);
    const head = pts[n - 1];
    return (
        <svg width={width} height={height} className="sparkline">
            {line && <path d={line} stroke={color} fill="none" strokeWidth="1.6"/>}
            {head && <circle cx={head[0]} cy={head[1]} r="2" fill={color}/>}
        </svg>
    );
}
