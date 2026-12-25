import {CapMemoryGroupGB, KillGroup, ResumeGroup, SnoozeGroup} from '../../wailsjs/go/app/App';
import {gib} from '../format';
import {suggestCap} from '../useStasis';
import ConfirmButton from './ConfirmButton';

// PausedStrip asks for a decision on one paused app. It is drawn from the
// live process state rather than from alert events, so it can't be missed
// and disappears by itself once the app is running again.
export default function PausedStrip({group, limits, run}) {
    const {name, rss, paused} = group;
    const cap = suggestCap(rss, 2);
    const some = paused.length < group.items.length;
    const system = paused[0].PauseReason === 'system-limit';
    return (
        <section className="strip" aria-label={`${name} is paused`} role="status">
            <div className="strip-text">
                <h2>{name} is paused and waiting for you</h2>
                <p>
                    {system
                        ? `Memory in use passed ${gib(limits.SystemLimit)} GiB while ${name} was still growing. It's using ${gib(rss)} GiB.`
                        : `It went over the ${limits.LimitGB} GiB limit for one process, and is using ${gib(rss)} GiB.`}
                    {some && ` ${paused.length} of its ${group.items.length} processes are paused.`}
                    {' '}Its work is still in memory.
                </p>
            </div>
            <div className="actions">
                <button className="main" onClick={() => run(() => CapMemoryGroupGB(name, cap))}>Resume with a {cap} GiB cap</button>
                <button title="The limits apply again after 15 seconds" onClick={() => run(() => ResumeGroup(name))}>Resume</button>
                <button onClick={() => run(() => SnoozeGroup(name))}>Snooze 5 min</button>
                <ConfirmButton confirm={`Kill ${name} for good?`} onConfirm={() => run(() => KillGroup(name))}>Kill</ConfirmButton>
            </div>
        </section>
    );
}
