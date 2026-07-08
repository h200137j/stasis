import {useEffect, useState} from 'react';
import {EventsOn} from '../../wailsjs/runtime/runtime';
import {Continue, IgnoreFor, Kill} from '../../wailsjs/go/app/App';
import {humanize} from '../format';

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

    const act = (fn) => {
        fn(alert.PID).then(dismiss);
    };

    const isSystem = alert.Reason === 'system-limit';

    return (
        <div className="alert-overlay">
            <div className="alert-box">
                <h2>{isSystem ? 'System memory pressure' : 'Memory threshold exceeded'}</h2>
                <p>
                    {isSystem ? (
                        <>
                            Total system memory usage passed the safe ceiling of {humanize(alert.Limit)}.
                            <strong> {alert.Name}</strong> (PID {alert.PID}, using {humanize(alert.Usage)}) was
                            paused (SIGSTOP) to stop it growing further, ahead of the Linux OOM killer.
                        </>
                    ) : (
                        <>
                            <strong>{alert.Name}</strong> (PID {alert.PID}) is using {humanize(alert.Usage)},
                            over the {humanize(alert.Limit)} threshold. The process has been paused (SIGSTOP).
                        </>
                    )}
                </p>
                <div className="alert-actions">
                    <button onClick={() => act(Continue)}>Continue</button>
                    <button onClick={() => act(Kill)}>Kill</button>
                    <button onClick={() => act(IgnoreFor)}>Ignore for 5 minutes</button>
                </div>
                {queue.length > 1 && <div className="alert-queue-note">{queue.length - 1} more alert(s) queued</div>}
            </div>
        </div>
    );
}
