import {useEffect, useMemo, useState} from 'react';
import {DefaultTrackNames, ListProcesses, StartMonitoring} from '../../wailsjs/go/app/App';
import {humanize} from '../format';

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

    const start = () => {
        StartMonitoring(Array.from(selected)).then(() => onStarted());
    };

    return (
        <div className="picker">
            <div className="picker-toolbar">
                <input
                    className="filter-input"
                    placeholder="Filter by name or PID…"
                    value={filter}
                    onChange={e => setFilter(e.target.value)}
                    autoFocus
                />
                <button onClick={load}>Rescan</button>
                <button className="primary" disabled={selected.size === 0} onClick={start}>
                    Start Monitoring ({selected.size})
                </button>
            </div>
            {loading ? (
                <div className="empty">Scanning processes…</div>
            ) : (
                <table className="process-table">
                    <thead>
                    <tr>
                        <th></th>
                        <th>Name</th>
                        <th>PID</th>
                        <th>Memory</th>
                    </tr>
                    </thead>
                    <tbody>
                    {visible.map(p => (
                        <tr key={p.PID} onClick={() => toggle(p.PID)} className={selected.has(p.PID) ? 'row-selected' : ''}>
                            <td><input type="checkbox" checked={selected.has(p.PID)} onChange={() => toggle(p.PID)}/></td>
                            <td>{p.Name}</td>
                            <td>{p.PID}</td>
                            <td>{humanize(p.RSS)}</td>
                        </tr>
                    ))}
                    </tbody>
                </table>
            )}
        </div>
    );
}
