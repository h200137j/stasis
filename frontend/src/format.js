export const GIB = 1024 ** 3;

// gib formats bytes as a bare GiB figure; the unit is written beside it.
export const gib = (bytes) => (bytes / GIB).toFixed(1);

export const plural = (n, word, many = `${word}es`) => (n === 1 ? `1 ${word}` : `${n} ${many}`);

export function clock(ms) {
    const d = new Date(ms);
    return `${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`;
}
