// Inline stroke icons (consistent 1.75 stroke, currentColor) — no emoji, no
// raster assets, so they theme and scale cleanly.
const base = {
    width: 16, height: 16, viewBox: '0 0 24 24', fill: 'none',
    stroke: 'currentColor', strokeWidth: 1.75, strokeLinecap: 'round', strokeLinejoin: 'round',
};

export const Logo = ({size = 26}) => (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="none">
        <defs>
            <linearGradient id="logo-g" x1="0" y1="0" x2="1" y2="1">
                <stop offset="0%" stopColor="#22d3ee"/>
                <stop offset="100%" stopColor="#6366f1"/>
            </linearGradient>
        </defs>
        <rect x="3" y="3" width="18" height="18" rx="6" stroke="url(#logo-g)" strokeWidth="1.8"/>
        <path d="M7 14.5c1.6 0 1.6-5 3.2-5s1.6 5 3.2 5 1.6-3 3.4-3"
              stroke="url(#logo-g)" strokeWidth="1.9" strokeLinecap="round" fill="none"/>
    </svg>
);

export const Activity = (p) => (
    <svg {...base} {...p}><path d="M3 12h4l3 8 4-16 3 8h4"/></svg>
);
export const Play = (p) => (
    <svg {...base} {...p}><path d="M6 4.5v15l13-7.5-13-7.5Z"/></svg>
);
export const Pause = (p) => (
    <svg {...base} {...p}><path d="M9 4v16M15 4v16"/></svg>
);
export const Skull = (p) => (
    <svg {...base} {...p}><path d="M12 3a8 8 0 0 0-5 14v3h10v-3a8 8 0 0 0-5-14Z"/><circle cx="9" cy="12" r="1.4" fill="currentColor" stroke="none"/><circle cx="15" cy="12" r="1.4" fill="currentColor" stroke="none"/></svg>
);
export const Clock = (p) => (
    <svg {...base} {...p}><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3 2"/></svg>
);
export const Plus = (p) => (
    <svg {...base} {...p}><path d="M12 5v14M5 12h14"/></svg>
);
export const Search = (p) => (
    <svg {...base} {...p}><circle cx="11" cy="11" r="6.5"/><path d="m20 20-3.5-3.5"/></svg>
);
export const Refresh = (p) => (
    <svg {...base} {...p}><path d="M4 12a8 8 0 0 1 13.7-5.6L20 8M20 4v4h-4"/><path d="M20 12a8 8 0 0 1-13.7 5.6L4 16M4 20v-4h4"/></svg>
);
export const Check = (p) => (
    <svg {...base} {...p}><path d="m5 12.5 4.5 4.5L19 6.5"/></svg>
);
export const Chip = (p) => (
    <svg {...base} {...p}><rect x="6.5" y="6.5" width="11" height="11" rx="2"/><path d="M10 3v3M14 3v3M10 18v3M14 18v3M3 10h3M3 14h3M18 10h3M18 14h3"/></svg>
);
export const Alert = (p) => (
    <svg {...base} {...p}><path d="M12 3 2.5 20h19L12 3Z"/><path d="M12 10v4.5M12 17.4v.1"/></svg>
);
export const ArrowLeft = (p) => (
    <svg {...base} {...p}><path d="M15 6l-6 6 6 6"/></svg>
);
export const Cap = (p) => (
    <svg {...base} {...p}><path d="M12 3v6M8 5.5 10 9M16 5.5 14 9"/><path d="M4 20a8 8 0 0 1 16 0Z"/></svg>
);
export const Unlock = (p) => (
    <svg {...base} {...p}><rect x="5" y="11" width="14" height="9" rx="2"/><path d="M8 11V8a4 4 0 0 1 7.2-2.4"/></svg>
);
export const Chevron = (p) => (
    <svg {...base} {...p}><path d="m8 5 8 7-8 7"/></svg>
);
// Shield = import mode (this group protected, gets full RAM). Filled check for
// the active/on state.
export const Shield = (p) => (
    <svg {...base} {...p}><path d="M12 3 5 6v5c0 4.2 2.9 7.6 7 9 4.1-1.4 7-4.8 7-9V6l-7-3Z"/><path d="m9 11.5 2 2 4-4.5"/></svg>
);
// Reclaim = return idle memory (down arrow into a tray).
export const Reclaim = (p) => (
    <svg {...base} {...p}><path d="M12 3v9m0 0 3.5-3.5M12 12 8.5 8.5"/><path d="M4 15v3a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2v-3"/></svg>
);
// Restart = power-cycle a service (circular arrow + power stem).
export const Restart = (p) => (
    <svg {...base} {...p}><path d="M12 3v6"/><path d="M6.3 7.3a8 8 0 1 0 11.4 0"/></svg>
);
// Droplet = drain the on-disk buffer-pool dump so next restart comes up cold.
export const Droplet = (p) => (
    <svg {...base} {...p}><path d="M12 3s6 6.5 6 11a6 6 0 0 1-12 0c0-4.5 6-11 6-11Z"/><path d="M5 20h14"/></svg>
);
