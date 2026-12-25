import {useEffect, useState} from 'react';
import './fonts.css';
import './App.css';
import Now from './components/Now';
import PausedStrip from './components/PausedStrip';
import Watchlist from './components/Watchlist';
import {useStasis} from './useStasis';

const savedTheme = () => {
    try {
        return localStorage.getItem('theme') === 'dark' ? 'dark' : 'light';
    } catch {
        return 'light';
    }
};

export default function App() {
    const stasis = useStasis();
    const {groups, limits, run, error, clearError} = stasis;
    const [view, setView] = useState('now');
    const [theme, setTheme] = useState(savedTheme);
    useEffect(() => {
        document.documentElement.dataset.theme = theme;
        try {
            localStorage.setItem('theme', theme);
        } catch { /* only a convenience */ }
    }, [theme]);

    const tab = (id, label) => (
        <button className="tab" aria-current={view === id ? 'page' : undefined} onClick={() => setView(id)}>{label}</button>
    );
    return (
        <div className="page">
            <header>
                <span className="brand">stasis</span>
                <nav aria-label="Main">
                    {tab('now', 'Now')}
                    {tab('watchlist', 'Watch list and limits')}
                </nav>
                <button className="tab theme" onClick={() => setTheme(theme === 'dark' ? 'light' : 'dark')}>
                    {theme === 'dark' ? 'Light theme' : 'Dark theme'}
                </button>
            </header>
            {error && (
                <div className="error" role="alert"><span>That didn't work: {error}</span><button onClick={clearError}>Dismiss</button></div>
            )}
            {groups.filter(g => g.paused.length).map(g => <PausedStrip key={g.key} group={g} limits={limits} run={run}/>)}
            {view === 'now' ? <Now {...stasis} openWatchlist={() => setView('watchlist')}/> : <Watchlist {...stasis}/>}
        </div>
    );
}
