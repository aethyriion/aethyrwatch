import { count, megabytes, minutes } from '#lib/format.ts';
import type { Operation, Server } from '#lib/types.ts';

export interface Line {
	key: string;
	title: string;
	text: string;
	state: 'done' | 'now' | 'next' | 'failed' | 'back';
	time: string;
}

interface Step {
	key: string;
	before: [string, string];
	after?: [string, string];
}

/** cancelled tells that somebody ended the wait. Nothing went wrong then. */
export function cancelled(o: Operation): boolean {
	return !!o.ended && !o.ok && !!o.detail?.endsWith('cancelled');
}

/** steps gives the parts of an operation, with what the panel saw of each. */
export function steps(s: Server, o: Operation, now: number, short: boolean): Line[] {
	const update = o.kind === 'update';
	const over = !!o.ended;
	const back = o.steps.some((v) => v.key === 'rollback');
	const limit = s.limit ? `Sign-in limit back to ${s.limit}.` : 'No sign-in limit, as before.';
	const size = s.backup?.size ? `, ${megabytes(s.backup.size)}` : '';

	const plan: Step[] = [];
	if (update) {
		plan.push({ key: 'download', before: [`Download ${o.new}`, o.size ? megabytes(o.size) : 'And its data pack, when it is a new one'] });
		if (!o.from_copy) plan.push({ key: 'backup', before: ['Back up accounts', 'An encrypted copy in the backup store'], after: ['Back up accounts', `Stored${size}${short ? '' : ', encrypted'}`] });
	}
	const hold: Step = {
		key: 'hold',
		before: ['Hold new sign-ins', short ? 'They wait in the queue' : `New players wait in the login queue. ${s.limit ? `The limit goes back to ${s.limit} at the end.` : 'They get in at the end.'}`]
	};
	const most = count(o.matches, 'match', 'matches');
	const wait: Step = {
		key: 'wait',
		before: ['Wait for matches', o.matches ? (short ? `${o.waiting} of ${o.matches} left` : `${o.waiting} of ${most} left. At 20 minutes the ${o.kind} goes ahead anyway.`) : 'Up to 20 minutes'],
		after: [cancelled(o) ? 'Wait for matches' : 'Waited for matches', waited(o)]
	};
	if (!o.from_copy) plan.push(hold, wait);
	plan.push({
		key: 'swap',
		before: [update ? 'Swap the version' : 'Restart the server', short ? 'Everyone is disconnected' : 'Everyone still online is disconnected.'],
		after: [update ? 'Swapped the version' : 'Restarted the server', update ? `${o.new} started.` : 'It answers again.']
	});
	if (update) plan.push({ key: 'check', before: ['Check its health', short ? 'Up to 4 minutes' : 'It must answer within 4 minutes, then stay up for 45 seconds.'], after: back ? ['Health check failed', `${o.new} was not healthy.`] : ['Checked its health', 'It answers and stays up.'] });
	if (back) plan.push({ key: 'rollback', before: [`Put ${o.old} back`, 'The version and the accounts'], after: o.lost ? [`Could not put ${o.old} back`, 'No version runs that is known to work.'] : [`Put ${o.old} back`, `Accounts are as they were just before the swap. ${limit}`] });
	else plan.push({ key: 'open', before: ['Let players in again', short && s.limit ? `Limit back to ${s.limit}` : limit] });

	return plan
		.map((p): Line | null => {
			const i = o.steps.findIndex((v) => v.key === p.key);
			if (i < 0) {
				// It never came: the operation ended before it, or passed over it because no match was running.
				if (over) return null;
				return { key: p.key, title: p.before[0], text: p.before[1], state: passed(plan, p.key, o) ? 'done' : 'next', time: '' };
			}
			const next = o.steps[i + 1];
			const done = !!next || over;
			const end = next?.at ?? o.ended;
			const [title, text] = done && p.after ? p.after : p.before;
			const state = !done ? 'now' : p.key === 'check' && back ? 'failed' : p.key === 'rollback' ? (o.lost ? 'failed' : 'back') : 'done';
			return { key: p.key, title, text, state, time: minutes((end ? new Date(end).getTime() : now) - new Date(o.steps[i].at).getTime()) };
		})
		.filter((l) => l !== null);
}

/** waited says how the wait ended. */
function waited(o: Operation): string {
	if (cancelled(o)) return 'Cancelled. The matches go on.';
	const at = (key: string) => new Date(o.steps.find((v) => v.key === key)?.at ?? o.ended ?? o.began).getTime();
	if (at('swap') - at('hold') >= 20 * 60_000) return 'At 20 minutes the last ones were cut off.';
	return o.matches === 1 ? 'The match finished.' : `All ${o.matches} matches finished.`;
}

/** passed tells that a later step has begun already. */
function passed(plan: { key: string }[], key: string, o: Operation): boolean {
	const later = plan.slice(plan.findIndex((p) => p.key === key) + 1).map((p) => p.key);
	return o.steps.some((v) => later.includes(v.key));
}
