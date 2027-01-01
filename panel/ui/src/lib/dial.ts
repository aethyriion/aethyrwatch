/** The dial's geometry. Its middle is 0,0, and angles go clockwise from the top, in degrees. */
export interface Part {
	kind: 'match' | 'queue' | 'menu' | 'free';
	from: number;
	to: number;
}

const gap = 2.2; // between two places
const joint = 1; // between two arcs

export function parts(match: number, queue: number, menu: number, limit: number): { parts: Part[]; end: number } {
	const used = match + queue + menu;
	// Game admins never wait, so more people than places can be there.
	const all = limit > 0 ? Math.max(limit, used) : used;
	const groups = [
		['match', match],
		['queue', queue],
		['menu', menu],
		['free', all - used]
	] as const;
	const list: Part[] = [];
	if (all === 0) return { parts: [{ kind: 'free', from: 0, to: 359.99 }], end: 0 };
	const each = 360 / all;
	const single = limit > 0 && all <= 64;
	let at = 0;
	for (const [kind, n] of groups) {
		if (single) {
			for (let i = 0; i < n; i++, at++) list.push({ kind, from: at * each + gap / 2, to: (at + 1) * each - gap / 2 });
		} else if (n > 0) {
			const size = n * each;
			const cut = size === 360 ? 0.01 : Math.min(joint, size / 3);
			list.push({ kind, from: at * each + cut / 2, to: (at + n) * each - cut / 2 });
			at += n;
		}
	}
	return { parts: list, end: used * each };
}

export function point(angle: number, r: number): [number, number] {
	const a = ((angle - 90) * Math.PI) / 180;
	return [r * Math.cos(a), r * Math.sin(a)];
}

export function arc(from: number, to: number, r: number): string {
	const [x1, y1] = point(from, r);
	const [x2, y2] = point(to, r);
	return `M${x1.toFixed(2)} ${y1.toFixed(2)}A${r} ${r} 0 ${to - from > 180 ? 1 : 0} 1 ${x2.toFixed(2)} ${y2.toFixed(2)}`;
}
