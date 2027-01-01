import type { Entry } from '#lib/types.ts';

/** recent puts who and what in one line, for the short list beside a server. */
export function recent(e: Entry): string {
	if (e.role === 'agent') return e.text;
	if (e.role === 'visitor') return `${e.actor} tried to sign in`;
	if (e.text.startsWith('Announcement:')) return `${e.actor} sent an announcement`;
	return `${e.actor} ${e.text[0].toLowerCase()}${e.text.slice(1).replace(/, \d+ players? sent home$/, '')}`;
}

/** outcome is what is added to an entry that did not simply work. */
export function outcome(e: Entry): string {
	if (e.result === 'failed') return `Failed${e.detail ? `: ${e.detail}` : ''}`;
	if (e.result === 'unknown') return 'The result is not known';
	if (e.result === 'asked') return 'No result yet';
	return '';
}
