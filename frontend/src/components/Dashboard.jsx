import {useEffect, useRef, useState} from 'react';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {
    Continue,
    GetLimitBytes,
    GetSystemLimitBytes,
    GetSystemTotalBytes,
    GetSystemUsedBytes,
    GetTracked,
    IgnoreFor,
    Kill,
    PollIntervalSeconds,
} from '../../wailsjs/go/app/App';
import {humanize} from '../format';
import {useCountUp} from '../hooks';
import {AreaChart, Gauge, Sparkline} from './charts';
import {Activity, Chip, Clock, Pause, Play, Plus, Skull} from './icons';

const MIB = 1024 * 1024;

function statusOf(t) {
    if (t.Paused) return {key: 'paused', label: 'Paused'};
    if (t.IgnoreUntil && new Date(t.IgnoreUntil) > new Date()) return {key: 'ignoring', label: 'Snoozed'};
    return {key: 'tracking', label: 'Live'};
}

// AnimatedBytes eases a byte figure and renders it as split value/unit so the
// unit stays visually subordinate. Uses tabular numerals (see CSS) to avoid
// width jitter as digits change.
function AnimatedBytes({bytes, className = ''}) {
    const v = useCountUp(bytes);
    const [num, unit] = humanize(v).split(' ');
    return (
        <span className={`bytes ${className}`}>
            <span className="bytes-num">{num}</span>
            <span className="bytes-unit">{unit}</span>
        </span>
    );
}

function Kpi({icon, label, value, tone = '', delay = 0}) {
    return (
        <div className={`kpi ${tone}`} style={{animationDelay: `${delay}ms`}}>
            <div className="kpi-icon">{icon}</div>
            <div className="kpi-body">
                <div className="kpi-value">{value}</div>
                <div className="kpi-label">{label}</div>
            </div>
        </div>
    );
}

function ProcessRow({t, history, limit, index, onResume, onKill, onSnooze}) {
    const st = statusOf(t);
    const rss = t.Info.RSS;
    const frac = limit > 0 ? Math.min(1, rss / limit) : 0;
    const barTone = frac >= 0.9 ? 'danger' : frac >= 0.75 ? 'warn' : 'ok';
    const sparkColor = st.key === 'paused' ? '#fb7185' : barTone === 'danger' ? '#ef4444' : barTone === 'warn' ? '#fbbf24' : '#22d3ee';
    return (
        <div className={`proc ${st.key === 'paused' ? 'is-paused' : ''}`} style={{animationDelay: `${60 + index * 45}ms`}}>
            <div className="proc-id">
                <span className={`dot ${st.key}`}/>
                <div className="proc-name-wrap">
                    <div className="proc-name" title={t.Info.Name}>{t.Info.Name}</div>
                    <div className="proc-pid">PID {t.Info.PID}</div>
                </div>
            </div>

            <div className="proc-meter">
                <div className="proc-mem"><AnimatedBytes bytes={rss}/></div>
                <div className="meter">
                    <div className={`meter-fill ${barTone}`} style={{width: `${frac * 100}%`}}/>
                </div>
            </div>

            <div className="proc-spark">
                <Sparkline data={history} color={sparkColor} ceiling={limit}/>
            </div>

            <div className={`proc-status ${st.key}`}>{st.label}</div>

            <div className="proc-actions">
                {t.Paused && (
                    <button className="icon-btn ok" title="Resume" onClick={() => onResume(t.Info.PID)}>
                        <Play/>
                    </button>
                )}
                <button className="icon-btn" title="Snooze 5 min" onClick={() => onSnooze(t.Info.PID)}>
                    <Clock/>
                </button>
                <button className="icon-btn danger" title="Kill process" onClick={() => onKill(t.Info.PID)}>
                    <Skull/>
                </button>
            </div>
        </div>
    );
}

export default function Dashboard({onAddMore}) {
    const [tracked, setTracked] = useState([]);
    const [limit, setLimit] = useState(0);
    const [pollInterval, setPollInterval] = useState(1);
    const [sysUsed, setSysUsed] = useState(0);
    const [sysTotal, setSysTotal] = useState(0);
    const [sysLimit, setSysLimit] = useState(0);
    const [sysHistory, setSysHistory] = useState([]);
    const procHistory = useRef({}); // pid -> number[]
    const [, forceTick] = useState(0);

    useEffect(() => {
        GetTracked().then(applyTracked);
        GetLimitBytes().then(setLimit);
        PollIntervalSeconds().then(setPollInterval);
        GetSystemTotalBytes().then(setSysTotal);
        GetSystemLimitBytes().then(setSysLimit);
        GetSystemUsedBytes().then(v => {
            setSysUsed(v);
            setSysHistory([v]);
        });

        function applyTracked(list) {
            setTracked(list);
            const h = procHistory.current;
            const live = new Set();
            for (const t of list) {
                live.add(t.Info.PID);
                const arr = h[t.Info.PID] || [];
                arr.push(t.Info.RSS);
                if (arr.length > 40) arr.shift();
                h[t.Info.PID] = arr;
            }
            for (const pid of Object.keys(h)) if (!live.has(Number(pid))) delete h[pid];
            forceTick(n => n + 1);
        }

        const unsubTracked = EventsOn('tracker:update', applyTracked);
        const unsubSystem = EventsOn('system:update', v => {
            setSysUsed(v);
            setSysHistory(prev => {
                const next = prev.length >= 90 ? prev.slice(prev.length - 89) : prev.slice();
                next.push(v);
                return next;
            });
        });
        return () => {
            unsubTracked();
            unsubSystem();
        };
    }, []);

    const act = (fn) => (pid) => fn(pid);
    const pausedCount = tracked.filter(t => t.Paused).length;
    const headroom = sysLimit > 0 ? Math.max(0, sysLimit - sysUsed) : (sysTotal > 0 ? Math.max(0, sysTotal - sysUsed) : 0);

    return (
        <div className="dashboard">
            <header className="topbar">
                <div className="brand">
                    <div className="brand-mark"><Activity width={22} height={22}/></div>
                    <div>
                        <h1>stasis</h1>
                        <div className="brand-sub">memory sentinel</div>
                    </div>
                </div>
                <div className="topbar-right">
                    <div className="live-pill">
                        <span className="live-dot"/>
                        LIVE · {pollInterval}s
                    </div>
                    <button className="btn primary" onClick={onAddMore}>
                        <Plus/> Add processes
                    </button>
                </div>
            </header>

            <section className="overview">
                <div className="card gauge-card">
                    <div className="card-title">System memory</div>
                    <Gauge
                        value={sysUsed}
                        max={sysTotal}
                        ceiling={sysLimit}
                        unit="in use"
                        sub={sysTotal > 0 ? `${humanize(sysUsed)} / ${humanize(sysTotal)}` : 'unavailable'}
                    />
                    <div className="gauge-legend">
                        {sysLimit > 0 && <span><i className="swatch ceiling"/>ceiling {humanize(sysLimit)}</span>}
                        <span><i className="swatch head"/>headroom {humanize(headroom)}</span>
                    </div>
                </div>

                <div className="card chart-card">
                    <div className="card-head">
                        <div className="card-title">Usage timeline</div>
                        <div className="card-now"><AnimatedBytes bytes={sysUsed}/></div>
                    </div>
                    <AreaChart data={sysHistory} ceiling={sysLimit} max={sysTotal} height={168}/>
                    <div className="chart-foot">
                        <span>live · sampled every {pollInterval}s</span>
                        {sysLimit > 0 && <span className="ceiling-note">— ceiling {humanize(sysLimit)}</span>}
                    </div>
                </div>
            </section>

            <section className="kpis">
                <Kpi icon={<Chip/>} label="Tracked processes" value={tracked.length} delay={40}/>
                <Kpi icon={<Pause/>} label="Paused" value={pausedCount} tone={pausedCount > 0 ? 'danger' : ''} delay={90}/>
                <Kpi icon={<Activity/>} label="Per-process limit" value={humanize(limit)} delay={140}/>
                <Kpi icon={<Chip/>} label="Headroom" value={humanize(headroom)} tone={headroom < sysTotal * 0.1 ? 'warn' : ''} delay={190}/>
            </section>

            <section className="proc-section">
                <div className="section-head">
                    <h2>Monitored processes</h2>
                    <span className="count-badge">{tracked.length}</span>
                </div>

                {tracked.length === 0 ? (
                    <div className="empty">
                        <div className="empty-icon"><Activity width={30} height={30}/></div>
                        <div className="empty-title">Nothing tracked yet</div>
                        <div className="empty-sub">Add a process to start watching its memory in real time.</div>
                        <button className="btn primary" onClick={onAddMore}><Plus/> Add processes</button>
                    </div>
                ) : (
                    <div className="proc-list">
                        <div className="proc-list-head">
                            <span>Process</span><span>Memory / limit</span><span>Trend</span><span>Status</span><span/>
                        </div>
                        {tracked.map((t, i) => (
                            <ProcessRow
                                key={t.Info.PID}
                                t={t}
                                index={i}
                                limit={limit}
                                history={procHistory.current[t.Info.PID] || []}
                                onResume={act(Continue)}
                                onKill={act(Kill)}
                                onSnooze={act(IgnoreFor)}
                            />
                        ))}
                    </div>
                )}
            </section>
        </div>
    );
}
