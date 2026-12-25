import {useEffect, useMemo, useRef, useState} from 'react';
import {GetWatchedNames, ListProcesses, SetLimits, SetWatchedNames} from '../../wailsjs/go/app/App';
import {GIB, gib, plural} from '../format';

export default function Watchlist({groups, limits, refreshLimits, run}) {
    const [procs, setProcs] = useState(null);
    const [watched, setWatched] = useState(new Set());
    const [query, setQuery] = useState('');
    const saving = useRef(Promise.resolve());

    const load = () => Promise.all([ListProcesses(), GetWatchedNames()]).then(([list, names]) => {
        setProcs(list || []);
        setWatched(new Set(names || []));
    });
    useEffect(() => { run(load); }, []);

    // One entry per name, watched ones first; including watched names with
    // nothing running, which could otherwise never be removed.
    const apps = useMemo(() => {
        const byKey = new Map();
        for (const p of procs || []) {
            const key = p.Name.toLowerCase();
            let a = byKey.get(key);
            if (!a) byKey.set(key, a = {key, name: p.Name, rss: 0, count: 0});
            a.rss += p.RSS;
            a.count++;
        }
        for (const key of watched) if (!byKey.has(key)) byKey.set(key, {key, name: key, rss: 0, count: 0});
        // Kernel threads have no memory of their own; nothing to watch.
        return [...byKey.values()].filter(a => a.rss > 0 || watched.has(a.key)).sort((a, b) => b.rss - a.rss);
    }, [procs, watched]);
    const biggest = apps[0]?.rss || 1;
    const q = query.trim().toLowerCase();
    const visible = q ? apps.filter(a => a.key.includes(q)) : apps;

    const toggle = (key) => {
        const next = new Set(watched);
        if (!next.delete(key)) next.add(key);
        setWatched(next);
        // One save at a time, in click order: each sends the whole list.
        saving.current = saving.current.then(() => run(() => SetWatchedNames([...next])));
    };

    return (
        <>
            <div className="headline">
                <h1>Watching {plural(watched.size, 'app', 'apps')}</h1>
                <p className="soft">Tick a name to watch every process that uses it, including ones that start later. The list saves as you change it.</p>
            </div>
            <div className="columns">
                <section className="col-main" aria-label="Apps">
                    <div className="find">
                        <label htmlFor="find"><b>Find an app</b></label>
                        <button onClick={() => run(load)}>Refresh</button>
                        <input id="find" type="search" value={query} onChange={e => setQuery(e.target.value)}/>
                    </div>
                    {procs === null ? <p className="soft">Looking for running apps…</p> : visible.length === 0 ? (
                        <p>Nothing running matches that name. Try a shorter one.</p>
                    ) : (
                        <ul className="picks">
                            {visible.map(a => {
                                const on = watched.has(a.key);
                                return (
                                    <li key={a.key}>
                                        <label>
                                            <input type="checkbox" checked={on} onChange={() => toggle(a.key)}/>
                                            <span className={`pick-name ${on ? 'on' : ''}`} title={a.name}>{a.name}</span>
                                            <span className="pick-count soft">{a.count ? plural(a.count, 'process') : 'Not running'}</span>
                                            <span className="pick-bar" aria-hidden="true"><span className={on ? 'on' : ''} style={{width: `${(a.rss / biggest) * 100}%`}}/></span>
                                            <span className="pick-size">{a.count === 0 ? '' : a.rss >= GIB / 10 ? `${gib(a.rss)} GiB` : `${Math.round(a.rss / 1024 ** 2)} MiB`}</span>
                                        </label>
                                    </li>
                                );
                            })}
                        </ul>
                    )}
                    <p className="soft foot">stasis isn't listed because it never watches itself.</p>
                </section>
                {limits.SystemTotal > 0 && <LimitsPanel {...{groups, limits, refreshLimits, run}}/>}
            </div>
        </>
    );
}

// LimitsPanel applies changes only on Save: dragging through a low value
// must not freeze half the desktop on the way.
function LimitsPanel({groups, limits, refreshLimits, run}) {
    const [limit, setLimit] = useState(limits.LimitGB);
    const [reserve, setReserve] = useState(limits.ReserveGB);
    const totalGB = limits.SystemTotal / GIB;
    const changed = limit !== limits.LimitGB || reserve !== limits.ReserveGB;
    const now = Date.now();
    const hit = groups.filter(g => g.items.some(t =>
        !t.Paused && !t.Capped && !t.Protected && new Date(t.IgnoreUntil).getTime() < now && t.Info.RSS > limit * GIB)).map(g => g.name);
    return (
        <section className="limits" aria-label="Limits">
            <h2>When to step in</h2>
            <div>
                <label htmlFor="limit"><b>Limit for one process</b></label>
                <output className="big">{limit} GiB</output>
                <input id="limit" type="range" min="0.5" max={Math.max(Math.floor(totalGB), limit)} step="0.5" value={limit} onChange={e => setLimit(Number(e.target.value))}/>
                <p className="soft">A watched process over this is paused right away.</p>
            </div>
            <div>
                <label htmlFor="reserve"><b>Memory to keep free</b></label>
                <output className="big">{reserve} GiB</output>
                <input id="reserve" type="range" min="0.5" max={Math.max(Math.floor(totalGB / 2), reserve, 1)} step="0.5" value={reserve} onChange={e => setReserve(Number(e.target.value))}/>
                <div className="mini" aria-hidden="true"><div style={{width: `${((totalGB - reserve) / totalGB) * 100}%`}}/></div>
                <p className="soft">Past {(totalGB - reserve).toFixed(1)} GiB in use, stasis pauses watched apps that are still growing.</p>
            </div>
            {changed && hit.length > 0 && <p className="note">Saving this pauses {hit.join(', ')} now.</p>}
            <div className="actions">
                <button className="main" disabled={!changed} onClick={() => run(async () => { await SetLimits(limit, reserve); await refreshLimits(); })}>
                    {changed ? 'Save limits' : 'Limits saved'}
                </button>
                {(limit !== 2 || reserve !== 2) && <button onClick={() => { setLimit(2); setReserve(2); }}>Reset both to 2 GiB</button>}
            </div>
        </section>
    );
}
