export function humanize(bytes) {
    const gib = bytes / (1024 * 1024 * 1024);
    if (gib >= 1) return `${gib.toFixed(2)} GiB`;
    const mib = bytes / (1024 * 1024);
    return `${mib.toFixed(2)} MiB`;
}
