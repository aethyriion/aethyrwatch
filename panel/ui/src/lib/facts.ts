import { answers, groups } from '#lib/app.svelte.ts';
import { ago, clock, gigabytes, megabytes, percent, span } from '#lib/format.ts';
import type { Fact } from '#lib/Stats.svelte';
import type { Server } from '#lib/types.ts';

/** From these on, a figure is shown as a warning. */
const highCPU = 75;
const manySkipped = 0.1;

const skippedText = (n: number | null) => (n === null ? '–' : percent(n, 2));

export function uptime(s: Server, now: number): string {
	return s.started ? `${span(now - new Date(s.started).getTime())} up` : '';
}

function people(s: Server): Fact[] {
	if (!answers(s))
		return [
			{ label: 'Players', value: '?', note: `was ${s.players}`, tone: 'dim' },
			{ label: 'Matches', value: '?', note: `was ${s.matches}`, tone: 'dim' }
		];
	const g = groups(s);
	return [
		{ label: 'Players', value: String(s.players), note: s.limit ? `limit ${s.limit}` : 'no limit', line: s.limit ? `${s.players}, limit ${s.limit}` : `${s.players}, no limit` },
		{ label: 'Matches', value: String(s.matches), note: g.known ? `${g.match} in play` : '', line: String(s.matches) }
	];
}

/** forAdmin is the row of figures on a server's card. */
export function forAdmin(s: Server, now: number): Fact[] {
	const m = s.machine!;
	const known = answers(s);
	const stored = s.backup?.stored;
	const update = s.operation?.kind === 'update' ? s.operation : null;
	return [
		...people(s),
		known
			? { label: 'CPU', value: percent(m.cpu_percent), note: `${m.cpus} vCPU`, line: `${percent(m.cpu_percent)} of ${m.cpus} vCPU`, tone: m.cpu_percent >= highCPU ? 'warn' : undefined }
			: { label: 'CPU', value: '?', note: `${m.cpus} vCPU`, tone: 'dim' },
		known
			? { label: 'Skipped ticks', value: skippedText(m.skipped_percent), note: 'last hour', line: skippedText(m.skipped_percent), tone: (m.skipped_percent ?? 0) >= manySkipped ? 'warn' : undefined }
			: { label: 'Skipped ticks', value: '?', tone: 'dim' },
		{ label: 'Backup', value: stored ? ago(stored, now) : 'None', note: stored ? 'stored' : '', line: stored ? `${ago(stored, now)}, stored` : 'None', tone: old(s, now) ? 'warn' : undefined },
		{ label: 'Version', value: s.version, note: update ? `to ${update.new}` : known ? uptime(s, now) : 'last known', line: s.version }
	];
}

/** glance is what a phone shows of each server when there are several. */
export function glance(s: Server, now: number): Fact[] {
	if (!answers(s))
		return [
			{ label: 'Last seen', value: clock(s.seen_at) },
			{ label: 'Last stored backup', value: ago(s.backup?.stored, now) }
		];
	const all = forAdmin(s, now);
	return ['Players', 'CPU', 'Skipped ticks'].map((name) => all.find((f) => f.label === name)!).map((f) => (f.label === 'CPU' ? { ...f, line: f.value } : f));
}

export function forModerator(s: Server, now: number): Fact[] {
	return [
		...people(s),
		{ label: 'Searching', value: answers(s) ? String(s.searching) : '?', tone: answers(s) ? undefined : 'dim' },
		{ label: 'Login queue', value: answers(s) ? String(s.waiting) : '?', note: 'waiting', line: String(s.waiting), tone: answers(s) ? undefined : 'dim' },
		{ label: 'Version', value: s.version, note: uptime(s, now), line: s.version }
	];
}

export function machine(s: Server): Fact[] {
	const m = s.machine!;
	const used = gigabytes(m.memory_total_bytes - m.memory_available_bytes);
	const all = gigabytes(m.memory_total_bytes);
	const free = gigabytes(m.disk_free_bytes);
	const disk = gigabytes(m.disk_total_bytes);
	return [
		{ label: 'CPU', value: percent(m.cpu_percent), note: `${m.cpus} vCPU`, line: `${percent(m.cpu_percent)} of ${m.cpus} vCPU`, tone: m.cpu_percent >= highCPU ? 'warn' : undefined },
		{ label: 'Memory', value: `${used} GB`, note: `of ${all} GB`, line: `${used} of ${all} GB` },
		{ label: 'Disk free', value: `${free} GB`, note: `of ${disk} GB`, line: `${free} of ${disk} GB`, tone: m.disk_free_bytes < m.disk_total_bytes / 10 ? 'warn' : undefined },
		{ label: 'Skipped ticks', value: skippedText(m.skipped_percent), note: 'last hour', line: skippedText(m.skipped_percent), tone: (m.skipped_percent ?? 0) >= manySkipped ? 'warn' : undefined },
		{ label: 'Refused matches', value: String(m.refused_today), note: 'today', tone: m.refused_today > 0 ? 'warn' : undefined },
		{ label: 'Time lost to host', value: percent(m.steal_percent, 1), note: 'steal', line: percent(m.steal_percent, 1) }
	];
}

/** old tells that the last stored backup is over 36 hours old, or that there is none. */
export function old(s: Server, now: number): boolean {
	return !!s.backup && (!s.backup.stored || now - new Date(s.backup.stored).getTime() > 36 * 3_600_000);
}

export function backupLine(s: Server, now: number): string {
	const b = s.backup;
	if (!b?.stored) return 'None is stored';
	return `${ago(b.stored, now)}${b.size ? `, ${megabytes(b.size)}` : ''}, stored`;
}
