import {useEffect, useMemo, useState} from 'react';
import {GetWatchedNames, ListProcesses, SetWatchedNames} from '../../wailsjs/go/app/App';
import {humanize} from '../format';
import {ArrowLeft, Check, Play, Refresh, Search} from './icons';

export default function Picker({onStarted}) {
    const [processes, setProcesses] = useState([]);
    const [selected, setSelected] = useState(new Set());
    const [filter, setFilter] = useState('');
    const [loading, setLoading] = useState(true);

    const load = () => {
        setLoading(true);
        Promise.all([ListProcesses(), GetWatchedNames()]).then(([procs, watched]) => {
            setProcesses(procs);
            setSelected(new Set(watched.map(n => n.toLowerCase())));
            setLoading(false);
        });
    };

    useEffect(load, []);

    // One row per unique process name — every running instance rolled up
    // into a single total, so "code" reads as one entry instead of 27.
    const grouped = useMemo(() => {
        const byName = new Map();
        for (const p of processes) {
            const key = p.Name.toLowerCase();
            const g = byName.get(key) || {name: p.Name, totalRSS: 0, count: 0};
            g.totalRSS += p.RSS;
            g.count += 1;
            byName.set(key, g);
        }
        return Array.from(byName.values()).sort((a, b) => b.totalRSS - a.totalRSS);
    }, [processes]);

    const toggle = (nameKey) => {
        setSelected(prev => {
            const next = new Set(prev);
            if (next.has(nameKey)) next.delete(nameKey);
            else next.add(nameKey);
            return next;
        });
    };

    const visible = useMemo(() => {
        const q = filter.trim().toLowerCase();
        if (!q) return grouped;
        return grouped.filter(g => g.name.toLowerCase().includes(q));
    }, [grouped, filter]);

    const maxRss = useMemo(() => visible.reduce((m, g) => Math.max(m, g.totalRSS), 1), [visible]);

    const apply = () => {
        SetWatchedNames(Array.from(selected)).then(() => onStarted());
    };

    return (
        <div className="picker">
            <header className="topbar">
                <div className="brand">
                    <button className="icon-btn ghost" title="Back" onClick={onStarted}><ArrowLeft/></button>
                    <div>
                        <h1>Watched processes</h1>
                        <div className="brand-sub">check a name to always track every instance of it — remembered across restarts</div>
                    </div>
                </div>
                <div className="topbar-right">
                    <button className="btn" onClick={load}><Refresh/> Rescan</button>
                    <button className="btn primary" onClick={apply}>
                        <Play/> Save watch list
                        {selected.size > 0 && <span className="btn-badge">{selected.size}</span>}
                    </button>
                </div>
            </header>

            <div className="search-wrap">
                <Search/>
                <input
                    className="search-input"
                    placeholder="Filter by name…"
                    value={filter}
                    onChange={e => setFilter(e.target.value)}
                    autoFocus
                />
                {filter && <button className="clear-btn" onClick={() => setFilter('')}>Clear</button>}
            </div>

            {loading ? (
                <div className="scan-list">
                    {Array.from({length: 7}).map((_, i) => (
                        <div className="skeleton-row" key={i} style={{animationDelay: `${i * 70}ms`}}/>
                    ))}
                </div>
            ) : visible.length === 0 ? (
                <div className="empty">
                    <div className="empty-title">No matching processes</div>
                    <div className="empty-sub">Try a different name.</div>
                </div>
            ) : (
                <div className="pick-list">
                    {visible.map((g, i) => {
                        const key = g.name.toLowerCase();
                        const on = selected.has(key);
                        const frac = Math.min(1, g.totalRSS / maxRss);
                        return (
                            <div
                                key={key}
                                className={`pick ${on ? 'on' : ''}`}
                                onClick={() => toggle(key)}
                                style={{animationDelay: `${Math.min(i, 20) * 22}ms`}}
                            >
                                <div className={`check ${on ? 'on' : ''}`}>{on && <Check width={13} height={13}/>}</div>
                                <div className="pick-name" title={g.name}>{g.name}</div>
                                <div className="pick-pid">{g.count} {g.count === 1 ? 'process' : 'processes'}</div>
                                <div className="pick-mem">
                                    <div className="pick-bar"><div className="pick-bar-fill" style={{width: `${frac * 100}%`}}/></div>
                                    <span>{humanize(g.totalRSS)}</span>
                                </div>
                            </div>
                        );
                    })}
                </div>
            )}
        </div>
    );
}
