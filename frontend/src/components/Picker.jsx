import {useEffect, useMemo, useState} from 'react';
import {DefaultTrackNames, ListProcesses, StartMonitoring} from '../../wailsjs/go/app/App';
import {humanize} from '../format';
import {ArrowLeft, Check, Play, Refresh, Search} from './icons';

export default function Picker({onStarted}) {
    const [processes, setProcesses] = useState([]);
    const [selected, setSelected] = useState(new Set());
    const [filter, setFilter] = useState('');
    const [loading, setLoading] = useState(true);

    const load = () => {
        setLoading(true);
        Promise.all([ListProcesses(), DefaultTrackNames()]).then(([procs, defaults]) => {
            setProcesses(procs);
            const lowerDefaults = defaults.map(d => d.toLowerCase());
            const preChecked = new Set(
                procs
                    .filter(p => lowerDefaults.some(d => p.Name.toLowerCase().includes(d)))
                    .map(p => p.PID)
            );
            setSelected(preChecked);
            setLoading(false);
        });
    };

    useEffect(load, []);

    const toggle = (pid) => {
        setSelected(prev => {
            const next = new Set(prev);
            if (next.has(pid)) next.delete(pid);
            else next.add(pid);
            return next;
        });
    };

    const visible = useMemo(() => {
        const q = filter.trim().toLowerCase();
        if (!q) return processes;
        return processes.filter(p => p.Name.toLowerCase().includes(q) || String(p.PID).includes(q));
    }, [processes, filter]);

    const maxRss = useMemo(() => visible.reduce((m, p) => Math.max(m, p.RSS), 1), [visible]);

    const start = () => {
        StartMonitoring(Array.from(selected)).then(() => onStarted());
    };

    return (
        <div className="picker">
            <header className="topbar">
                <div className="brand">
                    <button className="icon-btn ghost" title="Back" onClick={onStarted}><ArrowLeft/></button>
                    <div>
                        <h1>Add processes</h1>
                        <div className="brand-sub">select what to keep in stasis</div>
                    </div>
                </div>
                <div className="topbar-right">
                    <button className="btn" onClick={load}><Refresh/> Rescan</button>
                    <button className="btn primary" disabled={selected.size === 0} onClick={start}>
                        <Play/> Start monitoring
                        {selected.size > 0 && <span className="btn-badge">{selected.size}</span>}
                    </button>
                </div>
            </header>

            <div className="search-wrap">
                <Search/>
                <input
                    className="search-input"
                    placeholder="Filter by name or PID…"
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
                    <div className="empty-sub">Try a different name or PID.</div>
                </div>
            ) : (
                <div className="pick-list">
                    {visible.map((p, i) => {
                        const on = selected.has(p.PID);
                        const frac = Math.min(1, p.RSS / maxRss);
                        return (
                            <div
                                key={p.PID}
                                className={`pick ${on ? 'on' : ''}`}
                                onClick={() => toggle(p.PID)}
                                style={{animationDelay: `${Math.min(i, 20) * 22}ms`}}
                            >
                                <div className={`check ${on ? 'on' : ''}`}>{on && <Check width={13} height={13}/>}</div>
                                <div className="pick-name" title={p.Name}>{p.Name}</div>
                                <div className="pick-pid">PID {p.PID}</div>
                                <div className="pick-mem">
                                    <div className="pick-bar"><div className="pick-bar-fill" style={{width: `${frac * 100}%`}}/></div>
                                    <span>{humanize(p.RSS)}</span>
                                </div>
                            </div>
                        );
                    })}
                </div>
            )}
        </div>
    );
}
