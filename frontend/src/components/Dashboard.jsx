import {useEffect, useState} from 'react';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {
    GetLimitBytes,
    GetSystemLimitBytes,
    GetSystemTotalBytes,
    GetSystemUsedBytes,
    GetTracked,
    PollIntervalSeconds,
} from '../../wailsjs/go/app/App';
import {humanize} from '../format';

function status(tracked) {
    if (tracked.Paused) return 'PAUSED';
    if (tracked.IgnoreUntil && new Date(tracked.IgnoreUntil) > new Date()) return 'ignoring';
    return 'tracking';
}

function SystemMemoryBar({used, total, limit}) {
    if (!total) return null;
    const usedPct = Math.min(100, (used / total) * 100);
    const limitPct = Math.min(100, (limit / total) * 100);
    const over = limit > 0 && used > limit;
    return (
        <div className="sysmem">
            <div className="sysmem-label">
                System memory: {humanize(used)} / {humanize(total)}
                {limit > 0 && <> &nbsp;(ceiling {humanize(limit)})</>}
            </div>
            <div className="sysmem-bar">
                <div className={`sysmem-fill ${over ? 'over' : ''}`} style={{width: `${usedPct}%`}}/>
                {limit > 0 && <div className="sysmem-limit-marker" style={{left: `${limitPct}%`}}/>}
            </div>
        </div>
    );
}

export default function Dashboard({onAddMore}) {
    const [tracked, setTracked] = useState([]);
    const [limit, setLimit] = useState(0);
    const [pollInterval, setPollInterval] = useState(2);
    const [sysUsed, setSysUsed] = useState(0);
    const [sysTotal, setSysTotal] = useState(0);
    const [sysLimit, setSysLimit] = useState(0);

    useEffect(() => {
        GetTracked().then(setTracked);
        GetLimitBytes().then(setLimit);
        PollIntervalSeconds().then(setPollInterval);
        GetSystemTotalBytes().then(setSysTotal);
        GetSystemLimitBytes().then(setSysLimit);
        GetSystemUsedBytes().then(setSysUsed);
        const unsubTracked = EventsOn('tracker:update', setTracked);
        const unsubSystem = EventsOn('system:update', setSysUsed);
        return () => {
            unsubTracked();
            unsubSystem();
        };
    }, []);

    return (
        <div className="dashboard">
            <div className="dashboard-header">
                <div>Threshold: {humanize(limit)} &nbsp;|&nbsp; polling every {pollInterval}s</div>
                <button onClick={onAddMore}>Add processes</button>
            </div>
            <SystemMemoryBar used={sysUsed} total={sysTotal} limit={sysLimit}/>
            {tracked.length === 0 ? (
                <div className="empty">Nothing tracked yet. Click "Add processes" to pick some.</div>
            ) : (
                <table className="process-table">
                    <thead>
                    <tr>
                        <th>Name</th>
                        <th>PID</th>
                        <th>Memory</th>
                        <th>Status</th>
                    </tr>
                    </thead>
                    <tbody>
                    {tracked.map(t => (
                        <tr key={t.Info.PID} className={t.Paused ? 'row-paused' : ''}>
                            <td>{t.Info.Name}</td>
                            <td>{t.Info.PID}</td>
                            <td>{humanize(t.Info.RSS)}</td>
                            <td>{status(t)}</td>
                        </tr>
                    ))}
                    </tbody>
                </table>
            )}
        </div>
    );
}
