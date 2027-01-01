import assert from 'node:assert/strict';
import test from 'node:test';
import { parts } from '#lib/dial.ts';
import { ago, brief, gigabytes, minutes, span, stamp, words } from '#lib/format.ts';
import { alike, byName } from '#lib/players.ts';
import { steps } from '#lib/steps.ts';
import type { Operation, Server } from '#lib/types.ts';

test('the dial shows one segment for each place up to 64, and arcs above', () => {
	const kinds = (list: { kind: string }[]) => ['match', 'queue', 'menu', 'free'].map((k) => list.filter((p) => p.kind === k).length);
	assert.deepEqual(kinds(parts(31, 2, 4, 60).parts), [31, 2, 4, 23]);
	assert.deepEqual(kinds(parts(0, 0, 0, 64).parts), [0, 0, 0, 64]);
	assert.deepEqual(kinds(parts(96, 6, 10, 200).parts), [1, 1, 1, 1]);
	assert.deepEqual(kinds(parts(5, 0, 1, 0).parts), [1, 0, 1, 0], 'no limit means no free places');
	assert.deepEqual(kinds(parts(0, 0, 0, 0).parts), [0, 0, 0, 1]);
	assert.equal(parts(3, 0, 0, 2).end, 360, 'game admins can be more than the places');
	for (const p of parts(1, 1, 1, 65).parts) assert.ok(p.to > p.from && p.from >= 0 && p.to <= 360);
});

test('times are said as people say them', () => {
	const now = new Date(2026, 11, 31, 14, 30);
	assert.equal(stamp(new Date(2026, 11, 31, 14, 2).toISOString(), now), 'Today, 14:02');
	assert.equal(stamp(new Date(2026, 11, 30, 23, 59).toISOString(), now), 'Yesterday, 23:59');
	assert.equal(stamp(new Date(2026, 11, 25, 16, 23).toISOString(), now), '25 Dec, 16:23');
	assert.equal(brief(new Date(2026, 11, 30, 23, 59).toISOString(), false, now), '30 Dec');
	assert.deepEqual([span(59_000), span(3 * 3_600_000), span(38 * 3_600_000), span(6 * 86_400_000)], ['less than 1 min', '3 h', '38 h', '6 days']);
	assert.deepEqual([ago(null, 0), ago(new Date(0).toISOString(), 1000)], ['never', 'just now']);
	assert.deepEqual([minutes(492_000), minutes(252_000, true), minutes(3_725_000), minutes(-5)], ['8:12', '04:12', '1:02:05', '0:00']);
	assert.deepEqual([gigabytes(9.8e9), gigabytes(16e9), words(' a  b,c ')], ['9.8', '16', 3]);
});

const at = (s: number) => new Date(1_800_000_000_000 + s * 1000).toISOString();
const server = { limit: 60, backup: { size: 3_100_000 } } as unknown as Server;
const operation = (kind: string, seen: string[], more: object = {}) =>
	({ kind, old: 'a41f2c9', new: 'b7d03e1', size: 412e6, matches: 4, waiting: 2, began: at(0), steps: seen.map((key, i) => ({ key, at: at(i * 60) })), ...more }) as unknown as Operation;
const short = (o: Operation) => steps(server, o, new Date(at(600)).getTime(), false).map((l) => `${l.key} ${l.state}`);

test('the steps of an operation', () => {
	assert.deepEqual(short(operation('update', ['download', 'backup', 'hold', 'wait'])), ['download done', 'backup done', 'hold done', 'wait now', 'swap next', 'check next', 'open next']);
	assert.deepEqual(short(operation('update', ['download', 'backup', 'hold', 'swap'])), ['download done', 'backup done', 'hold done', 'wait done', 'swap now', 'check next', 'open next'], 'no match was running');
	assert.deepEqual(short(operation('restart', ['hold', 'swap', 'open'], { ended: at(500) })), ['hold done', 'swap done', 'open done']);
	const back = operation('update', ['download', 'backup', 'hold', 'wait', 'swap', 'check', 'rollback'], { ended: at(500) });
	assert.deepEqual(short(back).slice(-3), ['swap done', 'check failed', 'rollback back']);
	const lost = operation('update', ['download', 'swap', 'check', 'rollback'], { ended: at(500), from_copy: true, lost: true });
	assert.deepEqual(short(lost), ['download done', 'swap done', 'check failed', 'rollback failed'], 'no backup and no wait after a failed rollback');
	assert.deepEqual(short(operation('update', ['download', 'swap'], { from_copy: true })), ['download done', 'swap now', 'check next', 'open next']);
	const stopped = operation('update', ['download', 'backup', 'hold', 'wait', 'open'], { ended: at(300), ok: false, detail: 'the server was not touched: cancelled' });
	assert.equal(steps(server, stopped, 0, false)[3].text, 'Cancelled. The matches go on.');
	assert.deepEqual(short(operation('update', ['download'], { ended: at(50) })), ['download done'], 'what never began is not listed');
});

test('two accounts whose names differ only in capitals stay two, side by side', () => {
	const names = ['KESK', 'Wren', 'ivo', 'kesk', 'kesko', 'wren'];
	assert.deepEqual(names.map((name) => ({ name })).sort(byName).map((a) => a.name), ['ivo', 'KESK', 'kesk', 'kesko', 'Wren', 'wren']);
	assert.deepEqual([alike('kesk', names), alike('KESK', names), alike('ivo', names)], [['KESK'], ['kesk'], []]);
});
