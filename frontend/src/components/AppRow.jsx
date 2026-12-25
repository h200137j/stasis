import {useId, useState} from 'react';
import {
    CapMemoryGroupGB, ColdRestart, Continue, EnterImportMode, ExitImportMode, Kill, KillGroup,
    ReclaimGroup, RestartService, ResumeGroup, SnoozeGroup, UncapMemoryGroup,
} from '../../wailsjs/go/app/App';
import {GIB, gib, plural} from '../format';
import {suggestCap} from '../useStasis';
import ConfirmButton from './ConfirmButton';

function statusOf(g) {
    const n = plural(g.items.length, 'process');
    if (g.paused.length) return `${n}, ${g.paused.length === g.items.length ? 'paused' : `${g.paused.length} paused`}`;
    if (g.protected) return `${n}, import mode`;
    if (g.cap) return `${n}, capped at ${gib(g.cap)} GiB`;
    if (g.snoozed) return `${n}, snoozed`;
    return n;
}

function Trend({data}) {
    if (data.length < 2) return <svg className="trend" aria-hidden="true"/>;
    const max = Math.max(...data);
    const min = Math.min(...data);
    // At least a 5% span, so allocator jitter doesn't look like a cliff.
    const span = Math.max(max - min, max * 0.05, 1);
    const top = (max + min + span) / 2; // centres a flat line
    const points = data.map((v, i) => `${(2 + (i / (data.length - 1)) * 106).toFixed(1)},${(4 + ((top - v) / span) * 28).toFixed(1)}`);
    return (
        <svg className="trend" viewBox="0 0 110 36" aria-hidden="true">
            <polyline points={points.join(' ')}/>
        </svg>
    );
}

export default function AppRow({group: g, limits, run, restartable, coldRestartable}) {
    const [open, setOpen] = useState(false);
    const [busy, setBusy] = useState('');
    const act = async (label, action) => {
        setBusy(label);
        await run(action);
        setBusy('');
    };
    return (
        <li className="row">
            <div className="row-main">
                <div className={`swatch ${g.paused.length ? 'paused' : `s${g.color}`}`}/>
                <div className="row-name">
                    <b title={g.name}>{g.name}</b>
                    <span className="soft">{busy || statusOf(g)}</span>
                </div>
                <Trend data={g.trend}/>
                <div className="row-size">{gib(g.rss)} <small>GiB</small></div>
                <div className="actions">
                    <button
                        disabled={!!busy || g.protected}
                        title={g.protected ? 'Not available in import mode' : 'Move idle memory to swap. Memory in active use stays.'}
                        aria-label={`Reclaim idle memory from ${g.name}`}
                        onClick={() => act('Reclaiming…', () => ReclaimGroup(g.name))}
                    >Reclaim</button>
                    <button aria-expanded={open} aria-label={`${open ? 'Close' : 'Manage'} ${g.name}`} onClick={() => setOpen(!open)}>
                        {open ? 'Close' : 'Manage'}
                    </button>
                </div>
            </div>
            {open && <Manage {...{g, limits, run, act, busy: !!busy, restartable, coldRestartable}}/>}
        </li>
    );
}

function Manage({g, limits, run, act, busy, restartable, coldRestartable}) {
    const id = useId();
    const [cap, setCap] = useState(() => (g.cap ? g.cap / GIB : suggestCap(g.rss)));
    const [others, setOthers] = useState(1.5);
    const maxCap = Math.max(Math.floor(limits.SystemTotal / GIB), Math.ceil(cap), 2);
    const tight = cap * GIB < g.rss;
    return (
        <div className="manage">
            <div className="line">
                <label htmlFor={`${id}cap`}><b>Memory cap</b></label>
                <input id={`${id}cap`} type="range" min="0.5" max={maxCap} step="0.5" value={cap} onChange={e => setCap(Number(e.target.value))}/>
                <output className="cap-value">{cap} GiB</output>
                {!g.protected && <button className="main" onClick={() => run(() => CapMemoryGroupGB(g.name, cap))}>Set cap</button>}
                {g.cap > 0 && <button onClick={() => run(() => UncapMemoryGroup(g.name))}>Remove cap</button>}
            </div>
            {tight && (
                <p className="note">{g.name} is using more than {cap} GiB now. Linux will push the rest to swap, which slows it down, and may kill it if swap runs out.</p>
            )}

            <div className="line">
                <div className="grow">
                    <b>Import mode</b>
                    <div className="soft">
                        {g.protected
                            ? `On. Ending it caps ${g.name} at the ${cap} GiB set above and frees the other apps.`
                            : `Never pauses ${g.name}, and caps every other watched app so it gets the memory.`}
                    </div>
                </div>
                {g.protected ? (
                    <button className="main" onClick={() => run(() => ExitImportMode(g.name, cap))}>End import mode</button>
                ) : (
                    <>
                        <label className="soft" htmlFor={`${id}others`}>Cap others at</label>
                        <input id={`${id}others`} className="num" type="number" min="0.5" step="0.5" value={others} onChange={e => setOthers(e.target.value)}/>
                        <span className="soft">GiB</span>
                        <button disabled={!(Number(others) >= 0.25)} onClick={() => run(() => EnterImportMode(g.name, Number(others)))}>Start import mode</button>
                    </>
                )}
            </div>

            <ul className="procs" aria-label={`${g.name} processes`}>
                {g.items.map(t => (
                    <li key={t.Info.PID}>
                        <span className="grow">PID {t.Info.PID}{t.Paused && ', paused'}</span>
                        <span>{(t.Info.RSS / GIB).toFixed(2)} GiB</span>
                        {t.Paused && <button onClick={() => run(() => Continue(t.Info.PID))} aria-label={`Resume PID ${t.Info.PID}`}>Resume</button>}
                        <ConfirmButton confirm="Kill it?" aria-label={`Kill PID ${t.Info.PID}`} onConfirm={() => run(() => Kill(t.Info.PID))}>Kill</ConfirmButton>
                    </li>
                ))}
            </ul>

            <div className="actions">
                {g.paused.length > 0 && <button onClick={() => run(() => ResumeGroup(g.name))}>Resume</button>}
                <button onClick={() => run(() => SnoozeGroup(g.name))}>Snooze 5 min</button>
                {restartable && (
                    <ConfirmButton disabled={busy} confirm="Restart and drop connections?" onConfirm={() => act('Restarting…', () => RestartService(g.name))}>
                        Restart service
                    </ConfirmButton>
                )}
                {coldRestartable && (
                    <ConfirmButton
                        disabled={busy}
                        title="Stops the service, clears its saved buffer pool, and starts it again with empty memory"
                        confirm="Restart cold and drop connections?"
                        onConfirm={() => act('Restarting…', () => ColdRestart(g.name))}
                    >Restart cold</ConfirmButton>
                )}
                {g.items.length > 1
                    ? <ConfirmButton confirm={`Kill all ${g.items.length} processes?`} onConfirm={() => run(() => KillGroup(g.name))}>Kill all</ConfirmButton>
                    : null}
            </div>
        </div>
    );
}
