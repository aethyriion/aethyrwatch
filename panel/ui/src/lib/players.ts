import type { Player, Server } from '#lib/types.ts';

export function where(s: Server, p: Player): string {
	return s.match_list?.find((m) => m.id === p.match)?.label ?? '';
}

export const states = { match: 'In a match', queue: 'Searching', menu: 'In the menu' };

/** alike gives the other names that differ from this one only in capitals. The server keeps a password for each, and one player for all. */
export function alike(name: string, names: string[]): string[] {
	return names.filter((n) => n !== name && n.toLowerCase() === name.toLowerCase());
}

/** byName puts names that differ only in capitals beside each other. */
export function byName(a: { name: string }, b: { name: string }): number {
	const [x, y] = [a.name.toLowerCase(), b.name.toLowerCase()];
	return x < y || (x === y && a.name < b.name) ? -1 : 1;
}

export function has(text: string, ...fields: (string | undefined)[]): boolean {
	const t = text.trim().toLowerCase();
	return fields.some((f) => f?.toLowerCase().includes(t));
}
