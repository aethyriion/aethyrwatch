export function count(n: number, what: string, many = what + 's'): string {
	return `${n} ${n === 1 ? what : many}`;
}

export function clock(at: string | Date): string {
	return new Date(at).toLocaleTimeString('en-GB', { hour: '2-digit', minute: '2-digit' });
}

function day(at: Date): string {
	return at.toLocaleDateString('en-GB', { day: 'numeric', month: 'short' });
}

/** daysAgo counts midnights, not 24 hours. */
function daysAgo(at: Date, now: Date): number {
	const midnight = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
	return Math.round((midnight(now) - midnight(at)) / 86_400_000);
}

/** stamp gives "Today, 14:02", "Yesterday, 21:15" or "25 Dec, 16:23". */
export function stamp(text: string, now = new Date()): string {
	const at = new Date(text);
	const days = daysAgo(at, now);
	const name = days === 0 ? 'Today' : days === 1 ? 'Yesterday' : day(at);
	return `${name}, ${clock(at)}`;
}

/** date gives "7 Jan, 14:02", for a time that is still to come. */
export function date(text: string): string {
	const at = new Date(text);
	return `${day(at)}, ${clock(at)}`;
}

/** brief gives only the time for today and only the day before that. */
export function brief(text: string, yesterday = true, now = new Date()): string {
	const at = new Date(text);
	const days = daysAgo(at, now);
	return days === 0 ? clock(at) : days === 1 && yesterday ? 'Yesterday' : day(at);
}

/** span gives a length in its largest unit: "6 days", "3 h", "2 min". */
export function span(ms: number): string {
	const minutes = Math.floor(ms / 60_000);
	if (minutes < 1) return 'less than 1 min';
	if (minutes < 60) return `${minutes} min`;
	if (minutes < 48 * 60) return `${Math.floor(minutes / 60)} h`;
	return count(Math.floor(minutes / 1440), 'day');
}

export function ago(at: string | null | undefined, now: number): string {
	if (!at) return 'never';
	const ms = now - new Date(at).getTime();
	return ms < 60_000 ? 'just now' : `${span(ms)} ago`;
}

/** minutes gives "8:12" or "1:02:05". */
export function minutes(ms: number, pad = false): string {
	const s = Math.max(0, Math.floor(ms / 1000));
	const two = (n: number) => String(n).padStart(2, '0');
	const m = Math.floor(s / 60);
	if (m >= 60) return `${Math.floor(m / 60)}:${two(m % 60)}:${two(s % 60)}`;
	return `${pad ? two(m) : m}:${two(s % 60)}`;
}

export function percent(n: number, digits = 0): string {
	return `${n.toFixed(digits)}%`;
}

export function gigabytes(n: number): string {
	const v = n / 1e9;
	return v >= 100 || Math.abs(v - Math.round(v)) < 0.05 ? v.toFixed(0) : v.toFixed(1);
}

export function megabytes(n: number): string {
	return n >= 20e6 ? `${(n / 1e6).toFixed(0)} MB` : `${(n / 1e6).toFixed(1)} MB`;
}

export function words(list: string): number {
	return list.split(/[\s,]+/).filter(Boolean).length;
}
