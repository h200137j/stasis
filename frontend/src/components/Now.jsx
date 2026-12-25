import {useEffect, useState} from 'react';
import {GetBufferPoolPaths, GetRestartCommands} from '../../wailsjs/go/app/App';
import {clock, gib} from '../format';
import AppRow from './AppRow';
import MemoryBar from './MemoryBar';
import Timeline from './Timeline';

export default function Now({groups, history, events, used, limits, run, openWatchlist}) {
    const [restart, setRestart] = useState({});     // app key -> command
    const [cold, setCold] = useState({});           // app key -> dump file path
    useEffect(() => {
        GetRestartCommands().then(m => setRestart(m || {}));
        GetBufferPoolPaths().then(m => setCold(m || {}));
    }, []);

    const {SystemTotal: total, SystemLimit: ceiling} = limits;
    const room = (ceiling || total) - used;
    const ready = total > 0 && used > 0;
    return (
        <>
            <section aria-label="System memory" className="hero">
                <div className="headline">
                    <h1>{!ready ? 'Reading memory…' : room >= 0 ? `${gib(room)} GiB of room left` : `${gib(-room)} GiB over the line`}</h1>
                    {ready && (
                        <p className="soft">
                            {gib(used)} of {gib(total)} GiB is in use.
                            {ceiling > 0 && ` ${room >= 0 ? `At ${gib(ceiling)} GiB` : 'Now'}, stasis pauses watched apps that are still growing.`}
                        </p>
                    )}
                </div>
                <MemoryBar groups={groups} used={used} limits={limits}/>
            </section>

            <div className="columns">
                <section className="col-main">
                    <h2>Watched apps</h2>
                    {groups.length === 0 ? (
                        <div className="empty">
                            <p>None of the apps on your watch list are running. stasis picks them up when they start.</p>
                            <button className="main" onClick={openWatchlist}>Choose apps to watch</button>
                        </div>
                    ) : (
                        <ul className="rows">
                            {groups.map(g => (
                                <AppRow key={g.key} group={g} limits={limits} run={run} restartable={!!restart[g.key]} coldRestartable={!!cold[g.key]}/>
                            ))}
                        </ul>
                    )}
                </section>
                <section className="col-side">
                    <div>
                        <h2>Last 90 seconds</h2>
                        <Timeline history={history} events={events} limits={limits}/>
                    </div>
                    <div>
                        <h2>What happened</h2>
                        {events.length === 0
                            ? <p className="soft">Nothing yet. Anything stasis pauses, caps or reclaims shows up here.</p>
                            : (
                                <ol className="log">
                                    {events.map(e => <li key={e.ID}><time>{clock(e.Time)}</time><span>{e.Message}</span></li>)}
                                </ol>
                            )}
                    </div>
                </section>
            </div>
        </>
    );
}
