import {useCallback, useEffect, useMemo, useRef, useState} from 'react';
import {EventsOn} from '../wailsjs/runtime/runtime';
import {GetLimits, GetSnapshot} from '../wailsjs/go/app/App';
import {GIB} from './format';

const TREND_LEN = 60; // samples kept per app for the row's trend line
const COLORS = 4;     // --s1..--s4 in App.css

// useStasis is the app's single source of live data. It lives above the
// views, so switching between them loses nothing.
export function useStasis() {
    const [snap, setSnap] = useState({Tracked: [], History: [], Events: []});
    const [limits, setLimits] = useState({LimitGB: 0, ReserveGB: 0, SystemLimit: 0, SystemTotal: 0});
    const [error, setError] = useState(null);
    const trends = useRef(new Map()); // app key -> number[]
    const colors = useRef(new Map()); // app key -> 1..COLORS, stable while the app runs

    const refresh = useCallback(() => GetSnapshot().then(setSnap), []);
    const refreshLimits = useCallback(() => GetLimits().then(setLimits), []);

    useEffect(() => {
        refresh();
        refreshLimits();
        return EventsOn('update', (next) => {
            const sums = new Map();
            for (const t of next.Tracked) {
                const key = t.Info.Name.toLowerCase();
                sums.set(key, (sums.get(key) || 0) + t.Info.RSS);
            }
            for (const key of trends.current.keys()) if (!sums.has(key)) trends.current.delete(key);
            for (const [key, sum] of sums) {
                trends.current.set(key, [...(trends.current.get(key) || []), sum].slice(-TREND_LEN));
            }
            setSnap(next);
        });
    }, [refresh, refreshLimits]);

    // run performs a backend action, shows any failure, and updates the
    // screen right away instead of at the next poll.
    const run = useCallback(async (action) => {
        setError(null);
        try {
            await action();
        } catch (e) {
            setError(String(e?.message ?? e));
        }
        await refresh();
    }, [refresh]);

    const groups = useMemo(() => groupByApp(snap.Tracked, trends.current, colors.current), [snap.Tracked]);

    return {
        groups,
        history: snap.History,
        events: snap.Events,
        used: snap.History[snap.History.length - 1] || 0,
        limits,
        refreshLimits,
        error,
        clearError: () => setError(null),
        run,
    };
}

// groupByApp rolls every process of a name (27 "code" processes, say) into
// one entry with the combined total.
function groupByApp(tracked, trends, colors) {
    const byKey = new Map();
    for (const t of tracked) {
        const key = t.Info.Name.toLowerCase();
        let g = byKey.get(key);
        if (!g) byKey.set(key, g = {key, name: t.Info.Name, rss: 0, items: []});
        g.rss += t.Info.RSS;
        g.items.push(t);
    }
    const now = Date.now();
    for (const g of byKey.values()) {
        if (!colors.has(g.key)) colors.set(g.key, (colors.size % COLORS) + 1);
        g.color = colors.get(g.key);
        g.trend = trends.get(g.key) || [];
        g.items.sort((a, b) => b.Info.RSS - a.Info.RSS);
        g.paused = g.items.filter(t => t.Paused);
        g.protected = g.items.some(t => t.Protected);
        g.cap = g.items.find(t => t.Capped)?.CapBytes || 0;
        g.snoozed = g.items.some(t => new Date(t.IgnoreUntil).getTime() > now);
    }
    // Largest first, but in quarter-GiB steps: rows of similar size shouldn't
    // swap places under the pointer on every poll.
    const rank = (g) => Math.round(g.rss / (GIB / 4));
    return [...byKey.values()].sort((a, b) => rank(b) - rank(a) || a.key.localeCompare(b.key));
}

// suggestCap is a cap in GiB that leaves the app some room to grow.
export const suggestCap = (rss, room = 1) => Math.ceil(rss / GIB) + room;
