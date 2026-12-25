import {gib} from '../format';

const W = 320, H = 150, TOP = 26;

// Timeline draws the last 90 one-second samples of memory in use, marking
// when stasis paused something.
export default function Timeline({history, events, limits}) {
    if (history.length < 2) return <p className="soft">Collecting the first samples…</p>;
    const {SystemTotal: total, SystemLimit: ceiling} = limits;
    // Zoom to the data, but always keep the pausing line in view.
    const top = Math.max(ceiling, ...history, 1);
    const low = Math.min(...history);
    const floor = Math.max(0, low - Math.max((top - low) * 0.3, total * 0.02));
    const step = W / 89;
    const x = (i) => W - (history.length - 1 - i) * step;
    const y = (v) => TOP + ((top - v) / (top - floor || 1)) * (H - TOP);
    const line = history.map((v, i) => `${x(i).toFixed(1)} ${y(v).toFixed(1)}`).join(' L');
    const pauses = events
        .filter(e => e.Pause)
        .map(e => ({id: e.ID, i: history.length - 1 - Math.round((Date.now() - e.Time) / 1000)}))
        .filter(p => p.i >= 0 && p.i < history.length);
    return (
        <svg
            className="timeline" viewBox={`0 0 ${W} ${H}`} role="img"
            aria-label={`Memory in use went from ${gib(history[0])} to ${gib(history[history.length - 1])} GiB`}
        >
            {ceiling > 0 && (
                <>
                    <line x1="0" x2={W} y1={y(ceiling)} y2={y(ceiling)} className="tl-ceiling"/>
                    <text x="0" y={y(ceiling) - 8}>{gib(ceiling)}, pausing starts</text>
                </>
            )}
            <path className="tl-area" d={`M${line} L${W} ${H} L${x(0).toFixed(1)} ${H}Z`}/>
            <path className="tl-line" d={`M${line}`}/>
            {pauses.map(p => <circle key={p.id} cx={x(p.i)} cy={y(history[p.i])} r="5"><title>Paused</title></circle>)}
        </svg>
    );
}
