import {useEffect, useState} from 'react';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {CapMemoryGroupGB, Continue, IgnoreFor, Kill} from '../../wailsjs/go/app/App';
import {humanize} from '../format';
import {Alert, Cap, Clock, Play, Skull} from './icons';

const GIB = 1024 * 1024 * 1024;

export default function AlertModal() {
    const [queue, setQueue] = useState([]);

    useEffect(() => {
        return EventsOn('tracker:alert', (alert) => {
            setQueue(prev => [...prev, alert]);
        });
    }, []);

    if (queue.length === 0) return null;
    const alert = queue[0];
    const dismiss = () => setQueue(prev => prev.slice(1));
    const act = (fn) => fn(alert.PID).then(dismiss);

    // Doing real work (like a large DB import) shouldn't get frozen — cap
    // the whole group (every process named alert.Name, combined) instead,
    // a couple GiB above current usage, so it keeps running but the
    // kernel bounds its total footprint rather than us freezing it.
    const suggestedCapGB = Math.ceil(alert.Usage / GIB) + 2;
    const capAndContinue = () => CapMemoryGroupGB(alert.Name, suggestedCapGB).then(dismiss);

    const isSystem = alert.Reason === 'system-limit';
    const overBy = alert.Usage > alert.Limit ? alert.Usage - alert.Limit : 0;

    return (
        <div className="alert-overlay">
            <div className="alert-box" key={alert.PID + '-' + alert.Usage}>
                <div className="alert-glyph"><Alert width={26} height={26}/></div>
                <div className="alert-kicker">{isSystem ? 'System memory pressure' : 'Threshold exceeded'}</div>
                <h2>
                    <span className="alert-proc">{alert.Name}</span> was paused
                </h2>
                <p>
                    {isSystem ? (
                        <>
                            Total system memory passed the safe ceiling of <b>{humanize(alert.Limit)}</b>.
                            <span className="alert-proc-inline"> {alert.Name}</span> (PID {alert.PID}) was using{' '}
                            <b>{humanize(alert.Usage)}</b> and got a <code>SIGSTOP</code> to arrest its growth
                            before the kernel OOM killer steps in.
                        </>
                    ) : (
                        <>
                            <span className="alert-proc-inline">{alert.Name}</span> (PID {alert.PID}) hit{' '}
                            <b>{humanize(alert.Usage)}</b>, over the <b>{humanize(alert.Limit)}</b> limit
                            {overBy > 0 && <> by {humanize(overBy)}</>}. It has been paused (<code>SIGSTOP</code>).
                        </>
                    )}
                </p>

                <div className="alert-stats">
                    <div className="alert-stat">
                        <span>Using</span><b>{humanize(alert.Usage)}</b>
                    </div>
                    <div className="alert-stat">
                        <span>Limit</span><b>{humanize(alert.Limit)}</b>
                    </div>
                    <div className="alert-stat danger">
                        <span>Over by</span><b>{humanize(overBy)}</b>
                    </div>
                </div>

                <div className="alert-actions">
                    <button className="btn primary" onClick={capAndContinue}>
                        <Cap/> Cap at {suggestedCapGB} GiB &amp; continue
                    </button>
                    <button className="btn" onClick={() => act(Continue)}><Play/> Resume (no cap)</button>
                    <button className="btn" onClick={() => act(IgnoreFor)}><Clock/> Snooze 5 min</button>
                    <button className="btn danger" onClick={() => act(Kill)}><Skull/> Kill</button>
                </div>

                {queue.length > 1 && (
                    <div className="alert-queue-note">{queue.length - 1} more alert{queue.length > 2 ? 's' : ''} queued</div>
                )}
            </div>
        </div>
    );
}
