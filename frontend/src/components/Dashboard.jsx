import {memo, useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {
    CapMemoryGroupGB,
    ColdRestart,
    Continue,
    EnterImportMode,
    ExitImportMode,
    GetBufferPoolPaths,
    GetLimitBytes,
    GetRestartCommands,
    GetSystemLimitBytes,
    GetSystemTotalBytes,
    GetSystemUsedBytes,
    GetTracked,
    IgnoreFor,
    Kill,
    PollIntervalSeconds,
    ReclaimGroup,
    RestartService,
    UncapMemoryGroup,
} from '../../wailsjs/go/app/App';
import {humanize} from '../format';
import {useCountUp} from '../hooks';
import {AreaChart, Donut, Gauge, Sparkline} from './charts';
import {Activity, Cap, Chevron, Chip, Clock, Droplet, Pause, Play, Plus, Reclaim, Restart, Shield, Skull, Unlock} from './icons';

const MIB = 1024 * 1024;
const GIB = 1024 * 1024 * 1024;

function statusOf(t) {
    if (t.Protected) return {key: 'protected', label: 'Import mode'};
    if (t.Capped) return {key: 'capped', label: `Capped @ ${(t.CapBytes / GIB).toFixed(1)} GiB`};
    if (t.Paused) return {key: 'paused', label: 'Paused'};
    if (t.IgnoreUntil && new Date(t.IgnoreUntil) > new Date()) return {key: 'ignoring', label: 'Snoozed'};
    return {key: 'tracking', label: 'Live'};
}

function promptCapGB(currentBytes) {
    const suggested = Math.max(1, Math.ceil(currentBytes / GIB) + 1);
    const input = window.prompt('Cap memory at how many GiB? Process keeps running; the kernel bounds it.', suggested);
    if (input === null) return null;
    const gb = parseFloat(input);
    return Number.isFinite(gb) && gb > 0 ? gb : null;
}

function promptImportOthersGB() {
    const input = window.prompt('Import mode: cap every OTHER group at how many GiB each? (frees RAM for this group)', 1.5);
    if (input === null) return null;
    const gb = parseFloat(input);
    return Number.isFinite(gb) && gb > 0 ? gb : null;
}

function promptImportNormalGB() {
    const input = window.prompt('End import mode: cap this group at how many GiB now? (its normal ceiling)', 2);
    if (input === null) return null;
    const gb = parseFloat(input);
    return Number.isFinite(gb) && gb > 0 ? gb : null;
}

// AnimatedBytes eases a byte figure and renders it as split value/unit so the
// unit stays visually subordinate. Uses tabular numerals (see CSS) to avoid
// width jitter as digits change.
function AnimatedBytes({bytes, className = ''}) {
    const [num, unit] = useCountUp(bytes, humanize).split(' ');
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
    const effectiveLimit = t.Capped ? t.CapBytes : limit;
    const frac = effectiveLimit > 0 ? Math.min(1, rss / effectiveLimit) : 0;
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
                <Sparkline data={history} color={sparkColor} ceiling={effectiveLimit}/>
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

// groupStatus picks the single worst-case status across a group's
// instances to summarize in the collapsed row (paused is most urgent).
function groupStatus(items) {
    if (items.some(t => t.Protected)) return {key: 'protected', label: 'Import mode'};
    if (items.some(t => t.Paused)) return {key: 'paused', label: `Paused (${items.filter(t => t.Paused).length})`};
    if (items.some(t => t.Capped)) return {key: 'capped', label: `Capped (${items.filter(t => t.Capped).length})`};
    if (items.some(t => t.IgnoreUntil && new Date(t.IgnoreUntil) > new Date())) {
        return {key: 'ignoring', label: 'Snoozed'};
    }
    return {key: 'tracking', label: 'Live'};
}

// Memoized: a system-memory update re-renders Dashboard without touching any
// group, so rows only re-render when `group` itself is rebuilt by a poll.
const GroupRow = memo(function GroupRow({group, limit, index, expanded, onToggleExpand, histories, onResume, onKill, onSnooze, onCapGroup, onUncapGroup, onEnterImport, onExitImport, onReclaim, restartable, onRestart, coldRestartable, onColdRestart}) {
    const st = groupStatus(group.items);
    const rss = group.totalRSS;
    const groupProtected = group.items.some(t => t.Protected);
    const groupCapped = group.items.some(t => t.Capped);
    const groupCapBytes = groupCapped ? group.items.find(t => t.Capped).CapBytes : 0;
    const effectiveLimit = groupCapped ? groupCapBytes : limit;
    const frac = effectiveLimit > 0 ? Math.min(1, rss / effectiveLimit) : 0;
    const barTone = frac >= 0.9 ? 'danger' : frac >= 0.75 ? 'warn' : 'ok';
    const sparkColor = barTone === 'danger' ? '#ef4444' : barTone === 'warn' ? '#fbbf24' : '#22d3ee';
    const anyPaused = group.items.some(t => t.Paused);

    return (
        <div className="proc-group">
            <div className={`proc ${st.key === 'paused' ? 'is-paused' : ''}`} style={{animationDelay: `${60 + index * 45}ms`}}>
                <div className="proc-id proc-id-group" onClick={() => onToggleExpand(group.key)}>
                    <button className="icon-btn ghost chevron" title={expanded ? 'Collapse' : 'Expand'}>
                        <Chevron className={expanded ? 'rot90' : ''}/>
                    </button>
                    <span className={`dot ${st.key}`}/>
                    <div className="proc-name-wrap">
                        <div className="proc-name" title={group.name}>{group.name}</div>
                        <div className="proc-pid">{group.items.length} {group.items.length === 1 ? 'process' : 'processes'}</div>
                    </div>
                </div>

                <div className="proc-meter">
                    <div className="proc-mem"><AnimatedBytes bytes={rss}/></div>
                    <div className="meter">
                        <div className={`meter-fill ${barTone}`} style={{width: `${frac * 100}%`}}/>
                    </div>
                </div>

                <div className="proc-spark">
                    <Sparkline data={group.history} color={sparkColor} ceiling={effectiveLimit}/>
                </div>

                <div className={`proc-status ${st.key}`}>{st.label}</div>

                <div className="proc-actions">
                    {anyPaused && (
                        <button className="icon-btn ok" title="Resume all" onClick={() => group.items.filter(t => t.Paused).forEach(t => onResume(t.Info.PID))}>
                            <Play/>
                        </button>
                    )}
                    {groupProtected ? (
                        <button className="icon-btn protected" title="End import mode: restore other groups, cap this one normally" onClick={() => onExitImport(group.name)}>
                            <Shield/>
                        </button>
                    ) : (
                        <>
                            <button className="icon-btn" title="Import mode: protect this group (full RAM), squeeze every other group" onClick={() => onEnterImport(group.name)}>
                                <Shield/>
                            </button>
                            {groupCapped ? (
                                <button className="icon-btn" title="Remove group memory cap" onClick={() => onUncapGroup(group.name)}>
                                    <Unlock/>
                                </button>
                            ) : (
                                <button className="icon-btn" title="Cap this group's combined memory (keeps running, bounded)" onClick={() => onCapGroup(group.name, group.totalRSS)}>
                                    <Cap/>
                                </button>
                            )}
                            <button className="icon-btn" title="Reclaim idle memory (pushes cold pages to swap; hot memory can't be freed)" onClick={() => onReclaim(group.name)}>
                                <Reclaim/>
                            </button>
                        </>
                    )}
                    {restartable && (
                        <button className="icon-btn warn" title="Restart this service (stops and starts it)" onClick={() => onRestart(group.name)}>
                            <Restart/>
                        </button>
                    )}
                    {coldRestartable && (
                        <button className="icon-btn" title="Cold restart: stop, clear the buffer-pool dump, start — comes back up cold instead of re-warming" onClick={() => onColdRestart(group.name)}>
                            <Droplet/>
                        </button>
                    )}
                    <button className="icon-btn" title="Snooze all 5 min" onClick={() => group.items.forEach(t => onSnooze(t.Info.PID))}>
                        <Clock/>
                    </button>
                    <button className="icon-btn danger" title="Kill all" onClick={() => group.items.forEach(t => onKill(t.Info.PID))}>
                        <Skull/>
                    </button>
                </div>
            </div>

            {expanded && (
                <div className="proc-group-children">
                    {group.items.map((t, i) => (
                        <ProcessRow
                            key={t.Info.PID}
                            t={t}
                            index={i}
                            limit={limit}
                            history={histories.current[t.Info.PID] || NO_HISTORY}
                            onResume={onResume}
                            onKill={onKill}
                            onSnooze={onSnooze}
                        />
                    ))}
                </div>
            )}
        </div>
    );
});

const handleCapGroup = (name, currentBytes) => {
    const gb = promptCapGB(currentBytes);
    if (gb !== null) CapMemoryGroupGB(name, gb);
};
const handleEnterImport = (name) => {
    const gb = promptImportOthersGB();
    if (gb !== null) EnterImportMode(name, gb);
};
const handleExitImport = (name) => {
    const gb = promptImportNormalGB();
    if (gb !== null) ExitImportMode(name, gb);
};
// Reclaim errors are usually "reclaimed less than asked" (partial success),
// not failure — the RSS drop shows on the next poll. Only surface the
// protected-group refusal, which is a real "won't do it".
const handleReclaim = (name) => {
    ReclaimGroup(name).catch(err => {
        const msg = String(err);
        if (msg.includes('import mode')) window.alert(msg);
    });
};
// Restart stops and starts the service — destructive (drops connections /
// active work), so confirm first and surface any failure.
const handleRestart = (name) => {
    if (!window.confirm(`Restart "${name}"? This stops and starts the service — open connections and in-progress work will be dropped.`)) return;
    RestartService(name).catch(err => window.alert(String(err)));
};
// Cold restart stops the service, truncates the buffer-pool dump while
// it's down (truncating while it runs gets overwritten by the shutdown
// dump), then starts it — destructive like a restart, so confirm.
const handleColdRestart = (name) => {
    if (!window.confirm(`Cold-restart "${name}"? This stops the service, clears its buffer-pool dump, and starts it again — it will come back up cold, and open connections / in-progress work will be dropped.`)) return;
    ColdRestart(name).catch(err => window.alert(String(err)));
};

const HISTORY_LEN = 40; // samples kept per process
const NO_HISTORY = [];

// groupHistory sums its members' histories, aligned on the latest sample.
function groupHistory(items, histories) {
    const arrays = items.map(t => histories[t.Info.PID] || NO_HISTORY);
    const len = arrays.reduce((m, a) => Math.max(m, a.length), 0);
    const out = new Array(len).fill(0);
    for (const a of arrays) {
        const offset = len - a.length;
        for (let i = 0; i < a.length; i++) out[offset + i] += a[i];
    }
    return out;
}

export default function Dashboard({onAddMore}) {
    const [tracked, setTracked] = useState([]);
    const [limit, setLimit] = useState(0);
    const [pollInterval, setPollInterval] = useState(1);
    const [sysUsed, setSysUsed] = useState(0);
    const [sysTotal, setSysTotal] = useState(0);
    const [sysLimit, setSysLimit] = useState(0);
    const [sysHistory, setSysHistory] = useState([]);
    const [restartCmds, setRestartCmds] = useState({}); // lowercased name -> command
    const [bufferPoolPaths, setBufferPoolPaths] = useState({}); // lowercased name -> dump file path
    const procHistory = useRef({}); // pid -> number[]
    const [expanded, setExpanded] = useState(new Set());
    const toggleExpand = useCallback((key) => setExpanded(prev => {
        const next = new Set(prev);
        if (next.has(key)) next.delete(key);
        else next.add(key);
        return next;
    }), []);

    useEffect(() => {
        GetTracked().then(applyTracked);
        GetLimitBytes().then(setLimit);
        PollIntervalSeconds().then(setPollInterval);
        GetSystemTotalBytes().then(setSysTotal);
        GetSystemLimitBytes().then(setSysLimit);
        GetRestartCommands().then(m => setRestartCmds(m || {}));
        GetBufferPoolPaths().then(m => setBufferPoolPaths(m || {}));
        GetSystemUsedBytes().then(v => {
            setSysUsed(v);
            setSysHistory([v]);
        });

        function applyTracked(list) {
            const h = procHistory.current;
            const live = new Set();
            for (const t of list) {
                live.add(t.Info.PID);
                const arr = h[t.Info.PID] || [];
                arr.push(t.Info.RSS);
                if (arr.length > HISTORY_LEN) arr.shift();
                h[t.Info.PID] = arr;
            }
            for (const pid of Object.keys(h)) if (!live.has(Number(pid))) delete h[pid];
            setTracked(list); // re-renders; histories above are read from the ref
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

    const pausedCount = tracked.filter(t => t.Paused).length;
    const headroom = sysLimit > 0 ? Math.max(0, sysLimit - sysUsed) : (sysTotal > 0 ? Math.max(0, sysTotal - sysUsed) : 0);

    // Combined resident memory of everything stasis watches, versus how much
    // of total system usage that accounts for. RSS sums can nudge past
    // reported used memory (shared pages counted per-process), so clamp.
    const monitoredRSS = tracked.reduce((s, t) => s + t.Info.RSS, 0);
    const monitoredOfUsed = Math.min(monitoredRSS, sysUsed || monitoredRSS);
    const otherUsed = Math.max(0, sysUsed - monitoredOfUsed);
    const free = sysTotal > 0 ? Math.max(0, sysTotal - sysUsed) : 0;
    const seg = (b) => sysTotal > 0 ? `${Math.min(100, (b / sysTotal) * 100)}%` : '0%';

    // Roll every instance of a name (27 "code" processes, say) into one
    // row with a combined total, instead of making the user pick through
    // each PID individually.
    const groups = useMemo(() => {
        const byName = new Map();
        for (const t of tracked) {
            const key = t.Info.Name.toLowerCase();
            let g = byName.get(key);
            if (!g) byName.set(key, g = {key, name: t.Info.Name, totalRSS: 0, items: []});
            g.totalRSS += t.Info.RSS;
            g.items.push(t);
        }
        for (const g of byName.values()) g.history = groupHistory(g.items, procHistory.current);
        return Array.from(byName.values()).sort((a, b) => b.totalRSS - a.totalRSS);
    }, [tracked]);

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

            <section className="footprint">
                <div className="card footprint-card">
                    <div className="footprint-donut">
                        <Donut
                            value={monitoredOfUsed}
                            max={sysUsed}
                            center="of memory in use"
                            sub={`${tracked.length} proc${tracked.length === 1 ? '' : 's'}`}
                        />
                    </div>
                    <div className="footprint-body">
                        <div className="footprint-head">
                            <div className="card-title">Monitored footprint</div>
                            <div className="footprint-lead">
                                <AnimatedBytes bytes={monitoredRSS} className="lead"/>
                                <span className="footprint-of">watched of</span>
                                <AnimatedBytes bytes={sysUsed} className="lead dim"/>
                                <span className="footprint-of">in use</span>
                            </div>
                        </div>

                        <div className="stack-bar">
                            <div className="stack-seg monitored" style={{width: seg(monitoredOfUsed)}}
                                 title={`Monitored ${humanize(monitoredRSS)}`}/>
                            <div className="stack-seg other" style={{width: seg(otherUsed)}}
                                 title={`Other apps ${humanize(otherUsed)}`}/>
                            <div className="stack-seg free" style={{width: seg(free)}}
                                 title={`Free ${humanize(free)}`}/>
                        </div>

                        <div className="stack-legend">
                            <span><i className="swatch monitored"/>Monitored <b>{humanize(monitoredRSS)}</b></span>
                            <span><i className="swatch other"/>Other apps <b>{humanize(otherUsed)}</b></span>
                            <span><i className="swatch free"/>Free <b>{humanize(free)}</b></span>
                        </div>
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
                    <span className="count-badge">{groups.length}</span>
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
                        {groups.map((g, i) => {
                            const {key} = g;
                            return (
                                <GroupRow
                                    key={key}
                                    group={g}
                                    index={i}
                                    limit={limit}
                                    expanded={expanded.has(key)}
                                    onToggleExpand={toggleExpand}
                                    histories={procHistory}
                                    onResume={Continue}
                                    onKill={Kill}
                                    onSnooze={IgnoreFor}
                                    onCapGroup={handleCapGroup}
                                    onUncapGroup={UncapMemoryGroup}
                                    onEnterImport={handleEnterImport}
                                    onExitImport={handleExitImport}
                                    onReclaim={handleReclaim}
                                    restartable={!!restartCmds[key]}
                                    onRestart={handleRestart}
                                    coldRestartable={!!bufferPoolPaths[key]}
                                    onColdRestart={handleColdRestart}
                                />
                            );
                        })}
                    </div>
                )}
            </section>
        </div>
    );
}
