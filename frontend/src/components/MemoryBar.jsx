import {gib} from '../format';

// MemoryBar is all of the machine's RAM, split by watched app, with a line
// where pausing starts.
export default function MemoryBar({groups, used, limits}) {
    const {SystemTotal: total, SystemLimit: ceiling} = limits;
    if (!total || !used) return <div className="bar"/>;
    const watched = groups.reduce((n, g) => n + g.rss, 0);
    // Per-process RSS counts shared pages more than once, so the sum can
    // exceed what's really in use; shrink the segments to fit when it does.
    const scale = watched > used ? used / watched : 1;
    const other = Math.max(0, used - watched);
    const pct = (b) => (b / total) * 100;
    const segs = groups.map(g => ({
        key: g.key, name: g.name, bytes: g.rss, width: pct(g.rss * scale),
        tone: g.paused.length ? 'paused' : `s${g.color}`, note: g.paused.length ? 'Paused' : '',
    }));
    segs.push({key: ' other', name: 'Everything else', bytes: other, width: pct(other), tone: 's0', note: ''});
    const line = pct(ceiling);
    return (
        <div className="bar-wrap">
            <div className="bar">
                {segs.map(s => (
                    <div key={s.key} className={`seg ${s.tone}`} style={{width: `${s.width}%`}} title={`${s.name}, ${gib(s.bytes)} GiB`}>
                        {s.width > 6 && (
                            <div className="seg-label">
                                <b>{s.name}</b>
                                <span>{gib(s.bytes)} GiB</span>
                                {s.note && <span className="seg-note">{s.note}</span>}
                            </div>
                        )}
                    </div>
                ))}
            </div>
            {ceiling > 0 && (
                <>
                    <div className="bar-line" style={{left: `${line}%`}}/>
                    <div className="bar-line-label" style={line > 30 ? {right: `${100 - line}%`} : {left: `${line}%`}}>
                        Pausing starts at {gib(ceiling)}
                    </div>
                </>
            )}
        </div>
    );
}
